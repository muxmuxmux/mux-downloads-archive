package io.most.app

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationChannelGroup
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.service.notification.StatusBarNotification
import android.provider.Settings
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Shader
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import androidx.core.app.RemoteInput
import androidx.core.content.ContextCompat
import androidx.core.content.pm.ShortcutInfoCompat
import androidx.core.content.pm.ShortcutManagerCompat
import androidx.core.graphics.drawable.IconCompat
import io.most.shared.Account
import io.most.shared.AvatarMember
import io.most.shared.Conversation
import io.most.shared.Item
import io.most.shared.MostJson
import io.most.shared.NoticeCategory
import io.most.shared.NotificationCategories
import io.most.shared.UiState
import io.most.shared.long
import io.most.shared.networkLabel
import io.most.shared.visibleNotificationSummaryRows
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/**
 * Who a notification belongs to, for Profiles (Work, Personal) once they exist (apps.md "Android
 * notifications"). The profile decides the group key, the channel and a header badge. Until then
 * every notification has the default profile, which keeps today's single group and channels.
 */
data class NotificationProfile(val id: String = "", val label: String = "", val color: String = "") {
    fun groupKey(base: String) = if (id.isEmpty()) base else "$base.$id"
    fun channelId(base: String) = if (id.isEmpty()) base else "${base}__$id"
    fun channelName(base: String) = if (label.isEmpty()) base else "$label: $base"
    /** Text before the network in the header, or "" for the default profile. */
    val headerBadge: String get() = label

    companion object {
        val Default = NotificationProfile()
    }
}

/**
 * Message notifications (apps.md): one MessagingStyle notification per conversation, one channel per
 * source, grouped under a summary, with sender pictures, inline pictures, the network's icon,
 * inline reply and mark read.
 */
object Notifications {
    const val CHANNEL_SERVICE = "service"
    const val CHANNEL_REMINDERS = "reminders2"
    private const val OLD_CHANNEL_REMINDERS = "reminders"
    /** Message channel IDs; "messages_" channels had no vibration and are migrated (apps.md). */
    const val MESSAGE_PREFIX = io.most.shared.MessageChannelPrefix
    private const val OLD_MESSAGE_PREFIX = "messages_"
    const val ONGOING_ID = 1
    private const val SUMMARY_ID = 2
    private const val GROUP_KEY = "io.most.app.MESSAGES"
    private const val CHANNEL_GROUP = "messages"
    const val EXTRA_CONVERSATION = "io.most.app.CONVERSATION"
    const val EXTRA_TITLE = "io.most.app.TITLE"
    const val EXTRA_PROFILE = "io.most.app.PROFILE"
    private const val EXTRA_BLAST = "io.most.app.BLAST"
    private const val EXTRA_BLAST_ITEM = "io.most.app.BLAST_ITEM"
    /** A unique ID per notification tap, so a restored activity does not route it twice. */
    const val EXTRA_TAP = "io.most.app.TAP"
    /** The tap ID of launcher shortcuts, which route every time. */
    const val TAP_SHORTCUT = "shortcut"
    const val KEY_REPLY = "reply"
    const val ACTION_REPLY = "io.most.app.REPLY"
    const val ACTION_MARK_READ = "io.most.app.MARK_READ"
    private const val MAX_LINES = 7
    private const val EXTRA_STACK_TITLE = "io.most.app.STACK_TITLE"
    private const val EXTRA_STACK_PROFILE_LABEL = "io.most.app.STACK_PROFILE_LABEL"
    private const val EXTRA_STACK_POST = "io.most.app.STACK_POST"
    private const val EXTRA_STACK_COLLAGE = "io.most.app.STACK_COLLAGE"
    private const val EXTRA_HELD_SUMMARY = "io.most.app.HELD_SUMMARY"
    private const val AVATAR_PX = 128
    /** Every network's channel exists from the start, so its notification settings open before its first message. */
    private val knownNetworks = io.most.shared.NetworkSpecs.map { it.id }

    /** Whether MainActivity is in the foreground. */
    var appResumed: Boolean
        get() = UiState.resumed.value
        set(value) { UiState.resumed.value = value }

    private data class BlastNotice(val id: Long, val itemId: Long, val name: String)

