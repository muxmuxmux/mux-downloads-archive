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
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/** A delivery estimate's icon sits inline with the title's first line (calendar-meetings.md "Calendar view"). */
@OptIn(ExperimentalComposeUiApi::class)
class CalendarDeliveryIconOffscreenTest {
    private val title = "Parcel from Example Store arriving"

    private fun titleLayout(delivery: Boolean, width: Dp): TextLayoutResult {
        val calendar = if (delivery) CalendarDeliverySourceId else "work"
        val event = CalendarOccurrence("1", calendar, 0L, 3_600_000L, false, title,
            deliveryId = if (delivery) 7L else 0L)
        assertEquals(delivery, event.isDelivery)
        var layout: TextLayoutResult? = null
        val scene = ImageComposeScene(400, 400, Density(1f)) {
            MaterialTheme {
                Box {
                    TimedEvent(event, null, "UTC", width, showTime = false,
                        modifier = Modifier.width(width).height(160.dp), onClick = {},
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

    @Test
    fun iconStartsTheTitlesFirstLine() {
        val layout = titleLayout(delivery = true, width = 70.dp)
        val icon = layout.placeholderRects.single()
        assertNotNull(icon)
        assertTrue(icon.left <= 0.5f, "icon starts at ${icon.left}")
        assertTrue(icon.top >= layout.getLineTop(0) && icon.bottom <= layout.getLineBottom(0) + 0.5f,
            "icon $icon is outside the first line")
        assertEquals(0, layout.getLineForOffset(2), "the title does not continue beside the icon")
        assertTrue(layout.lineCount > 1, "a long title should wrap under the icon")
        assertTrue(layout.getLineLeft(1) <= 0.5f, "wrapped lines start at the block edge, not after an icon column")
    }

    @Test
    fun iconDoesNotNarrowTheTitle() {
        val plain = titleLayout(delivery = false, width = 70.dp)
        val delivery = titleLayout(delivery = true, width = 70.dp)
        assertEquals(plain.layoutInput.constraints.maxWidth, delivery.layoutInput.constraints.maxWidth)
        assertTrue(delivery.layoutInput.text.text.endsWith(title))
    }
}
