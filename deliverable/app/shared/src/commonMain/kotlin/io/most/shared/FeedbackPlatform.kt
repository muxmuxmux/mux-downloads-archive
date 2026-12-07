package io.most.shared

import androidx.compose.runtime.Composable

// Platform parts of feedback and the app log (login-and-health.md "Diagnostic log", "Feedback").

/** The app process's own recent log lines, oldest first: logcat on Android, console output on the Mac. */
expect suspend fun readAppLog(limit: Int): List<String>

/** Maker, model and OS version, for the report's device file. */
expect fun feedbackDeviceInfo(): Map<String, String>

/** "android" or "mac". */
expect val feedbackPlatform: String

/** Packs the report's files into one ZIP, in order. */
expect fun zipFeedbackFiles(files: List<FeedbackFile>): ByteArray

/** How the report left the app: handed to an email composer, or saved for the user to attach. */
sealed interface FeedbackHandoff {
    data object Composer : FeedbackHandoff
    data class Saved(val location: String) : FeedbackHandoff
    data class Failed(val message: String) : FeedbackHandoff
}

/**
 * Hands the ZIP to the system email composer addressed to [FEEDBACK_ADDRESS]. The user sends it;
 * mux never sends email itself.
 */
@Composable
expect fun rememberFeedbackSender(api: Api): suspend (ByteArray, String, String) -> FeedbackHandoff

/**
 * Opens the feedback sheet when the phone is shaken (Android), with a screenshot taken first. It
 * ignores shakes while [enabled] is false, the keyboard is open, a video plays or the sheet is open.
 */
@Composable
expect fun ShakeToFeedback(enabled: Boolean)

/** Shares the visible log lines as a text file through the system share sheet. */
@Composable
expect fun rememberLogSharer(): suspend (String, String) -> FeedbackHandoff
