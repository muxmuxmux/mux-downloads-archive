package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class JniCallbacksTest {
    @Test
    fun theCallbackHasTheMethodSherpaOnnxLooksUp() {
        var seen = 0
        val cb = jniFloatCallback { seen = it.size; 1 }
        // What offline-tts.cc does: GetMethodID(cls, "invoke", "([F)Ljava/lang/Integer;"), then CallObjectMethod.
        val invoke = cb.javaClass.getMethod("invoke", FloatArray::class.java)
        assertEquals(Integer::class.java, invoke.returnType)
        assertEquals(1, invoke.invoke(cb, FloatArray(3)))
        assertEquals(3, seen)
        assertEquals(0, jniFloatCallback { 0 }.let { it.javaClass.getMethod("invoke", FloatArray::class.java).invoke(it, FloatArray(0)) })
    }

    @Test
    fun aPlainLambdaLacksIt() {
        val plain: (FloatArray) -> Int = { 1 }
        assertFailsWith<NoSuchMethodException> {
            val m = plain.javaClass.getMethod("invoke", FloatArray::class.java)
            if (m.returnType != Integer::class.java) throw NoSuchMethodException("invoke([F) returns ${m.returnType}")
        }
    }
}
