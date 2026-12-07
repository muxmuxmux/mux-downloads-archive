package io.most.shared

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// Talk mode (talk-mode.md): hold to talk, replies read aloud. This file holds the rules; the
// talk area is TalkPanel.kt and the platform voices are SpeechOutput.

enum class TalkPress { Hold, Tap }
enum class TalkSends { Text, Voice, Both }
enum class TalkMuxSpeech { Stream, Complete }
enum class FloatingMux { Off, Chat, Talk }

/** Talk settings (talk-mode.md "Talk settings"), kept in the Core's global preferences. */
data class TalkSettings(
    val voice: String = "",
    val rate: Float = 1f,
    val pitch: Float = 1f,
    val press: TalkPress = TalkPress.Hold,
    val sends: TalkSends = TalkSends.Text,
    val readAloud: Boolean = true,
    val sayNames: Boolean = true,
    val muxSpeech: TalkMuxSpeech = TalkMuxSpeech.Stream,
    val keepScreenOn: Boolean = true,
    val idleMinutes: Int = 5,
    val headset: Boolean = false,
    val floating: FloatingMux = FloatingMux.Off,
    /** Read people in their own voices (talk-mode.md "Friends' voices"). */
    val clonedVoices: Boolean = true,
    /** mux's voice (talk-mode.md "Your own voice for mux"): "" for the Talk voice, a voice ID, or [MUX_VOICE_SELF]. */
    val muxVoice: String = "",
) {
    companion object {
        const val VOICE = "talk.voice"
        const val RATE = "talk.rate"
        const val PITCH = "talk.pitch"
        const val PRESS = "talk.press"
        const val SENDS = "talk.sends"
        const val READ = "talk.read"
        const val NAMES = "talk.names"
        const val MUX = "talk.mux"
        const val SCREEN = "talk.screen"
        const val IDLE = "talk.idle"
        const val HEADSET = "talk.headset"
        const val FLOATING = "talk.floating"
        const val CLONED = "talk.cloned"
        const val MUX_VOICE = "talk.mux_voice"
        /** mux's voice: the user's own synthetic voice. */
        const val MUX_VOICE_SELF = "self"
        /** `talk.voice` for the system's default voice, chosen explicitly. */
        const val SYSTEM_VOICE = "system"
        /** Set once the talk area's mux voices offer was answered with Not now. */
        const val VOICES_OFFER = "talk.voices_offer"

        val idleChoices = listOf(0, 2, 5, 10, 30)

        private inline fun <reified E : Enum<E>> enumOf(v: String?, default: E): E =
            enumValues<E>().firstOrNull { it.name.equals(v, ignoreCase = true) } ?: default

        private fun scale(v: String?): Float = v?.toFloatOrNull()?.takeIf { it.isFinite() }?.coerceIn(0.5f, 2f) ?: 1f

        /** The settings from global preferences; anything missing or invalid takes its default. */
        fun from(prefs: Map<String, String>?): TalkSettings {
            val p = prefs.orEmpty()
            return TalkSettings(
                voice = p[VOICE].orEmpty(),
                rate = scale(p[RATE]),
                pitch = scale(p[PITCH]),
                press = enumOf(p[PRESS], TalkPress.Hold),
                sends = enumOf(p[SENDS], TalkSends.Text),
                readAloud = p[READ] != "off",
                sayNames = p[NAMES] != "off",
                muxSpeech = enumOf(p[MUX], TalkMuxSpeech.Stream),
                keepScreenOn = p[SCREEN] != "off",
                idleMinutes = p[IDLE]?.toIntOrNull()?.takeIf { it in idleChoices } ?: 5,
                headset = p[HEADSET] == "on",
                floating = enumOf(p[FLOATING], FloatingMux.Off),
                clonedVoices = p[CLONED] != "off",
                muxVoice = p[MUX_VOICE].orEmpty(),
            )
        }
    }
}

/** What one release sends (talk-mode.md "What a press sends"). */
data class TalkSendPlan(val voice: Boolean, val text: Boolean, val note: String? = null)

