package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.ImageBitmap

// The platform side of sending and playing media (views.md "Attachments and emoji").

/** A file the user picked or recorded, copied to a temporary path the app owns. */
data class PickedFile(
    val path: String,
    val mime: String,
    val name: String,
    val width: Int = 0,
    val height: Int = 0,
    val durationMs: Int = 0,
    val waveform: List<Int> = emptyList(),
)

/** The system pickers the attachment sheet opens. */
enum class PickSource { Camera, Gallery, File, Contact, Event }

/**
 * Opens the system picker for a source. [onPicked] gets the copied file, or null after cancellation.
 * [onGalleryPicked] opts into a multiple-file Gallery result, empty after cancellation.
 */
@Composable
expect fun rememberPicker(
    onPicked: (PickSource, PickedFile?) -> Unit,
    onError: (String) -> Unit,
    onGalleryPicked: ((List<PickedFile>) -> Unit)? = null,
): (PickSource) -> Unit

/**
 * Records for the composer's voice panel (views.md "Voice"): one microphone capture that is encoded
 * as a voice note and kept as 16 kHz speech for the live transcript, asking for the microphone
 * permission first. Pausing stops the capture; the note continues seamlessly on resume.
 */
interface VoiceRecorder {
    /** Whether this platform can record at all; the microphone button shows only then. */
    val available: Boolean
    /**
     * Starts recording. [format] is the voice note's container, or null to keep only the speech
     * audio (a chat that takes no voice notes). [onStarted] runs once the permission is granted and
     * the microphone runs.
     */
    fun start(format: VoiceFormat?, onStarted: () -> Unit, onError: (String) -> Unit)
    /** Talk keeps captured speech in temporary storage independently of inference speed. */
    fun startTalk(format: VoiceFormat?, onStarted: () -> Unit, onError: (String) -> Unit) =
        start(format, onStarted, onError)
    val recordingError: String? get() = null
    fun pause()
    fun resume()
    /** Stops and returns the note, or null when nothing was recorded or no format was asked for. */
    fun stop(): PickedFile?
    /** Stops and deletes everything recorded. */
    fun cancel()
    /** Deletes a note [stop] returned. */
    fun discard(file: PickedFile)
    /** The current input level, 0–100. */
    fun level(): Int
    /** Recorded time, without the pauses. */
    val elapsedMs: Long
    /** 16 kHz speech samples recorded so far, counting dropped ones. */
    val speechSampleCount: Long
    /** The speech samples from [from] (absolute) to now. */
    fun speechSamples(from: Long): FloatArray
    /** Reads at most one inference window starting at an absolute sample index. */
    fun speechChunk(from: Long, count: Int): FloatArray = speechSamples(from).let {
        check(it.size >= count) { "Recorded audio is missing" }
        if (it.size == count) it else it.copyOf(count)
    }
    /** Lets the recorder forget the speech samples before [index]. */
    fun dropSpeechBefore(index: Long)
}

/** A content-free diagnostic line for the voice panel and Talk mode (counts and timings only). */
expect fun voiceLog(message: String)

/** Pauses things that must not run in the background: runs [onBackground] when the app leaves the screen. */
@Composable
expect fun OnAppBackground(onBackground: () -> Unit)

@Composable
expect fun rememberVoiceRecorder(): VoiceRecorder

/** Gets the current position once, asking for the location permission first. */
@Composable
expect fun rememberLocationRequest(
    onLocation: (lat: Double, lng: Double) -> Unit,
    onError: (String) -> Unit,
    permissionError: String = "mux needs the location permission to send where you are",
): () -> Unit

/** Opens a stored file in the system's viewer (videos, documents, contact cards, events). */
@Composable
expect fun rememberFileOpener(onError: (String) -> Unit): (path: String, mime: String) -> Unit

/** Plays one audio file at a time. */
interface AudioPlayer {
    /** Plays [path], or pauses it when it is already playing. */
    fun toggle(path: String)
    fun isPlaying(path: String): Boolean
    /** Playback position of [path] in milliseconds, or 0 when it is not the current file. */
    fun positionMs(path: String): Int
}

@Composable
expect fun rememberAudioPlayer(): AudioPlayer

/** Opens a web link, in the app that handles it (Messenger for messenger.com threads). */
@Composable
expect fun rememberUrlOpener(onError: (String) -> Unit): (url: String) -> Unit

/** The first frame of a video, scaled down to [maxSize], or null. */
expect fun loadVideoFrame(path: String, maxSize: Int): ImageBitmap?
