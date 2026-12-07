package io.most.shared

import java.io.IOException
import java.io.InputStream

/**
 * A bzip2 decoder for the mux voices archives (apps.md "Text to speech: sherpa-onnx"), so the app
 * needs no compression library. It follows the bzip2 1.0 format: Huffman-coded MTF symbols with
 * zero runs, the inverse Burrows–Wheeler transform, then the initial run-length coding. Each block's
 * CRC and the stream's combined CRC are checked; concatenated streams are read one after another.
 * The archives are checked against their pinned SHA-256 before they are decoded.
 */
class Bzip2InputStream(input: InputStream) : InputStream() {
    private val bits = BitReader(input)
    private var blockSize = 0
    private var tt = IntArray(0)
    private var done = false
    private var streamCrc = 0
    private var combinedCrc = 0

    // The block being emitted.
    private var remaining = 0
    private var tPos = 0
    private var blockCrc = 0
    private var computedCrc = -1
    // Run-length state of the final decoding stage.
    private var lastByte = -1
    private var sameCount = 0
    private var repeatLeft = 0
    private var blockStarted = false
    private var repeatByte = 0

    init {
        startStream(first = true)
    }

    private fun startStream(first: Boolean): Boolean {
        val b = bits.byteOrEnd()
        if (b < 0) {
            if (first) throw IOException("Empty bzip2 data")
            return false
        }
        if (b != 'B'.code || bits.bits(8) != 'Z'.code || bits.bits(8) != 'h'.code) throw IOException("Not bzip2 data")
        val level = bits.bits(8) - '0'.code
        if (level !in 1..9) throw IOException("Bad bzip2 block size")
        blockSize = level * 100_000
        if (tt.size < blockSize) tt = IntArray(blockSize)
        combinedCrc = 0
        return true
    }

    /** Decodes the next block; false at the end of all streams. */
    private fun nextBlock(): Boolean {
        while (true) {
            val magic = bits.bits48()
            if (magic == BLOCK_MAGIC) break
            if (magic != END_MAGIC) throw IOException("Bad bzip2 block header")
            streamCrc = bits.bits(32)
            if (streamCrc != combinedCrc) throw IOException("bzip2 stream CRC mismatch")
            bits.alignToByte()
            if (!startStream(first = false)) return false
        }
        blockCrc = bits.bits(32)
        if (bits.bits(1) != 0) throw IOException("Randomised bzip2 blocks are not supported")
        val origPtr = bits.bits(24)

        // The symbols in use.
        val inUse = BooleanArray(256)
        val groupsUsed = bits.bits(16)
        for (i in 0 until 16) if (groupsUsed and (0x8000 ushr i) != 0) {
            val g = bits.bits(16)
            for (j in 0 until 16) if (g and (0x8000 ushr j) != 0) inUse[i * 16 + j] = true
        }
        val seqToUnseq = IntArray(256)
        var nInUse = 0
        for (i in 0 until 256) if (inUse[i]) seqToUnseq[nInUse++] = i
        if (nInUse == 0) throw IOException("Bad bzip2 symbol map")
        val alphaSize = nInUse + 2

        // Huffman tables and the selector of each group of 50 symbols.
        val nGroups = bits.bits(3)
        if (nGroups !in 2..6) throw IOException("Bad bzip2 table count")
        val nSelectors = bits.bits(15)
        if (nSelectors < 1) throw IOException("Bad bzip2 selector count")
        val mtfGroups = IntArray(nGroups) { it }
        val selectors = IntArray(nSelectors)
        for (i in 0 until nSelectors) {
            var j = 0
            while (bits.bits(1) == 1) {
                j++
                if (j >= nGroups) throw IOException("Bad bzip2 selector")
            }
            val v = mtfGroups[j]
            for (k in j downTo 1) mtfGroups[k] = mtfGroups[k - 1]
            mtfGroups[0] = v
            selectors[i] = v
        }
        val tables = Array(nGroups) {
            val lengths = IntArray(alphaSize)
            var len = bits.bits(5)
            for (s in 0 until alphaSize) {
                while (true) {
                    if (len !in 1..20) throw IOException("Bad bzip2 code length")
                    if (bits.bits(1) == 0) break
                    len += if (bits.bits(1) == 0) 1 else -1
                }
                lengths[s] = len
            }
            Huffman(lengths)
        }

        // MTF symbols with zero runs, then the byte counts for the inverse transform.
        val mtf = IntArray(256) { it }
        val counts = IntArray(256)
        val eob = nInUse + 1
        var n = 0
        var group = -1
        var left = 0
        var run = 0
        var runWeight = 1
        fun flushRun() {
            if (run == 0) return
            val b = seqToUnseq[mtf[0]]
            if (n + run > blockSize) throw IOException("bzip2 block overflow")
            counts[b] += run
            repeat(run) { tt[n++] = b }
            run = 0
            runWeight = 1
        }
        while (true) {
            if (left == 0) {
                group++
                if (group >= nSelectors) throw IOException("bzip2 selectors exhausted")
                left = 50
            }
            left--
            val sym = tables[selectors[group]].decode(bits)
            if (sym == RUNA || sym == RUNB) {
                run += if (sym == RUNA) runWeight else runWeight * 2
                runWeight *= 2
                if (run > blockSize) throw IOException("bzip2 run overflow")
                continue
            }
            flushRun()
            if (sym == eob) break
            val idx = sym - 1
            if (idx !in 1 until nInUse) throw IOException("Bad bzip2 symbol")
            val v = mtf[idx]
            System.arraycopy(mtf, 0, mtf, 1, idx)
            mtf[0] = v
            val b = seqToUnseq[v]
            if (n >= blockSize) throw IOException("bzip2 block overflow")
            counts[b]++
            tt[n++] = b
        }
        if (origPtr !in 0 until n) throw IOException("Bad bzip2 origin")

        // Inverse Burrows–Wheeler transform: each entry keeps its byte in the low 8 bits and the
        // index of the next entry above them.
        val start = IntArray(256)
        var sum = 0
        for (i in 0 until 256) { start[i] = sum; sum += counts[i] }
        for (i in 0 until n) {
            val b = tt[i] and 0xff
            tt[start[b]] = tt[start[b]] or (i shl 8)
            start[b]++
        }
        tPos = tt[origPtr] ushr 8
        remaining = n
        computedCrc = -1
        lastByte = -1
        sameCount = 0
        repeatLeft = 0
        return true
    }

