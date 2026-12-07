package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

// The Map's layers (graph.md "Layers"): lighting, order, preferences and exact pins.
class MapLayersTest {
    @Test
    fun peopleAlwaysAbovePhotos() {
        assertTrue(MapLayerOrder.indexOf(MapLayer.People) > MapLayerOrder.indexOf(MapLayer.Photos))
        assertTrue(MapLayerOrder.indexOf(MapLayer.Photos) > MapLayerOrder.indexOf(MapLayer.Tiles))
        assertEquals(MapLayer.Live, MapLayerOrder.last())
        assertEquals(MapLayer.entries.toSet(), MapLayerOrder.toSet())
    }

    @Test
    fun photoStyleFollowsZoom() {
        assertEquals(0.72f, photoAlpha(3.0))
        assertEquals(0.9f, photoAlpha(12.0))
        assertTrue(photoAlpha(10.0) in 0.72f..0.9f)
        assertTrue(photoThumbDp(5.0) < photoThumbDp(15.0))
        for (level in WorldMinZoom..MaxZoom) assertTrue(photoThumbDp(level.toDouble()) < mapPersonDp(level.toDouble()))
    }

    @Test
    fun photosAreOffByDefaultAndRemembered() {
        // Nothing chosen on this screen: the remembered choice, off for a new install.
        assertEquals(false, mapPhotosOn(null, remembered = false))
        assertEquals(true, mapPhotosOn(null, remembered = true))
        // A tap on the button, or a profile's On the map (opened with Photos on), wins for this visit.
        assertEquals(true, mapPhotosOn(true, remembered = false))
        assertEquals(false, mapPhotosOn(false, remembered = true))
    }

    @Test
    fun peopleAndLiveHaveNoSwitch() {
        // Every layer is always drawn; only Photos can be empty (its list is empty while off).
        assertEquals(listOf(MapLayer.Tiles, MapLayer.Photos, MapLayer.People, MapLayer.Live), MapLayerOrder)
    }
}
