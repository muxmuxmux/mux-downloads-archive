package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.ui.Alignment
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertTrue

/** The network icon row above a multi-send bubble stays within the bubble (views.md "Hub list", Me). */
@OptIn(ExperimentalComposeUiApi::class, ExperimentalLayoutApi::class, ExperimentalFoundationApi::class)
class MultiSendBadgeFitOffscreenTest {
    private fun layout(width: Int, icons: Int): Triple<Rect, Rect, List<Rect>> {
        var bubble = Rect.Zero
        var row = Rect.Zero
        val marks = MutableList(icons) { Rect.Zero }
        val scene = ImageComposeScene(width, 400, Density(1f)) {
            BoxWithConstraints(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopEnd) {
                Box(Modifier.widthIn(max = maxWidth * 0.92f)) {
                    MessageWithStatus(
                        fromMe = true,
                        sourceBadge = {
                            FlowRow(
                                Modifier.onGloballyPositioned { row = it.boundsInRoot() },
                                horizontalArrangement = Arrangement.spacedBy(2.dp, Alignment.End),
                            ) {
                                for (i in 0 until icons) {
                                    Box(Modifier.size(22.dp).onGloballyPositioned { marks[i] = it.boundsInRoot() })
                                }
                            }
                        },
                        statusFooter = {},
                        sourceAtTop = true,
                        fitSourceBadge = true,
                    ) {
                        Box(propagateMinConstraints = true) {
                            Column(Modifier.widthIn(min = 76.dp).onGloballyPositioned { bubble = it.boundsInRoot() }.padding(8.dp)) {
                                Text("hi")
                            }
                        }
                    }
                }
            }
        }
        try {
            scene.render(0).close()
        } finally {
            scene.close()
        }
        return Triple(bubble, row, marks)
    }

    @Test
    fun fiveNetworkIconsWidenAShortBubble() {
        val (bubble, row, marks) = layout(width = 400, icons = 5)
        assertTrue(bubble.width >= row.width, "bubble $bubble is narrower than its icon row $row")
        for (mark in marks) {
            assertTrue(mark.left >= bubble.left && mark.right <= bubble.right, "icon $mark overflows bubble $bubble")
        }
    }

    @Test
    fun iconsWrapWhenTheyCannotFitOnOneLine() {
        val (bubble, row, marks) = layout(width = 140, icons = 8)
        assertTrue(marks.map { it.top }.distinct().size > 1, "icons did not wrap: $marks")
        assertTrue(row.left >= 0f && row.right <= 140f, "icon row $row leaves the screen")
        for (mark in marks) {
            assertTrue(mark.left >= bubble.left && mark.right <= bubble.right, "icon $mark overflows bubble $bubble")
        }
    }
}