    /** The next byte of the block's BWT output, before the final run-length stage. */
    private fun nextBwtByte(): Int {
        val e = tt[tPos]
        tPos = e ushr 8
        remaining--
        return e and 0xff
    }

    private fun finishBlock() {
        if (computedCrc.inv() != blockCrc) throw IOException("bzip2 block CRC mismatch")
        combinedCrc = ((combinedCrc shl 1) or (combinedCrc ushr 31)) xor blockCrc
        computedCrc = -1
    }

    private fun emit(b: Int): Int {
        computedCrc = (computedCrc shl 8) xor CRC_TABLE[((computedCrc ushr 24) xor b) and 0xff]
        return b
    }

    override fun read(): Int {
        val one = ByteArray(1)
        return if (read(one, 0, 1) < 0) -1 else one[0].toInt() and 0xff
    }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (len == 0) return 0
        var i = 0
        while (i < len) {
            if (repeatLeft > 0) {
                repeatLeft--
                b[off + i++] = emit(repeatByte).toByte()
                continue
            }
            if (remaining == 0) {
                if (done) break
                if (blockStarted) finishBlock()
                blockStarted = false
                if (!nextBlock()) { done = true; break }
                blockStarted = true
                continue
            }
            val c = nextBwtByte()
            if (sameCount == 4) {
                // Four equal bytes are followed by a count of further copies.
                repeatLeft = c
                repeatByte = lastByte
                sameCount = 0
                lastByte = -1
                continue
            }
            if (c == lastByte) sameCount++ else { lastByte = c; sameCount = 1 }
            b[off + i++] = emit(c).toByte()
        }
        return if (i == 0 && done) -1 else i
    }

    override fun close() = bits.close()

    private class Huffman(lengths: IntArray) {
        private val minLen = lengths.min()
        private val maxLen = lengths.max()
        private val limit = IntArray(maxLen + 2)
        private val base = IntArray(maxLen + 2)
        private val perm = IntArray(lengths.size)

        init {
            var pp = 0
            for (len in minLen..maxLen) for (s in lengths.indices) if (lengths[s] == len) perm[pp++] = s
            val count = IntArray(maxLen + 2)
            for (l in lengths) count[l]++
            var code = 0
            var index = 0
            for (len in minLen..maxLen) {
                base[len] = index - code
                code += count[len]
                index += count[len]
                limit[len] = code - 1
                code = code shl 1
            }
        }

        fun decode(bits: BitReader): Int {
            var len = minLen
            var code = bits.bits(minLen)
            while (len <= maxLen) {
                if (code <= limit[len]) {
                    val i = code + base[len]
                    if (i !in perm.indices) throw IOException("Bad bzip2 code")
                    return perm[i]
                }
                code = (code shl 1) or bits.bits(1)
                len++
            }
            throw IOException("Bad bzip2 code")
        }
    }

    internal class BitReader(private val input: InputStream) {
        private val buf = ByteArray(64 * 1024)
        private var pos = 0
        private var end = 0
        private var acc = 0L
        private var have = 0

        private fun nextByte(): Int {
            if (pos == end) {
                end = input.read(buf, 0, buf.size)
                pos = 0
                if (end <= 0) { end = 0; return -1 }
            }
            return buf[pos++].toInt() and 0xff
        }

        fun bits(n: Int): Int {
            while (have < n) {
                val b = nextByte()
                if (b < 0) throw IOException("Truncated bzip2 data")
                acc = (acc shl 8) or b.toLong()
                have += 8
            }
            have -= n
            return ((acc ushr have) and ((1L shl n) - 1)).toInt()
        }

        fun bits48(): Long = (bits(24).toLong() shl 24) or bits(24).toLong()

        fun alignToByte() { have -= have % 8 }

        /** The next whole byte, or -1 at the end of the input; only at a byte boundary. */
        fun byteOrEnd(): Int {
            if (have >= 8) return bits(8)
            val b = nextByte()
            return b
        }

        fun close() = input.close()
    }

    private companion object {
        const val RUNA = 0
        const val RUNB = 1
        const val BLOCK_MAGIC = 0x314159265359L
        const val END_MAGIC = 0x177245385090L

        /** bzip2's CRC-32: polynomial 0x04c11db7, most significant bit first. */
        val CRC_TABLE = IntArray(256) { i ->
            var c = i shl 24
            repeat(8) { c = if (c and 0x80000000.toInt() != 0) (c shl 1) xor 0x04c11db7 else c shl 1 }
            c
        }
    }
}
