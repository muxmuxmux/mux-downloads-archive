package io.most.shared

import androidx.compose.runtime.Composable

/**
 * Tap to share on Connect (views.md "Connect", "Tap to share (NFC)"): what the screen needs to
 * show the indicator. [enabled] follows NFC being turned on or off; [openSettings] opens the
 * system's NFC settings.
 */
class NfcShareState(val enabled: Boolean, val openSettings: () -> Unit)

/**
 * Offers [content], what the shown QR code holds, as an NFC Forum Type 4 Tag while the screen is in
 * the foreground, and nothing when it is null. While [reading], an NDEF tag or phone the device
 * touches goes to [onRead] as the text a QR code would hold. Returns null where there is no NFC
 * with host card emulation, so the screen shows nothing.
 */
@Composable
expect fun rememberNfcTapShare(content: String?, reading: Boolean, onRead: (String) -> Unit): NfcShareState?

/** NDEF messages for Connect codes: one record holding exactly what the QR code holds. */
object NdefCodes {
    private const val TNF_WELL_KNOWN = 0x01
    private const val TNF_MIME = 0x02
    private const val TNF_ABSOLUTE_URI = 0x03

    /** The NFC Forum URI record prefixes, by their code. */
    private val uriPrefixes = listOf(
        "", "http://www.", "https://www.", "http://", "https://", "tel:", "mailto:",
        "ftp://anonymous:anonymous@", "ftp://ftp.", "ftps://", "sftp://", "smb://", "nfs://", "ftp://",
        "dav://", "news:", "telnet://", "imap:", "rtsp://", "urn:", "pop:", "sip:", "sips:", "tftp:",
        "btspp://", "btl2cap://", "btgoep://", "tcpobex://", "irdaobex://", "file://", "urn:epc:id:",
        "urn:epc:tag:", "urn:epc:pat:", "urn:epc:raw:", "urn:epc:", "urn:nfc:",
    )

    private val scheme = Regex("^[A-Za-z][A-Za-z0-9+.-]*:\\S*$")

    /** True when [content] is a link (it has a scheme and no spaces), sent as a URI record. */
    fun isUri(content: String): Boolean = scheme.matches(content)

    /** The NDEF message for [content]: a URI record for a link, else a text record. */
    fun message(content: String): ByteArray =
        if (isUri(content)) record(TNF_WELL_KNOWN, "U".encodeToByteArray(), uriPayload(content))
        else record(TNF_WELL_KNOWN, "T".encodeToByteArray(), textPayload(content))

    /** A URI record's payload: the longest matching abbreviation's code, then the rest. */
    fun uriPayload(uri: String): ByteArray {
        var code = 0
        for (i in 1 until uriPrefixes.size) {
            if (uri.startsWith(uriPrefixes[i]) && uriPrefixes[i].length > uriPrefixes[code].length) code = i
        }
        return byteArrayOf(code.toByte()) + uri.substring(uriPrefixes[code].length).encodeToByteArray()
    }

    private fun textPayload(text: String): ByteArray {
        val lang = "en".encodeToByteArray()
        return byteArrayOf(lang.size.toByte()) + lang + text.encodeToByteArray()
    }

    /** One record that is the whole message, short when its payload fits in a byte. */
    private fun record(tnf: Int, type: ByteArray, payload: ByteArray): ByteArray {
        val short = payload.size < 256
        val header = 0x80 or 0x40 or (if (short) 0x10 else 0) or tnf
        val length = if (short) byteArrayOf(payload.size.toByte())
        else byteArrayOf((payload.size ushr 24).toByte(), (payload.size ushr 16).toByte(), (payload.size ushr 8).toByte(), payload.size.toByte())
        return byteArrayOf(header.toByte(), type.size.toByte()) + length + type + payload
    }

