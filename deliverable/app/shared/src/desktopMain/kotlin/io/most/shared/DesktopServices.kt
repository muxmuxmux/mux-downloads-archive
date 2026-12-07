package io.most.shared

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.ImageBitmap
import java.awt.Desktop
import java.io.File
import java.net.URI
import java.net.URLEncoder
import java.nio.file.Files
import java.nio.file.Path

private const val Unavailable = "Unavailable on this Mac preview."

@Composable actual fun rememberDeviceServices(): DeviceServices = DesktopDeviceServices

private object DesktopDeviceServices : DeviceServices {
    private val mapTiles = DesktopMapTiles(Path.of(System.getProperty("user.home"), "Library", "Caches", "mux", "tiles"))

    override suspend fun mapTile(z: Int, x: Int, y: Int): ImageBitmap? = mapTiles.tile(z, x, y, cachedOnly = false)
    override suspend fun cachedMapTile(z: Int, x: Int, y: Int): ImageBitmap? = mapTiles.tile(z, x, y, cachedOnly = true)
    override suspend fun searchPlaces(query: String): List<Place> = emptyList()
    override suspend fun addressOf(lat: Double, lng: Double): String? = null
    override suspend fun upcomingEvents(days: Int): List<CalEvent> = emptyList()
    override fun addToCalendar(event: CalEvent) {
        Desktop.getDesktop().open(File(writeTempFile("event.ics", buildIcs(event, "mux-${nowMillis()}"))))
    }
    override fun writeTempFile(name: String, text: String): String =
        Files.createTempDirectory("mux-document-").resolve(File(name).name).toFile().apply {
            writeText(text)
            deleteOnExit()
            parentFile.deleteOnExit()
        }.absolutePath
    override fun readText(path: String, maxBytes: Int): String? =
        runCatching { File(path).inputStream().use { it.readNBytes(maxBytes).decodeToString() } }.getOrNull()
    override suspend fun searchGifs(apiKey: String, query: String): List<GifResult> = emptyList()
    override suspend fun download(url: String, name: String): String? = null
    override suspend fun fetchPage(url: String): String? = null
    override suspend fun linkPreviewImage(url: String, maxAgeMs: Long, maxSize: Int): ImageBitmap? = null
    override suspend fun cachedPreviewText(key: String, maxAgeMs: Long, valid: (String) -> Boolean,
                                           fetch: suspend () -> String?): String? = null
}

@Composable actual fun rememberCalendarPermission(onResult: (Boolean) -> Unit): () -> Unit = { onResult(false) }
@Composable internal actual fun rememberBlockedNumbersSettings(): (() -> Boolean)? = null

@Composable actual fun rememberDialer(): ((String) -> Unit)? =
    if (Desktop.isDesktopSupported() && Desktop.getDesktop().isSupported(Desktop.Action.BROWSE)) {
        { number -> runCatching { Desktop.getDesktop().browse(URI("tel:" + number)) }; Unit }
    } else null
@Composable actual fun rememberOpenNotificationChannel(): (String) -> Unit = {}
@Composable actual fun NotificationPermissionRows() {}
@Composable actual fun LivePromotionRow() {}
@Composable actual fun BackgroundHealthCard() {}
@Composable actual fun BackgroundIssues(title: String?) {}
@Composable actual fun BackgroundCheckList() {}
@Composable internal actual fun StorageSettings(onModels: () -> Unit) { Text(Unavailable) }

// No microphone capture or speech engine on desktop yet, so the composer shows no microphone there.
@Composable actual fun rememberVoiceRecorder(): VoiceRecorder = object : VoiceRecorder {
    override val available = false
    override fun start(format: VoiceFormat?, onStarted: () -> Unit, onError: (String) -> Unit) = onError(Unavailable)
    override fun pause() {}
    override fun resume() {}
    override fun stop(): PickedFile? = null
    override fun cancel() {}
    override fun discard(file: PickedFile) {}
    override fun level(): Int = 0
    override val elapsedMs = 0L
    override val speechSampleCount = 0L
    override fun speechSamples(from: Long) = FloatArray(0)
    override fun dropSpeechBefore(index: Long) {}
}

@Composable actual fun OnAppBackground(onBackground: () -> Unit) {}

@Composable actual fun rememberSpeechOutput(): SpeechOutput {
    val output = androidx.compose.runtime.remember { MacSayOutput() }
    androidx.compose.runtime.DisposableEffect(output) { onDispose { output.release() } }
    return output
}

@Composable actual fun KeepScreenOn(enabled: Boolean) {}

actual fun voiceLog(message: String) = println(message)

@Composable actual fun HeadsetTalkButton(enabled: Boolean, onPress: () -> Unit) {}

/** macOS's own voices through `say` (talk-mode.md "Platforms"); nothing elsewhere. */
private class MacSayOutput : SpeechOutput {
    private val say = File("/usr/bin/say")
    private class Utterance(val command: List<String>, val generation: Long, val done: () -> Unit)

