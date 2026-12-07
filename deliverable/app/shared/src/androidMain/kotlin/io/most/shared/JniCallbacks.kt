package io.most.shared

/**
 * A `(FloatArray) -> Int` callback for sherpa-onnx's JNI, which calls the callback's
 * `invoke([F)Ljava/lang/Integer;` (sherpa-onnx/jni/offline-tts.cc). A Kotlin 2 lambda is compiled
 * with invokedynamic and has only `invoke(Object)Object`, so the lookup fails with
 * NoSuchMethodError; this class has the exact method. The cast in [jniFloatCallback] only changes
 * the static type: both are Function1 once erased.
 */
internal class JniFloatCallback(private val f: (FloatArray) -> Int) : (FloatArray) -> Int? {
    override fun invoke(samples: FloatArray): Int? = f(samples)
}

@Suppress("UNCHECKED_CAST")
internal fun jniFloatCallback(f: (FloatArray) -> Int): (FloatArray) -> Int = JniFloatCallback(f) as (FloatArray) -> Int
