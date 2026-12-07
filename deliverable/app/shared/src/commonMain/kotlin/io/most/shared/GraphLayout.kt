package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlin.io.encoding.Base64
import kotlin.math.abs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private const val MaxSavedGraphPeople = 4096
private const val CoordinateBytes = 4
private const val PointBytes = CoordinateBytes * 2
private const val SnapshotVersion: Byte = 1
private const val SnapshotHeaderBytes = PointBytes

internal expect fun hashGraphLayout(value: String): String

internal data class ForceLayoutKey(
    val profile: String, val nodes: List<ForceNode>, val links: List<ForceLink>, val pinnedId: Long?,
    val params: ForceParams, val spacing: Float,
) {
    val fingerprint: String by lazy {
        hashGraphLayout(buildString {
            // Bump the version when the layout solver or the saved coordinate format changes.
            append("graph-layout-v1|").append(profile.length).append(':').append(profile).append('|')
            append(pinnedId).append('|')
            val p = params
            for (setting in listOf(p.radius, p.linkLength, p.charge, p.gravity, p.clusterPull, p.padding, p.friction,
                p.cooling, p.connection, p.meAttraction, spacing)) {
                append(setting.toRawBits()).append(',')
            }
            append('|')
            if (p.linkStrengthMultiplier != ForceParams.DefaultLinkStrengthMultiplier) {
                append("link-multiplier=").append(p.linkStrengthMultiplier.toRawBits()).append('|')
            }
            for (node in nodes) {
                append(node.id).append(',').append(node.group).append(',').append(node.weight.toRawBits()).append(',')
                append(node.me).append(';')
            }
            append('|')
            for (link in links) {
                append(link.a).append(',').append(link.b).append(',').append(link.weight.toRawBits()).append(';')
            }
        })
    }

    val fitsDisk: Boolean get() = nodes.size in 1..MaxSavedGraphPeople
}

@ConsistentCopyVisibility
internal data class SettledForcePositions private constructor(private val byId: Map<Long, Offset>, private val alpha: Float) {

    fun restore(sim: ForceSim) {
        for ((i, node) in sim.nodes.withIndex()) {
            val point = byId.getValue(node.id)
            sim.x[i] = point.x; sim.px[i] = point.x
            sim.y[i] = point.y; sim.py[i] = point.y
        }
        sim.alpha = alpha
    }

    fun encode(key: ForceLayoutKey): String {
        val bytes = ByteArray(SnapshotHeaderBytes + key.nodes.size * PointBytes)
        bytes[0] = SnapshotVersion
        bytes.writeCoordinate(CoordinateBytes, alpha)
        for ((i, node) in key.nodes.withIndex()) {
            val point = byId.getValue(node.id)
            val start = SnapshotHeaderBytes + i * PointBytes
            bytes.writeCoordinate(start, point.x)
            bytes.writeCoordinate(start + CoordinateBytes, point.y)
        }
        return Base64.encode(bytes)
    }

