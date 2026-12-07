package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The suggestion cards' state logic (people.md "Suggestions"). */
class SuggestionCardsTest {
    private data class P(val id: Long, val recent: Long = 0)
    private data class S(val a: P, val b: P)

    private fun card(key: String, vararg ids: Long) = SuggestionCard(key, ids.map { P(it) })

    @Test
    fun pairsChainIntoOneCluster() {
        val card = P(1); val mailA = P(2); val mailB = P(3); val sms = P(4, recent = 9); val bob = P(5); val bobTg = P(6)
        // The two mail senders are never paired with each other, but both are linked through the card.
        val clusters = clusterPairs(listOf(S(mailA, card), S(card, mailB), S(sms, card), S(bob, bobTg)),
            members = { it.a to it.b }, key = { it.id }, recency = { it.recent })
        assertEquals(2, clusters.size)
        // The card is in the most pairs, so it comes first; then the recently active one.
        assertEquals(listOf(1L, 4L, 2L, 3L), clusters[0].map { it.id })
        assertEquals(listOf(5L, 6L), clusters[1].map { it.id })
    }

    @Test
    fun sameNetworkVerifiedGroupMatchesStaySeparateFromPossibleMatches() {
        val first = Conversation(id = 1, network = "whatsapp", accountId = "first", title = "Book club")
        val second = Conversation(id = 2, network = "whatsapp", accountId = "second", title = "Book club")
        val possible = Conversation(id = 3, network = "signal", title = "Book club")
        val cards = groupCards(listOf(
            GroupSuggestionView("legacy", "Same title", listOf(second, first)),
            GroupSuggestionView("near", "One different member", listOf(second, possible)),
            GroupSuggestionView("verified", conversations = listOf(first, second), exactRoster = true, memberCount = 4),
            GroupSuggestionView("duplicate", conversations = listOf(second, first), exactRoster = true, memberCount = 4),
        ))

        assertEquals(2, cards.size)
        assertEquals(listOf("verified"), cards[0].pairs.map { it.id })
        assertEquals(listOf(first, second), cards[0].members)
        assertEquals("Book club · 2 groups", cards[0].heading)
        assertEquals(listOf("Same verified members · 4 other members"), cards[0].evidence)
        assertEquals(listOf("near"), cards[1].pairs.map { it.id })
        assertEquals(listOf("Possible match", "One different member"), cards[1].evidence)
    }

    @Test
    fun groupReviewFreezesOnlyDisplayedSelectedPairsAndCrossingDismissals() {
        val first = Conversation(id = 1)
        val second = Conversation(id = 2)
        val third = Conversation(id = 3)
        val fourth = Conversation(id = 4)
        fun pair(id: String, a: Conversation, b: Conversation) =
            GroupSuggestionView(id, conversations = listOf(a, b), exactRoster = true, memberCount = 3)
        val card = groupCards(listOf(
            pair("one-two", first, second),
            pair("one-three", first, third),
            pair("two-three", second, third),
            pair("three-four", third, fourth),
        )).single()
        val ids = card.members.map { it.id }

        assertNull(card.review(CardSelection(ids, ids.toSet())))
        val review = card.review(CardSelection(ids, setOf(1L, 2L, 3L)))
        assertEquals(setOf(1L, 2L, 3L), review?.conversations?.map { it.id }?.toSet())
        assertEquals(listOf("one-two", "one-three", "two-three"), review?.suggestionIds)
        assertEquals(listOf("three-four"), review?.dismissSuggestionIds)
    }

    @Test
    fun possibleGroupReviewNeedsTheSelectedRoomsToBeConnected() {
        val first = Conversation(id = 1)
        val second = Conversation(id = 2)
        val third = Conversation(id = 3)
        val card = groupCards(listOf(
            GroupSuggestionView("one-two", conversations = listOf(first, second)),
            GroupSuggestionView("two-three", conversations = listOf(second, third)),
        )).single()
        val ids = card.members.map { it.id }
        assertNull(card.review(CardSelection(ids, setOf(1L, 3L))))
        assertEquals(listOf("one-two", "two-three"), card.review(CardSelection(ids, ids.toSet()))?.suggestionIds)
    }

