package io.most.shared

import java.io.ByteArrayInputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.nio.file.Files
import java.security.MessageDigest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertTrue

private fun resource(name: String): ByteArray =
    MuxVoicesInstallTest::class.java.getResourceAsStream("/muxvoices/$name")!!.use { it.readBytes() }

private fun sha(b: ByteArray) = MessageDigest.getInstance("SHA-256").digest(b).joinToString("") { "%02x".format(it) }

/** Remote files served from memory, with ranges; [failAfter] cuts a transfer after that many bytes. */
private class FakeSource(val files: Map<String, ByteArray>) : RangeSource {
    val requests = mutableListOf<Pair<Long, Long?>>()
    var failAfter: Long? = null

    override fun length(url: String) = files.getValue(url).size.toLong()

    override fun open(url: String, from: Long, to: Long?): InputStream {
        requests += from to to
        val data = files.getValue(url)
        val end = (to ?: (data.size - 1L)).coerceAtMost(data.size - 1L)
        val slice = data.copyOfRange(from.toInt(), (end + 1).toInt())
        val limit = failAfter
        if (limit == null || limit >= slice.size) return ByteArrayInputStream(slice)
        return object : InputStream() {
            var pos = 0
            override fun read(): Int = if (pos >= limit) throw IOException("connection reset") else slice[pos++].toInt() and 0xff
            override fun read(b: ByteArray, off: Int, len: Int): Int {
                if (pos >= limit) throw IOException("connection reset")
                val n = minOf(len.toLong(), limit - pos).toInt()
                System.arraycopy(slice, pos, b, off, n)
                pos += n
                return n
            }
        }
    }
}

class MuxVoicesInstallTest {
    private val roots = mutableListOf<File>()
    private fun root() = Files.createTempDirectory("muxvoices").toFile().also { roots += it }

    @AfterTest
    fun cleanup() = roots.forEach { it.deleteRecursively() }

    // ---- bzip2 and tar ----

    private fun untar(bytes: ByteArray): Map<String, ByteArray> {
        val out = LinkedHashMap<String, ByteArray>()
        readTar(Bzip2InputStream(ByteArrayInputStream(bytes))) { name, size, data ->
            out[name] = data.readBytes().also { assertEquals(size, it.size.toLong(), name) }
        }
        return out
    }

    @Test
    fun bzip2AndTarDecodeEveryFileExactly() {
        val files = untar(resource("sample.tar.bz2"))
        val expected = mapOf(
            "pkg/a.txt" to "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
            "pkg/runs.bin" to "35c0c0952d8807954845bf7efff5d3c0d6ee13080331994f3518974f7a113499",
            "pkg/all.bin" to "785b0751fc2c53dc14a4ce3d800e69ef9ce1009eb327ccf458afe09c242c26c9",
            // About 330 KB at block size 100k: four blocks.
            "pkg/text.txt" to "42794f06c9c2efc54eb13a3adac18286698a5eed81e1b77aec5147f329a1b385",
            "pkg/" + "long-directory-name/".repeat(6) + "file-with-a-long-name.txt" to
                "1272a49868c41260330ce643f91dffd1114abc24bf149dfb4ebfb8833bbe5670",
            "pkg/empty.bin" to "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
        )
        assertEquals(expected.keys, files.keys)
        for ((name, hash) in expected) assertEquals(hash, sha(files.getValue(name)), name)
    }

    @Test
    fun concatenatedStreamsAreReadOneAfterAnother() {
        val out = Bzip2InputStream(ByteArrayInputStream(resource("multistream.bz2"))).readBytes()
        assertEquals("a3712c2c34c6119f2331d983b9b4c688d6eb14cccee79ea480e75da24302c6d3", sha(out))
    }

    @Test
    fun corruptBzip2IsRefused() {
        val bad = resource("sample.tar.bz2").copyOf().also { it[2000] = (it[2000].toInt() xor 0x40).toByte() }
        assertFailsWith<IOException> { Bzip2InputStream(ByteArrayInputStream(bad)).readBytes() }
        assertFailsWith<IOException> { Bzip2InputStream(ByteArrayInputStream("not bzip".toByteArray())) }
        val truncated = resource("sample.tar.bz2").copyOf(10_000)
        assertFailsWith<IOException> { Bzip2InputStream(ByteArrayInputStream(truncated)).readBytes() }
    }

    // ---- installing ----

    private val lexicon = "alice || ˈ æ l ɪ s\nhello || h ə lˈ o ʊ\n".toByteArray()
    private val voice = resource("sample.tar.bz2")

    private fun assets(voiceSha: String = sha(voice)) = listOf(
        VoiceAsset.Archive("kristin", "https://example.com/kristin.tar.bz2", voiceSha, voice.size.toLong(), VoiceAsset.Format.TarBz2) { entry ->
            when (entry) {
                "pkg/a.txt" -> "kristin/tokens.txt"
                "pkg/text.txt" -> "kristin/model.onnx"
                else -> null
            }
        },
        VoiceAsset.Plain("lexicon", "https://example.com/lexicon-en-us.txt", sha(lexicon), lexicon.size.toLong(), "lexicon-en-us.txt"),
    )

