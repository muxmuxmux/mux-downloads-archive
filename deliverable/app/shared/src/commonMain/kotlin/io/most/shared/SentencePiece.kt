package io.most.shared

/**
 * A SentencePiece unigram tokenizer, enough for OPUS-MT's source models (apps.md "OPUS-MT"). It
 * reads the `.spm` model (a protobuf ModelProto) and segments text with the Viterbi algorithm over
 * the pieces' scores. Normalization is NFKC plus whitespace folding, which covers chat text; the
 * model's precompiled character map is not applied.
 */
class SentencePiece private constructor(private val pieces: Map<String, Float>, private val unknown: String, private val maxLen: Int) {

    /** Splits [text] into pieces; whitespace becomes "▁" and every word starts with one. */
    fun encode(text: String): List<String> {
        val norm = normalizeNfkc(text).trim().split(Regex("\\s+")).filter { it.isNotEmpty() }.joinToString(" ")
        if (norm.isEmpty()) return emptyList()
        val s = (SPACE + norm.replace(' ', SPACE)).codePointList()
        val n = s.size
        val best = FloatArray(n + 1) { Float.NEGATIVE_INFINITY }
        val from = IntArray(n + 1)
        val piece = arrayOfNulls<String>(n + 1)
        best[0] = 0f
        val unkScore = (pieces.values.minOrNull() ?: 0f) - UNK_PENALTY
        for (end in 1..n) {
            for (len in 1..minOf(maxLen, end)) {
                val start = end - len
                if (best[start] == Float.NEGATIVE_INFINITY) continue
                val sub = s.subList(start, end).joinToString("") { codePointString(it) }
                val score = pieces[sub] ?: if (len == 1) unkScore else continue
                val total = best[start] + score
                if (total > best[end]) {
                    best[end] = total
                    from[end] = start
                    piece[end] = if (sub in pieces) sub else unknown
                }
            }
        }
        val out = ArrayList<String>()
        var at = n
        while (at > 0) {
            out += piece[at]!!
            at = from[at]
        }
        out.reverse()
        // Consecutive unknown characters are one unknown piece, as in SentencePiece.
        return out.filterIndexed { i, p -> !(p == unknown && i > 0 && out[i - 1] == unknown) }
    }

    companion object {
        const val SPACE = '▁'
        private const val UNK_PENALTY = 10f

        /** Parses a SentencePiece model file. */
        fun load(bytes: ByteArray): SentencePiece {
            val pieces = HashMap<String, Float>()
            var unknown = "<unk>"
            val r = ProtoReader(bytes, 0, bytes.size)
            while (r.more()) {
                val (field, wire) = r.tag()
                if (field == 1 && wire == 2) {
                    val (start, end) = r.span()
                    var text = ""
                    var score = 0f
                    var type = 1
                    val p = ProtoReader(bytes, start, end)
                    while (p.more()) {
                        val (f, w) = p.tag()
                        when {
                            f == 1 && w == 2 -> { val (a, b) = p.span(); text = bytes.decodeToString(a, b) }
                            f == 2 && w == 5 -> score = Float.fromBits(p.fixed32())
                            f == 3 && w == 0 -> type = p.varint().toInt()
                            else -> p.skip(w)
                        }
                    }
                    when (type) {
                        1, 4 -> pieces[text] = score // normal and user-defined pieces
                        2 -> unknown = text
                    }
                } else {
                    r.skip(wire)
                }
            }
            val maxLen = pieces.keys.maxOfOrNull { it.codePointList().size } ?: 1
            return SentencePiece(pieces, unknown, maxLen)
        }
    }
}

private fun String.codePointList(): List<Int> {
    val out = ArrayList<Int>(length)
    var i = 0
    while (i < length) {
        val c = this[i]
        if (c.isHighSurrogate() && i + 1 < length && this[i + 1].isLowSurrogate()) {
            out += ((c.code - 0xD800) shl 10) + (this[i + 1].code - 0xDC00) + 0x10000
            i += 2
        } else {
            out += c.code
            i++
        }
    }
    return out
}

private fun codePointString(cp: Int): String =
    if (cp < 0x10000) cp.toChar().toString()
    else charArrayOf((((cp - 0x10000) shr 10) + 0xD800).toChar(), (((cp - 0x10000) and 0x3FF) + 0xDC00).toChar()).concatToString()

/** The few protobuf wire-format reads a SentencePiece model needs. */
internal class ProtoReader(private val b: ByteArray, private var pos: Int, private val end: Int) {
    fun more() = pos < end
    fun varint(): Long {
        var shift = 0
        var out = 0L
        while (true) {
            val x = b[pos++].toInt() and 0xFF
            out = out or ((x and 0x7F).toLong() shl shift)
            if (x < 0x80) return out
            shift += 7
        }
    }
    fun tag(): Pair<Int, Int> { val t = varint().toInt(); return (t ushr 3) to (t and 7) }
    fun span(): Pair<Int, Int> { val len = varint().toInt(); val s = pos; pos += len; return s to pos }
    fun fixed32(): Int {
        val v = (b[pos].toInt() and 0xFF) or ((b[pos + 1].toInt() and 0xFF) shl 8) or
            ((b[pos + 2].toInt() and 0xFF) shl 16) or ((b[pos + 3].toInt() and 0xFF) shl 24)
        pos += 4
        return v
    }
    fun skip(wire: Int) {
        when (wire) {
            0 -> varint()
            1 -> pos += 8
            2 -> span()
            5 -> pos += 4
            else -> error("unsupported protobuf wire type $wire")
        }
    }
}

/** Unicode NFKC normalization. */
expect fun normalizeNfkc(text: String): String
