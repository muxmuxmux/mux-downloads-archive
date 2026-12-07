package io.most.shared

import android.content.Context

/**
 * The F-Droid build downloads no prebuilt native code, so it has no mux voices; Talk mode reads with
 * the system voices (talk-mode.md "mux voices").
 */
@Suppress("UNUSED_PARAMETER")
fun installMuxVoices(context: Context) {}
