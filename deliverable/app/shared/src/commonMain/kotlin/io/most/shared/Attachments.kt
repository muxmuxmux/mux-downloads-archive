package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The composer's attachment, emoji and voice buttons and their sheets (views.md "Attachments and
// emoji"). Screens add them with one call to ComposerMediaButtons.

suspend fun Api.sendMedia(conversationId: Long, kind: String, file: PickedFile, caption: String = "",
    replyTo: String? = null, profileId: String? = null): Item =
    client.request("channel.send_media", buildJsonObject {
        put("conversation_id", conversationId); put("kind", kind); put("path", file.path); put("mime", file.mime)
        put("name", file.name); put("caption", caption)
        profileId?.let { put("profile_id", it) }
        if (!replyTo.isNullOrBlank()) put("reply_to", replyTo)
        if (file.width > 0) put("width", file.width)
        if (file.height > 0) put("height", file.height)
        if (file.durationMs > 0) put("duration_ms", file.durationMs)
        if (file.waveform.isNotEmpty()) put("waveform", JsonArray(file.waveform.map { JsonPrimitive(it) }))
    })

suspend fun Api.sendLocation(conversationId: Long, lat: Double, lng: Double, name: String = ""): Item =
    client.request("channel.send_location", buildJsonObject {
        put("conversation_id", conversationId); put("lat", lat); put("lng", lng); put("name", name)
    })

suspend fun Api.recentStickers(): List<Item> = client.request("media.recent_stickers", buildJsonObject { put("limit", 48) })

/** The kinds nearly every chat network takes, for a composer whose network's own list is unknown. */
val CommonMedia = MediaFeatures(kinds = mapOf("image" to MediaKind(), "video" to MediaKind(), "file" to MediaKind()))

/**
 * What a composer offers for its target (views.md "Composer"): the chat's own media when they list
 * any, else [network]'s 1:1 media, else [CommonMedia]; an unknown or empty list never leaves the
 * composer with emoji alone. Null only for a conversation the core says takes no files (an email or
 * GitHub thread).
 */
fun composerMedia(features: ChatFeatures, network: MediaFeatures? = null): MediaFeatures? {
    if (features.known && !features.attachable) return null
    return features.media?.takeIf { it.offersAny } ?: network?.takeIf { it.offersAny } ?: CommonMedia
}

/** The media for a reply target: an existing chat's own (with [loaded] its features), or a "new chat" network's. */
fun composerMedia(target: ReplyTarget, loaded: (Long) -> ChatFeatures): MediaFeatures? = when (target) {
    is ReplyTarget.Existing -> composerMedia(loaded(target.channel.id))
    is ReplyTarget.New -> composerMedia(ChatFeatures.Unknown, target.option.media)
    is ReplyTarget.Email -> null
}

/** The kind a picked file is sent as, or null when the network takes none that fits. */
fun sendKind(source: PickSource, file: PickedFile, media: MediaFeatures): String? {
    val m = file.mime
    fun ok(kind: String) = media.kinds[kind]?.let { it.takes(m) || it.mimeTypes.isEmpty() } == true
    return when (source) {
        PickSource.Camera -> "image".takeIf { ok(it) }
        PickSource.Gallery -> when {
            m == "image/gif" && ok("gif") -> "gif"
            m.startsWith("video/") -> "video".takeIf { ok(it) }
            m.startsWith("image/") -> "image".takeIf { ok(it) }
            else -> null
        } ?: "file".takeIf { ok(it) }
        PickSource.File, PickSource.Contact, PickSource.Event -> "file".takeIf { media.kinds.containsKey(it) }
    }
}

internal data class GalleryAttachment(val file: PickedFile, val kind: String, val captions: Boolean)

internal data class GallerySubmission(val submitted: Int, val error: String?)