    /**
     * What a scanned QR code would hold for an NDEF message read from a tag or phone: the first URI,
     * text or vCard record (a smart poster's URI counts), or null when it has none of them.
     */
    fun read(message: ByteArray): String? {
        for (r in records(message) ?: return null) {
            val type = r.type.decodeToString()
            val found = when {
                r.tnf == TNF_WELL_KNOWN && type == "U" && r.payload.isNotEmpty() -> {
                    val code = r.payload[0].toInt() and 0xFF
                    (uriPrefixes.getOrNull(code) ?: "") + r.payload.decodeToString(1, r.payload.size)
                }
                r.tnf == TNF_WELL_KNOWN && type == "T" && r.payload.isNotEmpty() -> {
                    val status = r.payload[0].toInt() and 0xFF
                    val start = 1 + (status and 0x3F)
                    // Bit 7 marks UTF-16 text.
                    if (start > r.payload.size) null
                    else if (status and 0x80 != 0) utf16(r.payload.copyOfRange(start, r.payload.size))
                    else r.payload.decodeToString(start, r.payload.size)
                }
                r.tnf == TNF_WELL_KNOWN && type == "Sp" -> read(r.payload)
                r.tnf == TNF_MIME && type.lowercase() in setOf("text/vcard", "text/x-vcard") -> r.payload.decodeToString()
                r.tnf == TNF_ABSOLUTE_URI -> type
                else -> null
            }
            if (!found.isNullOrBlank()) return found
        }
        return null
    }

    private fun utf16(bytes: ByteArray): String {
        var big = true
        var i = 0
        if (bytes.size >= 2) {
            val b0 = bytes[0].toInt() and 0xFF
            val b1 = bytes[1].toInt() and 0xFF
            if (b0 == 0xFF && b1 == 0xFE) { big = false; i = 2 } else if (b0 == 0xFE && b1 == 0xFF) i = 2
        }
        val sb = StringBuilder()
        while (i + 1 < bytes.size) {
            val hi = bytes[if (big) i else i + 1].toInt() and 0xFF
            val lo = bytes[if (big) i + 1 else i].toInt() and 0xFF
            sb.append(((hi shl 8) or lo).toChar())
            i += 2
        }
        return sb.toString()
    }

    private class Record(val tnf: Int, val type: ByteArray, val payload: ByteArray)

    /** The records of [message], or null when it is malformed or chunked. */
    private fun records(message: ByteArray): List<Record>? {
        val out = mutableListOf<Record>()
        var i = 0
        while (i < message.size) {
            val header = message[i].toInt() and 0xFF
            if (header and 0x20 != 0) return null
            val short = header and 0x10 != 0
            val hasId = header and 0x08 != 0
            i++
            if (i >= message.size) return null
            val typeLength = message[i++].toInt() and 0xFF
            val payloadLength: Long
            if (short) {
                if (i >= message.size) return null
                payloadLength = (message[i++].toInt() and 0xFF).toLong()
            } else {
                if (i + 4 > message.size) return null
                payloadLength = ((message[i].toLong() and 0xFF) shl 24) or ((message[i + 1].toLong() and 0xFF) shl 16) or
                    ((message[i + 2].toLong() and 0xFF) shl 8) or (message[i + 3].toLong() and 0xFF)
                i += 4
            }
            val idLength = if (hasId) { if (i >= message.size) return null; message[i++].toInt() and 0xFF } else 0
            val end = i.toLong() + typeLength + idLength + payloadLength
            if (end > message.size) return null
            val type = message.copyOfRange(i, i + typeLength)
            i += typeLength + idLength
            val payload = message.copyOfRange(i, end.toInt())
            i = end.toInt()
            out += Record(header and 0x07, type, payload)
            if (header and 0x40 != 0) break
        }
        return out
    }
}

/**
 * The card side of an NFC Forum Type 4 Tag (mapping version 2.0) holding one read-only NDEF
 * message: it answers SELECT of the NDEF Tag Application, SELECT and READ BINARY of the capability
 * container (E103) and the NDEF file (E104), and refuses everything else. One instance serves one
 * tap, so the message can't change while a reader is reading it.
 */
class Type4Tag(ndefMessage: ByteArray) {
    private val ndefFile: ByteArray = byteArrayOf((ndefMessage.size ushr 8).toByte(), ndefMessage.size.toByte()) + ndefMessage
    private val cc: ByteArray = run {
        val max = maxOf(ndefFile.size, 5)
        byteArrayOf(
            0x00, 0x0F, // CCLEN
            0x20, // mapping version 2.0
            0x00, 0xFF.toByte(), // MLe: the most a READ BINARY returns
            0x00, 0xFF.toByte(), // MLc
            0x04, 0x06, // NDEF File Control TLV
            0xE1.toByte(), 0x04, // its file ID
            (max ushr 8).toByte(), max.toByte(), // its size
            0x00, // read access: granted
            0xFF.toByte(), // write access: none
        )
    }
    private var appSelected = false
    private var file: ByteArray? = null