    private data class Line(
        val text: String, val ts: Long, val sender: String?, val senderKey: String?, val avatar: String,
        val picture: NotificationMedia.Picture? = null,
        /** An email's sender, subject and body, for the email layout (email.md "Notifications"). */
        val email: io.most.shared.EmailNotificationLine? = null,
        val blast: BlastNotice? = null,
        /** The item, so a mux assistant rule can fold its notification into a group (mux-ai.md "Rules"). */
        val itemId: Long = 0,
    )
    private val history = HashMap<Long, ArrayDeque<Line>>()
    private val conversations = HashMap<Long, Conversation>()
    private val categoriesByConversation = HashMap<Long, NoticeCategory?>()
    /** Each conversation's Reply action offer from its latest message's event (suggested-replies.md). */
    private val replySpecs = HashMap<Long, io.most.shared.NotificationReplySpec>()
    /** Conversations just replied to: the read that follows the reply keeps their notification. */
    private val keepOnNextRead = HashSet<Long>()
    private val avatars = object : LinkedHashMap<String, Bitmap?>(32, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Bitmap?>?) = size > 64
    }
    /** Pictures that could not be read (the file not there yet), and when: read again after [AVATAR_RETRY_MS]. */
    private val avatarMisses = HashMap<String, Long>()
    private const val AVATAR_RETRY_MS = 60_000L

    fun createChannels(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_SERVICE, "Background connection", NotificationManager.IMPORTANCE_MIN).apply {
            description = "Shown while mux keeps your networks connected"
            setShowBadge(false)
        })
        nm.createNotificationChannelGroup(NotificationChannelGroup(CHANNEL_GROUP, "Messages"))
        nm.createNotificationChannel(alertingChannel(CHANNEL_REMINDERS, "Reminders", nm.getNotificationChannel(OLD_CHANNEL_REMINDERS)).apply {
            description = "Chats you asked to be reminded about"
        })
        nm.deleteNotificationChannel(OLD_CHANNEL_REMINDERS)
        migrateMessageChannels(nm)
        for (n in knownNetworks) ensureChannel(nm, n, NotificationProfile.Default)
    }

    /**
     * A channel that alerts: high importance, the default sound and the default vibration, so a
     * message is noticed with the phone on vibrate too (apps.md "Android notifications"). When it
     * replaces an older channel, the user's own importance and sound from that one carry over.
     */
    private fun alertingChannel(id: String, name: String, previous: NotificationChannel? = null): NotificationChannel =
        NotificationChannel(id, name, previous?.importance ?: NotificationManager.IMPORTANCE_HIGH).apply {
            enableVibration(true)
            enableLights(true)
            if (previous != null) {
                if (previous.sound != Settings.System.DEFAULT_NOTIFICATION_URI) setSound(previous.sound, previous.audioAttributes)
                previous.description?.let { description = it }
                previous.group?.let { group = it }
                setShowBadge(previous.canShowBadge())
                lockscreenVisibility = previous.lockscreenVisibility
                setBypassDnd(previous.canBypassDnd())
            }
        }

    /**
     * Android ignores changes to an existing channel, and the first message channels had no
     * vibration. Each old "messages_…" channel becomes a "msg2_…" one with vibration, keeping its
     * name, group and the user's importance and sound, and the old one is deleted (once).
     */
    private fun migrateMessageChannels(nm: NotificationManager) {
        for (old in nm.notificationChannels) {
            val id = old.id
            if (!id.startsWith(OLD_MESSAGE_PREFIX)) continue
            val newId = MESSAGE_PREFIX + id.removePrefix(OLD_MESSAGE_PREFIX)
            if (nm.getNotificationChannel(newId) == null) {
                nm.createNotificationChannel(alertingChannel(newId, old.name.toString(), old))
            }
            nm.deleteNotificationChannel(id)
        }
    }

    /** One channel per source; sources beyond the chat networks (email) get theirs when first seen. */
    /**
     * The profile a conversation's notifications belong to: the one whose level won for its latest
     * message (chat-networks.md "Profiles and notifications"), or the default for Global.
     */
    private fun profileFor(conv: Conversation): NotificationProfile = synchronized(this) {
        owners[conv.id] ?: owners.values.firstOrNull { it.id.isEmpty() }
    } ?: NotificationProfile.Default

    private val owners = HashMap<Long, NotificationProfile>()

    private fun ownerOf(evt: JsonObject): NotificationProfile {
        fun str(key: String) = (evt[key] as? JsonPrimitive)?.content.orEmpty()
        val id = str("profile_id")
        // Global (no id) keeps the per-source channels and stack; it lends only its name and colour.
        return NotificationProfile(id, str("profile_name"), str("profile_color"))
    }

    /**
     * A custom profile's one channel, "<Profile> messages", in a channel group of its own, so Android's
     * settings can silence or re-sound the whole profile (apps.md "Android notifications").
     */
    private fun ensureProfileChannel(nm: NotificationManager, profile: NotificationProfile): String {
        val group = "profile_" + profile.id
        val id = MESSAGE_PREFIX + "_" + profile.id
        // Re-creating a group or channel with the same ID only renames it, so a renamed profile follows.
        nm.createNotificationChannelGroup(NotificationChannelGroup(group, profile.label))
        val existing = nm.getNotificationChannel(id)
        if (existing?.name?.toString() != "${profile.label} messages") {
            nm.createNotificationChannel(alertingChannel(id, "${profile.label} messages", existing).apply {
                this.group = group
            })
        }
        return id
    }

    /** Profiles changed: a deleted profile's channel group goes (apps.md "Android notifications"). */
    fun onProfilesChanged(context: Context) {
        val list = runCatching {
            MostJson.decodeFromJsonElement(kotlinx.serialization.serializer<io.most.shared.ProfileList>(),
                AndroidCore.callBlocking("profiles.list", JsonObject(emptyMap())))
        }.getOrNull() ?: return
        val ids = list.profiles.map { it.id }.toSet()
        val nm = context.getSystemService(NotificationManager::class.java)
        for (g in nm.notificationChannelGroups) {
            if (g.id.startsWith("profile_") && g.id.removePrefix("profile_") !in ids) nm.deleteNotificationChannelGroup(g.id)
        }
        // A renamed profile renames its group and channel.
        for (p in list.profiles) {
            if (!p.builtin && nm.getNotificationChannelGroup("profile_" + p.id) != null) {
                ensureProfileChannel(nm, NotificationProfile(p.id, p.name, p.color))
            }
        }
    }

    private fun ensureChannel(nm: NotificationManager, network: String, profile: NotificationProfile): String {
        if (profile.id.isNotEmpty()) return ensureProfileChannel(nm, profile)
        val id = MESSAGE_PREFIX + network.ifBlank { "other" }
        if (nm.getNotificationChannel(id) == null) {
            nm.createNotificationChannel(alertingChannel(id, "${networkLabel(network)} messages").apply {
                group = CHANNEL_GROUP
            })
        }
        return id
    }

    // Several accounts on one network (login-and-health.md "Several accounts per network"): each gets
    // its own channel, named after the account. A network with one account keeps its single channel.

    @Volatile
    private var accountsCache: List<Account>? = null

    /** Accounts changed: re-read them on the next notification. */
    fun onAccountsChanged() {
        accountsCache = null
    }

    private fun accounts(): List<Account> = accountsCache ?: runCatching {
        MostJson.decodeFromJsonElement(kotlinx.serialization.serializer<List<Account>>(), AndroidCore.callBlocking("accounts.list", JsonObject(emptyMap())))
    }.getOrDefault(emptyList()).also { accountsCache = it }

    /** The conversation's account when its network has more than one, else null. */
    private fun accountOf(conv: Conversation): Account? {
        val all = accounts()
        if (all.count { it.network == conv.network } < 2) return null
        return all.firstOrNull { it.id == conv.accountId }
    }

    private fun accountName(acc: Account) = io.most.shared.accountDisplayName(acc)

    private fun ensureAccountChannel(nm: NotificationManager, network: String, acc: Account, profile: NotificationProfile): String {
        if (profile.id.isNotEmpty()) return ensureProfileChannel(nm, profile)
        val id = MESSAGE_PREFIX + acc.id
        if (nm.getNotificationChannel(id) == null) {
            nm.createNotificationChannel(alertingChannel(id, "${networkLabel(network)} · ${accountName(acc)} messages").apply {
                group = CHANNEL_GROUP
            })
        }
        return id
    }

    private fun canPost(context: Context) =
        ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    fun onItemAdded(context: Context, evt: JsonObject) {
        // Profiles decide the delivery (chat-networks.md "Profiles and notifications"): a held message
        // is not posted but kept, so the next notification of the chat shows it too.
        val delivery = (evt["delivery"] as? JsonPrimitive)?.content.orEmpty()
        val held = delivery == "held"
        val sends = (evt["notify"] == JsonPrimitive(true) || held) && evt["system_allowed"] != JsonPrimitive(false)
        if (!sends && evt["otp"] == null) return
        val item = decode<Item>(evt["item"]) ?: return
        val category = NotificationCategoryPolicy.of(evt, when (item.kind) {
            "email" -> NoticeCategory.Email
            "tracking" -> null
            else -> NoticeCategory.Chat
        })
        val postAllowed = NotificationCategoryPolicy.allows(category, evt.long("notice_ts") ?: item.ts)
        val blastId = (evt["blast_id"] as? JsonPrimitive)?.content?.toLongOrNull()
        val blast = blastId?.takeIf { it > 0 }?.let {
            BlastNotice(it, item.id, (evt["blast_name"] as? JsonPrimitive)?.content.orEmpty().ifBlank { "Blast" })
        }
        // A one-time code keeps its own notification unless this message was routed to a Blast.
        if (blast == null && evt["otp"] != null &&
            CodeNotifications.onItemAdded(context, evt, silent = held || delivery == "silent",
                category = category, nativeAllowed = sends && postAllowed)
        ) return
        if (!sends || !postAllowed) return
        // A GitHub thread's title carries why the user is notified, "Review · initech/api#12 …" (github.md).
        val reason = (evt["github_reason"] as? JsonPrimitive)?.content.orEmpty()
        val conv = decode<Conversation>(evt["conversation"])?.let { if (reason.isNotEmpty()) it.copy(title = "$reason · ${it.title}") else it } ?: return
        if (item.fromMe) return
        if (appResumed && (UiState.visibleConversationId == conv.id || (blast != null && UiState.visibleBlastId == blast.id))) return
        val senderAvatar = io.most.shared.notificationAvatar((evt["sender_avatar"] as? JsonPrimitive)?.content.orEmpty(),
            item.senderName, conv.kind, conv.avatar, conv.title).uri
        val senderKey = (evt["item"] as? JsonObject)?.get("sender_identity_id")?.let { (it as? JsonPrimitive)?.content }
        // Photos, stickers, GIFs and video frames show inline; voice notes and files keep their label.
        val picture = NotificationMedia.pictureFor(context, item)
        val line = Line(item.summary.ifBlank { "New message" }, item.ts, item.senderName.ifBlank { conv.title }, senderKey, senderAvatar, picture,
            email = io.most.shared.emailNotificationLine(item, conv.title), blast = blast, itemId = item.id)
        // A mux assistant rule already claimed this item: it goes to the rule's group, never its own notification.
        val ruleGroup = if (held) null else synchronized(this) { pendingRuleGroups.remove(item.id) }
        if (ruleGroup != null) {
            addToRuleGroup(context, ruleGroup, conv, line, category, ownerOf(evt))
            return
        }
        synchronized(this) {
            categoriesByConversation[conv.id] = category
            if (held) {
                val lines = heldLines.getOrPut(conv.id) { ArrayDeque() }
                lines.addLast(line)
                while (lines.size > MAX_LINES) lines.removeFirst()
                return
            }
            val lines = history.getOrPut(conv.id) { ArrayDeque() }
            heldLines.remove(conv.id)?.let { lines.addAll(it) }
            lines.addLast(line)
            while (lines.size > MAX_LINES) lines.removeFirst()
            conversations[conv.id] = conv
            if (item.eventType == io.most.shared.KdePairRequestEvent) replySpecs.remove(conv.id)
            else replySpecs[conv.id] = io.most.shared.notificationReplySpec(evt)
            val owner = ownerOf(evt)
            owners[conv.id] = owner
            // A renamed Global renames every Global notification, so they stay in one stack.
            if (owner.id.isEmpty()) owners.replaceAll { _, o -> if (o.id.isEmpty()) owner else o }
        }
        post(context, conv.id, alert = true, silent = delivery == "silent")
    }

    /** Messages held for a profile's summary, per conversation, until the chat next notifies or is read. */
    private val heldLines = HashMap<Long, ArrayDeque<Line>>()

    fun onCategorySettings(context: Context, settings: NotificationCategories) {
        synchronized(this) {
            val disabled = categoriesByConversation.filterValues { !settings.allows(it) }.keys
            for (id in disabled) {
                heldLines.remove(id)
                history.remove(id)
                replySpecs.remove(id)
                keepOnNextRead.remove(id)
                categoriesByConversation.remove(id)
            }
        }
        synchronized(stackLock) {
            val manager = context.getSystemService(NotificationManager::class.java)
            val disabledPosts = pendingStackPosts.filterValues { !settings.allows(it.category) }.keys
            for (id in disabledPosts) {
                manager.cancel(id)
                pendingStackPosts.remove(id)
            }
            val active = runCatching { manager.activeNotifications.toList() }.getOrNull() ?: return
            val removed = mutableSetOf<String>()
            for (posted in active) {
                val n = posted.notification
                val summary = n.extras?.getString(EXTRA_HELD_SUMMARY)?.let { stored ->
                    runCatching { MostJson.parseToJsonElement(stored) as? JsonObject }.getOrNull()
                }
                if (summary != null) {
                    onProfileSummary(context, summary, refresh = true)
                } else if (!settings.allows(NotificationCategoryPolicy.of(n))) {
                    removed += posted.key
                    manager.cancel(posted.tag, posted.id)
                }
            }
            updateStacks(context, manager, active.filter { it.key !in removed }, settings)
            scheduleStackUpdate(context)
        }
    }

    /**
     * A profile's or quiet hours' summary (apps.md "Android notifications"): one notification in the
     * profile's stack with a line per chat. Tapping it opens the hub with the profile active.
     */
    fun onProfileSummary(context: Context, evt: JsonObject, refresh: Boolean = false) {
        if (!canPost(context)) return
        val owner = ownerOf(evt)
        val settings = NotificationCategoryPolicy.current() ?: return
        val original = (evt["conversations"] as? JsonArray).orEmpty()
        val chats = visibleNotificationSummaryRows(evt, settings)
        val summaryID = summaryId(owner) + 50_000
        if (refresh && chats.size == original.size) return
        if (refresh && chats.isEmpty()) NotificationManagerCompat.from(context).cancel(summaryID)
        val total = chats.sumOf { it.long("count")?.toInt() ?: 0 }
        if (total <= 0 || chats.isEmpty()) return
        val nm = context.getSystemService(NotificationManager::class.java)
        val channel = if (owner.id.isNotEmpty()) ensureProfileChannel(nm, owner) else ensureSummaryChannel(nm)
        val inbox = NotificationCompat.InboxStyle()
        // A Blast may have held both chat and mail routes. Keep category data for future
        // filtering, but combine its visible title and count.
        val display = chats.groupBy { line -> line.long("blast_id")?.let { "blast:$it" } ?: line }
            .values.map { lines -> lines.first() to lines.sumOf { it.long("count")?.toInt() ?: 0 } }
        for ((c, count) in display.take(7)) {
            val title = (c["title"] as? JsonPrimitive)?.content.orEmpty().ifBlank { "Chat" }
            inbox.addLine("$title: $count")
        }
        val quiet = (evt["quiet"] as? JsonPrimitive)?.content == "true"
        val what = "$total ${if (total == 1) "message" else "messages"} in ${display.size} ${if (display.size == 1) "chat" else "chats"}"
        val title = listOf(owner.headerBadge, what).filter { it.isNotBlank() }.joinToString(" · ")
        val onlyChat = display.singleOrNull()?.first
        val onlyBlast = (onlyChat?.get("blast_id") as? JsonPrimitive)?.content?.toLongOrNull()
        val open = if (onlyChat != null && onlyBlast != null && onlyBlast > 0L) {
            val name = (onlyChat["title"] as? JsonPrimitive)?.content.orEmpty()
            blastIntent(context, BlastNotice(onlyBlast, itemId = 0, name = name))
        } else {
            hubIntent(context, owner.id.ifEmpty { io.most.shared.GlobalProfileId })
        }
        val n = NotificationCompat.Builder(context, channel)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(if (quiet) "While quiet hours were on" else "While you were away")
            .setStyle(inbox.setSummaryText(if (quiet) "Quiet hours" else owner.label.ifBlank { null }))
            .setSubText(owner.headerBadge.ifBlank { null })
            .setGroup(owner.groupKey(GROUP_KEY) + ".summary")
            .apply { profileColor(owner)?.let { setColor(it) } }
            .setAutoCancel(true)
            .setOnlyAlertOnce(true)
            .apply {
                if (refresh) setSilent(true)
                addExtras(Bundle().apply {
                    putString(EXTRA_HELD_SUMMARY, JsonObject(evt + ("conversations" to JsonArray(chats))).toString())
                })
            }
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setContentIntent(PendingIntent.getActivity(context, summaryId(owner) + 7, open,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .build()
        try {
            NotificationManagerCompat.from(context).notify(summaryID, n)
        } catch (e: SecurityException) {
        }
    }

    /** Global's and quiet hours' summaries post here. */
    private fun ensureSummaryChannel(nm: NotificationManager): String {
        val id = "summaries"
        if (nm.getNotificationChannel(id) == null) {
            nm.createNotificationChannel(NotificationChannel(id, "Summaries", NotificationManager.IMPORTANCE_DEFAULT).apply {
                group = CHANNEL_GROUP
                description = "What arrived while a profile was outside its schedule or quiet hours were on"
            })
        }
        return id
    }

    /** The profile's colour as an ARGB int, for the notification's accent; null for Global. */
    private fun profileColor(p: NotificationProfile): Int? = when (p.color) {
        "red" -> 0xFFE5484D.toInt()
        "orange" -> 0xFFF76B15.toInt()
        "yellow" -> 0xFFE2B714.toInt()
        "green" -> 0xFF30A46C.toInt()
        "teal" -> 0xFF12A594.toInt()
        "blue" -> 0xFF3E63DD.toInt()
        "purple" -> 0xFF8E4EC6.toInt()
        "gray" -> 0xFF8B8D98.toInt()
        else -> null
    }

    /** Clear locally seen Blast copies while leaving the source's other notices and read state alone. */
    fun onBlastChanged(context: Context, evt: JsonObject) {
        if (evt["read"] != JsonPrimitive(true)) return
        val blastId = (evt["id"] as? JsonPrimitive)?.content?.toLongOrNull() ?: return
        val changed = synchronized(this) {
            for (lines in heldLines.values) lines.removeAll { it.blast?.id == blastId }
            val affected = history.filterValues { lines -> lines.removeAll { it.blast?.id == blastId } }
            val empty = affected.filterValues { lines -> lines.none { it.sender != null } }.keys
            for (id in empty) {
                history.remove(id)
                replySpecs.remove(id)
            }
            affected.keys.map { it to (it in empty) }
        }
        if (changed.isEmpty()) return
        val manager = context.getSystemService(NotificationManager::class.java)
        val active = manager.activeNotifications.map { it.id }.toSet()
        for ((id, empty) in changed) {
            val notification = notificationId(id)
            if (empty) cancelChild(context, id)
            else if (notification in active) post(context, id, alert = false, silent = true)
        }
    }

    fun onConversationChanged(context: Context, evt: JsonObject) {
        val conv = decode<Conversation>(evt["conversation"]) ?: return
        if (conv.unreadCount != 0) return
        if (synchronized(this) { keepOnNextRead.remove(conv.id) }) return
        dismiss(context, conv.id)
    }

    /** Read here or on another device: the notification goes away. */
    fun dismiss(context: Context, conversationId: Long) {
        synchronized(this) {
            keepOnNextRead.remove(conversationId); heldLines.remove(conversationId); replySpecs.remove(conversationId)
            categoriesByConversation.remove(conversationId)
            history.remove(conversationId)
        }
        cancelChild(context, conversationId)
        forgetInRuleGroups(context, conversationId)
    }

    // The mux assistant rule groups (mux-ai.md "Rules"): a Group notifications rule folds each matched item's
    // notification into one notification per account or conversation, keyed by the event's key, with
    // its unread count. Only an item that notified on its own is folded, so mute, quiet hours and
    // categories apply as usual, and the item is never shown twice.

    private data class RuleGroupRef(val key: String, val windowMs: Long, val at: Long)
    private data class RuleGroup(
        val key: String, val windowMs: Long, var started: Long, val lines: ArrayDeque<Pair<Long, Line>>,
        var conv: Conversation, var category: NoticeCategory?, var owner: NotificationProfile, var count: Int = 0,
    )
    private const val RULE_GROUP_KEY = "io.most.app.MUXAI_RULE."
    private val ruleGroups = HashMap<String, RuleGroup>()
    /** Rule groups for items whose item.added has not arrived yet. */
    private val pendingRuleGroups = object : LinkedHashMap<Long, RuleGroupRef>(16, 0.75f) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<Long, RuleGroupRef>?) = size > 64
    }

    private fun ruleGroupId(key: String) = 600_000 + (key.hashCode() and 0xffff)

    fun onRuleGroup(context: Context, evt: JsonObject) {
        fun str(k: String) = (evt[k] as? JsonPrimitive)?.content.orEmpty()
        val key = str("key").ifBlank { return }
        val itemId = str("item_id").toLongOrNull() ?: return
        val conversationId = str("conversation_id").toLongOrNull() ?: return
        val ref = RuleGroupRef(key, evt.long("window_ms") ?: 0L, System.currentTimeMillis())
        val taken = synchronized(this) {
            val lines = history[conversationId]
            val line = lines?.firstOrNull { it.itemId == itemId }
            if (lines == null || line == null) {
                pendingRuleGroups[itemId] = ref
                return
            }
            lines.remove(line)
            Triple(line, conversations[conversationId], lines.none { it.sender != null })
        }
        val (line, conv, empty) = taken
        if (empty) {
            synchronized(this) { history.remove(conversationId) }
            cancelChild(context, conversationId)
        } else post(context, conversationId, alert = false, silent = true)
        if (conv == null) return
        val category = synchronized(this) { categoriesByConversation[conversationId] }
        val owner = synchronized(this) { owners[conversationId] } ?: NotificationProfile.Default
        addToRuleGroup(context, ref, conv, line, category, owner)
    }

    private fun addToRuleGroup(context: Context, ref: RuleGroupRef, conv: Conversation, line: Line, category: NoticeCategory?, owner: NotificationProfile) {
        val now = System.currentTimeMillis()
        val alert = synchronized(this) {
            val g = ruleGroups.getOrPut(ref.key) { RuleGroup(ref.key, ref.windowMs, now, ArrayDeque(), conv, category, owner) }
            // A new coalescing window alerts once; the rest of the window updates quietly.
            val fresh = g.count == 0 || now - g.started > g.windowMs
            if (fresh) g.started = now
            g.lines.addLast(conv.id to line)
            while (g.lines.size > MAX_LINES) g.lines.removeFirst()
            g.count++
            g.conv = conv; g.category = category; g.owner = owner
            fresh
        }
        postRuleGroup(context, ref.key, alert)
    }

    private fun forgetInRuleGroups(context: Context, conversationId: Long) {
        val changed = synchronized(this) {
            ruleGroups.values.filter { g -> g.lines.any { it.first == conversationId } }.onEach { g ->
                val before = g.lines.size
                g.lines.removeAll { it.first == conversationId }
                g.count = (g.count - (before - g.lines.size)).coerceAtLeast(g.lines.size)
                if (g.lines.isEmpty()) g.count = 0
            }.map { it.key }
        }
        for (key in changed) postRuleGroup(context, key, alert = false)
    }

    private fun postRuleGroup(context: Context, key: String, alert: Boolean) {
        val nmc = NotificationManagerCompat.from(context)
        val g = synchronized(this) { ruleGroups[key]?.let { it.copy(lines = ArrayDeque(it.lines)) } } ?: return
        if (g.lines.isEmpty()) {
            synchronized(this) { ruleGroups.remove(key) }
            nmc.cancel(ruleGroupId(key))
            return
        }
        if (!canPost(context) || !NotificationCategoryPolicy.allows(g.category)) return
        val nm = context.getSystemService(NotificationManager::class.java)
        val conv = g.conv
        val account = accountOf(conv)
        val channel = if (account != null) ensureAccountChannel(nm, conv.network, account, g.owner) else ensureChannel(nm, conv.network, g.owner)
        val conversationsIn = g.lines.map { it.first }.distinct()
        val title = if (conversationsIn.size == 1) conv.title.ifBlank { networkLabel(conv.network) }
            else networkLabel(conv.network) + (account?.let { " · " + accountName(it) } ?: "")
        val countText = if (g.count == 1) "1 new message" else "${g.count} new messages"
        val style = NotificationCompat.InboxStyle().setBigContentTitle(title).setSummaryText(countText)
        for ((_, l) in g.lines) style.addLine(listOfNotNull(l.sender, l.email?.subject ?: l.text).joinToString(": "))
        val group = RULE_GROUP_KEY + key
        // A secure lock screen that hides sensitive content shows only the count.
        val public = NotificationCompat.Builder(context, channel)
            .setSmallIcon(NotificationIcons.smallIcon(conv.network))
            .setContentTitle(networkLabel(conv.network))
            .setContentText(countText)
            .setGroup(group)
            .build()
        val target = g.lines.last().first
        val open = PendingIntent.getActivity(context, ruleGroupId(key),
            conversationIntent(context, target, if (conversationsIn.size == 1) conv.title else ""),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val n = NotificationCompat.Builder(context, channel)
            .noticeCategory(g.category)
            .setSmallIcon(NotificationIcons.smallIcon(conv.network))
            .setContentTitle(title)
            .setContentText(countText)
            .setStyle(style)
            .setNumber(g.count)
            .setGroup(group)
            .setGroupSummary(true)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .setContentIntent(open)
            .setAutoCancel(true)
            .setOnlyAlertOnce(!alert)
            .setSilent(!alert)
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setSubText(listOf(g.owner.headerBadge, "Grouped by a mux assistant rule").filter { it.isNotBlank() }.joinToString(" · "))
            .setWhen(g.lines.last().second.ts)
            .build()
        try {
            nmc.notify(ruleGroupId(key), n)
        } catch (e: SecurityException) {
            // Permission revoked between the check and the post.
        }
    }

    fun addOwnReply(context: Context, conversationId: Long, text: String) {
        synchronized(this) {
            val lines = history[conversationId] ?: return
            lines.addLast(Line(text, System.currentTimeMillis(), null, null, ""))
            while (lines.size > MAX_LINES) lines.removeFirst()
            keepOnNextRead += conversationId
        }
        post(context, conversationId, alert = false)
    }

    fun replyFailed(context: Context, conversationId: Long, error: String) {
        synchronized(this) {
            val lines = history[conversationId] ?: return
            lines.addLast(Line("Reply not sent: $error", System.currentTimeMillis(), null, null, ""))
        }
        post(context, conversationId, alert = false)
    }

    /** A snooze came due (views.md "Reminders and snooze"): name the chat; tapping opens it. */
    fun onReminder(context: Context, evt: JsonObject) {
        val category = NotificationCategoryPolicy.of(evt,
            if ((evt["network"] as? JsonPrimitive)?.content in io.most.shared.EmailNetworks) NoticeCategory.Email else NoticeCategory.Chat)
        if (evt["notify"] == JsonPrimitive(false) ||
            !NotificationCategoryPolicy.allows(category, NotificationCategoryPolicy.timeOf(evt)) || !canPost(context)) return
        val title = (evt["title"] as? JsonPrimitive)?.content.orEmpty().ifBlank { "A chat" }
        val conversationId = (evt["conversation_id"] as? JsonPrimitive)?.content?.toLongOrNull() ?: return
        val threadId = (evt["thread_id"] as? JsonPrimitive)?.content.orEmpty()
        val open = conversationIntent(context, conversationId, title)
        val id = 500_000 + (threadId.hashCode() and 0xffff)
        val n = NotificationCompat.Builder(context, CHANNEL_REMINDERS)
            .noticeCategory(category)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Snoozed: $title")
            .setContentText("You snoozed this chat until now")
            .setCategory(NotificationCompat.CATEGORY_REMINDER)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, id, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .apply { avatarIcon(context, (evt["avatar"] as? JsonPrimitive)?.content.orEmpty())?.let { setLargeIcon(it.toIcon(context)) } }
            .build()
        try {
            NotificationManagerCompat.from(context).notify(id, n)
        } catch (e: SecurityException) {
        }
    }

    /**
     * An event reminder (calendar-meetings.md "Event reminders"): "Team sync in 10 min", with Join
     * when the event has a meeting link; tapping it opens the event's conversation.
     */
    fun onEventReminder(context: Context, evt: JsonObject) {
        if (!NotificationCategoryPolicy.allows(NoticeCategory.Calendar, NotificationCategoryPolicy.timeOf(evt)) || !canPost(context)) return
        fun str(key: String) = (evt[key] as? JsonPrimitive)?.content.orEmpty()
        val title = str("title").ifBlank { "An event" }
        val conversationId = str("conversation_id").toLongOrNull() ?: return
        val itemId = str("item_id").toLongOrNull() ?: 0L
        val minutes = str("minutes").toIntOrNull() ?: 0
        val start = str("start_ts").toLongOrNull() ?: 0L
        val joinUrl = str("join_url")
        val now = System.currentTimeMillis()
        val remaining = (start - now + 59_999) / 60_000
        val text = when {
            start < now - 60_000 -> "Started " + io.most.shared.friendlyTime(start, now)
            remaining <= 0 -> "Starting now"
            remaining < 60 -> "In $remaining min"
            else -> "Starts " + io.most.shared.friendlyTime(start, now)
        } + str("location").takeIf { it.isNotBlank() && !it.startsWith("http") }?.let { " · $it" }.orEmpty()
        val id = 600_000 + ((itemId * 31 + minutes).toInt() and 0xffff)
        val open = conversationIntent(context, conversationId, title)
        val n = NotificationCompat.Builder(context, CHANNEL_REMINDERS)
            .noticeCategory(NoticeCategory.Calendar)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(text)
            .setCategory(NotificationCompat.CATEGORY_EVENT)
            .setSilent(str("delivery") == "silent")
            .setOnlyAlertOnce(true)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, id, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .apply {
                if (joinUrl.isNotBlank()) {
                    val join = Intent(Intent.ACTION_VIEW, android.net.Uri.parse(joinUrl)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    addAction(0, io.most.shared.joinLabel(str("join_kind")),
                        PendingIntent.getActivity(context, id + 1, join, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
                }
            }
            .build()
        try {
            NotificationManagerCompat.from(context).notify(id, n)
        } catch (e: SecurityException) {
        }
    }

    /** Graph's birthday channel, made the first time one is announced (graph.md "Birthday notifications"). */
    private const val CHANNEL_BIRTHDAYS = "graph_birthdays"
    const val EXTRA_SCREEN = "io.most.app.SCREEN"
    const val EXTRA_PERSON = "io.most.app.PERSON"

    /** A birthday of the day (graph.md "Birthday notifications"); tapping it opens Today. */
    fun onGraphBirthday(context: Context, evt: JsonObject) {
        if (!NotificationCategoryPolicy.allows(NoticeCategory.Calendar, NotificationCategoryPolicy.timeOf(evt)) || !canPost(context)) return
        fun str(key: String) = (evt[key] as? JsonPrimitive)?.content.orEmpty()
        val nm = context.getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_BIRTHDAYS) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL_BIRTHDAYS, "Birthdays and visitors", NotificationManager.IMPORTANCE_DEFAULT).apply {
                description = "Birthdays of the day and people in town, from Graph"
            })
        }
        val id = 700_000 + (str("key").hashCode() and 0xffff)
        val personId = str("person_id").toLongOrNull() ?: 0L
        val open = Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://person/$personId"))
            .putExtra(EXTRA_SCREEN, "person")
            .putExtra(EXTRA_PERSON, personId)
            .putExtra(EXTRA_TAP, newTap())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        val n = NotificationCompat.Builder(context, CHANNEL_BIRTHDAYS)
            .noticeCategory(NoticeCategory.Calendar)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(str("title").ifBlank { "A birthday today" })
            .setContentText(if (str("kind") == "in_town") "Say hello" else "Say happy birthday")
            .setCategory(NotificationCompat.CATEGORY_EVENT)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, id, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .apply { avatarIcon(context, str("avatar"))?.let { setLargeIcon(it.toIcon(context)) } }
            .build()
        try {
            NotificationManagerCompat.from(context).notify(id, n)
        } catch (e: SecurityException) {
        }
    }

    private const val CHANNEL_REQUESTS = "requests"

    /**
     * A new request (requests.md "Notifications"): one quiet notification, no sound or vibration, on
     * its own channel; tapping it opens Requests. The core says whether the user's switch allows it.
     */
    fun onRequest(context: Context, evt: JsonObject) {
        val category = NotificationCategoryPolicy.of(evt, NoticeCategory.Chat)
        if ((evt["notify"] as? JsonPrimitive)?.content != "true" ||
            !NotificationCategoryPolicy.allows(category, NotificationCategoryPolicy.timeOf(evt)) || !canPost(context)) return
        val req = evt["request"] as? JsonObject ?: return
        fun str(key: String) = (req[key] as? JsonPrimitive)?.content.orEmpty()
        val nm = context.getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_REQUESTS) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL_REQUESTS, "Requests", NotificationManager.IMPORTANCE_LOW).apply {
                description = "Message requests, friend requests and invitations"
                setSound(null, null)
                enableVibration(false)
            })
        }
        val id = 800_000 + (str("id").hashCode() and 0xffff)
        val open = Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://requests/" + str("id")))
            .putExtra(EXTRA_SCREEN, "requests")
            .putExtra(EXTRA_TAP, newTap())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        val spec = io.most.shared.requestNotificationSpec(req)
        val n = NotificationCompat.Builder(context, CHANNEL_REQUESTS)
            .noticeCategory(category)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(spec.title)
            .setContentText(spec.text)
            .apply { requestAvatarIcon(context, spec)?.let { setLargeIcon(it.toIcon(context)) } }
            .setSilent(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .setCategory(NotificationCompat.CATEGORY_SOCIAL)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, id, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .build()
        try {
            NotificationManagerCompat.from(context).notify(id, n)
        } catch (e: SecurityException) {
        }
    }

    /**
     * The requester's round, badged picture (requests.md "Notifications"), through the same
     * [avatarIcon] as a message's sender. Reading the picture may wait on the core, so it gets
     * [REQUEST_AVATAR_TIMEOUT_MS]; a slow or missing one leaves the badged letter avatar.
     */
    private fun requestAvatarIcon(context: Context, spec: io.most.shared.RequestNotificationSpec): IconCompat? {
        val letter = { avatarIcon(context, "", spec.badgeNetwork, spec.avatar.letterName) }
        if (spec.avatar.uri.isBlank()) return letter()
        val picture = java.util.concurrent.CompletableFuture.supplyAsync {
            avatarIcon(context, spec.avatar.uri, spec.badgeNetwork, spec.avatar.letterName)
        }
        return runCatching { picture.get(REQUEST_AVATAR_TIMEOUT_MS, java.util.concurrent.TimeUnit.MILLISECONDS) }.getOrNull()
            ?: letter()
    }

    private const val REQUEST_AVATAR_TIMEOUT_MS = 2_000L

    private fun notificationId(conversationId: Long) = (1000 + conversationId).toInt()

    private fun shortcutId(conversationId: Long) = "conversation_$conversationId"

    private fun openIntent(context: Context, conv: Conversation) = conversationIntent(context, conv.id, conv.title)

    /**
     * Opens a conversation in MainActivity, from a notification, a shortcut or the call screen. Its
     * data URI makes it a distinct PendingIntent per conversation whatever the request code (Android
     * matches PendingIntents by action, data and component, not extras), so two notifications never
     * overwrite each other's target.
     */
    fun conversationIntent(context: Context, conversationId: Long, title: String, tap: String = newTap()): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://conversation/$conversationId"))
            .putExtra(EXTRA_CONVERSATION, conversationId)
            .putExtra(EXTRA_TITLE, title)
            .putExtra(EXTRA_TAP, tap)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    /** Opens the hub in a profile (a summary's tap). */
    fun hubIntent(context: Context, profileId: String): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://hub/" + android.net.Uri.encode(profileId)))
            .putExtra(EXTRA_PROFILE, profileId)
            .putExtra(EXTRA_TAP, newTap())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    fun personConversationIntent(context: Context, personId: Long, profileId: String, noticeId: Long): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://multi-send-failure/$noticeId"))
            .putExtra(EXTRA_SCREEN, "multi_send_failure")
            .putExtra(EXTRA_PERSON, personId)
            .putExtra(EXTRA_PROFILE, profileId)
            .putExtra(EXTRA_TAP, newTap())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    /** Opens a person's view, in [profileId] when set: a person's Direct Share target as a launcher shortcut. */
    fun personIntent(context: Context, personId: Long, profileId: String?): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://person/$personId"))
            .putExtra(EXTRA_SCREEN, "person")
            .putExtra(EXTRA_PERSON, personId)
            .apply { profileId?.let { putExtra(EXTRA_PROFILE, it) } }
            .putExtra(EXTRA_TAP, TAP_SHORTCUT)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    private fun blastIntent(context: Context, blast: BlastNotice): Intent =
        Intent(context, MainActivity::class.java)
            .setAction(Intent.ACTION_VIEW)
            .setData(android.net.Uri.parse("most://blast/${blast.id}/${blast.itemId}"))
            .putExtra(EXTRA_BLAST, blast.id)
            .putExtra(EXTRA_BLAST_ITEM, blast.itemId)
            .putExtra(EXTRA_TAP, newTap())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)

    private fun newTap() = java.util.UUID.randomUUID().toString()

    /** Where a tapped intent goes, or null when it is not a notification's. */
    fun navRequestOf(intent: Intent): io.most.shared.NavRequest? = if (intent.getStringExtra(EXTRA_SCREEN) == "multi_send_failure" &&
        intent.getLongExtra(EXTRA_PERSON, 0) > 0 && !intent.getStringExtra(EXTRA_PROFILE).isNullOrBlank())
        io.most.shared.NavRequest.Person(intent.getLongExtra(EXTRA_PERSON, 0), intent.getStringExtra(EXTRA_PROFILE))
        else if (intent.getStringExtra(EXTRA_SCREEN) == "person" && intent.getLongExtra(EXTRA_PERSON, 0) != 0L)
            io.most.shared.NavRequest.Person(intent.getLongExtra(EXTRA_PERSON, 0), intent.getStringExtra(EXTRA_PROFILE)?.takeIf { it.isNotBlank() })
        else if (intent.getLongExtra(EXTRA_BLAST, 0) > 0L)
            io.most.shared.NavRequest.Blast(intent.getLongExtra(EXTRA_BLAST, 0), intent.getLongExtra(EXTRA_BLAST_ITEM, 0))
        else if (intent.getStringExtra(EXTRA_SCREEN) == "requests") io.most.shared.NavRequest.Requests
        // A place in Settings by its route key, e.g. "settings:codes" (SettingsRoutes.kt).
        else if (intent.getStringExtra(EXTRA_SCREEN)?.startsWith("settings:") == true)
            io.most.shared.NavRequest.Settings(intent.getStringExtra(EXTRA_SCREEN)!!.removePrefix("settings:"))
        else if (intent.getStringExtra(EXTRA_SCREEN) == "otp" || intent.getStringExtra(EXTRA_SCREEN) == "otp_not")
            io.most.shared.codeNotificationRequest(intent.getStringExtra(EXTRA_SCREEN), intent.getLongExtra(CodeNotifications.EXTRA_ITEM, 0))
        else io.most.shared.notificationRequest(
        intent.getLongExtra(EXTRA_CONVERSATION, 0), intent.getStringExtra(EXTRA_TITLE), intent.getStringExtra(EXTRA_PROFILE),
    )

    private fun post(context: Context, conversationId: Long, alert: Boolean, silent: Boolean = false) {
        if (!canPost(context)) return
        val category = synchronized(this) { categoriesByConversation[conversationId] }
        if (!NotificationCategoryPolicy.allows(category)) return
        val (conv, lines) = synchronized(this) { conversations[conversationId] to history[conversationId]?.toList() }
        // After the user's own reply, the choices go: they answered the message they were for.
        val spec = synchronized(this) { replySpecs[conversationId] }?.let { if (lines?.lastOrNull()?.sender == null) it.copy(choices = emptyList()) else it }
            ?: io.most.shared.NotificationReplySpec(emptyList(), allowGenerated = true, label = "Reply")
        if (conv == null || lines.isNullOrEmpty()) return
        val blast = lines.lastOrNull { it.sender != null }?.blast
        val nm = context.getSystemService(NotificationManager::class.java)
        val profile = profileFor(conv)
        val account = accountOf(conv)
        val channel = if (account != null) ensureAccountChannel(nm, conv.network, account, profile) else ensureChannel(nm, conv.network, profile)

        // An email thread is a conversation with its senders (email.md "Notifications"): each email
        // is a message from its sender's person, with the sender's picture as the app shows it, the
        // subject and, on the newest, the body.
        val emailLines = lines.filter { it.email != null }
        val emailText = io.most.shared.emailNotificationText(emailLines.mapNotNull { it.email })
        val appearance = notificationConversationAppearance(
            conv, emailText != null, emailLines.mapNotNull { it.email?.sender }.distinct().size,
        )
        val groupStyle = blast != null || appearance.group
        val me = Person.Builder().setName("You").setKey("me").build()
        val messaging = NotificationCompat.MessagingStyle(me)
            .setConversationTitle(blast?.name ?: if (appearance.group) emailText?.title ?: conv.title else null)
            .setGroupConversation(groupStyle)
        val people = HashMap<String, Person>()
        // A sender can acquire a photo while older lines are still in the notification.
        val directSender = if (appearance.directSenderIcon) lines.lastOrNull { it.sender != null } else null
        val directPerson = directSender?.let { line ->
            val name = line.sender ?: conv.title
            val key = line.senderKey ?: name
            val icon = avatarIcon(context, line.avatar, conv.network, name, fallbackUri = conv.avatar)
            Person.Builder().setName(name).setKey(key).setIcon(icon).build().also { people[key] = it }
        }
        for (l in lines) {
            val email = l.email
            val sender = (email?.sender?.ifBlank { null } ?: l.sender)?.let { name ->
                val key = l.senderKey ?: name
                people.getOrPut(key) {
                    Person.Builder().setName(name).setKey(key).setIcon(avatarIcon(context, l.avatar, conv.network, name)).build()
                }
            }
            val text = email?.messageText(showBody = l === emailLines.last()) ?: l.text
            val message = NotificationCompat.MessagingStyle.Message(text, l.ts, sender)
            l.picture?.let { message.setData(it.mime, it.uri) }
            messaging.addMessage(message)
        }
        val style: NotificationCompat.Style = messaging
        val latestEmail = emailLines.lastOrNull()
        val emailPerson = latestEmail?.let { l -> people[l.senderKey ?: l.email?.sender.orEmpty()] }
        val emailIcon = latestEmail?.takeIf { appearance.newestEmailSenderIcon }?.let { l ->
            avatarIcon(context, l.avatar, conv.network, l.email?.sender.orEmpty())
        }
        val collage = appearance.members.takeIf { it.isNotEmpty() }?.let { conversationMemberAvatar(context, conv.network, it) }
        val conversationIcon = collage ?: emailIcon ?: directPerson?.icon ?: avatarIcon(context, conv.avatar, conv.network, conv.title)

        // A long-lived shortcut puts the notification in Android's Conversations section.
        val shortcut = ShortcutInfoCompat.Builder(context, shortcutId(conv.id))
            .setShortLabel((emailText?.title ?: conv.title).ifBlank { networkLabel(conv.network) })
            .setLongLived(true)
            .setIntent(conversationIntent(context, conv.id, conv.title, tap = TAP_SHORTCUT))
            .setIcon(conversationIcon ?: IconCompat.createWithResource(context, R.drawable.ic_launcher))
            .apply {
                if (!appearance.group) {
                    val person = if (emailText != null) emailPerson else directPerson ?: people.values.firstOrNull()
                    person?.let { setPerson(it) }
                }
            }
            .build()
        runCatching { ShortcutManagerCompat.pushDynamicShortcut(context, shortcut) }

        val requestCode = conversationId.toInt()
        val openPi = PendingIntent.getActivity(context, requestCode, blast?.let { blastIntent(context, it) } ?: openIntent(context, conv),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        // RemoteInput needs a mutable PendingIntent. The receiver sends only what the user typed or the
        // choice the user tapped, never by itself. The choices are the learned suggestions that cleared
        // the threshold. Android's System UI shows an app's choices instead of the assistant's
        // generated replies, never both, so a message with none of ours carries no choices and the
        // system's own smart replies may appear (suggested-replies.md "System suggestions").
        val replyPi = PendingIntent.getBroadcast(
            context, requestCode,
            Intent(context, ReplyReceiver::class.java).setAction(ACTION_REPLY).putExtra(EXTRA_CONVERSATION, conversationId),
            PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val reply = NotificationCompat.Action.Builder(0, spec.label, replyPi)
            .addRemoteInput(RemoteInput.Builder(KEY_REPLY).setLabel(spec.label)
                .apply { if (spec.choices.isNotEmpty()) setChoices(spec.choices.toTypedArray()) }
                .build())
            .setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_REPLY)
            .setAllowGeneratedReplies(spec.allowGenerated)
            .setShowsUserInterface(false)
            .build()
        val markReadPi = PendingIntent.getBroadcast(
            context, requestCode,
            Intent(context, ReplyReceiver::class.java).setAction(ACTION_MARK_READ).putExtra(EXTRA_CONVERSATION, conversationId),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val markRead = NotificationCompat.Action.Builder(0, "Mark read", markReadPi)
            .setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_MARK_AS_READ)
            .setShowsUserInterface(false)
            .build()

        val header = listOf(blast?.let { "Blast" }.orEmpty(), profile.headerBadge, networkLabel(conv.network) + (account?.let { " · " + accountName(it) } ?: ""))
            .filter { it.isNotBlank() }.joinToString(" · ")
        // A secure lock screen that hides sensitive content shows only this: no sender, text or picture.
        val newCount = lines.count { it.sender != null }
        val public = NotificationCompat.Builder(context, channel)
            .setSmallIcon(NotificationIcons.smallIcon(conv.network))
            .setContentTitle(networkLabel(conv.network))
            .setContentText(if (newCount == 1) "1 new message" else "$newCount new messages")
            .setSubText(profile.headerBadge.ifBlank { null })
            .setGroup(profile.groupKey(GROUP_KEY))
            .build()
        val stackPost = newTap()
        val n = NotificationCompat.Builder(context, channel)
            .noticeCategory(category)
            .addExtras(Bundle().apply {
                putString(EXTRA_STACK_TITLE, blast?.name ?: emailText?.title ?: conv.title)
                putString(EXTRA_STACK_PROFILE_LABEL, profile.headerBadge)
                putString(EXTRA_STACK_POST, stackPost)
                if (collage != null) putBoolean(EXTRA_STACK_COLLAGE, true)
            })
            .setSmallIcon(NotificationIcons.smallIcon(conv.network))
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .setStyle(style)
            .setContentTitle(blast?.name ?: emailText?.title ?: conv.title)
            .apply { emailText?.let { setContentText(it.text) } }
            .setContentIntent(openPi)
            .setAutoCancel(true)
            .setOnlyAlertOnce(!alert)
            // Delivered silently: listed, but no sound, vibration or heads-up (apps.md).
            .setSilent(silent)
            .apply { profileColor(profile)?.let { setColor(it) } }
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setAllowSystemGeneratedContextualActions(spec.allowGenerated)
            .setSubText(header)
            .setShortcutId(shortcut.id)
            .setGroup(profile.groupKey(GROUP_KEY))
            .setWhen(lines.last().ts)
            .setNumber(lines.size)
            .apply {
                if (emailText != null || appearance.group || directPerson != null) {
                    conversationIcon?.let { setLargeIcon(it.toIcon(context)) }
                }
            }
            .apply {
                if (blast == null) {
                    if (conv.network !in io.most.shared.ReceiveOnlyEmailNetworks) addAction(reply)
                    addAction(markRead)
                }
            }
            .build()
        synchronized(stackLock) {
            try {
                if (NotificationCategoryPolicy.allows(category)) {
                    val id = notificationId(conversationId)
                    NotificationManagerCompat.from(context).notify(id, n)
                    if (channelAllowsStack(nm, channel)) {
                        pendingStackPosts[id] = PendingStackPost(profile.groupKey(GROUP_KEY), stackPost, category)
                    }
                    scheduleStackUpdate(context)
                }
            } catch (e: SecurityException) {
                // Permission revoked between the check and the post.
            }
        }
    }

    private data class PendingStackPost(val group: String, val token: String, val category: NoticeCategory?)
    private val stackLock = Any()
    private val pendingStackPosts = HashMap<Int, PendingStackPost>()
    private val stackHandler = Handler(Looper.getMainLooper())
    private var stackUpdateScheduled = false

    private fun cancelChild(context: Context, conversationId: Long) = synchronized(stackLock) {
        val id = notificationId(conversationId)
        NotificationManagerCompat.from(context).cancel(id)
        pendingStackPosts.remove(id)
        scheduleStackUpdate(context)
    }

    /** Android posts asynchronously. Coalesce events before reading back the children. */
    private fun scheduleStackUpdate(context: Context, retry: Boolean = true) {
        if (stackUpdateScheduled) return
        stackUpdateScheduled = true
        val app = context.applicationContext
        stackHandler.postDelayed({
            val settings = NotificationCategoryPolicy.current()
            synchronized(stackLock) {
                stackUpdateScheduled = false
                val manager = app.getSystemService(NotificationManager::class.java)
                val active = runCatching { manager.activeNotifications.toList() }.getOrNull()
                if (active != null) updateStacks(app, manager, active, settings)
                if (retry && pendingStackPosts.isNotEmpty()) scheduleStackUpdate(app, retry = false)
            }
        }, 250)
    }

    private fun isConversationChild(posted: StatusBarNotification): Boolean =
        isStackConversation(posted.id, posted.tag, posted.notification.shortcutId,
            posted.notification.flags and Notification.FLAG_GROUP_SUMMARY != 0)

    private fun channelAllowsStack(manager: NotificationManager, id: String): Boolean {
        val channel = manager.getNotificationChannel(id) ?: return false
        return channel.importance != NotificationManager.IMPORTANCE_NONE &&
            channel.group?.let { manager.getNotificationChannelGroup(it)?.isBlocked } != true
    }

    /** Update a summary under the same Android key and group. Canceling it can cancel its children. */
    private fun updateStacks(
        context: Context,
        manager: NotificationManager,
        active: List<StatusBarNotification>,
        settings: NotificationCategories?,
    ) {
        if (!canPost(context)) return
        for ((group, records) in active.groupBy { it.notification.group }) {
            val profileId = messageStackProfile(group, GROUP_KEY) ?: continue
            val groupKey = requireNotNull(group)
            val summaryTag = "message_stack:$groupKey"
            val existing = records.firstOrNull {
                it.notification.flags and Notification.FLAG_GROUP_SUMMARY != 0 &&
                    (it.tag == summaryTag && it.id == SUMMARY_ID ||
                        it.tag == null && it.id == summaryId(NotificationProfile(profileId)))
            }
            val groupedChildren = records.filter { it.notification.flags and Notification.FLAG_GROUP_SUMMARY == 0 }
            val conversations = groupedChildren.filter(::isConversationChild)
            for (child in conversations) {
                val pending = pendingStackPosts[child.id] ?: continue
                if (pending.token == child.notification.extras?.getString(EXTRA_STACK_POST)) {
                    pendingStackPosts.remove(child.id)
                }
            }
            val allowed = conversations.filter {
                it.id !in pendingStackPosts &&
                    NotificationCategoryPolicy.of(it.notification).let { category ->
                        category == null || settings?.allows(category) == true
                    } &&
                    channelAllowsStack(manager, it.notification.channelId)
            }.sortedByDescending { it.postTime }
            if (allowed.isEmpty()) {
                if (existing == null) continue
                // Unknown children and in-flight posts also protect the group from cancellation.
                val hasChildren = groupedChildren.isNotEmpty() || active.any {
                    it.groupKey == existing.groupKey && it.notification.flags and Notification.FLAG_GROUP_SUMMARY == 0
                }
                if (canRemoveStackSummary(hasChildren, pendingStackPosts.values.any { it.group == groupKey })) {
                    manager.cancel(existing.tag, existing.id)
                    continue
                }
            }
            val firstChild = allowed.firstOrNull()?.notification
            val channel = firstChild?.channelId ?: existing?.notification?.channelId ?: continue
            val profileLabel = if (profileId.isEmpty()) {
                firstChild?.extras?.getString(EXTRA_STACK_PROFILE_LABEL)
            } else {
                manager.getNotificationChannelGroup("profile_$profileId")?.name
            }
            val content = conversationSummary(allowed.map { child ->
                val n = child.notification
                val extras = n.extras
                val knownPolicy = extras?.containsKey(EXTRA_STACK_POST) == true || NotificationCategoryPolicy.of(n) != null
                val canMirror = knownPolicy && n.visibility == Notification.VISIBILITY_PRIVATE && n.publicVersion != null
                val title = if (canMirror) {
                    extras?.getString(EXTRA_STACK_TITLE)
                        ?: extras?.getCharSequence(Notification.EXTRA_TITLE)?.toString()
                } else null
                val preview = if (canMirror && allowed.size == 1) {
                    NotificationCompat.MessagingStyle.extractMessagingStyleFromNotification(n)
                        ?.messages?.lastOrNull()?.text?.toString()
                        ?: extras?.getCharSequence(Notification.EXTRA_TEXT)?.toString()
                } else null
                StackConversation(title, preview, n.channelId, n.contentIntent.takeIf { canMirror },
                    hasPrivateCollage = canMirror && extras?.getBoolean(EXTRA_STACK_COLLAGE) == true)
            })
            val open = content.destination ?: PendingIntent.getActivity(context, SUMMARY_ID + 3,
                hubIntent(context, profileId.ifEmpty { io.most.shared.GlobalProfileId }),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            val public = NotificationCompat.Builder(context, channel)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(content.publicTitle)
                .build()
            val summary = NotificationCompat.Builder(context, channel)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(content.title)
                .setContentText(content.preview)
                .setSubText(profileLabel?.takeIf { it.isNotBlank() })
                .apply {
                    if (content.mirrorChildCollage) firstChild?.getLargeIcon()?.let { setLargeIcon(it) }
                    if (content.preview != null) {
                        setStyle(NotificationCompat.BigTextStyle().bigText(content.preview))
                    } else if (content.lines.isNotEmpty()) {
                        val inbox = NotificationCompat.InboxStyle()
                        content.lines.forEach { inbox.addLine(it) }
                        setStyle(inbox)
                    }
                }
                .setGroup(groupKey)
                .setGroupSummary(true)
                .setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN)
                .setOnlyAlertOnce(true)
                .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
                .setPublicVersion(public)
                .setCategory(NotificationCompat.CATEGORY_MESSAGE)
                .setContentIntent(open)
                .build()
            try {
                if (existing == null) manager.notify(summaryTag, SUMMARY_ID, summary)
                else manager.notify(existing.tag, existing.id, summary)
            } catch (e: SecurityException) {
                // Permission revoked between the check and the post.
            }
        }
    }

    private fun summaryId(profile: NotificationProfile) = if (profile.id.isEmpty()) SUMMARY_ID else SUMMARY_ID + 100_000 + (profile.id.hashCode() and 0xffff)

    /**
     * A round avatar for a notification. With [network], it carries the network's badge in the look
     * of the network icon setting, and a missing picture becomes a letter avatar of [name] so the
     * badge has something to sit on. Without a network it is the plain picture, or null to let
     * Android draw the initial.
     */
    fun avatarIcon(context: Context, uri: String, network: String? = null, name: String = "", fallbackUri: String = ""): IconCompat? {
        val primary = cachedAvatar(context, uri)
        val picture = primary ?: fallbackUri.takeUnless { it == uri }?.let { cachedAvatar(context, it) }
        val pictureUri = if (primary != null || picture == null) uri else fallbackUri
        if (network == null) return picture?.let { IconCompat.createWithBitmap(it) }
        val night = notificationNight(context)
        val mode = io.most.shared.notificationBadgeMode(io.most.shared.NetworkLogos.colour, night)
        // A letter avatar takes the theme's colours, so it is kept per theme.
        val key = io.most.shared.notificationBadgeKey(network, pictureUri, if (picture == null) "$name|${if (night) "dark" else "light"}" else "", mode)
        val badged = synchronized(avatars) { avatars[key] } ?: runCatching {
            NotificationIcons.badged(context, picture ?: NotificationIcons.letterAvatar(name, AVATAR_PX, night), network, mode)
        }.getOrNull()?.also { synchronized(avatars) { avatars[key] = it } }
        return (badged ?: picture)?.let { IconCompat.createWithBitmap(it) }
    }

    fun conversationMemberAvatar(context: Context, network: String, members: List<AvatarMember>): IconCompat? {
        val night = notificationNight(context)
        val mode = io.most.shared.notificationBadgeMode(io.most.shared.NetworkLogos.colour, night)
        return runCatching {
            val picture = drawNotificationMemberAvatar(members, AVATAR_PX, night) { cachedAvatar(context, it) }
            IconCompat.createWithBitmap(NotificationIcons.badged(context, picture, network, mode))
        }.getOrNull()
    }

    private fun notificationNight(context: Context): Boolean =
        (context.resources.configuration.uiMode and android.content.res.Configuration.UI_MODE_NIGHT_MASK) ==
            android.content.res.Configuration.UI_MODE_NIGHT_YES

    private fun cachedAvatar(context: Context, uri: String): Bitmap? {
        if (uri.isBlank()) return null
        // Retry unreadable pictures after a minute so later notification updates can use the photo.
        val now = System.currentTimeMillis()
        val (hit, recentMiss) = synchronized(avatars) {
            avatars[uri] to (avatarMisses[uri]?.let { now - it < AVATAR_RETRY_MS } == true)
        }
        return hit ?: if (recentMiss) null else loadAvatar(context, uri).also { picture ->
            synchronized(avatars) {
                if (picture != null) {
                    avatars[uri] = picture
                    avatarMisses.remove(uri)
                } else {
                    if (avatarMisses.size > 256) avatarMisses.clear()
                    avatarMisses[uri] = now
                }
            }
        }
    }

    private fun loadAvatar(context: Context, uri: String): Bitmap? = runCatching {
        AndroidCore.ensureStarted(context)
        val res = AndroidCore.callBlocking("media.path", buildJsonObject { put("uri", uri) }) as? JsonObject
        val path = (res?.get("path") as? JsonPrimitive)?.content ?: return null
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(path, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        var sample = 1
        while (minOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= AVATAR_PX) sample *= 2
        val src = BitmapFactory.decodeFile(path, BitmapFactory.Options().apply { inSampleSize = sample }) ?: return null
        circle(src)
    }.getOrNull()

    private fun circle(src: Bitmap): Bitmap {
        val size = minOf(src.width, src.height, AVATAR_PX)
        val out = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
        val scale = size.toFloat() / minOf(src.width, src.height)
        val shader = BitmapShader(src, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP).apply {
            val m = android.graphics.Matrix()
            m.setScale(scale, scale)
            m.postTranslate((size - src.width * scale) / 2f, (size - src.height * scale) / 2f)
            setLocalMatrix(m)
        }
        Canvas(out).drawCircle(size / 2f, size / 2f, size / 2f, Paint(Paint.ANTI_ALIAS_FLAG).apply { this.shader = shader })
        return out
    }

    private inline fun <reified T> decode(el: JsonElement?): T? =
        el?.let { runCatching { MostJson.decodeFromJsonElement(kotlinx.serialization.serializer<T>(), it) }.getOrNull() }
}