internal suspend fun Api.sendGallerySelection(
    conversationId: Long,
    files: List<GalleryAttachment>,
    caption: String,
    replyTo: String?,
    profileId: String? = null,
    captionLast: Boolean = false,
): GallerySubmission {
    // The mux assistant takes the caption as its instruction, so it follows every file there.
    val captionIndex = if (captionLast) files.indexOfLast { it.captions } else files.indexOfFirst { it.captions }
    var submitted = 0
    var firstError: String? = null
    for ((index, attachment) in files.withIndex()) {
        val error = runAction {
            val item = sendMedia(conversationId, attachment.kind, attachment.file,
                caption = caption.takeIf { index == captionIndex }.orEmpty(),
                replyTo = replyTo.takeIf { index == 0 }, profileId = profileId)
            if (item.chatSendProfileId.isBlank() && item.sendStatus in setOf("failed", "uncertain")) {
                throw CoreError(item.sendError.ifBlank { "Couldn’t confirm a file submission" })
            }
        }
        if (error == null) submitted++ else if (firstError == null) firstError = error
    }
    return GallerySubmission(submitted, firstError?.let { "Submitted $submitted of ${files.size} files. $it" })
}

/** Reads coordinates from "48.14, 17.10", a geo: URI or a pasted map link; null when there are none. */
fun parseLatLng(text: String): Pair<Double, Double>? {
    val patterns = listOf(
        Regex("!3d(-?\\d+(?:\\.\\d+)?)!4d(-?\\d+(?:\\.\\d+)?)"),
        Regex("(-?\\d{1,2}(?:\\.\\d+)?)\\s*,\\s*(-?\\d{1,3}(?:\\.\\d+)?)"),
    )
    for (re in patterns) {
        val m = re.find(text) ?: continue
        val lat = m.groupValues[1].toDoubleOrNull() ?: continue
        val lng = m.groupValues[2].toDoubleOrNull() ?: continue
        if (lat in -90.0..90.0 && lng in -180.0..180.0 && !(lat == 0.0 && lng == 0.0)) return lat to lng
    }
    return null
}

private fun formatDuration(ms: Long): String {
    val s = (ms / 1000).coerceAtLeast(0)
    return "${s / 60}:${(s % 60).toString().padStart(2, '0')}"
}

internal data class SharedAttachments(val attachments: List<GalleryAttachment>, val error: String?)

/** Which shared files a route takes, and why the rest are left out (views.md "Sharing to mux"). */
internal fun sharedAttachments(files: List<PickedFile>, media: MediaFeatures?): SharedAttachments {
    if (files.isEmpty()) return SharedAttachments(emptyList(), null)
    if (media == null || media.kinds.isEmpty()) {
        return SharedAttachments(emptyList(), "This chat doesn’t take files, so the shared ${if (files.size == 1) "file was" else "files were"} not attached")
    }
    val taken = files.mapNotNull { file ->
        sendKind(PickSource.Gallery, file, media)?.let { GalleryAttachment(file, it, media.kinds[it]?.caption == true) }
    }
    val left = files.size - taken.size
    val error = when {
        left == 0 -> null
        files.size == 1 -> "This chat doesn’t take this kind of file, so it was not attached"
        else -> "This chat doesn’t take $left of the ${files.size} shared files, so ${if (left == 1) "it was" else "they were"} not attached"
    }
    return SharedAttachments(taken, error)
}

private sealed interface Pending {
    data class File(val source: PickSource, val file: PickedFile, val kind: String) : Pending
    /** [conversationId] is null for a chat not started yet, which starts on Send. */
    data class Gallery(val conversationId: Long?, val files: List<GalleryAttachment>) : Pending
    data object Location : Pending
    data object Event : Pending
    data object Emoji : Pending
}

