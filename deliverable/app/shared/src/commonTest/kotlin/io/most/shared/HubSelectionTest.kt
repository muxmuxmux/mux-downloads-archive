package io.most.shared

import androidx.compose.ui.state.ToggleableState
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** A core that records every call and answers with an empty thread state or thread info. */
private class RecordingCore(private val failOn: Set<String> = emptySet()) : CoreClient {
    val calls = mutableListOf<Pair<String, JsonObject>>()
    override val events: SharedFlow<JsonObject> = MutableSharedFlow()
    override suspend fun call(method: String, params: JsonObject): JsonElement {
        calls += method to params
        if (params["thread_id"]?.toString()?.trim('"') in failOn) throw CoreError("nope")
        return when (method) {
            "hub.pin", "hub.unpin" -> buildJsonObject { put("thread_id", params["thread_id"].toString().trim('"')) }
            "thread.archive", "thread.unarchive", "thread.set_labels", "reminder.set", "reminder.clear" -> buildJsonObject { }
            else -> JsonNull
        }
    }
    fun methods() = calls.map { it.first }
    fun param(i: Int, key: String) = calls[i].second[key].toString()
}

class HubSelectionTest {
    private val a = Thread("a", conversationId = 1, conversationIds = listOf(1))
    private val person = Thread("p", kind = "person", conversationId = 2, conversationIds = listOf(2, 3, 4), networks = listOf("whatsapp", "telegram"))
    private val mail = Thread("m", conversationId = 5, conversationIds = listOf(5), networks = listOf("gmail"))

    @Test
    fun toggleSelectAllAndExit() {
        var s = HubSelection.None
        assertFalse(s.active)
        s = s.toggle("a")
        assertTrue(s.active); assertTrue("a" in s); assertEquals(1, s.count)
        s = s.toggle("b")
        assertEquals(setOf("a", "b"), s.ids)
        s = s.toggle("a")
        assertEquals(setOf("b"), s.ids)
        // Deselecting the last row ends selection.
        assertFalse(s.toggle("b").active)
        s = s.selectAll(listOf("a", "b", "c"))
        assertEquals(setOf("a", "b", "c"), s.ids)
        assertEquals(HubSelection.None, HubSelection.None.selectAll(emptyList()))
    }

    @Test
    fun selectionKeepsOnlyShownRows() {
        val s = HubSelection(setOf("a", "p", "gone"))
        assertEquals(setOf("a", "p"), s.retain(listOf("a", "p", "x")).ids)
        assertTrue(s.retain(listOf("a", "p", "gone")) === s)
        assertFalse(s.retain(emptyList()).active)
        // Selected rows come in list order, whatever the order of selection.
        assertEquals(listOf(a, person), HubSelection(setOf("p", "a")).selected(listOf(mail, a, person)))
    }

    @Test
    fun rowEligibilityMatchesTheSingleRowMenu() {
        assertTrue(a.canDeleteChat()); assertFalse(person.canDeleteChat()); assertFalse(mail.canDeleteChat())
        assertTrue(a.canMarkUnread()); assertFalse(mail.canMarkUnread()); assertFalse(a.copy(unreadCount = 2).canMarkUnread())
        assertEquals(listOf(2L, 3L, 4L), person.allConversationIds())
    }

    @Test
    fun labelsTriStateAndMerge() {
        val rows = listOf(a.copy(labels = listOf(1, 2)), person.copy(labels = listOf(1)))
        assertEquals(mapOf(1L to ToggleableState.On, 2L to ToggleableState.Indeterminate, 3L to ToggleableState.Off),
            labelChecks(rows, listOf(1, 2, 3)))
        // Checked added, cleared removed, half-checked (neither) kept.
        assertEquals(listOf(2L, 3L), mergeLabels(listOf(1, 2), checked = setOf(3), cleared = setOf(1)))
        assertEquals(listOf(1L, 3L), mergeLabels(listOf(1), checked = setOf(1, 3), cleared = emptySet()))
    }

    @Test
    fun messages() {
        assertEquals("Archived 5 conversations", bulkMessage("Archived", BulkResult(5)))
        assertEquals("Muted 1 conversation", bulkMessage("Muted", BulkResult(1)))
        assertEquals("Archived 2 conversations · 1 failed: nope", bulkMessage("Archived", BulkResult(2, 1, "nope")))
        assertEquals("1 failed: nope", bulkMessage("Archived", BulkResult(0, 1, "nope")))
    }

