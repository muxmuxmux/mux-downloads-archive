package io.most.app.steam

import android.content.Context
import android.graphics.Bitmap
import android.util.Base64
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import io.most.app.AndroidCore
import io.most.shared.CoreError
import `in`.dragonbra.javasteam.enums.EResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collect
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.select
import kotlinx.serialization.json.*
import java.io.ByteArrayOutputStream
import java.security.SecureRandom
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicReference

/** Android-local owner of JavaSteam sessions. Go owns account records, credentials and chat items. */
internal class AndroidSteam(context: Context) {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val logins = ConcurrentHashMap<String, Pairing>()
    private val sessions = ConcurrentHashMap<String, SteamFriendsTransport>()
    private val jobs = ConcurrentHashMap<String, Job>()
    private val machineId: ByteArray = context.getSharedPreferences("steam", Context.MODE_PRIVATE).let { prefs ->
        val saved = prefs.getString("machineId", null)
        if (saved != null) Base64.decode(saved, Base64.NO_WRAP) else ByteArray(32).also { id ->
            SecureRandom().nextBytes(id)
            check(prefs.edit().putString("machineId", Base64.encodeToString(id, Base64.NO_WRAP)).commit())
        }
    }

    fun start() {
        scope.launch {
            AndroidCore.events.collect { event ->
                if (event.string("type") == "account.removed") {
                    val id = event.string("account_id")
                    if (id?.startsWith("steam/") == true) jobs.remove(id)?.cancel()
                }
            }
        }
        scope.launch {
            AndroidCore.callBlocking("steam.accounts", buildJsonObject {}).jsonArray.forEach { value ->
                val account = value.jsonObject
                val id = account.string("id") ?: return@forEach
                if (account.string("state") != "BAD_CREDENTIALS") startAccount(id)
            }
        }
    }

    suspend fun intercept(method: String, params: JsonObject): JsonElement? {
        val loginId = params.string("login_id")
        return when {
            method == "login.start" && params.string("network") == "steam" -> {
                if (params.string("flow_id") != "qr") throw CoreError("Steam uses QR sign-in")
                startPairing()
            }
            method == "login.wait" && loginId?.startsWith("steam:") == true ->
                waitForPairing(loginId, logins[loginId] ?: throw CoreError("Steam QR sign-in has ended"))
            method == "login.cancel" && loginId?.startsWith("steam:") == true -> {
                logins.remove(loginId)?.job?.cancelAndJoin()
                JsonNull
            }
            method == "channel.send" -> send(params)
            method == "steam.friend_send" -> send(params, first = true)
            method == "chat.blocking" -> personAction(params, params.string("action").orEmpty())
            method == "chat.remove_connection" -> personAction(params, "remove_connection")
            method == "person.connect" && params.string("network") == "steam" -> addFriend(params)
            else -> null
        }
    }

    private class Pairing {
        val challenges = Channel<String>(Channel.CONFLATED)
        val done = CompletableDeferred<String>()
        lateinit var job: Job
    }

    private suspend fun startPairing(): JsonObject {
        val loginId = "steam:${UUID.randomUUID()}"
        val pairing = Pairing()
        logins[loginId] = pairing
        pairing.job = scope.launch {
            val account = AtomicReference<String?>(null)
            val transport = createTransport(account)
            var transferred = false
            try {
                transport.connect()
                val credentials = transport.approveQr { pairing.challenges.trySend(it) }
                val ownId = transport.logOn(credentials)
                val id = "steam/$ownId"
                jobs.remove(id)?.cancelAndJoin()
                AndroidCore.callBlocking("steam.register", buildJsonObject {
                    put("id", id)
                    put("account", buildJsonObject {
                        put("account_name", credentials.accountName)
                        put("refresh_token", credentials.refreshToken)
                    })
                })
                account.set(id)
                startAccount(id, transport, ownId)
                transferred = true
                pairing.done.complete(id)
            } catch (e: CancellationException) {
                pairing.done.cancel(e)
                throw e
            } catch (_: Exception) {
                pairing.done.completeExceptionally(CoreError("Steam sign-in could not finish"))
            } finally {
                if (!transferred) transport.close()
            }
        }
        return try {
            waitForPairing(loginId, pairing)
        } catch (e: Exception) {
            logins.remove(loginId, pairing)
            pairing.job.cancel()
            throw e
        }
    }

