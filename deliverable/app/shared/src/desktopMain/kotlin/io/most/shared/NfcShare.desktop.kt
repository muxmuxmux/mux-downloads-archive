package io.most.shared

import androidx.compose.runtime.Composable

/** The desktop app has no NFC (views.md "Connect"). */
@Composable
actual fun rememberNfcTapShare(content: String?, reading: Boolean, onRead: (String) -> Unit): NfcShareState? = null