fun talkSendPlan(sends: TalkSends, voice: VoiceSendability, transcript: String, hasSpeechModel: Boolean): TalkSendPlan {
    val canVoice = voice is VoiceSendability.Yes
    val hasText = transcript.isNotBlank()
    return when (sends) {
        TalkSends.Text -> when {
            hasText -> TalkSendPlan(voice = false, text = true)
            !hasSpeechModel -> TalkSendPlan(false, false, "A transcript needs a speech model")
            else -> TalkSendPlan(false, false, "Nothing heard")
        }
        TalkSends.Voice -> when {
            canVoice -> TalkSendPlan(voice = true, text = false)
            hasText -> TalkSendPlan(false, true, "This chat doesn't take voice messages, so the text was sent")
            else -> TalkSendPlan(false, false, (voice as? VoiceSendability.No)?.reason ?: "Nothing heard")
        }
        TalkSends.Both -> when {
            canVoice -> TalkSendPlan(voice = true, text = hasText)
            hasText -> TalkSendPlan(false, true, "This chat doesn't take voice messages, so only the text was sent")
            else -> TalkSendPlan(false, false, "Nothing heard")
        }
    }
}

/** What a failed release keeps for Retry: the voice note and the text still to send. */
data class TalkRetry(val voice: PickedFile?, val text: String?, val unconfirmed: Boolean = false)

/** The outcome of one release: a note to show, and what Retry would send when a stage failed. */
data class TalkSendResult(val notice: String?, val retry: TalkRetry? = null) {
    val failed: Boolean get() = retry != null
}

/**
 * Sends one release (talk-mode.md "What a press sends") with a timeout on every stage, so the talk
 * area never stays at "Sending…": a stage that fails or times out returns its reason and what
 * Retry would send. [sendVoice] and [sendText] return an error message, or null when accepted.
 */
class TalkSender(
    private val sendVoice: suspend (PickedFile) -> String?,
    private val sendText: suspend (String) -> String?,
    private val voiceTimeoutMs: Long = VOICE_TIMEOUT_MS,
    private val textTimeoutMs: Long = TEXT_TIMEOUT_MS,
) {
    suspend fun send(plan: TalkSendPlan, file: PickedFile?, text: String): TalkSendResult {
        if (plan.voice) {
            if (file == null) return TalkSendResult("The recording was too short")
            val started = nowMillis()
            val err = kotlinx.coroutines.withTimeoutOrNull(voiceTimeoutMs) {
                try { sendVoice(file) ?: "" }
                catch (e: Exception) { e.rethrowCancellation(); e.message ?: "Could not send the voice note" }
            }
            voiceLog("talk send stage=voice ms=${nowMillis() - started} ok=${err == ""}")
            val reason = when (err) {
                null -> "Voice-note delivery is unconfirmed. Check the chat before sending again."
                "" -> null
                else -> err
            }
            if (reason != null) return TalkSendResult(reason, TalkRetry(file, text.takeIf { plan.text }, unconfirmed = err == null))
        }
        if (plan.text) {
            val started = nowMillis()
            val err = kotlinx.coroutines.withTimeoutOrNull(textTimeoutMs) {
                try { sendText(text) ?: "" }
                catch (e: Exception) { e.rethrowCancellation(); e.message ?: "Could not send the text" }
            }
            voiceLog("talk send stage=text ms=${nowMillis() - started} ok=${err == ""}")
            val reason = when (err) {
                null -> "Text delivery is unconfirmed. Check the chat before sending again."
                "" -> null
                else -> err
            }
            if (reason != null) return TalkSendResult(reason, TalkRetry(null, text, unconfirmed = err == null))
        }
        return TalkSendResult(plan.note)
    }

    /** Sends what a failed release kept. */
    suspend fun retry(r: TalkRetry): TalkSendResult {
        if (r.unconfirmed) return TalkSendResult("Check the chat before sending again.", r)
        return send(TalkSendPlan(voice = r.voice != null, text = r.text != null), r.voice, r.text.orEmpty())
    }

    companion object {
        const val VOICE_TIMEOUT_MS = 60_000L
        const val TEXT_TIMEOUT_MS = 30_000L
    }
}

internal fun talkTextLimitError(text: String, maxLength: Int): String? =
    if (maxLength > 0 && text.length > maxLength) "This chat accepts up to $maxLength characters in one message"
    else null

