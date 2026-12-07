package io.most.shared

import androidx.compose.runtime.Composable
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.concurrent.Volatile

// Friends' voices (talk-mode.md "Friends' voices"): a synthetic copy of a person's voice, built on
// the device from voice notes they sent or samples recorded in mux, used only to read that person's
// own messages to the user in Talk mode. The safeguards are in safety.md "Synthetic voices": voices
// stay in the app's private storage and never reach the Core, backups, exports, MCP or phone tools.

/** One message or story the person sent that holds their voice (Core `person.voice_clips`). */
@Serializable
data class VoiceClipInfo(
    val item: Item,
    /** "voice", "video" or "story". */
    val source: String = "voice",
    val network: String = "",
    val chatTitle: String = "",
    val chatKind: String = "",
    val hasMedia: Boolean = true,
)

/** A person's clips, or with [own] the user's own sent clips for their own voice. */
suspend fun Api.personVoiceClips(personId: Long, own: Boolean = false, limit: Int = 300): List<VoiceClipInfo> =
    client.request<List<VoiceClipInfo>?>("person.voice_clips", buildJsonObject {
        put("person_id", personId); put("limit", limit); if (own) put("own", true)
    }).orEmpty()

/**
 * What the Voice clone page says when something fails: a [VoiceCloneError]'s own words, otherwise
 * [fallback]. The failure's class goes to the content-free log; its message never reaches the screen,
 * since raw errors can quote stored data.
 */
fun voiceCloneProblem(e: Exception, fallback: String): String {
    if (e is VoiceCloneError) return e.message ?: fallback
    voiceLog("voice clone: ${fallback.trimEnd('.')}: ${e::class.simpleName}")
    return fallback
}

/** One file the voice clone model is made of, with its pinned size and hash. */
data class VoiceCloneFile(val name: String, val url: String, val sizeBytes: Long, val sha256: String)

/** The voice clone model (talk-mode.md "The voice clone model"): Pocket TTS and its helpers. */
object VoiceCloneModel {
    private const val POCKET = "https://huggingface.co/csukuangfj2/sherpa-onnx-pocket-tts-int8-2026-01-26/resolve/4145e1e8ec6c81dc73a28641c6ab031ab57ea5b3/"
    private const val RELEASES = "https://github.com/k2-fsa/sherpa-onnx/releases/download/"

    val files = listOf(
        VoiceCloneFile("lm_flow.int8.onnx", POCKET + "lm_flow.int8.onnx", 9_962_530,
            "8d627d235c44a597da908e1085ebe241cbbe358964c502c5a5063d18851a5529"),
        VoiceCloneFile("lm_main.int8.onnx", POCKET + "lm_main.int8.onnx", 76_341_079,
            "bfc0c7e7e3d72864fa3bb2ee499f62f21ddc1474b885f5f3ca570f8be73e787e"),
        VoiceCloneFile("encoder.onnx", POCKET + "encoder.onnx", 72_713_165,
            "e8f2f6d301ffb96e398b138a7dc6d3038622d236044636b73d920bab85890260"),
        VoiceCloneFile("decoder.int8.onnx", POCKET + "decoder.int8.onnx", 22_693_618,
            "12b0857402d31aead94df19d6783b4350d1f740e811f3a3202c70ad89ae11eea"),
        VoiceCloneFile("text_conditioner.onnx", POCKET + "text_conditioner.onnx", 16_388_343,
            "0b84e837d7bfaf2c896627b03e3f080320309f37f4fc7df7698c644f7ba5e6b1"),
        VoiceCloneFile("vocab.json", POCKET + "vocab.json", 69_478,
            "6fb646346cf931016f70c4921aab0900ce7a304b893cb02135c74e294abfea01"),
        VoiceCloneFile("token_scores.json", POCKET + "token_scores.json", 123_616,
            "5be2f278caf9b9800741f0fd82bff677f4943ec764c356f907213434b622d958"),
        VoiceCloneFile("silero_vad.onnx", RELEASES + "asr-models/silero_vad.onnx", 643_854,
            "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"),
        VoiceCloneFile("gtcrn_simple.onnx", RELEASES + "speech-enhancement-models/gtcrn_simple.onnx", 535_638,
            "e77603ac0c23dac3227dd2d7135b3a585cbee2679048aecfa886657d3ae1b534"),
        VoiceCloneFile("campplus_en_voxceleb_16k.onnx",
            RELEASES + "speaker-recongition-models/3dspeaker_speech_campplus_sv_en_voxceleb_16k.onnx", 29_596_979,
            "98daf9bcf1c8abf3db374fec4c27a5eda7c58705bb3f180d057b085a72a88bb5"),
    )
    val sizeBytes: Long = files.sumOf { it.sizeBytes }

