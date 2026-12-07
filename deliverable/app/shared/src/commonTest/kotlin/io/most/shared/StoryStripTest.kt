package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

class StoryStripTest {
    private val day = 24 * 60 * 60 * 1000L
    private val now = 2 * day
    private val alice = GraphStoryPerson(GraphPerson(1, "Alice"), listOf("telegram", "whatsapp"), unseenTs = now - 20,
        preview = GraphStoryPreview(ts = now - 20))
    private val bob = GraphStoryPerson(GraphPerson(2, "Bob"), listOf("whatsapp"), preview = GraphStoryPreview(ts = now - 10))
    private val carol = GraphStoryPerson(GraphPerson(3, "Carol"), listOf("telegram"), unseenTs = now - 30,
        preview = GraphStoryPreview(ts = now - 30))

    @Test
    fun currentStoriesAreEligibleOnlyOutsideFilters() {
        val stories = listOf(alice, carol, bob)
        assertEquals(stories, storyStripPeople(stories, now, unfiltered = true, searching = false, selecting = false))
        assertTrue(storyStripPeople(stories, now, unfiltered = false, searching = false, selecting = false).isEmpty())
        assertTrue(storyStripPeople(stories, now, unfiltered = true, searching = true, selecting = false).isEmpty())
        assertTrue(storyStripPeople(stories, now, unfiltered = true, searching = false, selecting = true).isEmpty())
    }

    @Test
    fun pinnedPeopleKeepTheirCurrentStoryWithoutAnExtraTile() {
        val stories = listOf(alice, carol, bob)
        assertEquals(listOf(carol), unpinnedStoryPeople(stories, setOf(alice.person.id, bob.person.id)))
        assertEquals(stories, unpinnedStoryPeople(stories, emptySet()))
    }

    @Test
    fun groupStoryScopeIsDistinctFromAPersonWithTheSameId() {
        val group = GraphStoryPerson(person = GraphPerson(name = "Group"), groupId = alice.person.id)
        assertNotEquals(alice.stripId, group.stripId)
        assertEquals(listOf(group), unpinnedStoryPeople(listOf(alice, group), setOf(alice.stripId)))
        assertEquals(listOf(alice), unpinnedStoryPeople(listOf(alice, group), setOf(group.stripId)))
    }

    @Test
    fun viewedStoriesKeepTheirPositionAndCanFillAnOtherwiseEmptyStrip() {
        val stories = listOf(bob, alice, carol)
        assertEquals(listOf(bob, carol), unpinnedStoryPeople(stories, setOf(alice.person.id)))
        assertEquals(listOf(bob), unpinnedStoryPeople(listOf(bob), emptySet()))
        assertTrue(unpinnedStoryPeople(emptyList(), emptySet()).isEmpty())
    }

    @Test
    fun onlyTheHubProjectionLimitsPostAgeAndDimsEarlierUnseenStories() {
        val lastEligible = bob.copy(preview = GraphStoryPreview(ts = now - day + 1))
        val outOfWindow = carol.copy(preview = GraphStoryPreview(ts = now - day))
        val olderUnseen = alice.copy(unseenTs = now - day)
        val stories = listOf(olderUnseen, lastEligible, outOfWindow)
        assertEquals(listOf(olderUnseen.copy(unseenTs = 0), lastEligible),
            storyStripPeople(stories, now, unfiltered = true, searching = false, selecting = false))
        assertNotEquals(0L, stories[0].unseenTs)
        assertEquals(listOf(alice), storyStripPeople(listOf(alice), now, unfiltered = true, searching = false, selecting = false))
    }

    @Test
    fun discordCustomStatusExpiresWithoutHidingCurrentActivity() {
        val status = bob.copy(networks = listOf("discord"), preview = GraphStoryPreview(
            kind = "discord_status", text = "Reading · Playing Chess", ts = now - 10,
            expires = now + 1, afterExpiry = "Playing Chess",
        ))
        assertTrue(status.preview.hasPreview)
        assertEquals(listOf(status), storyStripPeople(listOf(status), now, true, false, false))
        val current = storyStripPeople(listOf(status), now + 1, true, false, false).single()
        assertEquals("Playing Chess", current.preview.label())
        val customOnly = status.copy(preview = status.preview.copy(afterExpiry = ""))
        assertTrue(storyStripPeople(listOf(customOnly), now + 1, true, false, false).isEmpty())
    }

    @Test
    fun storyPreviewPrefersOriginalTextOrCaption() {
        assertEquals("On the way", GraphStoryPreview(kind = "video", text = "On the way").label())
        assertEquals("Running late", GraphStoryPreview(kind = "text", text = "Running late").label())
        assertEquals("Photo story", GraphStoryPreview(kind = "image").label())
        assertEquals("Story unavailable", GraphStoryPreview(kind = "text").label())
    }

    @Test
    fun theViewerStartsAtTheFirstUnseenStoryRegardlessOfSource() {
        val earlier = GraphStory(network = "whatsapp", viewed = true)
        val unseen = GraphStory(network = "telegram")
        assertEquals(1, firstNewStory(listOf(earlier, unseen)))
        assertEquals(0, firstNewStory(listOf(earlier)))
        assertEquals(0, firstNewStory(emptyList()))
    }
}
