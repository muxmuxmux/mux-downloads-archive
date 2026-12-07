package io.most.app

import android.content.Context
import android.net.Uri
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.most.shared.MostJson
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

internal object PortableBackup {
    const val Mime = "application/octet-stream"
    const val Scope = "Google Photos index, completed imports, linked people, saved face crops and selected preferences."
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    var code by mutableStateOf("")
    var message by mutableStateOf("")
        private set
    var working by mutableStateOf(false)
        private set
    var preview by mutableStateOf<Preview?>(null)
        private set
    var ready by mutableStateOf(false)
        private set

    data class Preview(val token: String, val files: String, val bytes: String)

    fun acknowledgeRestore() {
        ready = false
    }

    fun pickerFailed() {
        message = "Android could not open a document picker."
    }

    fun read(context: Context, uri: Uri?) {
        if (uri == null || code.isBlank() || working || preview != null) return
        val secret = code
        run("Checking recovery code, document and database…", "Backup could not be verified. Check the recovery code, file and available space.") {
            val staged = withContext(Dispatchers.IO) {
                checkNotNull(context.contentResolver.openFileDescriptor(uri, "r")).use {
                    call(context, "stage") {
                        put("fd", it.fd)
                        put("code", secret)
                        // Keep room for SQLite's offline migration and app startup.
                        put("space", (context.filesDir.usableSpace - 64L * 1024 * 1024).coerceAtLeast(0L))
                    }.jsonObject
                }
            }
            val stats = staged.getValue("stats").jsonObject
            preview = Preview(staged.getValue("token").jsonPrimitive.content,
                stats.getValue("file_count").jsonPrimitive.content, stats.getValue("file_bytes").jsonPrimitive.content)
            code = ""
            message = "Backup verified. Review its contents before restoring."
        }
    }

    fun discard(context: Context) {
        val token = preview?.token ?: return
        run("Discarding staged backup…") {
            withContext(Dispatchers.IO) { call(context, "discard") { put("token", token) } }
            preview = null
            message = ""
        }
    }

    fun activate(context: Context) {
        val token = preview?.token ?: return
        run("Preparing restored store…") {
            withContext(Dispatchers.IO) { call(context, "activate") { put("token", token) } }
            preview = null
            message = ""
            ready = true
        }
    }

    private fun run(initial: String = "", failure: String = "The backup operation could not be completed.", block: suspend () -> Unit) {
        if (working) return
        working = true
        message = initial
        scope.launch {
            try {
                block()
            } catch (_: Exception) {
                message = failure
            } finally {
                working = false
            }
        }
    }

    fun call(context: Context, method: String, fields: JsonObjectBuilder.() -> Unit = {}): JsonElement {
        val request = buildJsonObject {
            put("method", method)
            put("parent", context.filesDir.absolutePath)
            if (method == "history.write" || method == "history.cleanup") put("scratch", context.cacheDir.absolutePath)
            fields()
        }.toString().encodeToByteArray()
        try {
            val response = io.most.shared.AppBusy.during("backup") { MostNative.nativeBackup(request) }
            val reply = try {
                MostJson.parseToJsonElement(response.decodeToString()).jsonObject
            } finally {
                response.fill(0)
            }
            check(reply["ok"]?.jsonPrimitive?.content == "true")
            return reply["result"] ?: JsonNull
        } finally {
            request.fill(0)
        }
    }
}