    /** The languages the model speaks (talk-mode.md "Languages"). */
    val languages = setOf("en")

    const val CREDIT = "Pocket TTS by Kyutai (CC-BY-4.0), Silero VAD (MIT), GTCRN (MIT) and 3D-Speaker CAM++ " +
        "(Apache-2.0), on sherpa-onnx (Apache-2.0). Kyutai forbids cloning a voice without explicit and lawful consent."
}

/** How noisy a clip is, from its speech-to-background level. */
enum class NoiseLevel(val label: String) { Clean("Clean"), Some("Some noise"), Noisy("Noisy") }

/** What the engine found in one clip. */
@Serializable
data class ClipQuality(
    /** The speech found, in milliseconds, after silence is dropped. */
    val speechMs: Long,
    val noise: NoiseLevel,
    /** False when the clip holds more than one voice; null when it is too short to tell. */
    val oneSpeaker: Boolean?,
    /** The clip has no sound track, or nothing audible. */
    val noSound: Boolean = false,
    /** The clip's speaker embedding (CAM++, normalized), to compare it with the person's other clips. */
    val embedding: List<Float>? = null,
)

/** The quality hint a clip row shows: "7 s of speech · Clean · One speaker". */
fun ClipQuality.hint(): String = if (noSound) "No sound" else buildList {
    add("${(speechMs + 500) / 1000} s of speech")
    add(noise.label)
    when (oneSpeaker) {
        true -> add("One speaker")
        false -> add("More than one voice")
        null -> {}
    }
}.joinToString(" · ")

/** The minimum speech of a clip that is checked automatically, and of a voice. */
const val CLONE_MIN_SPEECH_MS = 5_000L

/** The most speech a voice keeps. */
internal const val POCKET_REFERENCE_SECONDS = 10

/** Whether a clip is good enough to be checked automatically. */
fun ClipQuality.usable(): Boolean = !noSound && speechMs >= CLONE_MIN_SPEECH_MS && noise != NoiseLevel.Noisy && oneSpeaker != false

/** CAM++ cosine similarity below which a clip's voice is taken as someone else's. */
const val CLONE_SAME_SPEAKER = 0.45f

private fun cosine(a: List<Float>, b: FloatArray): Float {
    var s = 0f
    for (i in a.indices) s += a[i] * b[i]
    return s
}

private fun centroidOf(vs: List<List<Float>>): FloatArray {
    val c = FloatArray(vs.first().size)
    for (v in vs) for (i in c.indices) c[i] += v[i]
    var n = 0f
    for (x in c) n += x * x
    val len = kotlin.math.sqrt(n).coerceAtLeast(1e-6f)
    return FloatArray(c.size) { c[it] / len }
}

/**
 * The clips whose voice differs from the person's usual one (talk-mode.md, "May be someone else"):
 * the centroid of all clips' embeddings is refined twice on the clips that match it, and the clips
 * below [CLONE_SAME_SPEAKER] are returned. With fewer than three clips nothing can be told.
 */
fun otherSpeakerClips(embeddings: Map<String, List<Float>>): Set<String> {
    val all = embeddings.filterValues { it.isNotEmpty() }
    if (all.size < 3 || all.values.map { it.size }.toSet().size != 1) return emptySet()
    var kept = all
    repeat(2) {
        val c = centroidOf(kept.values.toList())
        val next = all.filterValues { cosine(it, c) >= CLONE_SAME_SPEAKER }
        if (next.size < 2) return emptySet()
        kept = next
    }
    val c = centroidOf(kept.values.toList())
    return all.filterValues { cosine(it, c) < CLONE_SAME_SPEAKER }.keys
}

/** Orders usable clips best first: clean before noisy, then more speech. */
private fun ClipQuality.score(): Long = (if (noise == NoiseLevel.Clean) 1_000_000L else 0L) + speechMs.coerceAtMost(60_000)

