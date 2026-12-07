package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

/** The hub snapshot shown while the core answers (views.md "Opening the app"). */
class HubSnapshotTest {
    @Test
    fun snapshotSurvivesTheFile() {
        val alice = Thread(id = "person:1", kind = "person", personId = 1, title = "Alice", networks = listOf("signal"),
            lastActivityTs = 1_700_000_000_000, unreadCount = 2, preview = "See you", draft = "ok")
        val entry = HubSnapshot.Entry(threads = listOf(alice), allThreads = listOf(alice),
            accounts = listOf(Account(id = "signal:1", network = "signal")), labels = listOf(Label(1, "Work", "blue")))
        val text = MostJson.encodeToString(HubSnapshot.Entry.serializer(), entry)
        assertEquals(entry, MostJson.decodeFromString(HubSnapshot.Entry.serializer(), text))
    }

    @Test
    fun snapshotKeepsOnlyTheFirstScreen() {
        val rows = (1..400).map { Thread(id = "conv:$it", title = "Chat $it") }
        val e = HubSnapshot.Entry.firstScreen(rows, rows, emptyList(), emptyList())
        assertEquals(rows.take(HubSnapshot.FIRST_SCREEN_ROWS), e.threads)
        assertEquals(HubSnapshot.FIRST_SCREEN_ROWS, e.allThreads.size)
    }

    @Test
    fun saveKeepsTheLatestInMemory() {
        val entry = HubSnapshot.Entry(threads = listOf(Thread(id = "conv:1", title = "Bob")))
        HubSnapshot.save(entry)
        assertEquals(entry, HubSnapshot.entry)
    }

    @Test
    fun timingReportsTheSnapshotThenTheCoreOnce() {
        val seen = mutableListOf<Pair<Int, Boolean>>()
        HubTiming.report = { rows, fromSnapshot -> seen += rows to fromSnapshot }
        HubTiming.shown(3, fromSnapshot = true)
        HubTiming.shown(3, fromSnapshot = true)
        HubTiming.shown(4, fromSnapshot = false)
        HubTiming.shown(5, fromSnapshot = false)
        HubTiming.shown(5, fromSnapshot = true)
        assertEquals(listOf(3 to true, 4 to false), seen)
    }
}
