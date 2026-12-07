package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.wrapContentSize
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.PI
import kotlin.math.asin
import kotlin.math.cos
import kotlin.math.sin

// The avatar's network badge and network cluster (views.md "Network branding", "Avatar badges").

/** A thread's networks for its avatar badge, most recent first. */
fun badgeNetworks(thread: Thread): List<String> =
    // Networks with a conversation first, by latest activity, then the person's other reachable
    // networks (views.md "Avatar badges").
    (thread.recentNetworks.ifEmpty { listOf(thread.previewNetwork) + thread.networks } + thread.reachableNetworks)
        .filter { it.isNotBlank() }.distinct()

/**
 * A person view header's networks: every network the person can be written on in the active
 * profile, the ones with a conversation first (views.md "Avatar badges").
 */
fun personHeaderNetworks(p: PersonDetail): List<String> =
    (p.channels.map { it.network } + p.newChats.filter { it.available }.map { it.network })
        .filter { it.isNotBlank() && !it.endsWith("contacts") }.distinct()

/** A person's networks for an avatar badge: the contact sources only when the person has nothing else. */
fun personBadgeNetworks(networks: List<String>): List<String> {
    val all = networks.filter { it.isNotBlank() }.distinct()
    return all.filterNot { it.endsWith("contacts") }.ifEmpty { all }
}

/** The most network icons a cluster shows on an avatar of [avatarSize] dp before "+N" takes the last place. */
fun maxClusterIcons(avatarSize: Int): Int = when {
    avatarSize >= 40 -> 4
    avatarSize >= 32 -> 3
    else -> 2
}

/** One badge: a network's icon, or with [network] null the "+[more]" badge. Its centre is in dp from the avatar's top left. */
data class BadgeSlot(val network: String?, val more: Int, val centerX: Float, val centerY: Float)

/** The badges of one avatar, all of [diameter] dp with a surface ring of [ring] dp, first on top. */
data class BadgeLayout(val diameter: Float, val ring: Float, val slots: List<BadgeSlot>)

/**
 * Where an avatar of [avatarSize] dp puts its badges. One network keeps the single badge at the bottom
 * right. Several networks get the cluster: smaller icons on an arc along the avatar's bottom-right
 * edge, centred on the diagonal and overlapping by about a quarter, at most [maxClusterIcons] of them,
 * the last one "+N" when there are more networks than that.
 */
fun avatarBadgeLayout(networks: List<String>, avatarSize: Int): BadgeLayout? {
    val nets = networks.filter { it.isNotBlank() }.distinct()
    if (nets.isEmpty()) return null
    val s = avatarSize.toFloat()
    if (nets.size == 1) {
        val d = (s * 0.42f).coerceAtLeast(14f)
        return BadgeLayout(d, ringOf(d), listOf(BadgeSlot(nets[0], 0, s - d / 2 + d * 0.18f, s - d / 2 + d * 0.12f)))
    }
    val max = maxClusterIcons(avatarSize)
    val shown: List<Pair<String?, Int>> =
        if (nets.size <= max) nets.map { it to 0 } else nets.take(max - 1).map { it to 0 } + (null to nets.size - (max - 1))
    val d = (s * 0.34f).coerceAtLeast(12f)
    val r = s / 2 + d * 0.08f
    // Neighbouring centres 0.72 of a diameter apart, measured along the chord.
    val step = 2 * asin((0.36f * d / r).coerceAtMost(1f))
    val start = PI.toFloat() / 4 - step * (shown.size - 1) / 2
    val slots = shown.mapIndexed { i, (network, more) ->
        val a = start + i * step
        BadgeSlot(network, more, s / 2 + r * cos(a), s / 2 + r * sin(a))
    }
    return BadgeLayout(d, ringOf(d), slots)
}

private fun ringOf(diameter: Float) = (diameter * 0.1f).coerceAtLeast(1.5f)

/** The cluster's description: "WhatsApp and Telegram", "WhatsApp, Telegram and Signal", "WhatsApp, Telegram and 2 more". */
fun clusterLabel(networks: List<String>): String {
    val names = networks.filter { it.isNotBlank() }.distinct().map { networkLabel(it) }
    return when (names.size) {
        0 -> ""
        1 -> names[0]
        2 -> "${names[0]} and ${names[1]}"
        3 -> "${names[0]}, ${names[1]} and ${names[2]}"
        else -> "${names[0]}, ${names[1]} and ${names.size - 2} more"
    }
}

/** Draws [networks]' badges over an avatar of [avatarSize] dp; the caller's box is the avatar's, aligned top start. */
@Composable
fun BoxScope.AvatarBadges(networks: List<String>, avatarSize: Int) {
    val layout = avatarBadgeLayout(networks, avatarSize) ?: return
    val cluster = layout.slots.size > 1
    val label = if (cluster) clusterLabel(networks) else null
    val semantics = if (label != null) Modifier.clearAndSetSemantics { contentDescription = label } else Modifier
    Box(Modifier.matchParentSize().then(semantics)) {
        val d = layout.diameter
        // Drawn last to first, so the most recent network sits on top.
        for (slot in layout.slots.asReversed()) {
            Box(
                Modifier.offset((slot.centerX - d / 2).dp, (slot.centerY - d / 2).dp).size(d.dp).clip(CircleShape)
                    .background(MaterialTheme.colorScheme.surface).padding(layout.ring.dp),
                contentAlignment = Alignment.Center,
            ) {
                val inner = (d - 2 * layout.ring).dp
                val network = slot.network
                when {
                    network == null -> MoreBadge(slot.more, inner)
                    NetworkLogos.colour -> NetworkTile(network, inner, contentDescription = if (cluster) null else networkLabel(network))
                    else -> Box(Modifier.size(inner).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceVariant),
                        contentAlignment = Alignment.Center) {
                        Icon(networkGlyph(network), contentDescription = if (cluster) null else networkLabel(network),
                            tint = MaterialTheme.colorScheme.onSurface, modifier = Modifier.size(inner * 0.66f))
                    }
                }
            }
        }
    }
}

/** The "+N" badge: the count in the inverse surface colour, or in the neutral circle with one-colour icons. */
@Composable
private fun MoreBadge(more: Int, size: Dp) {
    val bg = if (NetworkLogos.colour) MaterialTheme.colorScheme.inverseSurface else MaterialTheme.colorScheme.surfaceVariant
    val fg = if (NetworkLogos.colour) MaterialTheme.colorScheme.inverseOnSurface else MaterialTheme.colorScheme.onSurface
    // Sized to the badge, not the font scale, so it always fits its circle.
    val fontSize = with(LocalDensity.current) { (size * if (more > 9) 0.4f else 0.5f).toSp() }
    Box(Modifier.size(size).clip(CircleShape).background(bg), contentAlignment = Alignment.Center) {
        // Line height equal to the font size, trimmed both ends and centred, so the glyphs sit in the
        // circle's optical centre instead of riding on the font's ascent and descent padding; unbounded
        // width keeps a wide "+12" centred rather than pinned to the left edge.
        Text(
            "+$more", color = fg, fontSize = fontSize, fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false,
            textAlign = TextAlign.Center,
            style = TextStyle(
                lineHeight = fontSize,
                lineHeightStyle = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.Both),
            ),
            modifier = Modifier.wrapContentSize(Alignment.Center, unbounded = true),
        )
    }
}
