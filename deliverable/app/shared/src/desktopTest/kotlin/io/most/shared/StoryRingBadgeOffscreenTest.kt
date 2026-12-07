package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import org.jetbrains.skia.Bitmap
import kotlin.math.hypot
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * The story ring never draws over an avatar's network badges (views.md "Avatar badges"): every
 * pixel a badge paints opaquely renders the same with the ring as without it, for one to six
 * networks and both ring states.
 */
@OptIn(ExperimentalComposeUiApi::class)
class StoryRingBadgeOffscreenTest {
    private val avatar = 44
    private val origin = 20

    @Composable
    private fun AvatarWithBadges(networks: List<String>) {
        Box(Modifier.size(avatar.dp)) {
            Box(Modifier.size(avatar.dp).clip(CircleShape).background(Color.Gray))
            AvatarBadges(networks, avatar)
        }
    }

    private fun render(content: @Composable () -> Unit): Bitmap {
        val scene = ImageComposeScene(100, 100, Density(1f)) { MaterialTheme { content() } }
        try {
            scene.render(0)
            return scene.render(16_000_000L).use { Bitmap.makeFromImage(it) }
        } finally {
            scene.close()
        }
    }

    @Test
    fun badgesStayAboveTheRing() {
        val all = listOf("whatsapp", "telegram", "signal", "messenger", "instagram", "discord")
        for (count in 1..all.size) for (unseen in listOf(true, false)) {
            val networks = all.take(count)
            val ringed = render {
                Box(Modifier.offset(origin.dp, origin.dp).storyRing(true, unseen)) { AvatarWithBadges(networks) }
            }
            val plain = render {
                Box(Modifier.offset(origin.dp, origin.dp).padding(StoryRingInset)) { AvatarWithBadges(networks) }
            }
            val layout = avatarBadgeLayout(networks, avatar)!!
            val inset = origin + 3
            var checked = 0
            for (slot in layout.slots) {
                val cx = inset + slot.centerX
                val cy = inset + slot.centerY
                val r = layout.diameter / 2 - 1
                for (x in (cx - r).toInt()..(cx + r).toInt()) for (y in (cy - r).toInt()..(cy + r).toInt()) {
                    if (hypot(x + 0.5f - cx, y + 0.5f - cy) > r) continue
                    // Only where the badge paints fully opaque; its antialiased rim may blend.
                    if (plain.getColor(x, y) ushr 24 != 0xFF) continue
                    assertEquals(plain.getColor(x, y), ringed.getColor(x, y),
                        "the ring drew over a badge at ($x, $y) with $count networks, unseen=$unseen")
                    checked++
                }
            }
            assertTrue(checked > 0)
            // The ring is still drawn where no badge covers it: the top of the circle.
            val top = origin + 1
            val mid = origin + (avatar + 6) / 2
            assertTrue(ringed.getColor(mid, top) != plain.getColor(mid, top), "the ring is missing")
        }
    }
}
