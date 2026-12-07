package io.most.shared

import android.content.Context

/** mux voices: the optional download for Talk mode (talk-mode.md "mux voices"). */
fun installMuxVoices(context: Context) {
    MuxVoices.platform = AndroidMuxVoices(context)
}