/**
 * The clips checked when the page first opens with no selection (talk-mode.md "The Voice clone
 * page"): the best three to five usable ones, or as many as there are.
 */
fun preselectClips(qualities: Map<String, ClipQuality>, others: Set<String> = emptySet()): Set<String> =
    qualities.filterValues { it.usable() }.filterKeys { it !in others }.entries
        .sortedByDescending { it.value.score() }
        .take(5).map { it.key }.toSet()

/** Where a clip comes from, as its row names it (talk-mode.md "The Voice clone page"). */
enum class ClipType(val label: String) {
    VoiceNote("Voice note"), Video("Video"), Story("Story"), Device("From device"), Recorded("Recorded");

    companion object {
        fun of(info: VoiceClipInfo): ClipType = when (info.source) {
            "story" -> Story
            "video" -> Video
            else -> VoiceNote
        }

        fun of(sample: VoiceSample): ClipType = if (sample.source == VoiceSample.DEVICE) Device else Recorded
    }
}

/** A clip on the Voice clone page: a voice note, video or story from a chat, or a sample. */
data class CloneClip(
    /** "item:<id>" or "sample:<id>". */
    val key: String,
    val type: ClipType,
    val durationMs: Long,
    val ts: Long,
    /** "WhatsApp · Alice", a picked file's name, or empty. */
    val source: String,
    /** The chat's message or story, or null for a sample. */
    val item: Item? = null,
    val sample: VoiceSample? = null,
)

/** Video rows use the exact local file already resolved for playback and training. */
internal fun CloneClip.videoThumbnailPath(localPath: String?): String? =
    localPath?.takeIf { it.isNotBlank() && item != null && (type == ClipType.Video || item.isVideo()) }

/** The clips of a person's chats as the page lists them, newest first, and how many have no media here. */
fun listChatClips(infos: List<VoiceClipInfo>, onDevice: Set<String>): Pair<List<CloneClip>, Int> {
    val shown = infos.filter { it.hasMedia && clipKey(it.item) in onDevice }
    val clips = shown.map { n ->
        val chat = if (n.chatKind == "dm" || n.source == "story") "" else n.chatTitle.ifBlank { "a group" }
        CloneClip(clipKey(n.item), ClipType.of(n), clipDurationMs(n.item), n.item.ts,
            listOf(networkLabel(n.network), chat).filter { it.isNotBlank() }.joinToString(" · "), item = n.item)
    }
    return clips.sortedByDescending { it.ts } to (infos.size - shown.size)
}

/** A voice note's length from its waveform info, else the media's `info.duration`. */
private fun clipDurationMs(item: Item): Long {
    val voice = item.voiceInfo().first.toLong()
    if (voice > 0) return voice
    val info = (item.payload as? kotlinx.serialization.json.JsonObject)?.get("info") as? kotlinx.serialization.json.JsonObject
    return (info?.get("duration") as? kotlinx.serialization.json.JsonPrimitive)?.content?.toLongOrNull() ?: 0L
}

fun clipKey(item: Item) = "item:${item.id}"
fun clipKey(sample: VoiceSample) = "sample:${sample.id}"

/** A sample recorded in mux or picked from the device for a person, kept only in the app's private storage. */
@Serializable
data class VoiceSample(
    val id: String,
    val path: String,
    val durationMs: Long,
    val ts: Long,
    /** [RECORDED] or [DEVICE]. */
    val source: String = RECORDED,
    /** A picked file's name, shown on its row. */
    val name: String = "",
) {
    companion object {
        const val RECORDED = "recorded"
        const val DEVICE = "device"
    }
}

/** A person's synthetic voice. */
@Serializable
data class PersonVoice(
    val personId: Long,
    /** The person's identities when it was built; it follows them through merges (people.md). */
    val identityIds: List<Long>,
    val name: String,
    val builtAt: Long,
    /** When the user confirmed they have the person's permission (talk-mode.md "Consent"). */
    val consentAt: Long,
    val clips: Int,
    val speechMs: Long,
    /** False until **Use this voice**; a voice that was never accepted is a draft. */
    val accepted: Boolean = false,
    /** **Turn off** keeps the voice but reads in the normal voice. */
    val enabled: Boolean = true,
    /** Built on the user's own profile: the user's own voice, which alone can be mux's voice. */
    val self: Boolean = false,
) {
    val active: Boolean get() = consentAt > 0 && accepted && enabled
}