    private val source get() = FakeSource(mapOf("https://example.com/lexicon-en-us.txt" to lexicon, "https://example.com/kristin.tar.bz2" to voice))

    @Test
    fun installsOnlyWhatIsKeptAndChecked() {
        val r = root()
        val inst = MuxVoicesInstaller(r, assets(), source)
        assertFalse(inst.isInstalled())
        val seen = mutableListOf<Long>()
        inst.install { done, _ -> seen += done }
        assertTrue(inst.isInstalled())
        assertContentEquals(lexicon, File(r, "installed/lexicon-en-us.txt").readBytes())
        assertEquals("hello\n", File(r, "installed/kristin/tokens.txt").readText())
        assertEquals(338_811, File(r, "installed/kristin/model.onnx").length())
        assertFalse(File(r, "installed/pkg").exists(), "entries that aren't kept are skipped")
        assertFalse(File(r, "download").exists(), "partial files are gone after the install")
        assertEquals(inst.totalDownloadBytes, seen.last())
        assertTrue(seen.zipWithNext().all { (a, b) -> b >= a }, "progress only moves forward")
    }

    @Test
    fun anInterruptedDownloadResumesFromTheSavedBytes() {
        val r = root()
        var progress = 0L
        // Stops once the voice archive is saved, before the lexicon.
        val first = MuxVoicesInstaller(r, assets(), source, shouldStop = { progress >= voice.size })
        assertFailsWith<MuxVoicesInstaller.StoppedException> { first.install { d, _ -> progress = d } }
        assertEquals(voice.size.toLong(), first.downloadedBytes())
        val src = source
        MuxVoicesInstaller(r, assets(), src).install { _, _ -> }
        val transferred = src.requests.sumOf { (from, to) -> to!! - from + 1 }
        assertEquals(lexicon.size.toLong(), transferred, "the saved archive is not fetched again")
        assertTrue(File(r, "installed/version").isFile)
    }

    @Test
    fun aDroppedConnectionKeepsWhatArrived() {
        val r = root()
        val src = source.also { it.failAfter = 10_000 }
        assertFailsWith<IOException> { MuxVoicesInstaller(r, assets(), src).install { _, _ -> } }
        assertTrue(MuxVoicesInstaller(r, assets(), src).downloadedBytes() >= 10_000)
        src.failAfter = null
        MuxVoicesInstaller(r, assets(), src).install { _, _ -> }
        assertTrue(MuxVoicesInstaller(r, assets(), src).isInstalled())
    }

    @Test
    fun aFileThatFailsItsCheckIsNotInstalledAndIsDownloadedAgain() {
        val r = root()
        val inst = MuxVoicesInstaller(r, assets(voiceSha = "0".repeat(64)), source)
        val e = assertFailsWith<IOException> { inst.install { _, _ -> } }
        assertEquals("kristin failed its integrity check", e.message)
        assertFalse(inst.isInstalled())
        assertFalse(File(r, "download/kristin.part").exists(), "a bad download is not resumed")
    }

    @Test
    fun archivePathsCannotLeaveTheInstall() {
        val r = root()
        val evil = assets().map {
            if (it is VoiceAsset.Archive) it.copy(keep = { e -> if (e == "pkg/a.txt") "../outside.txt" else null }) else it
        }
        assertFailsWith<IOException> { MuxVoicesInstaller(r, evil, source).install { _, _ -> } }
        assertFalse(File(r, "outside.txt").exists())
    }

    @Test
    fun deleteRemovesTheVoicesAndPartialFiles() {
        val r = root()
        val inst = MuxVoicesInstaller(r, assets(), source)
        inst.install { _, _ -> }
        assertTrue(inst.installedBytes() > 0)
        inst.delete()
        assertFalse(inst.isInstalled())
        assertEquals(0, inst.installedBytes())
    }

    // ---- the pinned catalog ----

    @Test
    fun theCatalogPinsVoiceDataOnly() {
        val list = MuxVoicesCatalog.android
        assertTrue(list.all { it.url.startsWith("https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/") })
        assertEquals(listOf("kristin", "john", "lexicon"), list.map { it.name })
        assertEquals(47_987_930, list.sumOf { it.downloadBytes })
        assertTrue(list.none { it.url.endsWith(".so") || it.url.endsWith(".aar") || it.url.endsWith(".jar") }, "no code is downloaded")
        val kristin = list[0] as VoiceAsset.Archive
        val dir = "vits-piper-en_US-kristin-medium-int8/"
        assertEquals("kristin/model.onnx", kristin.keep(dir + "en_US-kristin-medium.onnx"))
        assertEquals("kristin/tokens.txt", kristin.keep(dir + "tokens.txt"))
        assertEquals(null, kristin.keep(dir + "espeak-ng-data/en_dict"), "espeak data is not kept")
        assertEquals(null, kristin.keep(dir + "MODEL_CARD"))
        assertEquals("lexicon-en-us.txt", (list[2] as VoiceAsset.Plain).target)
    }
}