    private suspend fun waitForPairing(id: String, pairing: Pairing): JsonObject = try {
        select {
            pairing.done.onAwait { account ->
                logins.remove(id, pairing)
                buildJsonObject {
                    put("login_id", id)
                    put("network", "steam")
                    put("account_id", account)
                    put("done", true)
                }
            }
            pairing.challenges.onReceive { challenge ->
                buildJsonObject {
                    put("login_id", id)
                    put("network", "steam")
                    put("done", false)
                    put("qr_png", qrPng(challenge))
                    put("step", buildJsonObject {
                        put("type", "display_and_wait")
                        put("step_id", "most.steam.qr")
                        put("instructions", "Scan this code with Steam Guard in Steam Mobile and approve the sign-in.")
                        put("display_and_wait", buildJsonObject {
                            put("type", "qr")
                            put("data", challenge)
                        })
                    })
                }
            }
        }
    } catch (e: Exception) {
        logins.remove(id, pairing)
        pairing.job.cancel()
        throw e
    }

    private fun startAccount(id: String, initial: SteamFriendsTransport? = null, initialId: Long = 0) {
        val job = scope.launch(start = kotlinx.coroutines.CoroutineStart.LAZY) {
            var next = initial
            while (isActive) {
                val existing = next
                next = null
                val transport = existing ?: createTransport(AtomicReference(id))
                var needsApproval = false
                try {
                    val ownId = if (existing != null) initialId else {
                        state(id, "CONNECTING")
                        val data = AndroidCore.callBlocking("steam.credentials", accountParams(id)).jsonObject
                        transport.connect()
                        transport.logOn(SteamCredentials(
                            requireNotNull(data.string("account_name")), requireNotNull(data.string("refresh_token")),
                        ))
                    }
                    check(id == "steam/$ownId") { "Steam account changed" }
                    sessions[id] = transport
                    state(id, "CONNECTED")
                    coroutineScope {
                        val avatarQueue = MutableStateFlow(emptyList<SteamRosterFriend>())
                        val rosterSync = launch { synchronizeRoster(id, ownId, transport, avatarQueue) }
                        val gameSync = launch {
                            transport.rosterChanges.collect {
                                delay(1_000)
                                try {
                                    while (transport.resolveGameNames()) delay(1_000)
                                } catch (e: CancellationException) {
                                    throw e
                                } catch (_: Exception) {
                                    // Presence remains usable when Steam omits public product info.
                                }
                            }
                        }
                        val avatarSync = launch { synchronizeAvatars(id, transport, avatarQueue) }
                        try {
                            synchronizeHistory(id, ownId, transport)
                            transport.disconnected.await()
                        } finally {
                            rosterSync.cancelAndJoin()
                            avatarSync.cancelAndJoin()
                            gameSync.cancelAndJoin()
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: SteamRequestException) {
                    needsApproval = e.result in setOf(EResult.InvalidPassword, EResult.AccessDenied, EResult.Expired)
                } catch (_: Exception) {
                    // A connection or local storage failure can be retried using the saved token.
                } finally {
                    sessions.remove(id, transport)
                    transport.close()
                }
                if (needsApproval) {
                    state(id, "BAD_CREDENTIALS")
                    break
                }
                state(id, "TRANSIENT_DISCONNECT")
                delay(30_000)
            }
        }
        jobs.put(id, job)?.cancel()
        job.invokeOnCompletion { jobs.remove(id, job) }
        job.start()
    }

    private fun createTransport(account: AtomicReference<String?>) =
        SteamFriendsTransport(scope, machineId, { event ->
            account.get()?.let { id ->
                scope.launch { runCatching { deliver(id, event) } }
            }
        })

    /** Passes one received Friends event to Go. Nothing here sends anything to Steam. */
    private fun deliver(id: String, event: SteamFriendEvent) {
        when (event) {
            is SteamFriendMessage -> ingest(id, listOf(event), backfill = false)
            is SteamTyping -> AndroidCore.callBlocking("steam.typing", buildJsonObject {
                put("id", id)
                put("peer", event.peerId.toString())
            })
            is SteamReaction -> AndroidCore.callBlocking("steam.reaction", buildJsonObject {
                put("id", id)
                put("reaction", steamReactionJson(event))
            })
            is SteamReadAck -> AndroidCore.callBlocking("steam.read", buildJsonObject {
                put("id", id)
                put("peer", event.peerId.toString())
                put("timestamp", event.timestampSeconds)
            })
        }
    }

    private suspend fun synchronizeRoster(
        id: String, ownId: Long, transport: SteamFriendsTransport,
        avatarQueue: MutableStateFlow<List<SteamRosterFriend>>,
    ) {
        var saved: SteamRosterSnapshot? = null
        transport.rosterChanges.collect {
            // Coalesce the burst of persona names that often follows a full roster.
            delay(250)
            val roster = transport.rosterSnapshot(ownId) ?: return@collect
            if (roster == saved || sessions[id] !== transport || transport.disconnected.isCompleted) return@collect
            try {
                AndroidCore.callBlocking("steam.roster", buildJsonObject {
                    put("id", id)
                    put("friends", steamRosterPeople(roster.friends))
                    put("incoming", steamRosterPeople(roster.incoming))
                    roster.nicknames?.let { put("nicknames", steamNicknamesJson(it)) }
                })
                saved = roster
                avatarQueue.value = roster.friends.filter { it.avatarHash != null }
                    .map { SteamRosterFriend(it.id, null, it.avatarHash) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // A failed write cannot replace the previous roster.
            }
        }
    }

    private fun steamRosterPeople(people: List<SteamRosterFriend>) = buildJsonArray {
        for (person in people) {
            add(buildJsonObject {
                put("id", person.id.toString())
                person.name?.let { put("name", it) }
                person.avatarHash?.let { put("avatar_hash", it) }
                person.status?.let { put("status", it) }
                person.game?.let { put("game", it) }
                if (person.inGame) put("in_game", true)
                person.richPresence?.let { put("rich_presence", it) }
                person.lastOnline?.let { put("last_online", it) }
            })
        }
    }

    private suspend fun synchronizeAvatars(
        id: String, transport: SteamFriendsTransport, queue: MutableStateFlow<List<SteamRosterFriend>>,
    ) {
        queue.collectLatest { friends ->
            for (friend in friends) {
                if (sessions[id] !== transport || transport.disconnected.isCompleted) return@collectLatest
                try {
                    AndroidCore.callBlocking("steam.avatar", buildJsonObject {
                        put("id", id)
                        put("peer", friend.id.toString())
                        put("avatar_hash", requireNotNull(friend.avatarHash))
                    })
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    // Keep the cached photo and retry eligible avatars on the next roster or session.
                }
                kotlinx.coroutines.yield()
            }
        }
    }

    private suspend fun synchronizeHistory(id: String, ownId: Long, transport: SteamFriendsTransport) {
        try {
            for (peer in transport.activePeers()) {
                try {
                    ingest(id, transport.recentMessages(ownId, peer), backfill = true)
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    if (transport.disconnected.isCompleted) return
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // Live delivery remains available if history is temporarily unavailable.
        }
    }

    private suspend fun send(params: JsonObject, first: Boolean = false): JsonElement? {
        val target = AndroidCore.callBlocking(if (first) "steam.friend_target" else "steam.target", params)
            as? JsonObject ?: return null
        val id = requireNotNull(target.string("id"))
        val peer = requireNotNull(target.string("peer")).toLong()
        val text = params.string("text").orEmpty()
        if (text.isBlank()) throw CoreError("Enter a message")
        if (!params.string("reply_to").isNullOrEmpty()) throw CoreError("Steam quoted replies are unavailable")
        val session = sessions[id]?.takeUnless { it.disconnected.isCompleted } ?: throw CoreError("Steam is disconnected")
        if (first && !session.isConfirmedFriend(peer)) {
            throw CoreError("Steam has not confirmed this friend on the selected account")
        }
        val message = try {
            session.sendText(peer, text, UUID.randomUUID().toString())
        } catch (e: CancellationException) {
            if (!kotlin.coroutines.coroutineContext.isActive) throw e
            throw CoreError("Steam did not confirm delivery")
        } catch (_: SteamRequestException) {
            throw CoreError("Steam rejected the message")
        } catch (_: Exception) {
            throw CoreError("Steam did not confirm delivery")
        }
        return ingest(id, listOf(message), backfill = false, sent = true).single()
    }

    /**
     * Ignore, unignore or remove friend on Steam, one tap at a time (safety.md "Person actions on a
     * network"). Null hands any other network's chat to the core. Every attempt is logged in the
     * person's history through steam.person_action.
     */
    private suspend fun personAction(params: JsonObject, action: String): JsonElement? {
        val target = AndroidCore.callBlocking("steam.target", params) as? JsonObject ?: return null
        val id = requireNotNull(target.string("id"))
        val peer = requireNotNull(target.string("peer")).toLong()
        val kind = when (action) {
            "block" -> "network_block"
            "unblock" -> "network_unblock"
            "remove_connection" -> "network_remove_connection"
            "block_report_spam" -> throw CoreError("Steam reports stay in Steam")
            else -> throw CoreError("unsupported chat blocking action")
        }
        val session = sessions[id]?.takeUnless { it.disconnected.isCompleted } ?: throw CoreError("Steam is disconnected")
        val failure = try {
            when (action) {
                "block" -> session.ignoreFriend(peer, true)
                "unblock" -> session.ignoreFriend(peer, false)
                else -> session.removeFriend(peer)
            }
            null
        } catch (e: CancellationException) {
            if (!kotlin.coroutines.coroutineContext.isActive) throw e
            "Steam did not confirm"
        } catch (_: Exception) {
            "Steam did not confirm"
        }
        AndroidCore.callBlocking("steam.person_action", buildJsonObject {
            put("conversation_id", params["conversation_id"] ?: JsonNull)
            put("kind", kind)
            put("error", failure.orEmpty())
        })
        if (failure != null) throw CoreError(failure)
        return JsonNull
    }

    /**
     * Steam's Add friend on the Connect row (people.md "Connect and add"): the core checks the
     * option and returns the peer, the transport sends the request, and the core logs the attempt.
     */
    private suspend fun addFriend(params: JsonObject): JsonElement {
        val target = AndroidCore.callBlocking("steam.connect_target", params) as? JsonObject
            ?: throw CoreError("this connect action is unavailable")
        val id = requireNotNull(target.string("id"))
        val peer = requireNotNull(target.string("peer")).toLong()
        val session = sessions[id]?.takeUnless { it.disconnected.isCompleted } ?: throw CoreError("Steam is disconnected")
        val failure = try {
            session.addFriend(peer)
            null
        } catch (e: CancellationException) {
            if (!kotlin.coroutines.coroutineContext.isActive) throw e
            "Steam did not confirm"
        } catch (_: Exception) {
            "Steam did not confirm"
        }
        AndroidCore.callBlocking("steam.connect_done", buildJsonObject {
            put("person_id", params["person_id"] ?: JsonNull)
            put("account_id", id)
            put("error", failure.orEmpty())
        })
        if (failure != null) throw CoreError(failure)
        return buildJsonObject {}
    }

    private fun state(id: String, state: String) {
        runCatching {
            AndroidCore.callBlocking("steam.state", buildJsonObject { put("id", id); put("state", state) })
        }
    }

    private fun ingest(id: String, messages: List<SteamFriendMessage>, backfill: Boolean, sent: Boolean = false): JsonArray =
        AndroidCore.callBlocking(if (sent) "steam.sent" else "steam.ingest", buildJsonObject {
            put("id", id)
            put("messages", buildJsonArray {
                messages.forEach { message ->
                    add(buildJsonObject {
                        put("peer", message.peerId.toString())
                        message.peerName?.let { put("peer_name", it) }
                        put("timestamp", message.timestampSeconds)
                        put("ordinal", message.ordinal)
                        put("text", message.text)
                        put("outgoing", message.outgoing)
                        put("backfill", backfill)
                        if (message.kind != TEXT_KIND) put("kind", message.kind)
                        message.game?.let { put("game", it) }
                    })
                }
            })
        }).jsonArray

    private fun qrPng(challenge: String): String {
        val matrix = QRCodeWriter().encode(challenge, BarcodeFormat.QR_CODE, 384, 384)
        val pixels = IntArray(matrix.width * matrix.height) { index ->
            if (matrix[index % matrix.width, index / matrix.width]) 0xff000000.toInt() else 0xffffffff.toInt()
        }
        val bitmap = Bitmap.createBitmap(pixels, matrix.width, matrix.height, Bitmap.Config.ARGB_8888)
        return try {
            ByteArrayOutputStream().use { out ->
                check(bitmap.compress(Bitmap.CompressFormat.PNG, 100, out))
                Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP)
            }
        } finally {
            bitmap.recycle()
        }
    }

    private fun accountParams(id: String) = buildJsonObject { put("id", id) }
    private fun JsonObject.string(key: String) = (get(key) as? JsonPrimitive)?.contentOrNull
}
