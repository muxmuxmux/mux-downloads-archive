package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.ImageBitmap
import kotlin.concurrent.Volatile
import kotlinx.coroutines.flow.MutableStateFlow

/** Decodes an encoded image (PNG/JPEG/WebP). */
expect fun decodeImage(bytes: ByteArray): ImageBitmap?

/** Loads a local image file, scaled down to at most [maxSize] pixels on the long side. */
expect fun loadImageFile(path: String, maxSize: Int): ImageBitmap?

/** Back for the screen on top; a screen kept under the top (the hub, views.md "Opening screens") never gets it. */
@Composable
expect fun PlatformBackHandler(enabled: Boolean, onBack: () -> Unit)

/**
 * Back that follows the system back gesture where the platform has one (Android 14's predictive
 * back): [onProgress] gets the gesture's progress from 0 to 1, then either [onBack] when it commits
 * or [onCancel] when the user lets go without committing. A plain Back press just calls [onBack].
 */
@Composable
expect fun PlatformPredictiveBackHandler(enabled: Boolean, onProgress: (Float) -> Unit, onCancel: () -> Unit, onBack: () -> Unit)

/**
 * Runs a bridgev2 "cookies" login step in an embedded web view (login-and-health.md). A [failure] of
 * the last submit is shown in the login browser itself with Try again ([onRetry]) and, when it
 * names one, the network's other way to sign in ([onFallback]).
 */
@Composable
expect fun CookieLoginView(params: CookiesParams, submitting: Boolean, failure: CookieFailure?,
    onCookies: (Map<String, String>) -> Unit, onCancel: () -> Unit, onRetry: () -> Unit, onFallback: () -> Unit)

/** The existing, matching sign-in in mux's own browser, if this platform can reuse it. */
internal expect fun preferredMessengerBrowserFlow(loginId: String, flows: List<LoginFlow>): String?

/** The hub's card for the most important background fix (the battery exemption), when it is missing. */
@Composable
expect fun BackgroundHealthCard()

/**
 * The platform's failing background checks (login-and-health.md "Background checks"), each as an
 * inline warning row with its fix, under [title] when there are any. Nothing while all pass.
 */
@Composable
expect fun BackgroundIssues(title: String? = null)

/**
 * Every background check with its state, passing ones included, for Settings → Battery's System
 * part (battery.md); a failing one has its fix.
 */
@Composable
expect fun BackgroundCheckList()

/** Shared UI state that platform code (notifications) reads. */
object UiState {
    /** True while the app can show the selected timeline. */
    val resumed = MutableStateFlow(false)


    /** The conversation open on screen, so its messages don't raise notifications. */
    @Volatile
    var visibleConversationId: Long? = null

    /** The Blast timeline open on screen, independent of the original conversation's read state. */
    @Volatile
    var visibleBlastId: Long? = null

    /**
     * Short confirmations for the active screen's snackbar, such as a Report that closed the screen
     * it was opened from (email.md "Report an email").
     */
    val notices = kotlinx.coroutines.channels.Channel<ScreenNotice>(capacity = 8)
}

/**
 * A confirmation that is shown only while it is fresh, so it never surfaces out of context later.
 * [leaving] is the conversation whose view closes because of it, which leaves it to the next screen.
 */
data class ScreenNotice(val text: String, val at: Long, val leaving: Long? = null)
