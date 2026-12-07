package io.most.app

import android.app.Activity
import android.app.Instrumentation
import android.os.Bundle

/** Exercises MainActivity's field initializers before Android attaches its base context. */
class ArchiveStartupInstrumentation : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    override fun onStart() {
        var failure: Throwable? = null
        runOnMainSync {
            failure = runCatching { MainActivity() }.exceptionOrNull()
        }
        val results = Bundle().apply {
            putString("result", failure?.let { "fail: ${it.javaClass.simpleName}" } ?: "pass")
        }
        finish(if (failure == null) Activity.RESULT_OK else Activity.RESULT_CANCELED, results)
    }
}