/** Finalizes one release before either send can see its transcript. */
internal suspend fun sendTalkRecording(
    session: VoiceSession,
    sends: TalkSends,
    voiceLimitMs: Long?,
    sender: TalkSender,
    onReadyToSend: () -> Boolean = { true },
): TalkSendResult {
    val canVoice = session.sendability is VoiceSendability.Yes
    if (!session.finishTalk(sends != TalkSends.Voice || !canVoice)) {
        return TalkSendResult(session.captureError ?: session.error ?: "Transcription did not finish", TalkRetry(null, null))
    }
    val text = session.transcript.trim()
    val plan = talkSendPlan(sends, session.sendability, text, session.hasSpeechModel)
    val maxVoiceMs = minOf(voiceLimitMs ?: Long.MAX_VALUE, Int.MAX_VALUE.toLong())
    if (plan.voice && session.elapsedMs > maxVoiceMs) {
        val reason = if (voiceLimitMs == maxVoiceMs) "The recording exceeds this chat's voice-note duration limit"
            else "The recording exceeds the supported voice-note duration"
        if (!plan.text) return TalkSendResult(reason, TalkRetry(null, null))
        if (!onReadyToSend()) return TalkSendResult("Transcription cancelled", TalkRetry(null, null))
        return sender.send(plan.copy(voice = false, note = "$reason. Sent text."), null, text)
    }
    if (plan.voice && session.recordedFile == null) {
        return TalkSendResult("Could not prepare the voice note", TalkRetry(null, null))
    }
    if (!onReadyToSend()) return TalkSendResult("Transcription cancelled", TalkRetry(null, null))
    return sender.send(plan, session.recordedFile, text)
}

/** What reading [item] aloud says, or null when it is not read (talk-mode.md "Reading replies aloud"). */
fun talkSpeech(item: Item, group: Boolean, sayNames: Boolean): String? = talkParts(item, group, sayNames)?.text

/**
 * What reading a message says: "Alice says:" in a group, then the body. [ownWords] is true when the
 * body is the sender's exact text, which alone may be read in their synthetic voice (talk-mode.md
 * "Reading in a cloned voice"); descriptions such as "a photo" are not.
 */
data class TalkParts(val prefix: String?, val body: String, val ownWords: Boolean) {
    val text: String get() = if (prefix != null) "$prefix $body" else body
}

fun talkParts(item: Item, group: Boolean, sayNames: Boolean): TalkParts? {
    if (item.fromMe || item.redacted || item.kind != "message") return null
    // mux assistant tool and approval cards are not read; only its text replies.
    item.muxAI()?.let { if (it.kind != "assistant") return null }
    val payload = item.payload as? JsonObject
    val msgtype = (payload?.get("msgtype") as? JsonPrimitive)?.content
    val body = when {
        isVoiceNote(item) -> "a voice message"
        payload?.get("type")?.let { (it as? JsonPrimitive)?.content } == "m.sticker" || item.eventType == "m.sticker" -> "a sticker"
        msgtype == "m.image" -> "a photo"
        msgtype == "m.video" -> "a video"
        msgtype == "m.audio" -> "an audio file"
        msgtype == "m.file" -> "a file"
        msgtype == "m.location" -> "a location"
        else -> null
    }
    val text = body ?: item.summary.trim()
    if (text.isBlank()) return null
    val name = item.senderName.trim()
    return TalkParts(if (group && sayNames && name.isNotEmpty()) "$name says:" else null, text,
        ownWords = body == null && item.muxAI() == null && item.systemLine() == null && !item.isCard() && item.poll == null)
}

/**
 * The mux assistant's streamed reply read sentence by sentence (talk-mode.md, "As it streams"):
 * [push] returns the sentences a delta completed; [finish] returns what is left of the stored
 * reply once it arrives.
 */
class SentenceStream {
    private val pending = StringBuilder()
    private var spoken = 0
    private val full = StringBuilder()

    /** Everything streamed so far. */
    val text: String get() = full.toString()

    fun push(delta: String): List<String> {
        full.append(delta)
        pending.append(delta)
        val out = ArrayList<String>()
        while (true) {
            val end = sentenceEnd(pending) ?: break
            val s = pending.substring(0, end).trim()
            pending.deleteRange(0, end)
            spoken += end
            if (s.isNotEmpty()) out += s
        }
        return out
    }

