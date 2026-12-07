package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class WorldMapLoadingTest {
    @Test
    fun firstBatchShowsBeforeTraversalAndDuplicateMarkersAreMerged() = runTest {
        val alice = GraphMapPerson(1, "Alice")
        val bob = GraphMapPerson(2, "Bob")
        val pages = ArrayDeque(listOf(
            WorldMarkerPage("on", 1, next = 0, markers = listOf(bob)),
            WorldMarkerPage("on", 1, next = 1, markers = listOf(alice)),
            WorldMarkerPage("on", 1, markers = listOf(bob)),
        ))
        val batches = mutableListOf<Pair<Set<String>, Boolean>>()
        assertTrue(readWorldMarkers(null, fetch = { revision, offset, _, _ ->
            assertEquals(batches.size, 3 - pages.size)
            assertEquals(if (pages.size == 3) 0L else 1L, revision)
            assertEquals(if (pages.size == 1) 1 else 0, offset)
            pages.removeFirst()
        }) { _, markers, complete -> batches += markers.keys to complete })
        assertEquals(listOf(setOf("2") to false, setOf("1", "2") to false, setOf("1", "2") to true), batches)
    }

    @Test
    fun restartReplacesOldGenerationOnlyWhenComplete() = runTest {
        val stale = GraphMapPerson(1, "Alice")
        val current = GraphMapPerson(2, "Bob")
        val pages = ArrayDeque(listOf(
            WorldMarkerPage("on", 1, next = 1, markers = listOf(stale)),
            WorldMarkerPage(restart = true),
            WorldMarkerPage("on", 2, markers = listOf(current)),
        ))
        val batches = mutableListOf<Set<String>>()
        assertTrue(readWorldMarkers(null, previous = mapOf("9" to GraphMapPerson(9)), fetch = { _, _, _, _ ->
            pages.removeFirst()
        }) { _, markers, _ -> batches += markers.keys })
        assertEquals(listOf(setOf("9", "1"), setOf("2")), batches)
    }

    @Test
    fun failedContinuationLeavesAnAvailableBatch() = runTest {
        val person = GraphMapPerson(1, "Alice")
        val batches = mutableListOf<Set<String>>()
        assertFalse(readWorldMarkers(null, fetch = { revision, _, _, _ ->
            if (revision == 0L) WorldMarkerPage("on", 1, next = 1, markers = listOf(person)) else null
        }) { _, markers, _ -> batches += markers.keys })
        assertEquals(listOf(setOf("1")), batches)
    }

    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    @Test
    fun photosWaitForTheFirstContactDrawAndNextFrameWhileMorePeopleAreLoading() = runTest {
        val opening = InitialMapPhotos()
        val frame = CompletableDeferred<Unit>()
        val events = mutableListOf<String>()
        launch {
            opening.awaitContactFrame { frame.await() }
            events += "photo query"
        }

        // A page can be published before its background packing produces an on-screen face.
        opening.reportContactPass(visibleContact = false, peoplePending = true)
        runCurrent()
        assertTrue(events.isEmpty())

        events += "contact drawn"
        opening.reportContactPass(visibleContact = true, peoplePending = true)
        runCurrent()
        assertEquals(listOf("contact drawn"), events)

        frame.complete(Unit)
        runCurrent()
        assertEquals(listOf("contact drawn", "photo query"), events)
    }

    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    @Test
    fun aFinishedPeoplePassWithoutVisibleContactsReleasesPhotos() = runTest {
        val opening = InitialMapPhotos()
        var started = false
        launch {
            opening.awaitContactFrame {}
            started = true
        }
        opening.reportContactPass(visibleContact = false, peoplePending = true)
        runCurrent()
        assertFalse(started)
        opening.reportContactPass(visibleContact = false, peoplePending = false)
        runCurrent()
        assertTrue(started)
    }

}