/** Uses a contact clone only when exactly one accepted, consented voice owns this sender identity. */
fun voiceFor(voices: List<PersonVoice>, senderIdentityId: Long?, personId: Long? = null): PersonVoice? {
    if (senderIdentityId != null) {
        return voices.singleOrNull { it.active && !it.self && senderIdentityId in it.identityIds }
    }
    return personId?.let { id -> voices.singleOrNull { it.active && !it.self && it.personId == id } }
}

internal fun contactTalkVoice(settings: TalkSettings, voices: () -> List<PersonVoice>, sender: Long?): Pair<PersonVoice?, String> =
    (if (settings.clonedVoices && sender != null) voiceFor(voices(), sender) else null) to settings.voice

/** Accepts a trained owner voice only while its original mux training scope is still valid. */
internal suspend fun activateTrainedMuxVoice(
    engine: VoiceCloneEngine,
    built: PersonVoice,
    ownerId: Long?,
    stillInScope: () -> Boolean,
    select: suspend () -> Unit,
): Boolean {
    if (!built.self || built.consentAt <= 0 || built.personId != ownerId || !stillInScope()) return false
    val accepted = built.copy(accepted = true, enabled = true)
    engine.save(accepted)
    check(accepted in engine.voices()) { "Could not save the voice" }
    select()
    return true
}

/**
 * mux's voice when [choice] is [TalkSettings.MUX_VOICE_SELF]: the user's own active voice, never a
 * friend's (talk-mode.md "Your own voice for mux"). Any other choice is not a synthetic voice.
 */
fun muxVoiceFor(voices: List<PersonVoice>, choice: String, ownerId: Long?): PersonVoice? =
    if (choice != TalkSettings.MUX_VOICE_SELF) null
    else voices.firstOrNull { it.personId == ownerId && it.active && it.self }

/** Accepts the built voice. Only the owner's voice can also select the mux Talk preference. */
internal suspend fun useBuiltVoice(
    engine: VoiceCloneEngine,
    voice: PersonVoice,
    ownerId: Long?,
    selectMuxVoice: suspend (String) -> Unit,
) {
    check(voice.consentAt > 0) { "Consent is required before using the voice" }
    val accepted = voice.copy(accepted = true, enabled = true)
    engine.save(accepted)
    check(accepted in engine.voices()) { "Could not save the voice" }
    if (accepted.self && accepted.personId == ownerId) selectMuxVoice(TalkSettings.MUX_VOICE_SELF)
}

/** Why a build stopped, in words for the page. */
class VoiceCloneError(message: String) : Exception(message)

/** The prompt shown while recording a sample: public-domain Harvard sentences. */
const val CLONE_SAMPLE_PROMPT = "The birch canoe slid on the smooth planks. Glue the sheet to the dark blue background. " +
    "It's easy to tell the depth of a well. These days a chicken leg is a rare dish. Rice is often served in round bowls. " +
    "The juice of lemons makes fine punch. The box was thrown beside the parked truck."

/** The sentence **Preview** reads. */
const val CLONE_PREVIEW_TEXT = "Hey, it's me. I just wanted to say I'll be there in about ten minutes."

/**
 * On-device voice cloning. Android with the standard edition has it; elsewhere it is unavailable.
 * Callers keep one build or analysis at a time; synthesis calls are serialized by the engine.
 */
interface VoiceCloneEngine {
    val available: Boolean

    fun modelInstalled(): Boolean

    /** Downloads and verifies the model; [onProgress] gets the bytes received so far. Only after a tap. */
    suspend fun download(onProgress: (Long) -> Unit)

    fun deleteModel()

    /** Decodes a stored audio file and measures its speech, noise and speakers. */
    suspend fun analyze(path: String): ClipQuality

    /**
     * Builds a draft voice from [paths]: finds the speech, reduces noise, keeps the person's dominant
     * voice, within the Pocket TTS reference duration. Throws [VoiceCloneError].
     */
    suspend fun build(personId: Long, identityIds: List<Long>, name: String, consentAt: Long, paths: List<String>): PersonVoice