    /** The rest of [stored] after what was already read, or of the streamed text when null. */
    fun finish(stored: String?): String? {
        val all = stored ?: full.toString()
        val rest = if (all.startsWith(full.substring(0, spoken))) all.substring(spoken) else pending.toString()
        reset()
        return rest.trim().takeIf { it.isNotEmpty() }
    }

    fun reset() {
        pending.clear()
        full.clear()
        spoken = 0
    }

    private fun sentenceEnd(s: CharSequence): Int? {
        for (i in s.indices) {
            val c = s[i]
            if (c == '\n') return i + 1
            if (c == '.' || c == '!' || c == '?' || c == '…') {
                // A sentence ends at the mark followed by a space; "3.5" or "e.g." mid-word waits.
                if (i + 1 < s.length && s[i + 1].isWhitespace()) return i + 2
            }
        }
        return null
    }
}

/** The platform's text-to-speech voices (talk-mode.md "Talk settings"). */
data class TalkVoice(
    val id: String,
    val label: String,
    /** The language's name ("English"), for grouping in Talk settings. */
    val language: String = "",
    /** The language code ("en"), to put the device's language first. */
    val languageCode: String = "",
)

/**
 * The Talk settings voice list (talk-mode.md "Talk settings"): every installed voice once, grouped
 * by language with the device's language first, the rest alphabetically; voices in a group by label.
 */
fun talkVoiceGroups(voices: List<TalkVoice>, deviceLanguage: String): List<Pair<String, List<TalkVoice>>> =
    voices.distinctBy { it.id }
        .groupBy { it.language.ifBlank { "Other" } }
        .map { (lang, vs) -> lang to vs.distinctBy { it.label }.sortedBy { it.label.lowercase() } }
        .sortedWith(compareBy({ (_, vs) -> vs.none { it.languageCode.equals(deviceLanguage, true) } }, { it.first }))

/** Reads text aloud, one utterance after another. */
interface SpeechOutput {
    val available: Boolean
    /** Offline voices, best first. */
    fun voices(): List<TalkVoice>
    /** Queues [text]; [onDone] runs when it has been spoken, stopped or failed. */
    fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit = {})
    /** Resolves the voice when the utterance reaches playback. */
    fun speakResolved(text: String, resolve: () -> Pair<PersonVoice?, String>, rate: Float, pitch: Float,
        onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) {
        val (clone, voice) = resolve()
        if (clone != null) speakAs(clone, text, voice, rate, pitch, onStart, onDone)
        else {
            onStart(null)
            speak(text, voice, rate, pitch, onDone)
        }
    }

    /** Stops speaking and drops the queue. */
    fun stop()

    /**
     * Queues [text] in [clone]'s synthetic voice where it can be (talk-mode.md "Reading in a cloned
     * voice"), otherwise in the system [voice]. [onStart] gets the voice actually used, null for the
     * system one.
     */
    fun speakAs(clone: PersonVoice?, text: String, voice: String, rate: Float, pitch: Float,
        onStart: (PersonVoice?) -> Unit = {}, onDone: () -> Unit = {}) {
        onStart(null)
        speak(text, voice, rate, pitch, onDone)
    }
}

object NoSpeechOutput : SpeechOutput {
    override val available = false
    override fun voices() = emptyList<TalkVoice>()
    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) = onDone()
    override fun stop() {}
}

internal fun muxTalkVoice(settings: TalkSettings, voices: () -> List<PersonVoice>, ownerId: Long?): Pair<PersonVoice?, String> {
    val selected = settings.muxVoice
    val own = if (selected == TalkSettings.MUX_VOICE_SELF) muxVoiceFor(voices(), selected, ownerId) else null
    return own to selected.takeUnless { it.isBlank() || it == TalkSettings.MUX_VOICE_SELF }.orEmpty().ifEmpty { settings.voice }
}

/**
 * Turns one chat's events into speech while Talk mode is on: only messages that arrive after
 * [startedAt], only from others, and for the mux assistant as it streams or when complete.
 */