    @Test
    fun largerCardsStartCheckedAndRequireTwoSelectedMembers() {
        var sel = CardSelection(listOf(1, 2, 3, 4))
        assertTrue(sel.showsCheckboxes)
        assertTrue(sel.canMerge)
        assertEquals(listOf(1L, 2L, 3L, 4L), sel.chosen)
        sel = sel.toggle(1).toggle(3)
        assertEquals(listOf(2L, 4L), sel.chosen)
        assertEquals(listOf(1L, 3L), sel.rest)
        sel = sel.toggle(4).toggle(99)
        assertEquals(listOf(2L), sel.chosen)
        assertFalse(sel.canMerge)

        val refreshed = sel.reconcile(listOf(1, 2, 5))
        assertEquals(listOf(2L, 5L), refreshed.chosen)
    }

    @Test
    fun aPairAlwaysActsOnBothMembersWithoutCheckboxes() {
        val pair = CardSelection(listOf(1, 2, 3)).toggle(2).reconcile(listOf(1, 2))
        assertFalse(pair.showsCheckboxes)
        assertEquals(listOf(1L, 2L), pair.toggle(2).chosen)
        assertTrue(pair.canMerge)
        assertEquals(emptyList(), pair.rest)
    }

    @Test
    fun cardStaysWhileTwoRemain() {
        val c = card("p:x", 1, 2, 3, 4)
        val left = leftoverAfterMerge(c, listOf(1L, 2L), { it.id }, "p:")
        assertEquals(listOf(3L, 4L), left?.members?.map { it.id })
        assertTrue(left!!.leftover)
        assertEquals("p:left:3,4", left.key)
        val remaining = CardSelection(left.members.map { it.id })
        assertFalse(remaining.showsCheckboxes)
        assertEquals(listOf(3L, 4L), remaining.chosen)
        assertTrue(remaining.canMerge)
        // Only one left: the card goes away.
        assertNull(leftoverAfterMerge(card("p:y", 1, 2, 3), listOf(1L, 2L), { it.id }, "p:"))
    }

    @Test
    fun leftoverCardsComeFirstAndClaimTheirMembers() {
        val left = SuggestionCard("p:left:3,4", listOf(P(3), P(4)), leftover = true)
        // The core no longer clusters 3 and 4 together; 4 is clustered with 5 instead.
        val core = listOf(card("p:a", 4, 5), card("p:b", 6, 7, 8))
        val shown = arrangeCards(core, listOf(left), { it.id })
        assertEquals(listOf("p:left:3,4", "p:b"), shown.map { it.key })
        // A core card that holds every leftover member covers it, so the leftover is dropped.
        val covering = listOf(card("p:c", 3, 4, 9))
        assertEquals(listOf("p:c"), arrangeCards(covering, listOf(left), { it.id }).map { it.key })
        assertTrue(pruneLeftovers(covering, listOf(left), { it.id }).isEmpty())
        // Skipped cards stay hidden.
        assertEquals(listOf("p:left:3,4"), arrangeCards(core, listOf(left), { it.id }, skipped = setOf("p:b")).map { it.key })
    }

    @Test
    fun headerAndDetails() {
        assertEquals("Tesla · 4 possible matches", cardHeader("Tesla", 4))
        val mail = IdentityInfo(1, network = "gmail", nativeId = "noreply@tesla.example", emails = listOf("noreply@tesla.example"))
        assertEquals("noreply@tesla.example", identityDetail("gmail", listOf(mail)))
        val sms = IdentityInfo(2, network = "gmessages", phones = listOf("+16135550101"))
        assertEquals("+16135550101", identityDetail("gmessages", listOf(sms)))
        val tg = IdentityInfo(3, network = "telegram", nativeId = "12345", username = "alice")
        assertEquals("@alice", identityDetail("telegram", listOf(tg)))
        assertEquals("", identityDetail("telegram", listOf(tg.copy(username = ""))))
        val slack = IdentityInfo(4, network = "slack", nativeId = "T1-U1")
        assertEquals("Example Co workspace", identityDetail("slack", listOf(slack), listOf("Example Co")))
        val card = IdentityInfo(5, network = "androidcontacts", phones = listOf("+16135550102"))
        assertEquals("In your contacts · +16135550102", identityDetail("androidcontacts", listOf(card)))
        assertEquals("3 messages", memberActivity(0, 3, 0))
        assertEquals("", memberActivity(0, 0, 0))
    }
}
