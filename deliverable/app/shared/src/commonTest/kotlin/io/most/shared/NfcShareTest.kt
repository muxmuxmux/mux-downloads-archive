package io.most.shared

import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class NfcShareTest {
    private fun hex(s: String): ByteArray = s.replace(" ", "").chunked(2).map { it.toInt(16).toByte() }.toByteArray()
    private fun ByteArray.hex(): String = joinToString("") { (it.toInt() and 0xFF).toString(16).padStart(2, '0').uppercase() }

    private val selectApp = hex("00 A4 04 00 07 D2760000850101 00")
    private val selectCc = hex("00 A4 00 0C 02 E103")
    private val selectNdef = hex("00 A4 00 0C 02 E104")
    private fun read(offset: Int, le: Int) = byteArrayOf(0x00, 0xB0.toByte(), (offset ushr 8).toByte(), offset.toByte(), le.toByte())
    private fun ByteArray.sw() = copyOfRange(size - 2, size).hex()
    private fun ByteArray.body() = copyOfRange(0, size - 2)

    // ---- NDEF messages per Connect code ----

    @Test
    fun httpsLinkIsAnAbbreviatedUriRecord() {
        val m = NdefCodes.message("https://wa.me/15145550100")
        // MB|ME|SR, well-known; type "U"; code 0x04 for https://.
        assertEquals("D1" + "01" + "12" + "55" + "04", m.copyOfRange(0, 5).hex()) // payload: 1 + 17 bytes
        assertEquals("wa.me/15145550100", m.copyOfRange(5, m.size).decodeToString())
    }

    @Test
    fun wwwPrefixWinsOverPlainHttps() {
        assertEquals(0x02, NdefCodes.uriPayload("https://www.linkedin.com/in/alice-example?fromQR=1")[0].toInt())
        assertEquals(0x05, NdefCodes.uriPayload("tel:+16135550101")[0].toInt())
        assertEquals(0x06, NdefCodes.uriPayload("mailto:alice@example.com")[0].toInt())
        assertEquals(0x00, NdefCodes.uriPayload("xmpp:alice@example.org")[0].toInt())
        assertEquals(0x00, NdefCodes.uriPayload("bitchat://verify?v=1&noise=aa&sig=bb")[0].toInt())
    }

    @Test
    fun everyNetworkCodeRoundTrips() {
        val codes = selfQrCodes(SelfCodes(
            name = "Alice Example",
            phones = listOf("+16135550101"),
            emails = listOf("alice@example.com"),
            accounts = listOf(
                SelfAccount("whatsapp", "whatsapp:1", nativeId = "16135550101", phone = "+16135550101"),
                SelfAccount("telegram", "telegram:1", nativeId = "1", username = "alice_example"),
                SelfAccount("signal", "signal:1", nativeId = "uuid", link = "https://signal.me/#eu/abcdefABCDEF0123"),
                SelfAccount("messenger", "messenger:1", nativeId = "100004"),
                SelfAccount("instagram", "instagram:1", nativeId = "1", username = "alice.example"),
                SelfAccount("github", "github:alice", nativeId = "alice", username = "alice"),
                SelfAccount("discord", "discord:9", nativeId = "80351110224678912"),
                SelfAccount("googlechat", "googlechat:1", nativeId = "1", email = "alice@example.com"),
            ),
            bitchatVerify = "bitchat://verify?v=1&noise=aa&sig=bb",
        ))
        val withContent = codes.filter { it.content.isNotEmpty() }
        assertTrue(withContent.size >= 8)
        for (c in withContent) {
            val m = NdefCodes.message(c.content)
            assertEquals(c.content, NdefCodes.read(m), c.key)
            // Exactly one record: message begin and end both set.
            assertEquals(0xC0, m[0].toInt() and 0xC0, c.key)
        }
    }

    @Test
    fun googleChatAddressIsATextRecord() {
        assertFalse(NdefCodes.isUri("alice@example.com"))
        val m = NdefCodes.message("alice@example.com")
        assertEquals("54", m.copyOfRange(3, 4).hex()) // type "T"
        assertEquals("02656E", m.copyOfRange(4, 7).hex()) // UTF-8, "en"
        assertEquals("alice@example.com", NdefCodes.read(m))
    }

    @Test
    fun longPayloadUsesFourByteLength() {
        val long = "https://example.com/" + "a".repeat(300)
        val m = NdefCodes.message(long)
        assertEquals(0, m[0].toInt() and 0x10)
        assertEquals(long, NdefCodes.read(m))
    }

    // ---- Reading tags ----

    @Test
    fun readsSmartPosterVcardAndAbsoluteUri() {
        val uri = NdefCodes.message("https://t.me/alice_example")
        val sp = byteArrayOf(0xD1.toByte(), 0x02, uri.size.toByte()) + "Sp".encodeToByteArray() + uri
        assertEquals("https://t.me/alice_example", NdefCodes.read(sp))

        val vcard = "BEGIN:VCARD\nVERSION:3.0\nFN:Bob Example\nTEL:+16135550102\nEND:VCARD"
        val type = "text/vcard".encodeToByteArray()
        val mime = byteArrayOf(0xD2.toByte(), type.size.toByte(), vcard.length.toByte()) + type + vcard.encodeToByteArray()
        assertEquals(vcard, NdefCodes.read(mime))

        val abs = "https://example.com/x".encodeToByteArray()
        assertEquals("https://example.com/x", NdefCodes.read(byteArrayOf(0xD3.toByte(), abs.size.toByte(), 0x00) + abs))
    }

    @Test
    fun skipsUnknownRecordsAndRejectsMalformed() {
        val mime = "application/x-other".encodeToByteArray()
        val first = byteArrayOf(0x92.toByte(), mime.size.toByte(), 0x01) + mime + byteArrayOf(0x00) // MB, SR, MIME
        val uri = NdefCodes.message("tel:+16135550101").also { it[0] = (0x51).toByte() } // ME, SR, well-known
        assertEquals("tel:+16135550101", NdefCodes.read(first + uri))
        assertNull(NdefCodes.read(hex("D1 01 30 55 04 61"))) // length runs past the end
        assertNull(NdefCodes.read(ByteArray(0)))
    }

    @Test
    fun readsUtf16Text() {
        val text = "Bob"
        val payload = byteArrayOf(0x82.toByte()) + "en".encodeToByteArray() + byteArrayOf(0xFE.toByte(), 0xFF.toByte(), 0, 'B'.code.toByte(), 0, 'o'.code.toByte(), 0, 'b'.code.toByte())
        val m = byteArrayOf(0xD1.toByte(), 0x01, payload.size.toByte(), 'T'.code.toByte()) + payload
        assertEquals(text, NdefCodes.read(m))
    }

    // ---- Type 4 Tag APDUs ----

    @Test
    fun fullReadSequenceReturnsTheMessage() {
        val message = NdefCodes.message("https://wa.me/16135550101")
        val tag = Type4Tag(message)
        assertEquals("9000", tag.process(selectApp).hex())
        assertEquals("9000", tag.process(selectCc).hex())
        val cc = tag.process(read(0, 15))
        assertEquals("9000", cc.sw())
        val ccBody = cc.body()
        assertEquals(15, ccBody.size)
        assertEquals("000F20", ccBody.copyOfRange(0, 3).hex())
        assertEquals("0406E104", ccBody.copyOfRange(7, 11).hex())
        val max = ((ccBody[11].toInt() and 0xFF) shl 8) or (ccBody[12].toInt() and 0xFF)
        assertEquals(message.size + 2, max)
        assertEquals("00FF", ccBody.copyOfRange(13, 15).hex()) // readable, never writable

        assertEquals("9000", tag.process(selectNdef).hex())
        val nlen = tag.process(read(0, 2))
        assertEquals("9000", nlen.sw())
        val len = ((nlen[0].toInt() and 0xFF) shl 8) or (nlen[1].toInt() and 0xFF)
        assertEquals(message.size, len)
        val body = tag.process(read(2, len))
        assertEquals("9000", body.sw())
        assertContentEquals(message, body.body())
        assertEquals("https://wa.me/16135550101", NdefCodes.read(body.body()))
    }

    @Test
    fun readsInChunksAndClampsAtTheEnd() {
        val message = NdefCodes.message("https://example.com/" + "b".repeat(400))
        val tag = Type4Tag(message)
        tag.process(selectApp); tag.process(selectNdef)
        val out = mutableListOf<Byte>()
        var offset = 0
        val file = message.size + 2
        while (offset < file) {
            val r = tag.process(read(offset, 0x3B))
            assertEquals("9000", r.sw())
            assertTrue(r.body().size in 1..0x3B)
            out += r.body().toList()
            offset += r.body().size
        }
        assertContentEquals(message, out.toByteArray().copyOfRange(2, out.size))
        // Le 0 asks for up to 256; the tag returns at most its MLe of 255.
        assertEquals(255, tag.process(read(0, 0)).body().size)
        assertEquals("6B00", tag.process(read(file + 1, 1)).hex())
        assertEquals(0, tag.process(read(file, 1)).body().size)
    }

    @Test
    fun refusesOtherAppsFilesAndWrites() {
        val tag = Type4Tag(NdefCodes.message("tel:+16135550101"))
        // Files can't be selected before the application.
        assertEquals("6A82", tag.process(selectCc).hex())
        assertEquals("6986", tag.process(read(0, 2)).hex())
        // A payment application's AID is not ours.
        assertEquals("6A82", tag.process(hex("00 A4 04 00 0E 325041592E5359532E4444463031 00")).hex())
        assertFalse(Type4Tag.selectsApp(hex("00 A4 04 00 0E 325041592E5359532E4444463031 00")))
        assertTrue(Type4Tag.selectsApp(selectApp))
        assertTrue(Type4Tag.selectsApp(hex("00 A4 04 00 07 D2760000850101")))
        tag.process(selectApp)
        assertEquals("6A82", tag.process(hex("00 A4 00 0C 02 E105")).hex())
        assertEquals("6982", tag.process(hex("00 D6 00 00 02 0000")).hex())
        assertEquals("6D00", tag.process(hex("00 CA 00 00 00")).hex())
        assertEquals("6E00", tag.process(hex("80 A4 04 00 07 D2760000850101 00")).hex())
        assertEquals("6700", tag.process(hex("00 A4")).hex())
        assertEquals("6700", tag.process(hex("00 A4 04 00 09 D2760000850101")).hex())
        // Selecting another application deselects ours.
        tag.process(hex("00 A4 04 00 07 D2760000850100"))
        assertEquals("6A82", tag.process(selectNdef).hex())
    }
}
