package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

/** The two switches of Settings → Privacy & security → Screen sharing (safety.md "Screen sharing"). */
data class ScreenShareSettings(
    val hide: Boolean = ScreenSharePrivacy.DEFAULT_HIDE,
    val blockScreenshots: Boolean = ScreenSharePrivacy.DEFAULT_BLOCK_SCREENSHOTS,
)

/** How this device can keep mux off a shared screen. */
enum class ScreenShareKind {
    /** Android 15 and later: sensitive content is hidden from MediaProjection only. */
    AndroidContentSensitivity,
    /** Android 14 and earlier: only FLAG_SECURE hides mux, and it also blocks screenshots. */
    AndroidSecureFlag,
    /** macOS: NSWindow sharing type none, which also hides mux from the user's own screenshots. */
    Mac,
}

/** What an Android window gets for [ScreenShareSettings] on an API level. */
data class AndroidScreenProtection(
    /** View.setContentSensitivity(CONTENT_SENSITIVITY_SENSITIVE) on every window's root view. */
    val contentSensitive: Boolean,
    /** WindowManager.LayoutParams.FLAG_SECURE on the activity windows. */
    val flagSecure: Boolean,
    /** Activity.setRecentsScreenshotEnabled(false). */
    val hideRecents: Boolean,
)

const val ANDROID_CONTENT_SENSITIVITY_API = 35
const val ANDROID_RECENTS_SCREENSHOT_API = 33

fun screenShareKind(androidSdk: Int): ScreenShareKind =
    if (androidSdk >= ANDROID_CONTENT_SENSITIVITY_API) ScreenShareKind.AndroidContentSensitivity
    else ScreenShareKind.AndroidSecureFlag

/**
 * The Android mechanisms for [settings] (safety.md "Screen sharing"): content sensitivity from API 35,
 * FLAG_SECURE below it only with Also block screenshots, and no Recents screenshot from API 33.
 * Everything is off while hiding is off.
 */
fun androidScreenProtection(androidSdk: Int, settings: ScreenShareSettings): AndroidScreenProtection {
    if (!settings.hide) return AndroidScreenProtection(contentSensitive = false, flagSecure = false, hideRecents = false)
    val sensitivity = androidSdk >= ANDROID_CONTENT_SENSITIVITY_API
    return AndroidScreenProtection(
        contentSensitive = sensitivity,
        flagSecure = !sensitivity && settings.blockScreenshots,
        hideRecents = androidSdk >= ANDROID_RECENTS_SCREENSHOT_API,
    )
}

/** Whether Mac windows get sharing type none. */
fun macWindowsHidden(settings: ScreenShareSettings): Boolean = settings.hide

/** Whether Settings shows Also block screenshots: only where it is the only way to hide mux. */
fun showsBlockScreenshots(kind: ScreenShareKind): Boolean = kind == ScreenShareKind.AndroidSecureFlag

/** The note under Hide mux from screen sharing. */
fun screenShareHideNote(kind: ScreenShareKind): String = when (kind) {
    ScreenShareKind.AndroidContentSensitivity ->
        "Hidden from screen sharing, recording and casting. Your own screenshots still work"
    ScreenShareKind.AndroidSecureFlag ->
        "This Android version can hide mux from screen sharing only by also blocking screenshots, below. " +
            "Without that, nothing is hidden from sharing"
    ScreenShareKind.Mac ->
        "Hidden from screen sharing, recording and other apps. On the Mac this also hides mux from your own screenshots"
}

/** The note under Also block screenshots. */
const val BLOCK_SCREENSHOTS_NOTE = "On this Android version this is the only way to hide mux from screen sharing " +
    "and recording. Screenshots of mux stop working too"

/** Where the platform stores the two switches and applies them to its windows. */
interface ScreenSharePlatform {
    val kind: ScreenShareKind
    fun read(key: String, default: Boolean): Boolean
    fun write(key: String, value: Boolean)
    /** Applies [settings] to every open window now. Called on the UI thread. */
    fun apply(settings: ScreenShareSettings)
}

/**
 * The device-local Hide mux from screen sharing setting (safety.md "Screen sharing"). It is kept by
 * the platform, outside the core's prefs, so it is never in backups or the settings exchange.
 */
object ScreenSharePrivacy {
    const val DEFAULT_HIDE = true
    const val DEFAULT_BLOCK_SCREENSHOTS = false
    const val KEY_HIDE = "screen_share.hide"
    const val KEY_BLOCK_SCREENSHOTS = "screen_share.block_screenshots"

    var platform: ScreenSharePlatform? by mutableStateOf(null)
        private set
    var settings by mutableStateOf(ScreenShareSettings())
        private set

    /** Reads the stored switches and applies them; the platform calls this before its first window. */
    fun install(platform: ScreenSharePlatform) {
        this.platform = platform
        settings = ScreenShareSettings(
            hide = platform.read(KEY_HIDE, DEFAULT_HIDE),
            blockScreenshots = platform.read(KEY_BLOCK_SCREENSHOTS, DEFAULT_BLOCK_SCREENSHOTS),
        )
        platform.apply(settings)
    }

    fun setHide(on: Boolean) = update(settings.copy(hide = on), KEY_HIDE, on)

    fun setBlockScreenshots(on: Boolean) = update(settings.copy(blockScreenshots = on), KEY_BLOCK_SCREENSHOTS, on)

    private fun update(next: ScreenShareSettings, key: String, value: Boolean) {
        val p = platform ?: return
        settings = next
        p.write(key, value)
        p.apply(next)
    }
}
