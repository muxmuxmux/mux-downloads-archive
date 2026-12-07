package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.width
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/** Timed event text wraps to fill its block and is never ellipsized (calendar-meetings.md "Calendar view"). */
@OptIn(ExperimentalComposeUiApi::class)
class CalendarEventTextOffscreenTest {
    private val title = "Quarterly planning review with the design and platform teams"

    private fun titleLayout(width: Dp, height: Dp): TextLayoutResult {
        val event = CalendarOccurrence("1", "work", 0L, 3_600_000L, false, title)
        var layout: TextLayoutResult? = null
        val scene = ImageComposeScene(400, 400, Density(1f)) {
            MaterialTheme {
                Box {
                    TimedEvent(event, null, "UTC", width, showTime = true,
                        modifier = Modifier.width(width).height(height), onClick = {},
                        onTitleLayout = { layout = it })
                }
            }
        }
        try {
            scene.render(0).close()
        } finally {
            scene.close()
        }
        return assertNotNull(layout)
    }

    private fun assertNoEllipsis(layout: TextLayoutResult) {
        for (line in 0 until layout.lineCount) {
            assertFalse(layout.isLineEllipsized(line), "line $line is ellipsized")
        }
        assertFalse('…' in layout.layoutInput.text.text)
    }

    @Test
    fun longTitleWrapsOntoSeveralLinesInATallBlock() {
        val layout = titleLayout(width = 90.dp, height = 160.dp)
        assertTrue(layout.lineCount > 2, "title used ${layout.lineCount} line(s)")
        assertNoEllipsis(layout)
        assertEquals(title, layout.layoutInput.text.text)
    }

    @Test
    fun shortBlockCutsTitleOffWithoutEllipsis() {
        val layout = titleLayout(width = 90.dp, height = 14.dp)
        assertNoEllipsis(layout)
        assertTrue(layout.size.height <= 14, "title height ${layout.size.height} exceeds the block")
    }
}