    @Test
    fun muteFansOutOverEveryConversationAndSkipsEmail() = runTest {
        val core = RecordingCore()
        val r = HubBulk.mute(Api(core), listOf(a, person, mail), true)
        assertEquals(BulkResult(2), r)
        assertEquals(listOf("chat.mute", "chat.mute"), core.methods())
        assertEquals("[1]", core.param(0, "conversation_ids"))
        assertEquals("[2,3,4]", core.param(1, "conversation_ids"))
        // Undo puts each row back as it was.
        core.calls.clear()
        HubBulk.restoreMute(Api(core), listOf(a.copy(muted = true), person))
        assertEquals("true", core.param(0, "muted")); assertEquals("false", core.param(1, "muted"))
    }

    @Test
    fun markReadCoversEveryConversationOfUnreadRows() = runTest {
        val core = RecordingCore()
        HubBulk.markRead(Api(core), listOf(a, person.copy(unreadCount = 3)))
        assertEquals(listOf("channel.mark_read", "channel.mark_read", "channel.mark_read"), core.methods())
        assertEquals(listOf("2", "3", "4"), core.calls.map { it.second["conversation_id"].toString() })
        assertTrue(core.calls.all { it.second["auto"].toString() == "false" })
    }

    @Test
    fun archiveActsOnThreadsAndCountsFailures() = runTest {
        val core = RecordingCore(failOn = setOf("p"))
        val r = HubBulk.archive(Api(core), listOf(a, person, mail), true)
        assertEquals(2, r.done); assertEquals(1, r.failed); assertEquals("nope", r.error)
        assertEquals(listOf("\"a\"", "\"p\"", "\"m\""), core.calls.map { it.second["thread_id"].toString() })
        assertTrue(core.methods().all { it == "thread.archive" })
    }

    @Test
    fun pinOnlyChangesUnpinnedRowsInListOrder() = runTest {
        val core = RecordingCore()
        val (r, changed) = HubBulk.pin(Api(core), listOf(a, person.copy(pinned = true), mail), true)
        assertEquals(2, r.done)
        assertEquals(listOf("a", "m"), changed.map { it.id })
        assertEquals(listOf("hub.pin", "hub.pin"), core.methods())
    }

    @Test
    fun deleteOnlyWhatTheSingleDeleteWould() = runTest {
        val core = RecordingCore()
        val r = HubBulk.delete(Api(core), listOf(a, person, mail))
        assertEquals(1, r.done)
        assertEquals(listOf("chat.delete"), core.methods())
        assertEquals("1", core.param(0, "conversation_id"))
    }

    @Test
    fun labelsSkipRowsThatDoNotChange() = runTest {
        val core = RecordingCore()
        HubBulk.setLabels(Api(core), listOf(a.copy(labels = listOf(7)), person), checked = setOf(7), cleared = emptySet())
        assertEquals(listOf("thread.set_labels"), core.methods())
        assertEquals("\"p\"", core.param(0, "thread_id"))
        assertEquals("[7]", core.param(0, "label_ids"))
    }

    private val pending = ReminderInfo(dueTs = 2_000_000_000)
    private val fired = ReminderInfo(dueTs = 1_000, firedTs = 1_100)

    private fun actions(vararg rows: Thread, allSelected: Boolean = false, profile: Boolean = false) =
        selectionActions(rows.toList(), allSelected, profile)

    @Test
    fun snoozedSelectionOffersUnsnoozeAndChangeSnoozeTime() {
        val acts = actions(a.copy(reminder = pending), person.copy(reminder = pending))
        assertEquals(BulkAction.Unsnooze, acts.overflow.first())
        assertTrue(BulkAction.ChangeSnooze in acts.overflow)
        assertFalse(BulkAction.Snooze in acts.overflow)
        assertFalse(BulkAction.ClearSnooze in acts.overflow)
        assertEquals("Change snooze time…", BulkAction.ChangeSnooze.label)
    }

