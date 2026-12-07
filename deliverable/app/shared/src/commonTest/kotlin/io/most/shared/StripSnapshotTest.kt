package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The pin strip snapshot (views.md "Opening the app"). */
class StripSnapshotTest {
    private val hour = 60 * 60 * 1000L
    private val now = 100 * hour

    private fun story(id: Long, ts: Long, expires: Long = 0, afterExpiry: String = "", text: String = "") =
        GraphStoryPerson(GraphPerson(id, "P$id", "avatar-$id"), listOf("whatsapp"), unseenTs = ts,
            preview = GraphStoryPreview(key = "wa:$id", text = text, ts = ts, expires = expires, afterExpiry = afterExpiry, network = "whatsapp"))

    @Test
    fun expiredStoriesNeverShowFromTheSnapshot() {
        val live = story(1, now - hour, expires = now + hour)
        val expired = story(2, now - 2 * hour, expires = now - 1)
        val dayOld = story(3, now - 24 * hour)
        val noExpiry = story(4, now - 23 * hour)
        val status = story(5, now - hour, expires = now - 1, afterExpiry = "Playing Chess", text = "📚 Reading · Playing Chess")
        val saved = StripSnapshot.Saved(mapOf("everything" to StripSnapshot.Entry(listOf(live, expired, dayOld, noExpiry, status), storiesAt = now - hour)))
        val shown = snapshotFor(saved, "everything", now)!!.stories
        assertEquals(listOf(1L, 4L, 5L), shown.map { it.person.id })
        assertEquals("Playing Chess", shown.last().preview.text, "a status past its expiry shows its after-expiry text")
        assertEquals(0L, shown.last().unseenTs)
        // Later the remaining stories expire too.
        assertTrue(snapshotFor(saved, "everything", now + 24 * hour)!!.stories.isEmpty())
    }

    @Test
    fun staleSteamActivityIsDropped() {
        val playing = SteamPlayingContact(7, "Gina", "", "Fixture Game")
        val saved = StripSnapshot.Saved(mapOf("everything" to StripSnapshot.Entry(steam = listOf(playing), steamAt = now)))
        assertEquals(listOf(playing), snapshotFor(saved, "everything", now + StripSteamMaxAgeMs)!!.steam)
        assertTrue(snapshotFor(saved, "everything", now + StripSteamMaxAgeMs + 1)!!.steam.isEmpty())
        assertTrue(snapshotFor(saved, "everything", now - 1)!!.steam.isEmpty(), "a clock that went back drops it too")
    }

    @Test
    fun aProfileSeesOnlyItsOwnSnapshot() {
        val work = story(1, now - hour)
        val home = story(2, now - hour)
        val saved = StripSnapshot.Saved(mapOf("work" to StripSnapshot.Entry(listOf(work)), "everything" to StripSnapshot.Entry(listOf(home))), last = "work")
        assertEquals(listOf(work), snapshotFor(saved, stripProfileKey("work"), now)!!.stories)
        assertEquals(listOf(home), snapshotFor(saved, stripProfileKey(null), now)!!.stories)
        assertNull(snapshotFor(saved, stripProfileKey("family"), now), "a profile without a snapshot shows none, not another's")
    }

    @Test
    fun beforeProfilesLoadTheLastShownProfileIsUsed() {
        StripSnapshot.saveStories("work", listOf(story(1, now - hour)), now)
        assertEquals(listOf(1L), StripSnapshot.entry(null, profilesLoaded = false, now = now)!!.stories.map { it.person.id })
        assertNull(StripSnapshot.entry("family", profilesLoaded = true, now = now))
        StripSnapshot.saveStories(null, listOf(story(2, now - hour)), now)
        assertEquals(listOf(2L), StripSnapshot.entry("work", profilesLoaded = false, now = now)!!.stories.map { it.person.id })
        assertEquals(listOf(1L), StripSnapshot.entry("work", profilesLoaded = true, now = now)!!.stories.map { it.person.id })
    }

    @Test
    fun hidingAPersonRemovesThemFromEveryProfile() {
        val group = GraphStoryPerson(GraphPerson(name = "Group"), groupId = 1, preview = GraphStoryPreview(key = "sg:1", ts = now - hour))
        val saved = StripSnapshot.Saved(mapOf(
            "work" to StripSnapshot.Entry(listOf(story(1, now - hour), group), steam = listOf(SteamPlayingContact(1, "P1", "", "Game"))),
            "everything" to StripSnapshot.Entry(listOf(story(1, now - hour), story(2, now - hour))),
        ))
        val after = withoutPerson(saved, 1)
        assertEquals(listOf(group), after.profiles["work"]!!.stories, "a group ring with the same ID stays")
        assertTrue(after.profiles["work"]!!.steam.isEmpty())
        assertEquals(listOf(2L), after.profiles["everything"]!!.stories.map { it.person.id })
    }

    @Test
    fun theSnapshotKeepsOnlyWhatTheStripDraws() {
        val text = MostJson.encodeToString(StripSnapshot.Saved.serializer(),
            StripSnapshot.Saved(mapOf("everything" to StripSnapshot.Entry(listOf(story(1, now))))))
        assertTrue("online" !in text, "online presence is never cached")
        assertTrue("blob" !in text, "no story media")
    }
}
