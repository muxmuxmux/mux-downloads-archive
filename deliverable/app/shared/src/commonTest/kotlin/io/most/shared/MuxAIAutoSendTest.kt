package io.most.shared

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Background sends in the app (mux-ai.md "Sending from background turns"). All data is fictional. */
class MuxAIAutoSendTest {
    private fun obj(s: String): JsonObject = Json.parseToJsonElement(s).jsonObject

    private fun card(muxai: String) = Item(1, kind = MuxAICardKind, payload = obj("""{"muxai":$muxai}"""))

    private fun rule(maySend: Boolean, autoSend: Boolean) = parseMuxAIRules(Json.parseToJsonElement(
        """[{"ID":"rule_1","Revision":1,"State":"enabled","Display":"enabled","MaySend":$maySend,"AutoSend":$autoSend,
            "Spec":{"events":["incoming_message"],"accounts":["signal:me"],
                    "actions":[{"background_turn":{"account_id":"muxai:01","prompt":"Reply that I'm driving",
                    "user_request":"When Bob messages me, reply that I'm driving","auto_send":$autoSend}}]}}]""",
    )).single()

    @Test
    fun badgeAndSwitch() {
        val on = rule(maySend = true, autoSend = true)
        assertEquals("Sends automatically", muxAIRuleBadge(on))
        assertTrue(muxAIRuleShowsAutoSendSwitch(on))
        assertTrue(on.autoSend)
        assertTrue(on.spec.actions.single().turn!!.autoSend)
        assertEquals("When Bob messages me, reply that I'm driving", on.spec.actions.single().turn!!.userRequest)

        val off = rule(maySend = true, autoSend = false)
        assertNull(muxAIRuleBadge(off))
        assertTrue(muxAIRuleShowsAutoSendSwitch(off))
        assertFalse(off.autoSend)

        val summary = rule(maySend = false, autoSend = false)
        assertNull(muxAIRuleBadge(summary))
        assertFalse(muxAIRuleShowsAutoSendSwitch(summary))

        for (n in listOf("SMS/RCS", "Signal", "Telegram", "WhatsApp", "Messenger", "email")) {
            assertTrue(MuxAIRuleAutoSendExplanation.contains(n), n)
        }
    }

    @Test
    fun sentCardOffersDeleteForEveryone() {
        val v = muxAICardView(card(
            """{"id":"aus_1","kind":"card","trust":"host_card","text":"Sent to Bob on Signal: I'm driving",
               "result":{"card":"auto_sent","conversation_id":42,"native_id":"${'$'}sent-1","can_delete":true,"network":"signal","chat":"Bob"}}""",
        ).muxAI()!!)
        assertIs<MuxAICardView.AutoSend>(v)
        assertEquals(MuxAIAutoSendOutcome.Sent, v.outcome)
        assertEquals("Sent to Bob on Signal: I'm driving", v.text)
        assertEquals(42L to "\$sent-1", v.deleteTarget)
        assertEquals("signal", v.network)
    }

    @Test
    fun sentCardWithoutDelete() {
        val email = muxAICardView(card(
            """{"id":"aus_2","kind":"card","text":"Sent to bob@example.com on Gmail: Report attached",
               "result":{"card":"auto_sent","conversation_id":7,"can_delete":false,"network":"gmail"}}""",
        ).muxAI()!!)
        assertIs<MuxAICardView.AutoSend>(email)
        assertNull(email.deleteTarget)
    }

    @Test
    fun otherOutcomes() {
        fun view(kind: String, text: String) = muxAICardView(card(
            """{"id":"x","kind":"card","text":"$text","result":{"card":"$kind","conversation_id":42,"native_id":"n","can_delete":true}}""",
        ).muxAI()!!)
        val notSent = view("auto_not_sent", "Not sent to Bob: the limit for sends without your tap was reached")
        assertIs<MuxAICardView.AutoSend>(notSent)
        assertEquals(MuxAIAutoSendOutcome.NotSent, notSent.outcome)
        assertNull(notSent.deleteTarget)
        val unsure = view("auto_uncertain", "Sending to Bob may not have finished. Check the chat before sending again.")
        assertIs<MuxAICardView.AutoSend>(unsure)
        assertEquals(MuxAIAutoSendOutcome.Uncertain, unsure.outcome)
        assertNull(unsure.deleteTarget)
        val tap = view("auto_needs_tap", "This needs your tap: mux wanted to send a message to Dave. Nothing was done. Reply here to ask for it.")
        assertIs<MuxAICardView.AutoSend>(tap)
        assertEquals(MuxAIAutoSendOutcome.NeedsTap, tap.outcome)
    }
}
