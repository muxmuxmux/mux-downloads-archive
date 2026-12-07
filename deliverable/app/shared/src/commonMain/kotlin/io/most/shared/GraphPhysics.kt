package io.most.shared

import androidx.compose.foundation.layout.Row
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import kotlin.math.roundToInt

// The Graph page's Advanced sliders (graph.md "Advanced"): an experimental playground over the
// automatic sizes and forces, saved in the global prefs so it survives restarts.

/** One Advanced slider: its pref key, label, range, and where it reads and writes [ForceParams]. */
enum class ForceKnob(val key: String, val label: String, val min: Float, val max: Float, val get: (ForceParams) -> Float,
    val set: (ForceParams, Float) -> ForceParams) {
    Radius("radius", "Avatar size", 12f, 48f, { it.radius }, { p, v -> p.copy(radius = v) }),
    Link("link", "Link distance", 30f, 200f, { it.linkLength }, { p, v -> p.copy(linkLength = v) }),
    Connection("strength", "Connection strength", 0f, 3f, { it.connection }, { p, v -> p.copy(connection = v) }),
    LinkStrength("link_multiplier", "Link strength multiplier", 0f, 10f,
        { it.linkStrengthMultiplier }, { p, v -> p.copy(linkStrengthMultiplier = v) }),
    Charge("charge", "Repulsion (magnetism)", 100f, 6000f, { it.charge }, { p, v -> p.copy(charge = v) }),
    Gravity("gravity", "Gravity (centre pull)", 0f, 0.15f, { it.gravity }, { p, v -> p.copy(gravity = v) }),
    Cluster("cluster", "Cluster pull", 0f, 0.15f, { it.clusterPull }, { p, v -> p.copy(clusterPull = v) }),
    Padding("padding", "Collision padding", 0f, 30f, { it.padding }, { p, v -> p.copy(padding = v) }),
    Friction("friction", "Fluidity (speed kept)", 0.3f, 0.95f, { it.friction }, { p, v -> p.copy(friction = v) }),
    Cooling("cooling", "Cooling speed", 0.003f, 0.05f, { it.cooling }, { p, v -> p.copy(cooling = v) }),
}

/** The Advanced sliders' changes; a knob that is absent follows the automatic value. */
data class ForceOverrides(
    val values: Map<ForceKnob, Float> = emptyMap(),
    val spacing: Float? = null,
) {
    val isAuto: Boolean get() = values.isEmpty() && spacing == null
    val effectiveSpacing: Float get() = spacing ?: MaxSpacing

    fun applyTo(auto: ForceParams): ForceParams = values.entries.fold(auto) { p, (k, v) -> k.set(p, v.coerceIn(k.min, k.max)) }

    fun with(k: ForceKnob, v: Float): ForceOverrides = copy(values = values + (k to v.coerceIn(k.min, k.max)))

    fun withSpacing(value: Float): ForceOverrides = copy(spacing = value.coerceIn(MinSpacing, MaxSpacing))

    /** As a pref value: "key=value" pairs joined by ";", empty for automatic. */
    fun encode(): String = buildList {
        for (knob in ForceKnob.entries) values[knob]?.let { add("${knob.key}=$it") }
        spacing?.let { add("$SpacingKey=$it") }
    }.joinToString(";")

    companion object {
        const val PrefKey = "graph.physics"
        const val MinSpacing = 0.5f
        const val MaxSpacing = 2.5f
        private const val SpacingKey = "spacing"

        fun decode(s: String?): ForceOverrides {
            if (s.isNullOrBlank()) return ForceOverrides()
            val out = HashMap<ForceKnob, Float>()
            var spacing: Float? = null
            for (part in s.split(';')) {
                val (key, raw) = part.split('=', limit = 2).takeIf { it.size == 2 } ?: continue
                val value = raw.toFloatOrNull()?.takeIf { it.isFinite() } ?: continue
                if (key == SpacingKey) {
                    spacing = value.coerceIn(MinSpacing, MaxSpacing)
                    continue
                }
                val knob = ForceKnob.entries.firstOrNull { it.key == key } ?: continue
                out[knob] = value.coerceIn(knob.min, knob.max)
            }
            return ForceOverrides(out, spacing)
        }
    }
}

/** A knob's value as shown beside its slider. */
fun ForceKnob.format(v: Float): String = when (this) {
    ForceKnob.Gravity, ForceKnob.Cluster, ForceKnob.Cooling -> ((v * 1000).toInt() / 1000.0).toString()
    ForceKnob.LinkStrength -> "${((v * 100).roundToInt() / 100.0).toString().removeSuffix(".0")}×"
    ForceKnob.Friction, ForceKnob.Connection -> ((v * 100).toInt() / 100.0).toString()
    else -> v.toInt().toString()
}

/**
 * The Advanced group's sliders (graph.md "Advanced"): each starts at the automatic value for the
 * people drawn ([auto]), shows its value, and applies live; Reset to auto drops every change.
 */
@Composable
fun AdvancedForceSliders(auto: ForceParams, overrides: ForceOverrides, onChange: (ForceOverrides) -> Unit) {
    val current = overrides.applyTo(auto)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text("Experimental: changes apply to this page's picture and are kept.", style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
        TextButton(enabled = !overrides.isAuto, onClick = { onChange(ForceOverrides()) }) { Text("Reset to auto") }
    }
    val spacing = overrides.effectiveSpacing
    val spacingLabel = (spacing * 100).roundToInt() / 100.0
    Text("Spacing: $spacingLabel" + if (overrides.spacing == null) " (auto)" else "", style = MaterialTheme.typography.labelLarge)
    Slider(value = spacing, valueRange = ForceOverrides.MinSpacing..ForceOverrides.MaxSpacing,
        onValueChange = { onChange(overrides.withSpacing(it)) })
    for (k in ForceKnob.entries) {
        val v = k.get(current)
        Text(k.label + ": " + k.format(v) + if (k in overrides.values) "" else " (auto)", style = MaterialTheme.typography.labelLarge)
        Slider(value = v, valueRange = k.min..k.max, onValueChange = { onChange(overrides.with(k, it)) })
    }
}
