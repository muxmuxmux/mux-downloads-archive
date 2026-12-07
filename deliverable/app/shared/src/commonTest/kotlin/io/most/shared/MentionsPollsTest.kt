package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class MentionsPollsTest {
    @Test
    fun decodesPollResultsAndMentions() {
        val item = MostJson.decodeFromString<Item>(
            """{"id":1,"mentions_me":true,"poll":{"question":"Lunch?","max_selections":1,"voters":3,"closed":true,
               "options":[{"id":"a","text":"Pizza","votes":2,"mine":true},{"id":"b","text":"Salad","votes":1}]}}""")
        assertTrue(item.mentionsMe)
        val poll = item.poll!!
        assertEquals(listOf("Pizza", "Salad"), poll.options.map { it.text })
        assertTrue(poll.options[0].mine)
        assertEquals("3 votes · Closed", pollFooter(poll))
        assertEquals("Pizza, 2 votes, your vote", pollOptionDescription(poll.options[0], showCounts = true))
        assertEquals("Salad", pollOptionDescription(poll.options[1], showCounts = false))
    }

    @Test
    fun decodesUnreadMention() {
        val t = MostJson.decodeFromString<Thread>("""{"id":"g:1","muted":true,"unread_mention":true}""")
        assertTrue(t.muted && t.unreadMention)
        assertEquals("1 vote", pollFooter(Poll(voters = 1)))
    }
}
