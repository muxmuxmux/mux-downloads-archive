package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class EmailReportTest {
    @Test
    fun choicesFollowVerifiedCapabilitiesAndExplainTheirScope() {
        val mutedThreadOnly = emailReportChoices(EmailReportOptions(mute = true))
        assertEquals(listOf("mute"), mutedThreadOnly.map { it.id })
        assertEquals("Mute this thread in mux", mutedThreadOnly.single().title)

        val gmail = EmailReportOptions(
            mute = true, archive = true, spam = true,
            unsubscribe = UnsubSender(address = "bob@example.com", method = "mailto", account = "alice@example.com"),
        )
        val choices = emailReportChoices(gmail)
        assertEquals(listOf("unsubscribe", "mute", "archive", "spam"), choices.map { it.id })
        assertTrue(choices.first().description.contains("sends an email from alice@example.com"))
        assertEquals(listOf("archive"), emailReportChoices(EmailReportOptions(archive = true)).map { it.id })
    }

    @Test
    fun verifiedSpamIncludesArchiveWhilePreservingTheEarlierManualChoice() {
        val usable = setOf("archive", "spam", "mute")
        val both = emailReportSelection(setOf("archive", "spam", "mute"), usable, spamIncludesArchive = true)
        assertTrue(both.isChecked("archive"))
        assertTrue(both.isIncluded("archive"))
        assertEquals(setOf("spam", "mute"), both.actions)
        assertEquals("done", both.archiveOutcome(EmailReportOutcome("spam", "done"))?.status)
        assertEquals("uncertain", both.archiveOutcome(EmailReportOutcome("spam", "uncertain"))?.status)
        assertNull(both.archiveOutcome(EmailReportOutcome("spam", "failed")))

        val wasChecked = emailReportSelection(setOf("archive", "mute"), usable, spamIncludesArchive = true)
        assertTrue(wasChecked.isChecked("archive"))
        assertFalse(wasChecked.isIncluded("archive"))
        val wasUnchecked = emailReportSelection(setOf("mute"), usable, spamIncludesArchive = true)
        assertFalse(wasUnchecked.isChecked("archive"))

        val independent = emailReportSelection(setOf("archive", "spam"), usable, spamIncludesArchive = false)
        assertFalse(independent.isIncluded("archive"))
        assertEquals(setOf("archive", "spam"), independent.actions)
    }

    @Test
    fun onlyExplicitlySelectedActionsAreAppliedToTheExactEmail() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return MostJson.parseToJsonElement(when (method) {
                    "email.report.options" -> """{"mute":true,"archive":true,"spam":true,"spam_includes_archive":true}"""
                    "email.report.apply" -> """{"results":[{"action":"mute","status":"done"},{"action":"spam","status":"uncertain"}]}"""
                    else -> error(method)
                })
            }
        })
        val target = EmailReportTarget(7, 8, "gmail:alice@example.com")
        val options = api.emailReportOptions(target)
        assertEquals(listOf("email.report.options"), calls.map { it.first })
        val selection = emailReportSelection(linkedSetOf("mute", "archive", "spam"), setOf("mute", "archive", "spam"), options.spamIncludesArchive)
        assertTrue(selection.isIncluded("archive"))
        val results = api.applyEmailReport(target, selection.actions, "").results
        val payload = calls.last().second
        assertEquals(JsonPrimitive(7), payload["item_id"])
        assertEquals(JsonPrimitive(8), payload["conversation_id"])
        assertEquals(JsonPrimitive("gmail:alice@example.com"), payload["account_id"])
        assertEquals(JsonPrimitive(true), payload["confirmed"])
        assertEquals(JsonArray(listOf(JsonPrimitive("mute"), JsonPrimitive("spam"))), payload["actions"])
        assertFalse(results.any { it.retryable })
        assertTrue(EmailReportOutcome("archive", "failed").retryable)
    }

    @Test
    fun choicesNameTheThreadTheyCover() {
        val single = emailReportChoices(EmailReportOptions(archive = true, spam = true, threadSize = 1))
        assertEquals("Archive this email", single.first { it.id == "archive" }.title)
        val thread = emailReportChoices(EmailReportOptions(archive = true, spam = true, threadSize = 4))
        assertEquals("Archive this thread (4 emails)", thread.first { it.id == "archive" }.title)
        assertEquals("This thread (4 emails) moves to Gmail Spam.", thread.first { it.id == "spam" }.description)
    }

    @Test
    fun pop3OffersOnlyALocalHideAndSaysWhy() {
        val pop3 = emailReportChoices(EmailReportOptions(mute = true, hide = true, provider = "pop3", threadSize = 2))
        assertEquals(listOf("mute", "hide"), pop3.map { it.id })
        val hide = pop3.last()
        assertEquals("Hide this thread (2 emails) in mux", hide.title)
        assertTrue(hide.description.contains("POP3 has no server folders"))
    }

    @Test
    fun imapChoicesSayBeforehandWhetherTheServerOrMuxActs() {
        val server = emailReportChoices(EmailReportOptions(archive = true, spam = true, provider = "imap",
            spamRoute = "server", archiveRoute = "server", threadSize = 2)).associateBy { it.id }
        assertEquals("This thread (2 emails) moves to the server’s Junk folder.", server.getValue("spam").description)
        assertEquals("This thread (2 emails) moves to the server’s Archive folder.", server.getValue("archive").description)
        val local = emailReportChoices(EmailReportOptions(spam = true, provider = "imap", spamRoute = "local")).single()
        assertEquals("This server has no Junk folder, so mux hides this email on this device. The mail stays on the server.", local.description)
    }

    @Test
    fun notSpamIsOfferedOnlyWhenTheServerStillShowsTheEmailInJunk() {
        val inSpam = emailReportChoices(EmailReportOptions(already = listOf("spam"), notSpamCheck = true), notSpam = true)
        assertEquals(listOf("notspam"), inSpam.map { it.id })
        assertTrue(inSpam.single().description.contains("Best effort"))
        assertTrue(emailReportChoices(EmailReportOptions(already = listOf("spam"))).isEmpty())
        assertEquals("Moved to Inbox", emailReportConfirmation(setOf("notspam")))
    }

    @Test
    fun theNotSpamSlotNeverHoldsUpTheSheet() {
        // Pending: a spinner in the slot while everything else is already shown.
        assertEquals(NotSpamSlot.Checking, notSpamSlot(check = true, answer = null, failed = false))
        val pending = EmailReportOptions(mute = true, already = listOf("spam"), notSpamCheck = true)
        assertEquals(listOf("mute"), emailReportChoices(pending, notSpam = false).map { it.id })
        // Resolved: the action appears.
        assertEquals(NotSpamSlot.Offered, notSpamSlot(check = true, answer = true, failed = false))
        assertEquals(listOf("notspam", "mute"), emailReportChoices(pending, notSpam = true).map { it.id })
        // No, a timeout or an error: omitted quietly.
        assertEquals(NotSpamSlot.Omitted, notSpamSlot(check = true, answer = false, failed = false))
        assertEquals(NotSpamSlot.Omitted, notSpamSlot(check = true, answer = null, failed = true))
        assertEquals(NotSpamSlot.Omitted, notSpamSlot(check = false, answer = null, failed = false))
    }

    @Test
    fun theNotSpamCheckIsItsOwnCall() = runTest {
        val calls = mutableListOf<String>()
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method
                return MostJson.parseToJsonElement(when (method) {
                    "email.report.options" -> """{"mute":true,"already":["spam"],"not_spam_check":true}"""
                    "email.report.not_spam" -> """{"available":true}"""
                    else -> error(method)
                })
            }
        })
        val target = EmailReportTarget(1, 2, "imap:fixture")
        assertTrue(api.emailReportOptions(target).notSpamCheck)
        assertEquals(listOf("email.report.options"), calls)
        assertTrue(api.emailReportNotSpam(target))
        assertEquals(listOf("email.report.options", "email.report.not_spam"), calls)
    }

    @Test
    fun theConfirmationSaysWhichImapRouteHappened() {
        assertEquals("Moved to Junk on the server",
            emailReportConfirmation(setOf("spam"), mapOf("spam" to EmailReportOutcome("spam", "done", "Moved to Junk on the server"))))
        assertEquals("Hidden in mux: this server has no Archive folder · Muted",
            emailReportConfirmation(setOf("archive", "mute"),
                mapOf("archive" to EmailReportOutcome("archive", "done", "Hidden in mux: this server has no Archive folder"))))
        // Other details never replace the wording.
        assertEquals("Archived", emailReportConfirmation(setOf("archive"),
            mapOf("archive" to EmailReportOutcome("archive", "done", "the server applied the change; the local copy will refresh"))))
    }

    @Test
    fun aViewClosesOnlyWhenTheReportedThreadWasAllItShowed() {
        val thread = 10L
        val whatsApp = 20L
        // A person view with one email thread and nothing else pops back.
        assertTrue(emailReportClosesView(leftInbox = true, actedConversationId = thread, viewConversationIds = setOf(thread)))
        // The same person with a WhatsApp chat too stays and shows the chat.
        assertFalse(emailReportClosesView(leftInbox = true, actedConversationId = thread, viewConversationIds = setOf(thread, whatsApp)))
        // Mute alone, or a thread still in the Inbox, never closes the view.
        assertFalse(emailReportClosesView(leftInbox = false, actedConversationId = thread, viewConversationIds = setOf(thread)))
        // A view that does not opt in (Blast) never closes.
        assertFalse(emailReportClosesView(leftInbox = true, actedConversationId = thread, viewConversationIds = null))
    }

    @Test
    fun alreadyHandledStatesReadAsStatesNotErrors() {
        assertEquals(
            listOf("Already reported as spam", "Unsubscribed"),
            emailReportAlreadyLabels(listOf("spam", "unsubscribed")),
        )
        assertEquals(listOf("Already in Trash"), emailReportAlreadyLabels(listOf("trash")))
        assertEquals(listOf("Already archived"), emailReportAlreadyLabels(listOf("archived")))
        assertEquals(listOf("This email is no longer in this mailbox"), emailReportAlreadyLabels(listOf("removed", "future")))
        // An email in Spam offers only what still applies.
        assertTrue(emailReportChoices(EmailReportOptions(already = listOf("spam"))).isEmpty())
    }

    @Test
    fun aRealFailureSaysWhatFailed() {
        assertEquals("Couldn’t check the available actions: the selected email belongs to another account.",
            emailReportLoadError("the selected email belongs to another account"))
        assertEquals("Couldn’t check the available actions.", emailReportLoadError(null))
        assertEquals("Couldn’t check the available actions.", emailReportLoadError("  "))
    }

    @Test
    fun successDismissesAndAFailureKeepsEachResult() {
        val done = mapOf(
            "spam" to EmailReportOutcome("spam", "done"),
            "archive" to EmailReportOutcome("archive", "done", "Included in the move to Spam"),
            "unsubscribe" to EmailReportOutcome("unsubscribe", "done"),
        )
        assertEquals(EmailReportNext.Dismiss("Reported as spam · Unsubscribed", leaveScreen = true), emailReportNext(done, leftInbox = true))
        assertEquals(EmailReportNext.Dismiss("Muted", leaveScreen = false),
            emailReportNext(mapOf("mute" to EmailReportOutcome("mute", "done")), leftInbox = false))
        assertEquals(EmailReportNext.Dismiss("Archived", leaveScreen = false),
            emailReportNext(mapOf("archive" to EmailReportOutcome("archive", "done")), leftInbox = false))
        assertEquals("Hidden in mux", emailReportConfirmation(setOf("hide")))

        val partial = done + ("unsubscribe" to EmailReportOutcome("unsubscribe", "failed", "the unsubscribe option changed; reopen Report"))
        assertEquals(EmailReportNext.Stay, emailReportNext(partial, leftInbox = true))
        assertEquals(EmailReportNext.Stay, emailReportNext(mapOf("spam" to EmailReportOutcome("spam", "uncertain")), leftInbox = false))
        assertEquals(EmailReportNext.Stay, emailReportNext(emptyMap(), leftInbox = false))
    }

    @Test
    fun applyReadsWhetherTheThreadLeftTheInbox() = runTest {
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement =
                MostJson.parseToJsonElement("""{"results":[{"action":"archive","status":"done"}],"conversation_left_inbox":true}""")
        })
        val run = api.applyEmailReport(EmailReportTarget(1, 2, "gmail:alice@example.com"), setOf("archive"), "")
        assertTrue(run.conversationLeftInbox)
        assertEquals(EmailReportNext.Dismiss("Archived", leaveScreen = true),
            emailReportNext(run.results.associateBy { it.action }, run.conversationLeftInbox))
        val options = MostJson.decodeFromString(EmailReportOptions.serializer(),
            """{"mute":true,"already":["trash"],"provider":"gmail","thread_size":3,"thread_subject":"Offer"}""")
        assertEquals(listOf("trash"), options.already)
        assertEquals(3, options.threadSize)
        assertEquals("Offer", options.threadSubject)
    }
}
