package io.most.shared

import kotlin.math.abs
import kotlin.math.sqrt

/** A measured speech interval from one clip. Positions refer to the decoded audio. */
internal data class VoiceReferencePiece(val clip: Int, val start: Int, val samples: FloatArray)
internal data class PackedVoiceReference(val samples: FloatArray, val speechSamples: Int, val clips: Int)

/** Reject digital silence, DC offset and fragments too quiet to boost into a useful reference. */
internal fun audibleVoice(samples: FloatArray): Boolean {
    if (samples.isEmpty() || samples.any { !it.isFinite() }) return false
    val mean = samples.average()
    val variance = samples.sumOf { val ac = it - mean; ac * ac } / samples.size
    return variance >= 0.003 * 0.003
}

/** An averaged speaker embedding can sit between two unrelated speakers. Anchor to real speech. */
internal fun dominantVoiceIndices(embeddings: List<FloatArray>, threshold: Float): List<Int> {
    if (embeddings.isEmpty()) return emptyList()
    val sum = FloatArray(embeddings.first().size)
    for (embedding in embeddings) for (i in sum.indices) sum[i] += embedding[i]
    fun similarity(a: FloatArray, b: FloatArray): Float {
        var dot = 0f
        for (i in a.indices) dot += a[i] * b[i]
        return dot
    }
    // Embeddings are unit vectors, so dot product against the unnormalized sum orders the anchors.
    val anchor = embeddings[embeddings.indices.maxBy { similarity(embeddings[it], sum) }]
    val matching = embeddings.indices.filter { similarity(embeddings[it], anchor) >= threshold }
    return if (matching.size > embeddings.size / 2) matching else emptyList()
}

/** Selects by rank within the encoder's complete reference budget, then writes in source order. */
internal fun packVoiceReference(
    ranked: List<VoiceReferencePiece>,
    maxReferenceSamples: Int,
    gapSamples: Int,
    minPieceSamples: Int = 1,
): PackedVoiceReference {
    var remaining = maxReferenceSamples
    var speech = 0
    val selected = ArrayList<VoiceReferencePiece>()
    fun adjacent(left: VoiceReferencePiece?, right: VoiceReferencePiece?): Boolean =
        left != null && right != null && left.clip == right.clip && left.start + left.samples.size == right.start

    fun gap(left: VoiceReferencePiece?, right: VoiceReferencePiece?): Int =
        if (left != null && right != null && !adjacent(left, right)) gapSamples else 0

    val order = compareBy<VoiceReferencePiece>({ it.clip }, { it.start })
    for (piece in ranked) {
        val index = selected.indexOfFirst { order.compare(it, piece) > 0 }.let { if (it < 0) selected.size else it }
        val left = selected.getOrNull(index - 1)
        val right = selected.getOrNull(index)
        val leftCost = gap(left, piece) - gap(left, right)
        val fullCost = leftCost + piece.samples.size + gap(piece, right)
        // A trimmed piece no longer meets the right neighbor, even if the full interval did.
        val count = if (fullCost <= remaining) piece.samples.size
            else remaining - leftCost - if (right == null) 0 else gapSamples
        if (count < minPieceSamples) continue
        val chosen = if (count == piece.samples.size) piece else piece.copy(samples = piece.samples.copyOf(count))
        selected.add(index, chosen)
        speech += count
        remaining -= count + leftCost + gap(chosen, right)
    }
    if (speech == 0) return PackedVoiceReference(FloatArray(0), 0, 0)

    val out = FloatArray(maxReferenceSamples - remaining)
    var sum = 0.0
    var squares = 0.0
    var low = Float.POSITIVE_INFINITY
    var high = Float.NEGATIVE_INFINITY
    for (piece in selected) {
        for (sample in piece.samples) {
            sum += sample
            squares += sample.toDouble() * sample
            low = minOf(low, sample)
            high = maxOf(high, sample)
        }
    }
    val mean = sum / speech
    val rms = sqrt((squares / speech - mean * mean).coerceAtLeast(0.0))
    val peak = maxOf(abs(low - mean), abs(high - mean))
    val gain = minOf(0.1 / rms, 0.95 / peak, 8.0)
    var offset = 0
    for ((index, piece) in selected.withIndex()) {
        if (index > 0 && !adjacent(selected[index - 1], piece)) offset += gapSamples
        for (value in piece.samples) out[offset++] = ((value - mean) * gain).toFloat()
    }
    return PackedVoiceReference(out, speech, selected.map { it.clip }.distinct().size)
}
