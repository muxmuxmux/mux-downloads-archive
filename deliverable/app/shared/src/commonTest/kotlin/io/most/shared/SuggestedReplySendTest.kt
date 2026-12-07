package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.*
import kotlin.test.*

class SuggestedReplySendTest {
    private val route = PersonChannel(7, accountId = "whatsapp:fictional", network = "whatsapp", kind = "dm")
    private val turn = Item(11, conversationId = 7, accountId = "whatsapp:fictional", nativeId = "fictional-turn", summary = "Would you like tea?")
    private fun activation(person: Long? = null, group: Long? = null) = ReplyChipActivation(route, "work", turn.id, turn.replyTurnHash(), person, group)
    private inner class Recorder : CoreClient {
        override val events: SharedFlow<JsonObject> = MutableSharedFlow()
        val calls = mutableListOf<Pair<String, JsonObject>>()
        var available = true
        var conversationAccount = route.accountId
        var membership = true
        var latest = turn
        var failSend = false
        var sendWait: CompletableDeferred<Unit>? = null
        var onRead: (() -> Unit)? = null
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return when (method) {
                "replies.suggest" -> buildJsonObject { put("suggestions", buildJsonArray { add(buildJsonObject { put("text", "Sure!") }) }) }
                "accounts.list" -> MostJson.encodeToJsonElement(listOf(Account(route.accountId, network = route.network, state = "connected")))
                "conversation.get" -> {
                    onRead?.invoke()
                    if (available) MostJson.encodeToJsonElement(Conversation(route.id, accountId = conversationAccount, network = route.network, kind = route.kind)) else JsonNull
                }
                "person.get" -> MostJson.encodeToJsonElement(PersonDetail(42, channels = if (membership) listOf(route) else emptyList()))
                "person.timeline" -> MostJson.encodeToJsonElement(listOf(TimelineEntry("item", item = latest)))
                "group.get" -> MostJson.encodeToJsonElement(GroupDetail(70, conversations = if (membership) listOf(route) else emptyList()))
                "channel.items" -> MostJson.encodeToJsonElement(listOf(latest))
                "channel.features" -> MostJson.encodeToJsonElement(ChatFeatures(chat = true, send = true))
                "channel.send" -> {
                    sendWait?.await()
                    if (failSend) throw CoreError("Fictional transport result is uncertain")
                    MostJson.encodeToJsonElement(Item(12, conversationId = route.id, fromMe = true, summary = "Sure!"))
                }
                else -> error("Unexpected fictional call: $method")
            }
        }
        fun sends() = calls.filter { it.first == "channel.send" }
    }
    @Test
    fun generationSendsNothingAndActivationPostsExactTextOnce() = runTest {
        val core = Recorder(); val api = Api(core)
        api.suggestReplies(7)
        assertTrue(core.sends().isEmpty())
        val submission = ReplyChipSubmission(); var accepted = 0; var failure: String? = null
        val context = activation(); val text = "  Sure!  "
        repeat(3) { submission.submit(this, api, context, text, { true }, { conv, body -> api.sendMessage(conv, body) }, { accepted++ }, { failure = it }) }
        runCurrent()
        submission.submit(this, api, context.copy(channel = route.copy(unreadCount = 1, title = "Updated title")), text,
            { true }, { conv, body -> api.sendMessage(conv, body) }, { accepted++ }, { failure = it })
        runCurrent()
        assertEquals(1, core.sends().size)
        assertEquals(buildJsonObject { put("conversation_id", 7); put("text", text) }, core.sends().single().second,
            "exact plain send has no quote, mentions, attachment or translation")
        assertEquals(1, accepted); assertNull(failure)
    }
    @Test
    fun personAndGroupReadBackExactSelectedRouteAndProfile() = runTest {
        for (context in listOf(activation(person = 42), activation(group = 70))) {
            val core = Recorder(); val api = Api(core)
            ReplyChipSubmission().submit(this, api, context, "Sure!", { true }, { conv, text -> api.sendMessage(conv, text) }, {}, {})
            runCurrent()
            assertEquals(7L, core.sends().single().second.long("conversation_id"))
            assertTrue(core.calls.filter { it.first in setOf("conversation.get", "person.get", "person.timeline") }.all { it.second["profile_id"].toString() == "\"work\"" })
            assertFalse(core.calls.any { it.first.contains("start") || it.first.contains("multi") || it.first.contains("mark_read") })
        }
    }
    @Test
    fun staleUnavailableOrRemovedRouteNeverFallsBack() = runTest {
        for (failure in 0..6) {
            val core = Recorder(); val api = Api(core); var current = true
            when (failure) { 0 -> core.available = false; 1 -> core.membership = false; 2 -> core.latest = turn.copy(id = 99); 3 -> core.onRead = { current = false }; 4 -> core.conversationAccount = "whatsapp:other-fictional"; 5 -> core.membership = false; 6 -> core.latest = turn.copy(summary = "Changed fictional context") }
            var error: String? = null; val submission = ReplyChipSubmission()
            submission.submit(this, api, if (failure == 5) activation(group = 70) else activation(person = 42), "Sure!", { current }, { conv, text -> api.sendMessage(conv, text) }, {}, { error = it })
            runCurrent()
            assertTrue(core.sends().isEmpty(), "stale/unavailable route $failure cannot send anywhere")
            assertNotNull(error); assertEquals("Sure!", submission.failureText)
        }
    }
    @Test
    fun failedOrInFlightSendPreservesCustomDraftAndNeverRetries() = runTest {
        val core = Recorder(); val api = Api(core); core.sendWait = CompletableDeferred(); core.failSend = true
        val submission = ReplyChipSubmission(); var draft = ""; var failure: String? = null
        submission.submit(this, api, activation(), "Sure!", { draft.isEmpty() }, { conv, text -> api.sendMessage(conv, text) }, {}, { failure = it })
        runCurrent(); draft = "My separate custom draft"
        repeat(2) { submission.submit(this, api, activation(), "Sure!", { true }, { conv, text -> api.sendMessage(conv, text) }, {}, {}) }
        core.sendWait!!.complete(Unit); runCurrent()
        submission.submit(this, api, activation(), "Sure!", { true }, { conv, text -> api.sendMessage(conv, text) }, {}, {})
        runCurrent()
        assertEquals(1, core.sends().size); assertEquals("My separate custom draft", draft)
        assertEquals("Sure!", submission.failureText); assertTrue(failure.orEmpty().contains("Check this chat")); assertFalse(submission.busy)
    }
    @Test
    fun customModesBlockEvenWhenOpenedDuringValidation() = runTest {
        assertTrue(replyChipComposerIdle(false, false, false, false, false, false))
        for (mode in 0..5) {
            val state = MutableList(6) { false }
            fun idle() = replyChipComposerIdle(state[0], state[1], state[2], state[3], state[4], state[5])
            val core = Recorder(); val api = Api(core)
            core.onRead = { state[mode] = true }
            ReplyChipSubmission().submit(this, api, activation(), "Sure!", ::idle,
                { conv, text -> api.sendMessage(conv, text) }, {}, {})
            runCurrent()
            assertFalse(idle(), "custom mode $mode blocks chips")
            assertTrue(core.sends().isEmpty(), "opening custom mode $mode during validation cannot send")
        }
    }

}