    private val lock = Any()
    private val queue = java.util.concurrent.LinkedBlockingQueue<Utterance>()
    private var current: Process? = null
    private var generation = 0L
    @Volatile private var closed = false
    private val worker = java.lang.Thread({
        while (!closed) {
            val utterance = runCatching { queue.take() }.getOrNull() ?: break
            val process = synchronized(lock) {
                if (closed || utterance.generation != generation) null
                else runCatching { ProcessBuilder(utterance.command).redirectErrorStream(true).start() }
                    .getOrNull().also { current = it }
            }
            if (process != null) {
                runCatching { process.inputStream.readAllBytes(); process.waitFor() }
                synchronized(lock) { if (current === process) current = null }
            }
            utterance.done()
        }
    }, "mux-say").apply { isDaemon = true }

    override val available: Boolean = System.getProperty("os.name").orEmpty().startsWith("Mac") && say.canExecute()

    override fun voices(): List<TalkVoice> = if (!available) emptyList() else runCatching {
        val p = ProcessBuilder(say.path, "-v", "?").start()
        val out = p.inputStream.bufferedReader().readText()
        p.waitFor()
        out.lines().mapNotNull { line ->
            // "Alex                en_US    # Most people recognize me by my voice."
            val m = Regex("^(.+?)\\s{2,}([a-z]{2}[_-][A-Z]{2})\\s").find(line) ?: return@mapNotNull null
            val tag = m.groupValues[2].replace('_', '-')
            val locale = java.util.Locale.forLanguageTag(tag)
            TalkVoice(m.groupValues[1].trim(), listOf(locale.getDisplayCountry(java.util.Locale.ENGLISH), m.groupValues[1].trim())
                .filter { it.isNotBlank() }.joinToString(" · "),
                language = locale.getDisplayLanguage(java.util.Locale.ENGLISH), languageCode = locale.language)
        }
    }.getOrDefault(emptyList())

    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
        if (!available) { onDone(); return }
        // `say` speaks about 175 words a minute by default; it has no pitch control.
        val cmd = buildList {
            add(say.path)
            if (voice.isNotBlank()) { add("-v"); add(voice) }
            add("-r"); add((175 * rate).toInt().toString())
            add("--"); add(text)
        }
        val queued = synchronized(lock) {
            if (closed) false else {
                if (!worker.isAlive) worker.start()
                queue.add(Utterance(cmd, generation, onDone))
            }
        }
        if (!queued) onDone()
    }

    override fun stop() {
        val dropped = ArrayList<Utterance>()
        synchronized(lock) {
            generation++
            queue.drainTo(dropped)
            current?.destroy()
        }
        dropped.forEach { it.done() }
    }

    fun release() {
        synchronized(lock) { closed = true }
        stop()
        worker.interrupt()
    }
}

@Composable actual fun rememberAudioPlayer(): AudioPlayer = object : AudioPlayer {
    override fun toggle(path: String) { runCatching { Desktop.getDesktop().open(File(path)) } }
    override fun isPlaying(path: String): Boolean = false
    override fun positionMs(path: String): Int = 0
}

@Composable actual fun rememberLocationRequest(
    onLocation: (lat: Double, lng: Double) -> Unit, onError: (String) -> Unit, permissionError: String,
): () -> Unit = { onError(Unavailable) }

@Composable actual fun rememberLiveShareRunner(): LiveShareRunner = object : LiveShareRunner {
    override fun start(info: LiveShareInfo) {}
    override fun stop(shareId: String) {}
}

@Composable actual fun rememberMapsOpener(): MapsOpener = object : MapsOpener {
    override fun show(t: MapsTarget): String? = open(t, "q")
    override fun directions(t: MapsTarget): String? = open(t, "daddr")
    private fun open(t: MapsTarget, key: String): String? = runCatching {
        val place = if (t.lat != null && t.lng != null) "${t.lat},${t.lng}" else t.address
        require(place.isNotBlank()) { "No map location." }
        Desktop.getDesktop().browse(URI("https://maps.apple.com/?$key=${URLEncoder.encode(place, Charsets.UTF_8)}"))
    }.exceptionOrNull()?.localizedMessage
}

@Composable actual fun rememberImageSharer(onError: (String) -> Unit): (ImageBitmap, String) -> Unit =
    { _, _ -> onError(Unavailable) }
@Composable actual fun rememberQrSharer(onError: (String) -> Unit): (QrSharePayload) -> Unit =
    { onError(Unavailable) }

@Composable internal actual fun rememberExportPicker(onPick: suspend (Int) -> Unit, onError: (String) -> Unit): () -> Unit =
    { onError(Unavailable) }

@Composable internal actual fun ExportFolderControls(
    api: Api, accountId: String, network: String, enabled: Boolean, chooseArchiveType: Boolean,
): suspend () -> Unit = {}

@Composable internal actual fun exportFolderConfigured(accountId: String): Boolean? = null
internal actual suspend fun importDirectoryFile(api: Api, accountId: String, fd: Int, incremental: Boolean): FileImportStatus =
    throw CoreError(Unavailable)

/** The desktop has no phone address book to add to (people.md "Connect and add"). */
@Composable actual fun rememberAddToPhoneContacts(): ((name: String, phones: List<String>, emails: List<String>) -> Unit)? = null
