package io.most.shared

import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors

/**
 * What friends' voices and the mux voices share of sherpa-onnx (apps.md "Text to speech:
 * sherpa-onnx"): one speech thread, so the two never synthesize at once. Callbacks go through
 * [jniFloatCallback]; the library itself is loaded once by the vendored API's companion objects.
 */
object SherpaRuntime {
    /** The one thread every sherpa-onnx synthesis runs on; made on first use, never at app start. */
    val executor: ExecutorService by lazy { Executors.newSingleThreadExecutor { r -> java.lang.Thread(r, "sherpa-tts") } }
}
