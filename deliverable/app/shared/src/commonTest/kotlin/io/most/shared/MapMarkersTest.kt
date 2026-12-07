package io.most.shared

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class MapMarkersTest {
    @Test
    fun compactPhotoStacksMoveBesidePinsWithoutLeavingThePreview() {
        val point = Offset(20f, 20f)
        val group = MapPhotoGroup(listOf(MapPhotoItem(point, GPhotosMapCell("photo", 45.0, -75.0, 1))))
        val slot = photoSlots(listOf(group), emptyList(), 30f, 24f, listOf(point), 24f, Size(180f, 120f)).single()
        assertTrue(slot.x in 21f..159f && slot.y in 21f..99f)
        assertTrue((slot - point).getDistance() <= 41f)
    }

    @Test
    fun photoStackHasItsOwnHitTargetAtASharedPlace() {
        val place = Offset(100f, 100f)
        val person = PlacedMapPerson(GraphMapPerson(1, "Alice"), place, place, exact = false)
        val group = MapPhotoGroup(listOf(MapPhotoItem(place, GPhotosMapCell(key = "photos", count = 34))))
        val centre = photoSlots(listOf(group), listOf(person), face = 30f, thumb = 22f).single()
        val marker = MapPhotoVisual(group, size = 22f, density = 1f, rest = centre)
        assertEquals(place, group.anchor)
        assertTrue((centre - person.slot).getDistance() >= 15f)
        assertTrue(marker.hit(centre, centre))
        assertFalse(marker.hit(centre, place))
        assertEquals(34, group.count)
    }

    @Test
    fun contactPhotoStackMakesRoomForThePlaceTouchTarget() {
        val pin = Offset(100f, 100f)
        val group = MapPhotoGroup(listOf(MapPhotoItem(pin, GPhotosMapCell(key = "photo", count = 1))))
        val centre = photoSlots(listOf(group), emptyList(), face = 30f, thumb = 22f,
            pins = listOf(pin), pinRadius = 24f).single()
        assertEquals(pin, group.anchor)
        assertTrue((centre - pin).getDistance() >= 24f + 22f * 0.68f)
    }

    @Test
    fun denseScreenConsolidatesMarkersWithoutDroppingMembers() {
        val items = (0 until 400).map { i ->
            MapPhotoItem(Offset(50f + i % 20 * 12f, 50f + i / 20 * 12f), GPhotosMapCell(key = "$i", count = i + 1))
        }
        val offScreen = MapPhotoItem(Offset(2000f, 2000f), GPhotosMapCell(key = "out", count = 1000))
        val groups = groupMapPhotos(items + offScreen, width = 400f, height = 400f, density = 1f)
        assertTrue(groups.size < items.size)
        assertTrue(groups.size <= 144)
        assertEquals(items.size, groups.sumOf { it.members.size })
        assertEquals(items.sumOf { it.photo.count }, groups.sumOf { it.count })
    }

    @Test
    fun markersRepelDuringCameraMotionAndKeepMomentumById() {
        val bodies = listOf(
            MapMarkerBody("person", Offset(100f, 100f), 18f, weight = 1.5f),
            MapMarkerBody("photo", Offset(114f, 100f), 13f),
        )
        val stationary = MapMarkerMotion(density = 1f)
        val panning = MapMarkerMotion(density = 1f)
        stationary.retarget(bodies)
        panning.retarget(bodies)
        for (i in 0..12) {
            val delta = Offset(i * 5f, i * -2f)
            val targets = bodies.map { it.copy(rest = it.rest + delta, anchor = it.anchor + delta) }.reversed()
            panning.retarget(targets)
            val frame = i * 16_666_667L
            stationary.advance(frame)
            panning.advance(frame)
            for (body in bodies) {
                val target = targets.single { it.key == body.key }
                assertTrue((panning.position(target) - (stationary.position(body) + delta)).getDistance() < 0.001f)
            }
        }
        assertTrue(stationary.position(bodies[0]).x < bodies[0].rest.x)
        assertTrue(stationary.position(bodies[1]).x > bodies[1].rest.x)
    }

    @Test
    fun repackingEasesWithoutHoldingTheGeographicAnchor() {
        val before = MapMarkerBody("person", Offset(100f, 100f), 15f)
        val after = before.copy(rest = Offset(143f, 100f), anchor = Offset(120f, 100f))
        val motion = MapMarkerMotion(density = 1f)
        motion.retarget(listOf(before))
        motion.finish()
        assertEquals(Offset(120f, 100f), motion.position(after))
        motion.retarget(listOf(after))
        motion.advance(0)
        val first = motion.position(after).x
        assertTrue(first > 120f && first < 123f)
        for (i in 1..12) motion.advance(i * 16_666_667L)
        assertTrue(motion.position(after).x > first + 5f)
    }

    @Test
    fun movementUsesFrameTimeAndEventuallyStops() {
        val initial = MapMarkerBody("person", Offset.Zero, 15f)
        val target = initial.copy(rest = Offset(30f, 0f))
        fun preview(interval: Long): Float {
            val motion = MapMarkerMotion(density = 1f)
            motion.retarget(listOf(initial))
            motion.finish()
            motion.retarget(listOf(target))
            for (time in 0L..200_000_000L step interval) motion.advance(time)
            return motion.position(target).x
        }
        assertTrue(kotlin.math.abs(preview(16_666_667L) - preview(8_333_333L)) < 2.5f)
        val motion = MapMarkerMotion(density = 1f)
        val bodies = listOf(target)
        motion.retarget(bodies)
        for (frame in 0..44) motion.advance(frame * 16_666_667L)
        assertFalse(motion.running)
        val settled = motion.position(target)
        motion.retarget(bodies)
        motion.advance(900_000_000)
        assertEquals(settled, motion.position(target))
    }

    @Test
    fun localPreviewsAreDistinctAndBoundedWhileTheGroupKeepsItsCount() {
        val first = GPhotosMapCell(uri = "content://media/a", count = 5, previews = listOf("content://media/a", "content://media/b"))
        val more = GPhotosMapCell(count = 4, previews = listOf("content://media/b", "", "content://media/c", "content://media/d"))
        assertEquals(listOf("content://media/a", "content://media/b", "content://media/c"), mapPhotoPreviews(listOf(first, more)))
        assertEquals(listOf("content://media/a"), mapPhotoPreviews(listOf(first.copy(previews = emptyList()))))
        val group = MapPhotoGroup(listOf(MapPhotoItem(Offset.Zero, first), MapPhotoItem(Offset.Zero, more)))
        val marker = MapPhotoVisual(group, size = 22f, density = 1f, rest = Offset.Zero)
        assertEquals(3, marker.photoUris.size)
        assertEquals(9, marker.group.count)
        assertTrue(marker.hit(Offset.Zero, Offset.Zero))
    }
}
