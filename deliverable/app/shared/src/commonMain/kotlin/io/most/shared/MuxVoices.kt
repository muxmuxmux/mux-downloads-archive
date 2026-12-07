package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

// mux voices (talk-mode.md "mux voices"): Kristin and John, one optional download, and the routing
// of Talk mode's speech between them and the system voices.

/** One of mux's own voices. */
data class MuxVoice(val id: String, val name: String, val description: String)

val MuxVoiceList = listOf(
    MuxVoice("mux:kristin", "Kristin", "Female, US English"),
    MuxVoice("mux:john", "John", "Male, US English"),
)

/** The platform side: the pinned download, the network, and the engine that speaks. */
interface MuxVoicesPlatform {
    /** Bytes transferred by a full download. */
    val downloadBytes: Long
    fun isInstalled(): Boolean
    fun installedBytes(): Long
    /** Bytes of a partial download already saved. */
    fun downloadedBytes(): Long
    /** Downloads, checks and installs; blocking. Throws when it fails or [shouldStop] stopped it. */
    fun install(shouldStop: () -> Boolean, progress: (done: Long, total: Long) -> Unit)
    fun delete()
    /** Whether the active network is metered (mobile data). */
    fun metered(): Boolean
    /** Calls [onUnmetered] once an unmetered network (Wi-Fi) is available; returns a cancel. */
    fun watchUnmetered(onUnmetered: () -> Unit): () -> Unit
    /** The engine for "mux:kristin" and "mux:john"; it reads only once installed. */
    val output: SpeechOutput
    /** Reads the sentences the mux voices can't pronounce (talk-mode.md "Words outside the dictionary"). */
    fun setFallback(fallback: SpeechOutput) {}
    /** Frees the loaded voice when Talk mode closes (talk-mode.md "Speed and memory"). */
    fun release() {}
    /** Loads [voice] and the lexicon in the background, so the first reply starts without waiting. */
    fun warmUp(voice: String) {}
}

sealed class MuxVoicesState {
    /** No platform support (the F-Droid build) or not known yet. */
    data object Unavailable : MuxVoicesState()
    /** Not downloaded; [savedBytes] of a partial download are kept. */
    data class NotInstalled(val savedBytes: Long = 0) : MuxVoicesState()
    /** On mobile data: the user chooses between it and waiting for Wi-Fi. */
    data object AskMobileData : MuxVoicesState()
    data object WaitingForWifi : MuxVoicesState()
    data class Downloading(val done: Long, val total: Long) : MuxVoicesState()
    data class Installed(val bytes: Long) : MuxVoicesState()
    data class Failed(val reason: String, val savedBytes: Long) : MuxVoicesState()
}

/** The download's state and actions, one per app process. */
object MuxVoices {
    /**
     * Set at app start; reads nothing then. The state is read from disk by [refresh] when Talk mode
     * or Talk settings open.
     */
    var platform: MuxVoicesPlatform? = null
    var state by mutableStateOf<MuxVoicesState>(MuxVoicesState.Unavailable)
        private set
    internal var scope: CoroutineScope = MainScope()
    internal var io = Dispatchers.Default
    private var job: Job? = null
    private var allowMobile = false
    private var cancelled = false
    private var stopWatch: (() -> Unit)? = null

    val installed: Boolean get() = state is MuxVoicesState.Installed
    val downloadBytes: Long get() = platform?.downloadBytes ?: 0

    fun refresh() {
        val p = platform ?: run { state = MuxVoicesState.Unavailable; return }
        if (job?.isActive == true) return
        state = if (p.isInstalled()) MuxVoicesState.Installed(p.installedBytes()) else MuxVoicesState.NotInstalled(p.downloadedBytes())
    }

    /** The user's tap on Download: on mobile data, asks first (talk-mode.md "Network"). */
    fun requestDownload() {
        val p = platform ?: return
        if (job?.isActive == true || installed) return
        if (p.metered()) state = MuxVoicesState.AskMobileData else start(mobile = false)
    }

