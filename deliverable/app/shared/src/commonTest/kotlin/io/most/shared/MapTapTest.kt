package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** Floating controls on the Map (graph.md "Map"). */
class MapTapTest {
    @Test
    fun zoomButtonsStopAtTheLimits() {
        assertEquals(ZoomControls(canZoomIn = true, canZoomOut = false), zoomControls(WorldMinZoom.toDouble()))
        assertEquals(ZoomControls(canZoomIn = true, canZoomOut = true), zoomControls(10.0))
        assertEquals(ZoomControls(canZoomIn = false, canZoomOut = true), zoomControls(MaxZoom.toDouble()))
    }

    @Test
    fun zoomButtonsWorkBetweenLevels() {
        assertEquals(ZoomControls(canZoomIn = true, canZoomOut = true), zoomControls(18.6))
        assertEquals(ZoomControls(canZoomIn = true, canZoomOut = true), zoomControls(1.2))
    }
}