    fun process(apdu: ByteArray): ByteArray {
        if (apdu.size < 4) return SW_WRONG_LENGTH
        if (apdu[0].toInt() != 0x00) return SW_CLA_NOT_SUPPORTED
        val ins = apdu[1].toInt() and 0xFF
        val p1 = apdu[2].toInt() and 0xFF
        val p2 = apdu[3].toInt() and 0xFF
        return when (ins) {
            0xA4 -> select(apdu, p1)
            0xB0 -> readBinary(apdu, p1, p2)
            0xD6 -> SW_SECURITY_NOT_SATISFIED
            else -> SW_INS_NOT_SUPPORTED
        }
    }

    /** The command's data field, or null when Lc doesn't match the command's length. */
    private fun data(apdu: ByteArray): ByteArray? {
        if (apdu.size < 6) return null
        val lc = apdu[4].toInt() and 0xFF
        // The data may be followed by one Le byte.
        if (apdu.size != 5 + lc && apdu.size != 6 + lc) return null
        return apdu.copyOfRange(5, 5 + lc)
    }

    private fun select(apdu: ByteArray, p1: Int): ByteArray {
        val data = data(apdu) ?: return SW_WRONG_LENGTH
        return when (p1) {
            0x04 -> {
                appSelected = data.contentEquals(NDEF_AID)
                file = null
                if (appSelected) SW_OK else SW_NOT_FOUND
            }
            0x00 -> {
                if (!appSelected) return SW_NOT_FOUND
                file = when {
                    data.contentEquals(CC_FILE) -> cc
                    data.contentEquals(NDEF_FILE) -> ndefFile
                    else -> null
                }
                if (file != null) SW_OK else SW_NOT_FOUND
            }
            else -> SW_INCORRECT_P1P2
        }
    }

    private fun readBinary(apdu: ByteArray, p1: Int, p2: Int): ByteArray {
        val f = file ?: return SW_NOT_ALLOWED
        if (apdu.size != 5) return SW_WRONG_LENGTH
        val offset = ((p1 and 0x7F) shl 8) or p2
        if (offset > f.size) return SW_WRONG_P1P2
        val le = (apdu[4].toInt() and 0xFF).let { if (it == 0) 256 else it }
        val end = minOf(f.size, offset + le, offset + 0xFF)
        return f.copyOfRange(offset, end) + SW_OK
    }

    companion object {
        val NDEF_AID = byteArrayOf(0xD2.toByte(), 0x76, 0x00, 0x00, 0x85.toByte(), 0x01, 0x01)
        val CC_FILE = byteArrayOf(0xE1.toByte(), 0x03)
        val NDEF_FILE = byteArrayOf(0xE1.toByte(), 0x04)
        val SW_OK = byteArrayOf(0x90.toByte(), 0x00)
        val SW_NOT_FOUND = byteArrayOf(0x6A, 0x82.toByte())
        val SW_WRONG_LENGTH = byteArrayOf(0x67, 0x00)
        val SW_WRONG_P1P2 = byteArrayOf(0x6B, 0x00)
        val SW_INCORRECT_P1P2 = byteArrayOf(0x6A, 0x86.toByte())
        val SW_NOT_ALLOWED = byteArrayOf(0x69, 0x86.toByte())
        val SW_SECURITY_NOT_SATISFIED = byteArrayOf(0x69, 0x82.toByte())
        val SW_INS_NOT_SUPPORTED = byteArrayOf(0x6D, 0x00)
        val SW_CLA_NOT_SUPPORTED = byteArrayOf(0x6E, 0x00)

        /** True when [apdu] selects the NDEF Tag Application, which starts a new tap. */
        fun selectsApp(apdu: ByteArray): Boolean =
            apdu.size >= 5 + NDEF_AID.size && apdu[0].toInt() == 0x00 && (apdu[1].toInt() and 0xFF) == 0xA4 &&
                apdu[2].toInt() == 0x04 && (apdu[4].toInt() and 0xFF) == NDEF_AID.size &&
                apdu.copyOfRange(5, 5 + NDEF_AID.size).contentEquals(NDEF_AID)
    }
}