    /** **Use mobile data**. */
    fun useMobileData() = start(mobile = true)

    /** **Wait for Wi-Fi**: starts once Wi-Fi is back, while mux runs. */
    fun waitForWifi() {
        val p = platform ?: return
        state = MuxVoicesState.WaitingForWifi
        stopWatch?.invoke()
        stopWatch = p.watchUnmetered {
            scope.launch { if (state == MuxVoicesState.WaitingForWifi) start(mobile = false) }
        }
    }

    private fun start(mobile: Boolean) {
        val p = platform ?: return
        if (job?.isActive == true) return
        stopWatch?.invoke()
        stopWatch = null
        allowMobile = mobile
        cancelled = false
        state = MuxVoicesState.Downloading(p.downloadedBytes(), p.downloadBytes)
        job = scope.launch {
            var lostWifi = false
            val result = runCatching {
                withContext(io) {
                    p.install(shouldStop = {
                        if (!allowMobile && p.metered()) lostWifi = true
                        cancelled || lostWifi
                    }) { done, total -> scope.launch { if (state is MuxVoicesState.Downloading) state = MuxVoicesState.Downloading(done, total) } }
                }
            }
            when {
                result.isSuccess -> state = MuxVoicesState.Installed(p.installedBytes())
                cancelled -> state = MuxVoicesState.NotInstalled(p.downloadedBytes())
                // Wi-Fi went away: wait for it again, keeping what was saved.
                lostWifi -> waitForWifi()
                else -> state = MuxVoicesState.Failed(
                    result.exceptionOrNull()?.message ?: "The download failed", p.downloadedBytes())
            }
        }
    }

    /** Stops a download or a wait; what was saved stays for later. */
    fun cancel() {
        cancelled = true
        stopWatch?.invoke()
        stopWatch = null
        if (job?.isActive != true) platform?.let { state = MuxVoicesState.NotInstalled(it.downloadedBytes()) }
    }

    /** Removes the voices and any partial download; reading aloud returns to the system voice. */
    fun delete() {
        val p = platform ?: return
        cancel()
        scope.launch {
            job?.join()
            p.output.stop()
            withContext(io) { p.delete() }
            state = MuxVoicesState.NotInstalled(0)
        }
    }
}

/** Which engine and voice reads aloud (talk-mode.md "Talk settings"). */
data class TalkVoiceRoute(val mux: Boolean, val voice: String)

/**
 * The `talk.voice` setting resolved: a mux voice when it is chosen and installed, Kristin when
 * nothing was chosen and the mux voices are installed, otherwise the system voice; `system` and
 * a voice that isn't installed read with the system default.
 */
fun resolveTalkVoice(pref: String, muxInstalled: Boolean): TalkVoiceRoute = when {
    pref.startsWith("mux:") -> if (muxInstalled && MuxVoiceList.any { it.id == pref }) TalkVoiceRoute(true, pref) else TalkVoiceRoute(false, "")
    pref.isBlank() -> if (muxInstalled) TalkVoiceRoute(true, MuxVoiceList.first().id) else TalkVoiceRoute(false, "")
    pref == TalkSettings.SYSTEM_VOICE -> TalkVoiceRoute(false, "")
    else -> TalkVoiceRoute(false, pref)
}

/** Talk mode's speech: each utterance goes to the mux voices or the system voices by [resolveTalkVoice]. */
class TalkSpeechRouter(private val system: SpeechOutput, private val mux: () -> SpeechOutput?, private val muxInstalled: () -> Boolean) : SpeechOutput {
    override val available: Boolean get() = system.available || muxInstalled()
    override fun voices(): List<TalkVoice> = system.voices()

    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
        val route = resolveTalkVoice(voice, muxInstalled())
        val m = mux()
        if (route.mux && m != null) m.speak(text, route.voice, rate, pitch, onDone)
        else system.speak(text, route.voice, rate, pitch, onDone)
    }

    override fun stop() {
        system.stop()
        mux()?.stop()
    }
}
