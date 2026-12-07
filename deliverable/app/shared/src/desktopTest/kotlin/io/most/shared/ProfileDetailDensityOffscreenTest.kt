package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** A profile detail value keeps its icons on its own line at a narrow phone width (views.md "Layout"). */
@OptIn(ExperimentalComposeUiApi::class)
class ProfileDetailDensityOffscreenTest {
    private class Measured(val row: Rect, val actions: List<Rect>)

    private fun layout(pageWidth: Dp, value: String, actions: Int, sources: Int): Measured {
        var row = Rect.Zero
        val bounds = MutableList(actions) { Rect.Zero }
        val icons = listOf(ProfileSourceIcon.Local, ProfileSourceIcon.Inferred, ProfileSourceIcon.Evidence,
            ProfileSourceIcon.Network("telegram")).take(sources)
        val scene = ImageComposeScene(pageWidth.value.toInt(), 400, Density(1f)) {
            MaterialTheme {
                // The profile card's page margin and inner inset around the field rows.
                Column(Modifier.width(pageWidth).padding(horizontal = 8.dp).padding(horizontal = ProfileCardInset)) {
                    ProfileFieldGroup("Email") {
                        Box(Modifier.onGloballyPositioned { row = it.boundsInRoot() }) {
                            ProfileFieldValue(value, icons, onSources = {}, singleLine = true, trailing = {
                                for (i in 0 until actions) Box(Modifier.onGloballyPositioned { bounds[i] = it.boundsInRoot() }) {
                                    ProfileValueAction(Glyphs.Mail, "Action $i") {}
                                }
                            })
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
        return Measured(row, bounds)
    }

    private fun assertOneLine(m: Measured, pageWidth: Dp) {
        assertEquals(ProfileRowHeight.value, m.row.height, "the row ${m.row} is not one 40 dp line")
        for (a in m.actions) {
            assertEquals(ProfileRowHeight.value, a.width, "action $a is not a compact 40 dp button")
            assertTrue(a.top >= m.row.top && a.bottom <= m.row.bottom, "action $a wrapped off the value's line ${m.row}")
            assertTrue(a.right <= pageWidth.value, "action $a overflows the page")
        }
        for ((left, right) in m.actions.zipWithNext()) assertTrue(left.right <= right.left, "actions overlap: $left $right")
    }

    @Test
    fun longEmailWithSourcesAndActionStaysOnOneLineOnANarrowPhone() {
        val m = layout(320.dp, "alice.wonderland.longaddress@example.com", actions = 1, sources = 3)
        assertOneLine(m, 320.dp)
    }

    @Test
    fun twoActionsAndManySourcesStayOnOneLine() {
        val m = layout(320.dp, "https://www.example.com/people/alice", actions = 2, sources = 4)
        assertOneLine(m, 320.dp)
    }

    @Test
    fun shortValueLeavesActionsAtTheEnd() {
        val m = layout(360.dp, "+1 613 555 0101", actions = 1, sources = 1)
        assertOneLine(m, 360.dp)
        assertTrue(m.actions.single().right >= m.row.right - 0.5f, "the action is not at the end of the row")
    }
}
