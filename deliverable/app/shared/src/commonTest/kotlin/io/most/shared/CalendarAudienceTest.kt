package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class CalendarAudienceTest {
    private val email = CalendarAudienceRow("email", 1, "Alice", address = "alice@example.com")
    private val chat = CalendarAudienceRow("chat", 2, "Bob", route = CalendarAudienceRoute(321, "whatsapp", "example-account", "Bob"))
    private val review = CalendarAudienceResult("example-snapshot", listOf(email, chat), listOf(email.address), text = "Event: Workshop")
    private val proof = CalendarSavedNoticeProof(CalendarNoticeSaveRequest("work", "example-snapshot", review.attendeeEmails),
        "calendar-account", "10", "20", "calendar-uid", 1000, 2000, 1000, 2000, false, "UTC", "Workshop", review.attendeeEmails)

    @Test
    fun selectionCanCombineLocalPeopleGroupsAndExactManualAddresses() {
        val selection = CalendarAudienceSelection(setOf(1), setOf(22), listOf("alice@example.com"))
        val choice = CalendarAudienceChoice(selection)
        val excluded = choice.excluding(email)
        assertEquals(setOf(22L), excluded.selection.groupIds)
        assertTrue(excluded.selection.personIds.isEmpty())
        assertTrue(excluded.selection.manualEmails.isEmpty())
        assertEquals(mapOf("email" to 1L), excluded.excluded)
        assertTrue(excluded.selecting(selection).excluded.isEmpty())
    }

    @Test
    fun changedRoutesAndIncompleteCountsRequireRenewedConsent() {
        assertTrue(review.matchesDestinations(review.copy(snapshotId = "", text = "")))
        assertFalse(review.matchesDestinations(review.copy(hiddenCount = 1)))
        assertFalse(review.matchesDestinations(review.copy(rows = listOf(email, chat.copy(route = chat.route!!.copy(accountId = "another"))))))
        assertFalse(review.matchesReview(review.copy(text = "Event: Changed workshop")))
        assertEquals(listOf(CalendarGuest(email.address, "Alice")), review.guests(emptyList()))
    }

    @Test
    fun aManualAddressReplacesTheUnresolvedOrChatRowWithoutReusingItsRoute() {
        val original = CalendarAudienceChoice(CalendarAudienceSelection(setOf(2), setOf(22)))
        val next = original.usingManualEmail(chat, "bob.new@example.com")
        assertEquals(setOf(22L), next.selection.groupIds)
        assertEquals(listOf("bob.new@example.com"), next.selection.manualEmails)
        assertEquals(mapOf("chat" to 2L), next.excluded)
        assertEquals(CalendarManualGuest("Bob"), next.manualPeople["bob.new@example.com"])
    }

    @Test
    fun eachSeatKeepsItsExplicitEmailOrExactChatDestination() {
        val secondary = CalendarAudienceRoute(654, "whatsapp", "work-account", "Bob", "Work number")
        val row = chat.copy(emailOptions = listOf("home@example.com", "WORK@example.com"),
            chatOptions = listOf(chat.route!!, secondary))
        val choice = CalendarAudienceChoice(CalendarAudienceSelection(setOf(2), setOf(22)))
        val usingEmail = choice.usingKnownEmail(row, "work@example.com")
        assertEquals(mapOf("chat" to "WORK@example.com"), usingEmail.emailOverrides)
        assertEquals(choice.selection, usingEmail.selection)
        assertEquals(usingEmail, usingEmail.usingKnownEmail(row, "sibling@example.com"))

        val usingWork = usingEmail.usingChat(row, secondary.destination)
        assertEquals(emptyMap(), usingWork.emailOverrides)
        assertEquals(mapOf("chat" to secondary.destination), usingWork.chatOverrides)
        assertEquals(usingWork, usingWork.usingChat(row, secondary.destination.copy(accountId = "another-account")))
        assertEquals("WhatsApp · Work number · Bob", calendarAudienceRouteLabel(emptyList(), secondary))
        assertTrue(usingWork.clearingDestination(row.key).chatOverrides.isEmpty())
        assertTrue(usingWork.excluding(row).chatOverrides.isEmpty())
        assertTrue(usingWork.selecting(CalendarAudienceSelection()).chatOverrides.isEmpty())
        assertEquals(
            CalendarAudienceChoice(CalendarAudienceSelection(setOf(2))),
            MostJson.decodeFromString<CalendarAudienceChoice>("""{"selection":{"person_ids":[2]}}"""),
        )
    }

    @Test
    fun previewAndFinalReviewCarryTheSameSeatOverrides() {
        val primary = chat.route!!
        val choice = CalendarAudienceChoice(CalendarAudienceSelection(personIds = setOf(1, 2), groupIds = setOf(22)))
            .usingKnownEmail(email.copy(emailOptions = listOf("work@example.com")), "work@example.com")
            .usingChat(chat, primary.destination)
        val request = CalendarAudienceRequest("work", WorkspaceCalendar("10", "calendar-account"), choice, emptyList(),
            canInvite = true, edit = false)
        val time = CalendarAudienceTime("Workshop", 1000, 2000, allDay = false, tz = "UTC")
        val inline = calendarAudienceParams(request, time, resolveOnly = true)
        val final = calendarAudienceParams(request, time, resolveOnly = false)
        assertEquals(final, kotlinx.serialization.json.JsonObject(inline - "resolve_only"))
        assertEquals("work@example.com", final.getValue("email_overrides").jsonObject.getValue("email").jsonPrimitive.content)
        val route = final.getValue("chat_overrides").jsonObject.getValue("chat").jsonObject
        assertEquals(setOf("conversation_id", "network", "account_id"), route.keys)
        assertEquals("321", route.getValue("conversation_id").jsonPrimitive.content)
        assertEquals("example-account", route.getValue("account_id").jsonPrimitive.content)
    }

    @Test
    fun staleOverridesAreUnresolvedAndNeverEqualTheReviewedDestination() {
        val fallback = CalendarAudienceRoute(654, "signal", "personal-account", "Bob", "Personal")
        val stale = chat.copy(address = "another@example.com", staleChoice = true, chatOptions = listOf(fallback))
        assertTrue(stale.unresolved)
        assertEquals(null, stale.chat)
        assertEquals(null, stale.email)
        assertEquals(listOf(fallback), stale.availableChats)
        assertFalse(review.matchesDestinations(review.copy(rows = listOf(email, stale))))
        val renamed = chat.copy(route = chat.route!!.copy(label = "New room label", accountLabel = "Work"))
        assertTrue(review.matchesDestinations(review.copy(rows = listOf(email, renamed))))
    }

    @Test
    fun onlyExactPositivelySavedAudienceCanConfirm() = runTest {
        var confirms = 0
        suspend fun attempt(saved: CalendarSaveResult, verified: Boolean) =
            finishCalendarAudienceSave("work", review, saved, verify = { verified }, confirm = { profile, snapshot ->
                assertEquals("work", profile)
                assertEquals(review.snapshotId, snapshot)
                confirms++
                Broadcast(99)
            })
        assertFalse(attempt(CalendarSaveResult("20"), true).verified)
        assertFalse(attempt(CalendarSaveResult("20", proof.copy(verifiedAttendees = emptyList())), true).verified)
        assertFalse(attempt(CalendarSaveResult("21", proof), true).verified)
        assertFalse(attempt(CalendarSaveResult("20", proof), false).verified)
        assertEquals(0, confirms)
        assertEquals(99L, attempt(CalendarSaveResult("20", proof), true).dispatch?.id)
        assertEquals(1, confirms)
    }

    @Test
    fun nativeProofCarriesSnapshotEvenWhenVerifiedAttendeesAreEmpty() {
        val request = proof.copy(verifiedAttendees = emptyList()).recordParams()
        assertEquals("example-snapshot", request.getValue("snapshot_id").jsonPrimitive.content)
        assertTrue(request.getValue("attendee_emails").jsonArray.isEmpty())
    }
}
