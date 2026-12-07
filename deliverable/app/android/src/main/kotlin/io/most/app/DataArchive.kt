package io.most.app

import android.content.Context
import android.os.ParcelFileDescriptor
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.security.MessageDigest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put

internal object DataArchive {
    const val MaxInputBytes = (1024L + 192) * 1024 * 1024
    private val PlainHeader = "MOST-PORTABLE-PLAIN/1\n".encodeToByteArray()
    private val EncryptedHeader = "age-encryption.org/v1\n".encodeToByteArray()

    enum class Protection { Plain, Encrypted }

    fun protection(input: InputStream): Protection? {
        val prefix = ByteArray(EncryptedHeader.size)
        for (index in prefix.indices) {
            val byte = input.read()
            if (byte == -1) return null
            prefix[index] = byte.toByte()
        }
        return when {
            prefix.contentEquals(EncryptedHeader) -> Protection.Encrypted
            prefix.contentEquals(PlainHeader) -> Protection.Plain
            else -> null
        }
    }

    fun stageInput(source: InputStream, destination: OutputStream): Protection {
        val input = source.buffered()
        input.mark(EncryptedHeader.size)
        val envelope = checkNotNull(protection(input))
        input.reset()
        val buffer = ByteArray(64 * 1024)
        var bytes = 0L
        while (true) {
            val count = input.read(buffer)
            if (count < 0) break
            bytes += count
            check(bytes <= MaxInputBytes)
            destination.write(buffer, 0, count)
        }
        return envelope
    }

    data class Coverage(val category: String, val network: String, val rows: Long, val carriedRows: Long = 0)

    data class Selection(val categories: Set<String>, val networks: Set<String>) {
        fun includes(row: Coverage): Boolean =
            row.category in categories && (row.network == "local" || row.network in networks)
    }

    data class Fingerprint(val bytes: Long, val digest: String)

    data class Receipt(
        val fingerprint: Fingerprint,
        val coverage: List<Coverage>,
        val encrypted: Boolean,
        val recoveryCode: String?,
    )

    private fun write(context: Context, file: File, encrypted: Boolean, code: String? = null): Receipt =
        readReceipt(call(context, file, "unified.write") {
            put("encrypted", encrypted)
            if (code != null) put("code", code)
        })

    fun writeVerified(context: Context, file: File, encrypted: Boolean, code: String? = null): Receipt {
        val receipt = write(context, file, encrypted, code)
        check(receipt.encrypted == encrypted && (receipt.recoveryCode != null) == encrypted)
        val verified = verify(context, file, (code ?: receipt.recoveryCode).orEmpty())
        check(verified.encrypted == encrypted && verified.fingerprint == receipt.fingerprint)
        return receipt
    }

    fun verify(context: Context, file: File, code: String): Receipt =
        readReceipt(call(context, file, "unified.verify") {
            if (code.isNotBlank()) put("code", code)
        })

    data class Prepared(val token: String, val selectedRows: Long, val installedRows: Long, val preservedRows: Long)

    fun prepare(context: Context, file: File, code: String, selection: Selection, verified: Receipt): Prepared {
        val result = call(context, file, "unified.prepare") {
            put("bytes", verified.fingerprint.bytes)
            put("digest", verified.fingerprint.digest)
            put("encrypted", verified.encrypted)
            if (code.isNotBlank()) put("code", code)
            put("selection", buildJsonObject {
                put("categories", JsonArray(selection.categories.sorted().map { JsonPrimitive(it) }))
                put("networks", JsonArray(selection.networks.sorted().map { JsonPrimitive(it) }))
            })
        }
        return Prepared(result.getValue("token").jsonPrimitive.content,
            result.getValue("selectedRows").jsonPrimitive.long,
            result.getValue("materializedRows").jsonPrimitive.long,
            result.getValue("recoveryOnlyRows").jsonPrimitive.long)
    }

    private fun call(
        context: Context,
        file: File,
        method: String,
        fields: JsonObjectBuilder.() -> Unit,
    ) = ParcelFileDescriptor.open(file, if (method == "unified.write") {
        ParcelFileDescriptor.MODE_READ_WRITE or ParcelFileDescriptor.MODE_TRUNCATE
    } else {
        ParcelFileDescriptor.MODE_READ_ONLY
    }).use { fd ->
        PortableBackup.call(context, method) {
            put("fd", fd.fd)
            fields()
        }.jsonObject
    }

    private fun readReceipt(receipt: JsonObject): Receipt {
        val manifest = receipt.getValue("manifest").jsonObject
        return Receipt(
            Fingerprint(receipt.getValue("bytes").jsonPrimitive.long, receipt.getValue("digest").jsonPrimitive.content),
            manifest.getValue("coverage").jsonArray.map { entry ->
                val row = entry.jsonObject
                Coverage(row.getValue("category").jsonPrimitive.content, row.getValue("network").jsonPrimitive.content,
                    row.getValue("rows").jsonPrimitive.long, row["carriedRows"]?.jsonPrimitive?.longOrNull ?: 0)
            },
            manifest.getValue("encrypted").jsonPrimitive.boolean,
            receipt["recoveryCode"]?.jsonPrimitive?.content,
        )
    }

    fun rememberSize(context: Context, bytes: Long, encrypted: Boolean) {
        context.getSharedPreferences("data_archive_sizes", Context.MODE_PRIVATE).edit()
            .putLong(encrypted.toString(), bytes).apply()
    }

    fun lastSize(context: Context, encrypted: Boolean): Long? =
        context.getSharedPreferences("data_archive_sizes", Context.MODE_PRIVATE)
            .getLong(encrypted.toString(), 0).takeIf { it > 0 }

    fun matches(input: InputStream, expected: Fingerprint): Boolean {
        require(expected.bytes in 1..MaxInputBytes)
        val hash = MessageDigest.getInstance("SHA-256")
        val buffer = ByteArray(64 * 1024)
        var bytes = 0L
        while (true) {
            val count = input.read(buffer)
            if (count < 0) break
            bytes += count
            if (bytes > expected.bytes) return false
            hash.update(buffer, 0, count)
        }
        val digits = "0123456789abcdef"
        val hex = buildString {
            for (byte in hash.digest()) {
                append(digits[(byte.toInt() and 0xff) ushr 4])
                append(digits[byte.toInt() and 0x0f])
            }
        }
        return bytes == expected.bytes && hex == expected.digest
    }
}