    companion object {
        fun capture(sim: ForceSim, phase: Float): SettledForcePositions? {
            if (sim.n == 0) return null
            val positions = HashMap<Long, Offset>(sim.n)
            for ((i, node) in sim.nodes.withIndex()) {
                val point = if (phase >= 1f) Offset(sim.x[i], sim.y[i])
                    else Offset(sim.drawX(i, phase), sim.drawY(i, phase))
                if (!point.x.isFinite() || !point.y.isFinite()) return null
                positions[node.id] = point
            }
            val alpha = when {
                sim.held >= 0 -> maxOf(sim.alpha, ForceSim.WarmAlpha)
                sim.active -> sim.alpha
                else -> 0f
            }
            return SettledForcePositions(positions, alpha)
        }

        fun decode(key: ForceLayoutKey, encoded: String): SettledForcePositions? {
            if (!key.fitsDisk) return null
            val size = key.nodes.size * PointBytes
            val withHeader = size + SnapshotHeaderBytes
            if (encoded.length != 4 * ((size + 2) / 3) && encoded.length != 4 * ((withHeader + 2) / 3)) return null
            val bytes = try { Base64.decode(encoded) } catch (_: IllegalArgumentException) { return null }
            val start = when (bytes.size) {
                size -> 0 // Earlier snapshots could be saved mid-motion without recording it.
                withHeader -> SnapshotHeaderBytes
                else -> return null
            }
            val alpha = if (start == 0) ForceSim.WarmAlpha else {
                if (bytes[0] != SnapshotVersion || (1 until CoordinateBytes).any { bytes[it] != 0.toByte() }) return null
                bytes.readCoordinate(CoordinateBytes).takeIf { it in 0f..1f } ?: return null
            }
            val positions = HashMap<Long, Offset>(key.nodes.size)
            for ((i, node) in key.nodes.withIndex()) {
                val x = bytes.readCoordinate(start + i * PointBytes)
                val y = bytes.readCoordinate(start + i * PointBytes + CoordinateBytes)
                if (!x.isFinite() || !y.isFinite() || abs(x) > 10_000_000f || abs(y) > 10_000_000f) return null
                positions[node.id] = Offset(x, y)
            }
            return SettledForcePositions(positions, alpha)
        }
    }
}

private fun ByteArray.writeCoordinate(start: Int, value: Float) {
    val bits = value.toRawBits()
    for (i in 0 until CoordinateBytes) this[start + i] = (bits ushr (8 * i)).toByte()
}

private fun ByteArray.readCoordinate(start: Int): Float {
    var bits = 0
    for (i in 0 until CoordinateBytes) bits = bits or ((this[start + i].toInt() and 0xff) shl (8 * i))
    return Float.fromBits(bits)
}

/** The UI's immediate cache plus a coordinate-only fallback in the private Graph database. */
internal object GraphLayouts {
    private var owner: Api? = null
    private var revision = 0L
    private val layouts = LinkedHashMap<ForceLayoutKey, SettledForcePositions>()
    private val writes = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private val writeMutex = Mutex()

    private fun forOwner(api: Api) {
        if (owner !== api) {
            layouts.clear()
            owner = api
            revision++
        }
    }

    private fun remember(key: ForceLayoutKey, positions: SettledForcePositions) {
        layouts.remove(key)
        layouts[key] = positions
        if (layouts.size > 4) layouts.remove(layouts.keys.first())
    }

    suspend fun restore(api: Api, key: ForceLayoutKey, sim: ForceSim): Boolean {
        forOwner(api)
        val currentRevision = revision
        val positions = layouts[key] ?: if (key.fitsDisk) load(api, key) else null
        if (positions == null || revision != currentRevision || key.params != sim.params || key.spacing != sim.spacing) return false
        remember(key, positions)
        positions.restore(sim)
        return true
    }

    private suspend fun load(api: Api, key: ForceLayoutKey): SettledForcePositions? {
        return try {
            val fingerprint = withContext(Dispatchers.Default) { key.fingerprint }
            val encoded = api.client.request<String>("graph.layout", buildJsonObject { put("key", fingerprint) })
            withContext(Dispatchers.Default) { SettledForcePositions.decode(key, encoded) }
        } catch (e: Exception) {
            e.rethrowCancellation()
            null
        }
    }

    fun save(api: Api, key: ForceLayoutKey, sim: ForceSim, phase: Float = 1f) {
        val positions = SettledForcePositions.capture(sim, phase) ?: return
        forOwner(api)
        val currentRevision = revision
        if (layouts[key] == positions) return
        remember(key, positions)
        if (!key.fitsDisk) return
        writes.launch {
            try {
                val (fingerprint, encoded) = withContext(Dispatchers.Default) { key.fingerprint to positions.encode(key) }
                writeMutex.withLock {
                    if (revision == currentRevision && layouts[key] === positions) {
                        api.client.call("graph.layout", buildJsonObject { put("key", fingerprint); put("value", encoded) })
                    }
                }
            } catch (e: Exception) {
                e.rethrowCancellation()
            }
        }
    }

    fun clear(api: Api) {
        if (owner === api) {
            layouts.clear()
            revision++
        }
    }
}