/**
 * The attachment, emoji and microphone buttons of a composer, with every sheet and dialog they open.
 * [media] is what to offer (see [composerMedia]); null leaves only the emoji button. A chat not
 * started yet has no [conversationId] but a [startConversation], which runs when the user taps Send
 * in a preview or dialog (views.md "Reply channel").
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ComposerMediaButtons(
    api: Api,
    conversationId: Long?,
    media: MediaFeatures?,
    onInsertText: (String) -> Unit,
    replyTo: () -> String? = { null },
    onSent: () -> Unit = {},
    onError: (String?) -> Unit,
    startConversation: (suspend () -> Long)? = null,
    /** Puts a gallery selection's caption on its last file, as the mux assistant needs (mux-ai.md "Attachments"). */
    captionLast: Boolean = false,
    /** For Talk mode: a group chat says who is speaking; the mux assistant's replies stream (talk-mode.md). */
    talkGroup: Boolean = false,
    talkMux: Boolean = false,
    /** The destination key ("c:<id>", "p:<id>") whose shared files this composer takes (views.md "Sharing to mux"). */
    shareKey: String? = null,
    /** False while the chat's features are still loading, so shared files wait for the real ones. */
    mediaKnown: Boolean = true,
) {
    val scope = rememberCoroutineScope()
    val profileId = LocalProfiles.current?.scopeId
    var sheet by remember { mutableStateOf(false) }
    var pending by remember { mutableStateOf<Pending?>(null) }
    var sending by remember { mutableStateOf(false) }
    var galleryDestination by remember { mutableStateOf<Long?>(null) }
    val currentDestination by rememberUpdatedState(conversationId)
    val canSend = conversationId != null || startConversation != null
    val canAttach = canSend && media != null && media.offersAny
    val offered = media
    @Suppress("NAME_SHADOWING") val media = media ?: MediaFeatures()

    LaunchedEffect(conversationId) {
        val gallery = pending as? Pending.Gallery
        if (gallery != null && gallery.conversationId != conversationId) pending = null
    }

    // The inline voice panel (views.md "Voice"). Switching the chat or the Send channel discards it.
    val recorder = rememberVoiceRecorder()
    var voice by remember { mutableStateOf<VoiceSession?>(null) }
    var voiceDraft by remember { mutableStateOf<VoiceDraft?>(null) }
    var voiceModel by remember { mutableStateOf(false) }
    // The composer's draft: the transcript goes in at the cursor and Send text is its Send.
    val voiceHost = LocalComposerVoice.current
    val voiceOpen = voice?.let { it.phase != VoicePhase.Closed } == true
    LaunchedEffect(voiceOpen) {
        voiceHost?.active?.value = voiceOpen
        if (!voiceOpen) {
            // A recording that could not start says why.
            voice?.error?.let { onError(it) }
            voice = null
            voiceDraft = null
        }
    }
    // Talk mode (talk-mode.md): the floating mux button can open a chat with it on.
    var talk by remember { mutableStateOf(TalkLaunch.take(conversationId)) }
    var talkFor by remember { mutableStateOf(conversationId) }
    // Without a recorder (desktop) there is no talk area, so the composer stays as it is.
    LaunchedEffect(talk) { voiceHost?.talk?.value = talk && recorder.available }
    LaunchedEffect(conversationId) {
        voice?.close()
        voice = null
        // Switching the chat or the Send channel leaves Talk mode, unless it was opened in it.
        if (talkFor != conversationId) {
            talkFor = conversationId
            talk = TalkLaunch.take(conversationId)
        }
    }
    androidx.compose.runtime.DisposableEffect(Unit) {
        onDispose {
            voice?.close()
            voiceHost?.active?.value = false
            voiceHost?.talk?.value = false
        }
    }

    fun showPickedFile(source: PickSource, file: PickedFile?) {
        if (file != null) {
            val kind = sendKind(source, file, media)
            if (kind == null) onError("This chat does not take this kind of file")
            else pending = Pending.File(source, file, kind)
        }
    }
    val pick = rememberPicker(
        onPicked = ::showPickedFile,
        onError = { onError(it) },
        onGalleryPicked = conversationId?.let { destination ->
            { files ->
                val matches = galleryDestination == currentDestination && destination == currentDestination
                galleryDestination = null
                if (files.isNotEmpty()) {
                    if (!matches) onError("The chat changed. Select the files again.")
                    else if (files.size == 1) showPickedFile(PickSource.Gallery, files.single())
                    else {
                        val attachments = files.mapNotNull { file ->
                            sendKind(PickSource.Gallery, file, media)?.let { kind ->
                                GalleryAttachment(file, kind, media.kinds[kind]?.caption == true)
                            }
                        }
                        if (attachments.size != files.size) onError("This chat does not take one or more of these files")
                        else pending = Pending.Gallery(destination, attachments)
                    }
                }
            }
        },
    )
    // Files shared from another app open in the preview, once this chat's features are known.
    LaunchedEffect(shareKey, mediaKnown, canSend, conversationId, ShareLaunch.revision) {
        if (shareKey == null || !mediaKnown || !canSend) return@LaunchedEffect
        val files = ShareLaunch.take(shareKey)
        if (files.isEmpty()) return@LaunchedEffect
        val taken = sharedAttachments(files, offered)
        taken.error?.let { onError(it) }
        val accepted = taken.attachments
        pending = when {
            accepted.isEmpty() -> null
            accepted.size == 1 && files.size == 1 -> Pending.File(PickSource.Gallery, accepted.single().file, accepted.single().kind)
            else -> Pending.Gallery(conversationId, accepted)
        }
    }
    val services = rememberDeviceServices()
    val liveRunner = rememberLiveShareRunner()

    fun send(block: suspend (Long) -> Unit) {
        if (!canSend) return
        sending = true
        scope.launch {
            // A "new chat" target starts its 1:1 only now, on the user's tap on Send.
            val err = runAction { block(conversationId ?: startConversation!!()) }
            sending = false
            if (err == null) { pending = null; onSent() }
            onError(err)
        }
    }


    // The composer toolbar (views.md "Composer"): the supported attachment actions inline as outline
    // icons, then emoji and the microphone. "+" appears only when not every action fits, and its
    // sheet then holds just the ones that didn't.
    class Action(val icon: androidx.compose.ui.graphics.vector.ImageVector, val label: String, val run: () -> Unit)
    val k = media.kinds
    val actions = if (!canAttach) emptyList() else buildList {
        if (platformCapabilities.deviceSources && k.containsKey("image")) add(Action(Glyphs.Camera, "Camera") { pick(PickSource.Camera) })
        if (k.containsKey("image") || k.containsKey("video")) add(Action(Glyphs.Gallery, "Gallery") {
            galleryDestination = conversationId
            pick(PickSource.Gallery)
        })
        if (k.containsKey("file")) add(Action(Glyphs.Attach, "File") { pick(PickSource.File) })
        // One Location entry for a point and, where the network keeps it moving, a live location
        // (location-sharing.md "Sending"); none where the network takes neither.
        if (platformCapabilities.deviceSources && locationOptions(media).isNotEmpty()) add(Action(Glyphs.Place, "Location") { pending = Pending.Location })
        if (platformCapabilities.deviceSources && k.containsKey("file")) add(Action(Glyphs.Contact, "Contact") { pick(PickSource.Contact) })
        if (platformCapabilities.deviceSources && k.containsKey("file")) add(Action(Glyphs.Event, "Event") { pending = Pending.Event })
    }
    // The microphone is in every composer that can send text (views.md "Voice").
    val mic = recorder.available && (voiceHost != null || canSend)
    // The mux chat loads the speech model as it opens; other chats load it on the mic press, when
    // recording starts (talk-mode.md "Loading speech"). Mere visibility loads nothing: the model is big.
    LaunchedEffect(mic, talkMux) { if (mic && talkMux) api.itemTextState.liveTranscriber.warmUp() }
    // What didn't fit, for the "+" sheet; a plain holder, as writing state while composing would loop.
    val overflowHolder = remember { arrayOf<List<Any>>(emptyList()) }
    // Sends from the voice panel, only on the user's tap; the panel closes once the send is accepted.
    fun sendVoiceNote(session: VoiceSession) {
        if (!canSend || sending) return
        sending = true
        scope.launch {
            val file = session.takeVoice()
            if (file == null) {
                sending = false
                session.sendFailed("The recording was too short")
                return@launch
            }
            // Never left at "sending": a send that doesn't answer in time fails with a reason.
            val started = nowMillis()
            val err = kotlinx.coroutines.withTimeoutOrNull(TalkSender.VOICE_TIMEOUT_MS) {
                runAction { api.sendMedia(conversationId ?: startConversation!!(), "voice", file, replyTo = replyTo(), profileId = profileId) } ?: ""
            }.let { if (it == null) "Sending the voice note timed out" else it.ifEmpty { null } }
            voiceLog("voice panel send stage=voice ms=${nowMillis() - started} ok=${err == null}")
            sending = false
            if (err == null) {
                // The voice note went instead of the text: only this recording's transcript leaves the draft.
                voiceDraft?.clear()
                session.close()
                onSent()
            } else session.sendFailed(err)
        }
    }

    // Send text (or Insert): the finished transcript stays in the composer's draft, after the
    // user's own text, and goes through the composer's own Send (views.md "Voice").
    fun sendTranscript(session: VoiceSession) {
        if (sending) return
        val host = voiceHost
        val binding = voiceDraft
        sending = true
        scope.launch {
            try {
                if (host != null && binding != null) {
                    binding.push(session.finish())
                    voiceLog("voice panel send stage=composer")
                    // Let the composer recompose with the new draft before its Send reads it, without
                    // waiting on frames that may not come.
                    kotlinx.coroutines.withTimeoutOrNull(500) {
                        androidx.compose.runtime.withFrameNanos {}
                        androidx.compose.runtime.withFrameNanos {}
                    }
                    session.close()
                    if (host.draft().isNotBlank()) host.send?.invoke()
                } else {
                    val text = session.takeText()
                    if (text == null) { session.sendFailed("Nothing to send yet"); return@launch }
                    val started = nowMillis()
                    val err = kotlinx.coroutines.withTimeoutOrNull(TalkSender.TEXT_TIMEOUT_MS) {
                        runAction { api.sendMessage(conversationId ?: startConversation!!(), text, replyTo(), profileId = profileId) } ?: ""
                    }.let { if (it == null) "Sending timed out" else it.ifEmpty { null } }
                    voiceLog("voice panel send stage=text ms=${nowMillis() - started} ok=${err == null}")
                    if (err == null) { session.close(); onSent() } else session.sendFailed(err)
                }
            } finally {
                sending = false
            }
        }
    }

    val openTalkSettings = LocalOpenTalkSettings.current
    if (talk && mic) {
        TalkPanel(api, conversationId, talkGroup, talkMux, recorder, voiceHost,
            sendability = if (canSend) voiceSendability(media) else VoiceSendability.No("This chat doesn't take voice messages"),
            voiceLimitMs = media?.kinds?.get("voice")?.maxDurationS?.takeIf { it > 0 }?.let { it * 1000 },
            sendVoice = { file -> runAction { api.sendMedia(conversationId ?: startConversation!!(), "voice", file, replyTo = replyTo(), profileId = profileId) }.also { if (it == null) onSent() } },
            // TalkSender bounds both sends with a timeout.
            sendText = { text -> runAction { api.sendMessage(conversationId ?: startConversation!!(), text, replyTo(), profileId = profileId) }.also { if (it == null) onSent() } },
            onExit = { talk = false },
            onSettings = { openTalkSettings?.invoke() })
        return
    }

    val session = voice
    val binding = voiceDraft
    if (session != null && binding != null && voiceHost != null) BindVoiceDraft(binding, session, voiceHost)
    if (session != null && voiceOpen) VoicePanel(session, sending, voiceMaxDurationMs(media),
        textLabel = if (voiceHost != null && voiceHost.send == null) "Insert" else "Send text",
        canSendText = if (voiceHost != null) {
            (session.phase == VoicePhase.Recording && session.hasSpeechModel) || session.transcript.isNotBlank() ||
                (voiceHost.send != null && voiceHost.draft().isNotBlank())
        } else session.canSendText,
        onSendVoice = { sendVoiceNote(session) },
        onSendText = { sendTranscript(session) },
        onGetModel = { voiceModel = true },
        onClear = {
            voiceDraft?.clear()
            session.clear()
        },
        showTranscript = voiceHost == null)
    else androidx.compose.foundation.layout.BoxWithConstraints {
        // Plain icons with at least 40 dp touch targets (views.md "Composer").
        val slot = 40.dp
        // Emoji and the microphone always stay; the rest fill what is left.
        val fixed = 1 + (if (mic) 2 else 0)
        val room = ((maxWidth / slot).toInt() - fixed).coerceAtLeast(0)
        val inline = if (actions.size <= room) actions else actions.take((room - 1).coerceAtLeast(0))
        val overflow = actions.drop(inline.size)
        overflowHolder[0] = overflow
        Row(verticalAlignment = Alignment.CenterVertically) {
            @Composable
            fun tool(icon: androidx.compose.ui.graphics.vector.ImageVector, label: String, onClick: () -> Unit) {
                androidx.compose.material3.IconButton(onClick = onClick, modifier = Modifier.size(slot)) {
                    androidx.compose.material3.Icon(icon, contentDescription = label, modifier = Modifier.size(20.dp),
                        tint = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            for (a in inline) tool(a.icon, a.label, a.run)
            if (overflow.isNotEmpty()) tool(Glyphs.Add, "More attachments") { sheet = true }
            tool(Glyphs.Smiley, "Emoji") { pending = Pending.Emoji }
            if (mic) tool(Glyphs.Talk, "Talk mode") {
                voice?.close()
                talk = true
            }
            if (mic) tool(Glyphs.Mic, "Record voice") {
                if (voice == null) {
                    onError(null)
                    val sendability = if (canSend) voiceSendability(media) else VoiceSendability.No("This chat doesn't take voice messages")
                    val session = VoiceSession(recorder, sendability, voiceMaxDurationMs(media),
                        api.itemTextState.liveTranscriber, scope)
                    voiceDraft = voiceHost?.let { VoiceDraft(it, session) }
                    voice = session
                    session.start()
                }
            }
        }
    }

    if (sheet) {
        ModalBottomSheet(onDismissRequest = { sheet = false }) {
            Column(Modifier.fillMaxWidth().padding(bottom = 24.dp)) {
                @Suppress("UNCHECKED_CAST")
                for (a in overflowHolder[0] as List<Action>) {
                    Row(Modifier.fillMaxWidth().clickable { sheet = false; a.run() }.padding(horizontal = 24.dp, vertical = 14.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        androidx.compose.material3.Icon(a.icon, contentDescription = null, modifier = Modifier.size(22.dp),
                            tint = MaterialTheme.colorScheme.onSurfaceVariant)
                        Spacer(Modifier.width(16.dp))
                        Text(a.label, style = MaterialTheme.typography.bodyLarge)
                    }
                }
            }
        }
    }


    if (voiceModel) SpeechModelDialog(api.itemTextState, onDismiss = { voiceModel = false }, onInstalled = { voiceModel = false })

    when (val p = pending) {
        is Pending.File -> FilePreviewDialog(p, media.kinds[p.kind]?.caption == true, sending,
            onSend = { caption -> send { api.sendMedia(it, p.kind, p.file, caption, replyTo(), profileId) } },
            onDismiss = { pending = null })
        is Pending.Gallery -> if (p.conversationId == conversationId) GalleryPreviewDialog(p.files, sending, onSend = { caption ->
            if (!sending && p.conversationId == currentDestination) {
                sending = true
                val reply = replyTo()
                scope.launch {
                    try {
                        // A shared selection for a chat not started yet starts it now, on the user's Send.
                        var started: Long? = null
                        val startError = if (p.conversationId == null) runAction { started = startConversation!!() } else null
                        val destination = p.conversationId ?: started
                        if (destination == null) {
                            onError(startError)
                            return@launch
                        }
                        val result = api.sendGallerySelection(destination, p.files, caption, reply, profileId, captionLast)
                        if (pending === p) pending = null
                        if (result.submitted > 0 && (p.conversationId == null || p.conversationId == currentDestination)) onSent()
                        onError(result.error)
                    } finally {
                        sending = false
                    }
                }
            }
        }, onDismiss = { pending = null })
        Pending.Location -> LocationSheet(services, locationOptions(media), sending,
            untilStopped = media?.liveLocationUntilStopped == true, incognito = IncognitoState.on,
            onSendPoint = { lat, lng, label -> send { api.sendLocation(it, lat, lng, label) } },
            onShareLive = { lat, lng, d ->
                send { conv ->
                    val info = api.liveStart(conv, lat, lng, d)
                    liveRunner.start(info)
                    LiveShares.refresh(api)
                }
            },
            onError = { onError(it) }, onDismiss = { pending = null })
        Pending.Event -> EventPicker(services, onPicked = { ev ->
            val name = ev.title.replace(Regex("[^A-Za-z0-9 _-]"), "").trim().ifBlank { "event" } + ".ics"
            val path = services.writeTempFile(name, buildIcs(ev, "${nowMillis()}-${ev.startMs}@most"))
            pending = Pending.File(PickSource.Event, PickedFile(path, "text/calendar", name), "file")
        }, onError = { onError(it) }, onDismiss = { pending = null })
        Pending.Emoji -> EmojiPickerDialog(api = api, allowed = emptyList(), onPick = { onInsertText(it) }, onDismiss = { pending = null },
            stickers = if (!canSend) null else StickerSource(api, media,
                onSendItem = { item -> send { api.forward(item.nativeId, it, profileId) } },
                onSendGif = { g ->
                    send { conv ->
                        val path = services.download(g.mp4Url, "giphy-${g.id}.mp4") ?: throw IllegalStateException("The GIF did not download")
                        api.sendMedia(conv, "gif", PickedFile(path, "video/mp4", "giphy-${g.id}.mp4", g.width, g.height), replyTo = replyTo(), profileId = profileId)
                    }
                }))
        null -> {}
    }
}

@Composable
private fun GalleryPreviewDialog(
    files: List<GalleryAttachment>,
    sending: Boolean,
    onSend: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    var caption by remember { mutableStateOf("") }
    val action = "Send ${files.size} ${if (files.all { it.kind == "image" }) "photos" else "files"}"
    AlertDialog(
        onDismissRequest = { if (!sending) onDismiss() },
        title = { Text(action) },
        text = {
            Column {
                LazyVerticalGrid(
                    columns = GridCells.Fixed(3),
                    modifier = Modifier.fillMaxWidth().heightIn(max = 228.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    items(files) { attachment -> GalleryPreviewTile(attachment.file) }
                }
                if (files.any { it.captions }) {
                    Spacer(Modifier.height(8.dp))
                    OutlinedTextField(caption, { caption = it }, enabled = !sending,
                        placeholder = { Text("Add a caption") }, maxLines = 4, modifier = Modifier.fillMaxWidth())
                }
            }
        },
        confirmButton = { TextButton(enabled = !sending, onClick = { onSend(caption) }) { Text(if (sending) "Sending…" else "Send") } },
        dismissButton = { TextButton(enabled = !sending, onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
private fun GalleryPreviewTile(file: PickedFile) {
    val preview by produceState<ImageBitmap?>(null, file.path) {
        value = when {
            file.mime.startsWith("image/") -> decodeImageFile(file.path, 240)
            file.mime.startsWith("video/") -> decodeVideoFrame(file.path, 240)
            else -> null
        }
    }
    Box(Modifier.fillMaxWidth().aspectRatio(1f).clip(RoundedCornerShape(8.dp))
        .background(MaterialTheme.colorScheme.surfaceVariant), contentAlignment = Alignment.Center) {
        val image = preview
        if (image != null) {
            Image(image, contentDescription = file.name, contentScale = ContentScale.Fit, modifier = Modifier.matchParentSize())
        } else {
            Text(file.name, modifier = Modifier.padding(6.dp), style = MaterialTheme.typography.labelSmall,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun FilePreviewDialog(p: Pending.File, captions: Boolean, sending: Boolean, onSend: (String) -> Unit, onDismiss: () -> Unit) {
    var caption by remember { mutableStateOf("") }
    val f = p.file
    val preview by produceState<ImageBitmap?>(null, f.path) {
        value = when {
            f.mime.startsWith("image/") -> decodeImageFile(f.path, 720)
            f.mime.startsWith("video/") -> decodeVideoFrame(f.path, 720)
            else -> null
        }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(when (p.source) {
            PickSource.Contact -> "Send contact card"
            PickSource.Event -> "Send event"
            else -> when (p.kind) { "image" -> "Send photo"; "video" -> "Send video"; "gif" -> "Send GIF"; else -> "Send file" }
        }) },
        text = {
            Column {
                val img = preview
                if (img != null) {
                    Image(img, contentDescription = f.name, contentScale = ContentScale.Fit,
                        modifier = Modifier.fillMaxWidth().heightIn(max = 320.dp).clip(RoundedCornerShape(12.dp)))
                    Spacer(Modifier.height(8.dp))
                }
                val event = if (p.source == PickSource.Event) rememberDeviceServices().readText(f.path)?.let { parseIcs(it) } else null
                if (event != null) EventCardContent(event)
                else if (img == null || p.kind == "file") Text(f.name, maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (f.durationMs > 0) Text(formatDuration(f.durationMs.toLong()), style = MaterialTheme.typography.labelMedium)
                if (captions) {
                    Spacer(Modifier.height(8.dp))
                    OutlinedTextField(caption, { caption = it }, placeholder = { Text("Add a caption") }, maxLines = 4, modifier = Modifier.fillMaxWidth())
                }
            }
        },
        confirmButton = { TextButton(enabled = !sending, onClick = { onSend(caption) }) { Text(if (sending) "Sending…" else "Send") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