    @Test
    fun mixedSnoozeSelectionOffersUnsnoozeAndClear() {
        val acts = actions(a.copy(reminder = pending), person, mail.copy(reminder = fired))
        assertEquals(listOf(BulkAction.Unsnooze, BulkAction.ClearSnooze), acts.overflow.take(2))
        // Nothing snoozed: the forward action only.
        val plain = actions(a, person)
        assertTrue(BulkAction.Snooze in plain.overflow)
        assertFalse(BulkAction.Unsnooze in plain.overflow); assertFalse(BulkAction.ChangeSnooze in plain.overflow)
    }

    @Test
    fun archivedAndMutedSelectionsOfferTheirUndoingAction() {
        val archived = actions(a.copy(archived = true), person.copy(archived = true))
        assertEquals(BulkAction.Unarchive, archived.overflow.first())
        assertFalse(BulkAction.Archive in archived.overflow)
        val muted = actions(a.copy(muted = true), person.copy(muted = true))
        assertEquals(BulkAction.Unmute, muted.overflow.first())
        assertFalse(BulkAction.Mute in muted.overflow)
        // A mixed selection offers both directions.
        val mixed = actions(a.copy(archived = true, muted = true), person)
        assertTrue(listOf(BulkAction.Unarchive, BulkAction.Unmute, BulkAction.Archive, BulkAction.Mute).all { it in mixed.overflow })
        // Email rows have no Mute.
        assertFalse(BulkAction.Mute in actions(mail).overflow)
        // Unsubscribe… only while an email thread is selected (email.md "Several senders at once").
        assertTrue(BulkAction.Unsubscribe in actions(mail, a).overflow)
        assertFalse(BulkAction.Unsubscribe in actions(a, person).overflow)
    }

    @Test
    fun readIconFollowsTheSelection() {
        assertEquals(BulkAction.MarkRead, actions(a.copy(unreadCount = 1), person.copy(unreadCount = 2)).icons.first())
        assertEquals(BulkAction.MarkUnread, actions(a, person).icons.first())
        // Mixed: Mark as unread on the bar, Mark as read in the overflow.
        val mixed = actions(a.copy(unreadCount = 1), person)
        assertEquals(BulkAction.MarkUnread, mixed.icons.first())
        assertTrue(BulkAction.MarkRead in mixed.overflow)
    }

    @Test
    fun barKeepsFewIconsAndMovesTheRestToTheOverflow() {
        for (rows in listOf(listOf(a), listOf(a.copy(unreadCount = 1, pinned = true)), listOf(mail), listOf(a, person, mail))) {
            val acts = selectionActions(rows, allSelected = false, hasCustomProfile = true)
            assertTrue(acts.icons.size <= 3, "$acts")
            assertTrue(listOf(BulkAction.Archive, BulkAction.Snooze, BulkAction.SelectAll, BulkAction.Labels, BulkAction.Profile).all { it in acts.overflow })
            assertTrue(acts.icons.none { it in acts.overflow })
            // A 360 dp phone with the rail open (56 dp) keeps room for the title: ✕, the icons and ⋮ are 48 dp each.
            val titleRoom = 360 - 56 - 48 * (acts.icons.size + 2)
            assertTrue(titleRoom >= 64, "$titleRoom")
        }
        assertFalse(BulkAction.SelectAll in actions(a, allSelected = true).overflow)
        assertEquals("3", selectionTitle(3))
    }

    @Test
    fun singleRowMenuLabelsSnoozeAsChangeWhilePending() {
        assertEquals("Change snooze time…", snoozeMenuLabel(pending))
        assertEquals("Snooze…", snoozeMenuLabel(fired))
        assertEquals("Snooze…", snoozeMenuLabel(null))
    }

    @Test
    fun unsnoozeCancelsOnlyPendingSnoozesAndUndoRestoresTheirTimes() = runTest {
        val core = RecordingCore()
        val rows = listOf(a.copy(reminder = pending), person, mail.copy(reminder = fired))
        assertEquals(BulkResult(1), HubBulk.unsnooze(Api(core), rows))
        assertEquals(listOf("reminder.clear"), core.methods())
        assertEquals("\"a\"", core.param(0, "thread_id"))
        core.calls.clear()
        HubBulk.restoreSnooze(Api(core), rows)
        assertEquals(listOf("reminder.set"), core.methods())
        assertEquals("2000000000", core.param(0, "due_ts"))
        assertEquals("Unsnoozed 3 chats", bulkMessage("Unsnoozed", BulkResult(3), "chat"))
    }
}