class TalkReader(
    private val output: SpeechOutput,
    private val conversationId: Long,
    private val group: Boolean,
    private val mux: Boolean,
    private val startedAt: Long,
    private val settings: () -> TalkSettings,
    private val onSpeaking: (Boolean) -> Unit = {},
    /** A short note for the talk area, such as a pending mux approval. */
    private val onNotice: (String) -> Unit = {},
    /** The stored synthetic voices (talk-mode.md "Friends' voices"). */
    private val voices: () -> List<PersonVoice> = { emptyList() },
    private val ownerId: () -> Long? = { null },
    /** The person whose synthetic voice is speaking, or null. */
    private val onSynthetic: (String?) -> Unit = {},
) {
    private val stream = SentenceStream()
    private var streamed = false
    private val read = HashSet<Long>()
    private var queued = 0

    private fun say(text: String, voice: String? = null) {
        val s = settings()
        queued++
        onSpeaking(true)
        output.speak(text, voice ?: s.voice, s.rate, s.pitch) {
            queued = (queued - 1).coerceAtLeast(0)
            if (queued == 0) onSpeaking(false)
        }
    }

    private fun sayMux(text: String) = sayResolved(text) { muxTalkVoice(settings(), voices, ownerId()) }

    private fun sayResolved(text: String, resolve: () -> Pair<PersonVoice?, String>) {
        val s = settings()
        queued++
        onSpeaking(true)
        var syntheticStarted = false
        output.speakResolved(text, resolve, s.rate, s.pitch, onStart = { clone ->
            if (clone != null || syntheticStarted) onSynthetic(clone?.let { if (it.self) "You" else it.name })
            syntheticStarted = clone != null
        }) {
            if (syntheticStarted) onSynthetic(null)
            queued = (queued - 1).coerceAtLeast(0)
            if (queued == 0) onSpeaking(false)
        }
    }

    /** The streamed reply that was already read in full, so its stored copy is not read again. */
    private var readStream: String? = null

    fun onEvent(evt: JsonObject) {
        val s = settings()
        if (!s.readAloud || evt.long("conversation_id") != conversationId) return
        when (evt.type()) {
            "muxai.delta" -> if (mux && s.muxSpeech == TalkMuxSpeech.Stream) {
                streamed = true
                stream.push((evt["text"] as? JsonPrimitive)?.content.orEmpty()).forEach(::sayMux)
            }
            "muxai.turn" -> if (mux && streamed) {
                // The turn ended before the stored reply arrived: read the rest of what streamed.
                streamed = false
                readStream = stream.text
                stream.finish(null)?.let(::sayMux)
            }
            "item.added" -> {
                val obj = evt["item"] as? JsonObject ?: return
                val item = runCatching { MostJson.decodeFromJsonElement(Item.serializer(), obj) }.getOrNull() ?: return
                // Catch-up and backfill deliver old messages too; only new ones are read.
                if (item.fromMe || (item.ts in 1 until startedAt - ARRIVAL_SLACK_MS) || !read.add(item.id)) return
                if (mux && item.muxAI()?.cardResult()?.let { it.card == "approval" && it.state.ifBlank { "pending" } == "pending" } == true) {
                    onNotice("mux is asking for approval")
                    return
                }
                if (mux) {
                    val text = talkSpeech(item, false, false) ?: return
                    when {
                        streamed -> {
                            streamed = false
                            stream.finish(text)?.let(::sayMux)
                        }
                        readStream != null && readStream!!.trim() == text.trim() -> readStream = null
                        else -> sayMux(text)
                    }
                    return
                }
                val parts = talkParts(item, group, s.sayNames) ?: return
                // Never the mux assistant, the user or a description: only the sender's own text.
                val sender = item.senderIdentityId.takeIf { parts.ownWords }
                if (contactTalkVoice(s, voices, sender).first == null) say(parts.text) else {
                    parts.prefix?.let(::say)
                    sayResolved(parts.body) { contactTalkVoice(settings(), voices, sender) }
                }
            }
        }
    }

    companion object {
        /** How much older than Talk mode's start a newly arriving message may be (clock skew). */
        const val ARRIVAL_SLACK_MS = 120_000L
    }

    fun stop() {
        output.stop()
        stream.reset()
        streamed = false
        queued = 0
        onSpeaking(false)
        onSynthetic(null)
    }
}

/** A Talk request for the next channel screen that opens this conversation (the floating mux button). */
object TalkLaunch {
    var conversationId: Long? = null

    fun take(id: Long?): Boolean {
        if (id == null || conversationId != id) return false
        conversationId = null
        return true
    }
}