    /** Every stored voice, drafts included. */
    fun voices(): List<PersonVoice>

    fun save(voice: PersonVoice)

    /** Deletes the person's voice and its processed audio, and their recorded samples unless [withSamples] is false. */
    fun deleteVoice(personId: Long, withSamples: Boolean = true)

    fun deleteAllVoices()

    fun samples(personId: Long): List<VoiceSample>

    /** Moves a recording or a picked file into the person's private samples; [source] is a [VoiceSample] source. */
    fun addSample(personId: Long, file: PickedFile, source: String = VoiceSample.RECORDED): VoiceSample

    fun deleteSample(personId: Long, id: String)

    /** The checked clips, or null when the page never saved a selection. */
    fun selection(personId: Long): Set<String>?

    fun setSelection(personId: Long, keys: Set<String>)

    /** Speaks [text] in [voice]; [onDone] runs when it has been spoken, stopped or failed (false). */
    fun speak(voice: PersonVoice, text: String, rate: Float, onDone: (Boolean) -> Unit)

    fun stop()

    /** Frees the loaded synthesis model; it loads again on the next speak. */
    fun release()
}

object NoVoiceCloneEngine : VoiceCloneEngine {
    override val available = false
    override fun modelInstalled() = false
    override suspend fun download(onProgress: (Long) -> Unit) = throw UnsupportedOperationException("Voice cloning is not available on this device")
    override fun deleteModel() {}
    override suspend fun analyze(path: String): ClipQuality = throw UnsupportedOperationException("Voice cloning is not available on this device")
    override suspend fun build(personId: Long, identityIds: List<Long>, name: String, consentAt: Long, paths: List<String>): PersonVoice =
        throw VoiceCloneError("Voice cloning is not available on this device")
    override fun voices() = emptyList<PersonVoice>()
    override fun save(voice: PersonVoice) {}
    override fun deleteVoice(personId: Long, withSamples: Boolean) {}
    override fun deleteAllVoices() {}
    override fun samples(personId: Long) = emptyList<VoiceSample>()
    override fun addSample(personId: Long, file: PickedFile, source: String): VoiceSample = throw UnsupportedOperationException("Voice cloning is not available on this device")
    override fun deleteSample(personId: Long, id: String) {}
    override fun selection(personId: Long): Set<String>? = null
    override fun setSelection(personId: Long, keys: Set<String>) {}
    override fun speak(voice: PersonVoice, text: String, rate: Float, onDone: (Boolean) -> Unit) = onDone(false)
    override fun stop() {}
    override fun release() {}
}

/** The engine in use; platform code sets it once at start. */
object VoiceCloning {
    @Volatile
    var engine: VoiceCloneEngine = NoVoiceCloneEngine
}

/**
 * The language the person mostly writes in, from the languages of their recent texts; null when
 * there are too few to tell. The page says "Not available for <language> yet" when it is one the
 * model does not speak.
 */
fun dominantLanguage(langs: List<String?>): String? {
    val known = langs.filterNotNull().map { it.substringBefore('-').lowercase() }
    if (known.size < 3) return null
    val (lang, n) = known.groupingBy { it }.eachCount().maxByOrNull { it.value } ?: return null
    return lang.takeIf { n * 2 > known.size }
}

/** What the Voice clone page picks from the device: any audio or video file, or a video from the gallery. */
enum class ClipPick { Audio, Video }

/**
 * The system pickers for device clips (talk-mode.md "The Voice clone page"): the file is copied to
 * the app's private temporary space and passed to [onPicked], or null after cancellation.
 */
@Composable
expect fun rememberClipPicker(
    onPicked: (PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onImporting: (Boolean) -> Unit,
): (ClipPick) -> Unit

/** Reports import activity around the actual copy and delivers only a readable result. */
internal suspend fun importVoiceClip(
    copy: suspend () -> PickedFile?,
    onImporting: (Boolean) -> Unit,
    onPicked: (PickedFile) -> Unit,
    onError: (String) -> Unit,
) {
    onImporting(true)
    try {
        val file = copy()
        if (file != null) onPicked(file)
        else onError("Couldn't read this file. Try selecting another copy.")
    } catch (e: Exception) {
        e.rethrowCancellation()
        onError("Couldn't read this file. Try selecting another copy.")
    } finally {
        onImporting(false)
    }
}
