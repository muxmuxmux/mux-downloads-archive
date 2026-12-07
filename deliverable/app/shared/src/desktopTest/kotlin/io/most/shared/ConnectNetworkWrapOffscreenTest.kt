package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.unit.Density
import kotlin.math.abs
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

@OptIn(ExperimentalComposeUiApi::class)
class ConnectNetworkWrapOffscreenTest {
    @Test
    fun rowsAreCenteredAndWideWindowsPackMoreThanThreeChips() {
        val codes = listOf("signal", "telegram", "whatsapp", "discord", "matrix", "line", "xmpp")
            .map { QrCode(it, it, it.replaceFirstChar(Char::uppercase), "fixture", "fixture:$it") }
        for (width in listOf(320, 480, 920)) {
            val chips = mutableMapOf<String, Rect>()
            val scene = ImageComposeScene(width, 300, Density(1f)) {
                CompositionLocalProvider(LocalConnectLayoutProbe provides { tag, rect -> chips[tag] = rect }) {
                    MaterialTheme { ConnectNetworkChips(codes, codes.first().key, onPick = {}) }
                }
            }
            try {
                scene.render(0).close()
                scene.render(1_000_000_000).close()
                assertEquals(codes.size, chips.size)
                val rows = chips.values.groupBy { it.top }
                for (row in rows.values) {
                    val left = row.minOf { it.left }
                    val right = row.maxOf { it.right }
                    assertTrue(left >= 0 && right <= width)
                    assertTrue(abs(left + right - width) <= 2, "row is not centered at width $width")
                    assertTrue(row.all { it.height >= 40f })
                }
                if (width == 320) assertTrue(rows.size > 1)
                if (width == 920) assertEquals(codes.size, rows.values.single().size)
            } finally {
                scene.close()
            }
        }
    }

    @Test
    fun cameraStatusExposesOnlyRecoverablePermissionActions() {
        assertTrue(macQrAvailability(2).canAsk)
        assertTrue(macQrAvailability(3).canAsk)
        assertFalse(macQrAvailability(4).canAsk)
        assertFalse(macQrAvailability(6).canAsk)
        assertEquals(null, macQrAvailability(1).note)
    }
}
