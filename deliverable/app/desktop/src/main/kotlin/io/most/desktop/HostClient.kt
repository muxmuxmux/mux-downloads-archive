package io.most.desktop

import io.most.shared.CoreClient
import io.most.shared.CoreError
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.runInterruptible
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.*
import java.io.BufferedInputStream
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.StandardProtocolFamily
import java.net.UnixDomainSocketAddress
import java.nio.channels.Channels
import java.nio.channels.SocketChannel
import java.nio.file.Path

internal fun messengerHistoryTimeoutMillis(method: String): Long? = when (method) {
    "messenger_history.status" -> 75_000L
    "messenger_history.restore" -> 135_000L
    else -> null
}

/**
 * The Mac helper is waiting because the Keychain item of the secret store key is missing while the
 * store exists (data-model.md, "Secrets"). Only the user's Retry or confirmed Start fresh continues.
 */
internal class KeychainMissingError(message: String) : IOException(message)

internal class HostClient(path: Path, private val synthetic: Boolean) : CoreClient {
    private val address = UnixDomainSocketAddress.of(path)
    private val coreEvents = MutableSharedFlow<JsonObject>(extraBufferCapacity = 64)
    override val events = coreEvents.asSharedFlow()

    override suspend fun call(method: String, params: JsonObject): JsonElement {
        suspend fun request() = runInterruptible(Dispatchers.IO) {
            connect(method, params) { input -> result(readFrame(input)) }.also {
                if (synthetic) println("Shared Core call: $method")
            }
        }
        messengerHistoryTimeoutMillis(method)?.let { timeout ->
            return withTimeoutOrNull(timeout) { request() }
                ?: throw IOException("Messenger did not confirm the outcome. Check backup status before trying another PIN.")
        }
        return when (method) {
            "archive.current.preview", "archive.current.apply", "archive.current.export",
            "archive.current.verify_export" -> request()
            else -> withTimeout(when (method) {
                "login.wait" -> 30 * 60_000L
                "desktop.archive.preview", "desktop.archive.apply" -> 16 * 60_000L
                // Speech blocks until it ends; the request's own deadline bounds it.
                "desktop.phone.run" -> 3 * 60_000L
                else -> 45_000L
            }) { request() }
        }
    }

    suspend fun collectEvents(onConnected: () -> Unit) {
        kotlinx.coroutines.coroutineScope {
            val eventQueue = kotlinx.coroutines.channels.Channel<JsonObject>(64)
            val reader = launch(Dispatchers.IO) {
                runInterruptible {
                    connect("desktop.subscribe", buildJsonObject {}) { input ->
                        result(readFrame(input))
                        check(eventQueue.trySend(buildJsonObject { put("type", "desktop.connected") }).isSuccess)
                        while (true) {
                            val frame = readFrame(input)
                            if (frame["type"]?.jsonPrimitive?.content != "desktop.heartbeat") {
                                check(eventQueue.trySend(frame).isSuccess)
                            }
                        }
                    }
                }
            }
            try {
                for (frame in eventQueue) {
                    if (frame["type"]?.jsonPrimitive?.content == "desktop.connected") onConnected()
                    else coreEvents.emit(frame)
                }
            } finally {
                reader.cancel()
                eventQueue.cancel()
            }
        }
    }

    /**
     * A failed connection is distinct from a server rejection. Callers must
     * not replay a mutation when the Core result could have been lost.
     */
    private fun <T> connect(method: String, params: JsonObject, consume: (BufferedInputStream) -> T): T {
        val request = buildJsonObject {
            put("method", method)
            put("params", params)
        }
        return SocketChannel.open(StandardProtocolFamily.UNIX).use { channel ->
            channel.connect(address)
            Channels.newOutputStream(channel).write((request.toString() + "\n").encodeToByteArray())
            consume(Channels.newInputStream(channel).buffered())
        }
    }

    private fun readFrame(input: BufferedInputStream): JsonObject {
        val bytes = ByteArrayOutputStream()
        repeat(8 * 1024 * 1024) {
            when (val next = input.read()) {
                -1 -> throw IOException("The Mac sync service disconnected.")
                10 -> return Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)).jsonObject
                else -> bytes.write(next)
            }
        }
        throw IOException("The Mac sync service response exceeded the size limit.")
    }

    private fun result(frame: JsonObject): JsonElement {
        if (frame["host_state"]?.jsonPrimitive?.contentOrNull == "keychain_missing") {
            throw KeychainMissingError(frame["error"]?.jsonPrimitive?.contentOrNull
                ?: "mux can't read its saved logins (Keychain item missing)")
        }
        if (frame["ok"]?.jsonPrimitive?.booleanOrNull != true) {
            throw CoreError(
                frame["error"]?.jsonPrimitive?.contentOrNull ?: "Core rejected the request.",
                frame["error_code"]?.jsonPrimitive?.contentOrNull,
            )
        }
        return frame["result"] ?: JsonNull
    }
}
