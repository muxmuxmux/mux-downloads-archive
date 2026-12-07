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

/** The mux assistant in the app (mux-ai.md): stored item payloads, cards, streaming and rules. */
class MuxAITest {
    private fun obj(s: String): JsonObject = Json.parseToJsonElement(s).jsonObject

    private fun card(muxai: String) = Item(1, kind = MuxAICardKind, payload = obj("""{"muxai":$muxai}"""))

    @Test
    fun visibleNameIsMux() {
        // mux-ai.md "Name": the contact, the chat and the network are named exactly "mux".
        assertEquals("mux", MuxAIName)
        assertEquals("mux", networkSpec(MuxAINetwork)?.label)
        assertEquals("mux", networkLabel(MuxAINetwork))
    }

    @Test
    fun assistantAttribution() {
        val item = Item(2, kind = "message", payload = obj(
            """{"msgtype":"m.text","body":"Hi Alice","muxai":{"id":"a1","kind":"assistant","trust":"model_output","text":"Hi Alice","account_id":"muxai:01","provider":"Example","model":"gpt-test"}}""",
        ))
        val mi = item.muxAI()!!
        assertEquals("assistant", mi.kind)
        assertEquals("Example · gpt-test", muxAIAttribution(mi))

        val withheld = mi.copy(provider = "", model = "", modelWithheld = true)
        assertEquals("Bob's key · Model not reported",
            muxAIAttribution(withheld, listOf(MuxAIProvider(id = "muxai:01", label = "Bob's key"))))
        assertNull(Item(3, payload = obj("""{"body":"plain"}""")).muxAI())
    }

    @Test
    fun approvalCard() {
        val v = muxAICardView(card(
            """{"id":"apr_1","kind":"card","trust":"host_card","text":"Approval needed: Reply to Bob",
               "result":{"card":"approval","state":"pending","approval":{"id":"ap1","tool":"mux.review_send","action":"send",
               "proposal":{"summary":"Reply to Bob","detail":{"to":"bob@example.com","body":"See you <a href=x>soon</a>","count":2}}}}}""",
        ).muxAI()!!)
        assertIs<MuxAICardView.Approval>(v)
        assertEquals("pending", v.state)
        assertEquals("Reply to Bob", v.summary)
        // Detail is plain label and value text, markup kept as characters.
        assertEquals(listOf("to" to "bob@example.com", "body" to "See you <a href=x>soon</a>", "count" to "2"), v.detail)

        val declined = muxAICardView(card(
            """{"id":"apr_1","kind":"card","result":{"card":"approval","state":"declined","approval":{"id":"ap1","tool":"mux.draft"}}}""",
        ).muxAI()!!)
        assertIs<MuxAICardView.Approval>(declined)
        assertEquals("mux.draft", declined.summary)
        assertEquals("Declined. Nothing was done.", muxAIApprovalStateLabel(declined.state))
    }

    @Test
    fun noticeAndRuleCards() {
        val usage = muxAICardView(card("""{"id":"e1","kind":"card","text":"The provider's usage limit was reached.","result":{"card":"usage"}}""").muxAI()!!)
        assertEquals(MuxAICardView.Notice("usage", "The provider's usage limit was reached."), usage)
        val run = muxAICardView(card(
            """{"id":"r1","kind":"card","text":"Alice wrote about lunch.","provider":"Example","model_withheld":true,
               "result":{"card":"rule_run","rule_id":"rule_1","revision":2,"conversation_id":"7","item_id":"9"}}""",
        ).muxAI()!!)
        assertEquals(MuxAICardView.RuleRun("Alice wrote about lunch.", "Example · Model not reported"), run)
        val followup = muxAICardView(card(
            """{"id":"f1","kind":"card","text":"Alice has not replied yet.","provider":"Example","model":"gpt-test",
               "result":{"card":"followup_run","followup_id":"fu_1","status":"completed"}}""",
        ).muxAI()!!)
        assertEquals(MuxAICardView.RuleRun("Alice has not replied yet.", "Example · gpt-test", "Scheduled follow-up"), followup)
        val tap = muxAICardView(card(
            """{"id":"t1","kind":"card","text":"This needs your tap: mux wanted to send a message. Nothing was done. Reply here to ask for it.",
               "result":{"card":"needs_tap","followup_id":"fu_1","action":"send_message"}}""",
        ).muxAI()!!)
        assertEquals(MuxAICardView.Other("This needs your tap: mux wanted to send a message. Nothing was done. Reply here to ask for it."), tap)
        assertEquals(MuxAICardView.Compaction, muxAICardView(card("""{"id":"c1","kind":"compaction","text":"summary"}""").muxAI()!!))
    }

    @Test
    fun toolCards() {
        val call = muxAICardView(card("""{"id":"t1","kind":"tool_call","call_id":"c1","tool":"mux.search_email","args":{"query":"lunch","limit":5}}""").muxAI()!!)
        assertEquals(MuxAICardView.ToolCall("mux.search_email", "c1", listOf("query" to "lunch", "limit" to "5")), call)
        assertEquals("Used mux.search_email", muxAIToolLine("mux.search_email"))
        assertEquals("mux.search_email did not run", muxAIToolLine("mux.search_email", failed = true))

        val sources = toolResultSources(obj(
            """{"tool":"mux.search_email","records":[
               {"trust":"untrusted_data","kind":"email","network_id":"gmail","sender":{"name":"Alice","address":"alice@example.com"},"subject":"Lunch","body":"secret body"},
               {"trust":"untrusted_data","kind":"message","sender":{"address":"bob@example.com"}}]}""",
        ))
        assertEquals(2, sources.size)
        assertTrue(sources[0].startsWith("email · "))
        assertTrue(sources[0].endsWith(" · Alice · Lunch"))
        assertFalse(sources.any { "secret body" in it })
        assertEquals("message · bob@example.com", sources[1])
        assertEquals(listOf("Status: cancelled"), toolResultSources(obj("""{"status":"cancelled"}""")))
    }

    @Test
    fun streaming() {
        var s = MuxAIStream()
        s = s.after(obj("""{"type":"muxai.delta","conversation_id":5,"turn_id":"t","item_id":"msg_1","text":"Hel"}"""), 5)
        s = s.after(obj("""{"type":"muxai.delta","conversation_id":5,"turn_id":"t","item_id":"msg_1","text":"lo"}"""), 5)
        s = s.after(obj("""{"type":"muxai.delta","conversation_id":6,"turn_id":"t","item_id":"msg_9","text":"other chat"}"""), 5)
        assertEquals(listOf(MuxAILiveReply("msg_1", "Hello")), s.replies)
        assertTrue(s.running)
        // An item arriving does not drop the streamed text; the stored reply takes its row by its ID.
        assertEquals(s, s.after(obj("""{"type":"item.added","conversation_id":5,"item":{"id":2,"from_me":false}}"""), 5))
        assertEquals(listOf(MuxAIReplyView("msg_1", "Hello")), s.liveRows(emptySet()))
        assertEquals(emptyList<MuxAIReplyView>(), s.liveRows(setOf("msg_1")))
        val done = s.after(obj("""{"type":"muxai.turn","conversation_id":5,"status":"completed"}"""), 5)
        assertFalse(done.running)
        // The text stays until its stored item is in the list, then is let go.
        assertEquals(listOf(MuxAIReplyView("msg_1", "Hello")), done.liveRows(emptySet()))
        assertEquals(emptyList<MuxAILiveReply>(), done.settled(setOf("msg_1")).replies)
    }

    @Test
    fun providers() {
        val ps = MostJson.decodeFromString(MuxAIProviders.serializer(),
            """{"providers":[{"id":"muxai:01","kind":"endpoint","label":"Example","base_url":"https://example.com/v1","model":"m1","ready":true,"created_ts":1},
               {"id":"muxai:02","kind":"chatgpt","label":"alice@example.com","ready":false}],"selected":{"provider_id":"muxai:01","model":"m2"}}""")
        assertEquals("Example", ps.current?.label)
        assertEquals("https://example.com/v1", ps.providers[0].baseUrl)
        assertFalse(ps.providers[1].ready)
        assertEquals("m2", ps.selected.model)
    }

    @Test
    fun rules() {
        val rules = parseMuxAIRules(Json.parseToJsonElement(
            """[{"ID":"rule_1","Revision":2,"Profile":"everything","State":"awaiting_approval","Display":"awaiting_approval",
                "Spec":{"events":["incoming_mail"],"accounts":["gmail:alice"],"when":{"field":"sender_address","value":"bob@example.com"},
                        "actions":[{"group_notifications":{"window_seconds":600,"group_by":"conversation"}},{"background_turn":{"account_id":"muxai:01","prompt":"Summarize"}}],
                        "limits":{},"one_shot":true,"expires_at":"2026-12-03T10:00:00Z"},
                "NextEligible":"0001-01-01T00:00:00Z","LastOutcome":"","LastRun":"0001-01-01T00:00:00Z","Hash":"abc","ApprovalHash":""}]""",
        ))
        val r = rules.single()
        assertTrue(r.awaitingApproval)
        assertEquals("abc", r.hash)
        assertNull(goTimeMillis(r.nextEligible))
        assertEquals(1796292000000L, goTimeMillis(r.spec.expiresAt))
        val label = { id: String -> if (id == "gmail:alice") "Alice's mail" else if (id == "muxai:01") "Example" else id }
        assertEquals("New mail on Alice's mail matching its conditions (once)", muxAIRuleTrigger(r.spec, label))
        assertEquals("Group notifications by conversation over 10 min; Background AI turn with Example", muxAIRuleAction(r.spec, label))
        assertEquals("Waiting for your approval", muxAIRuleStateLabel(r.display))

        val log = parseMuxAIRunLog(Json.parseToJsonElement(
            """[{"ID":4,"Time":"2026-12-02T09:00:00Z","RuleID":"rule_1","Revision":2,"EventRef":"9","Action":"background_turn",
                "Decision":"suppressed_incognito","Status":"skipped","Reason":"","Provider":"Example","Model":"m1","Tokens":0}]""",
        ))
        assertEquals("background turn · suppressed incognito · skipped · Example · m1", muxAIRunLogLine(log.single()))
    }

    @Test
    fun ruleEditChangesOnlyTheEditedFields() {
        val raw = Json.parseToJsonElement(
            """{"events":["incoming_mail"],"accounts":["gmail:test"],"when":{"field":"sender_address","value":"alice@example.com"},
            "actions":[{"draft_on_match":{"body":"Old text"}}],"limits":{"daily_runs":20,"cooldown_seconds":60},"future_field":1}""",
        ).jsonObject
        val edited = editMuxAIRuleSpec(raw, draftBody = "Thanks, I will reply soon.", prompt = null, dailyRuns = 5)
        assertEquals("Thanks, I will reply soon.",
            edited["actions"].toString().substringAfter("\"body\":\"").substringBefore("\""))
        assertTrue(edited["limits"].toString().contains("\"daily_runs\":5"))
        assertTrue(edited["limits"].toString().contains("\"cooldown_seconds\":60"))
        assertEquals(raw["when"], edited["when"])
        assertEquals(raw["future_field"], edited["future_field"])
    }

    @Test
    fun modelListDecodesAndReduces() {
        val list = MostJson.decodeFromString(MuxAIModelList.serializer(),
            """{"models":[{"id":"model-a","name":"Model A"},{"id":"model-b","name":"model-b"}],"current":"model-a","base_url":"https://example.com/v1"}""")
        assertEquals("https://example.com/v1", list.baseUrl)
        assertEquals("model-a", list.current)

        var st: MuxAIModelsState = MuxAIModelsState.Idle
        assertNull(muxAIModelsStatus(st))
        assertEquals("Enter the base URL", muxAIModelsStatus(st, "Enter the base URL"))
        st = st.after(MuxAIModelsEvent.Started)
        assertEquals(MuxAIModelsState.Loading, st)
        assertEquals("Loading models…", muxAIModelsStatus(st))
        st = st.after(MuxAIModelsEvent.Listed(list.models + MuxAIModel("model-a", "dup") + MuxAIModel(" ", "")))
        assertEquals(listOf("model-a", "model-b"), st.listed.map { it.id })
        assertNull(muxAIModelsStatus(st))
        assertEquals("No models listed", muxAIModelsStatus(MuxAIModelsState.Idle.after(MuxAIModelsEvent.Listed(emptyList()))))
        val failed = st.after(MuxAIModelsEvent.Failed("The provider did not list its models: Incorrect API key (HTTP 401, invalid_api_key)"))
        assertIs<MuxAIModelsState.Failed>(failed)
        assertTrue(muxAIModelsStatus(failed)!!.contains("Incorrect API key"))
        assertTrue(failed.listed.isEmpty())
        assertEquals("The models could not be listed.", (st.after(MuxAIModelsEvent.Failed(null)) as MuxAIModelsState.Failed).message)
        assertEquals(MuxAIModelsState.Idle, failed.after(MuxAIModelsEvent.Cleared))
    }

    @Test
    fun modelOptionsAndPick() {
        val ms = listOf(MuxAIModel("gpt-plan-a", "Plan A"), MuxAIModel("gpt-plan-b", "Plan B"))
        assertEquals(ms, muxAIModelOptions(ms, "gpt-plan-b"))
        assertEquals(ms, muxAIModelOptions(ms, ""))
        // A custom or no longer listed choice stays visible, first.
        assertEquals(listOf("my-custom", "gpt-plan-a", "gpt-plan-b"), muxAIModelOptions(ms, "my-custom").map { it.id })
        assertEquals("Plan B", muxAIModelName(ms, "gpt-plan-b"))
        assertEquals("other", muxAIModelName(ms, "other"))

        assertEquals("gpt-plan-a", muxAIPickAfterList(ms, "", custom = false))
        assertEquals("gpt-plan-b", muxAIPickAfterList(ms, "gpt-plan-b", custom = false))
        assertEquals("gpt-plan-a", muxAIPickAfterList(ms, "gone-model", custom = false))
        assertEquals("my-custom", muxAIPickAfterList(ms, "my-custom", custom = true))
        assertEquals("", muxAIPickAfterList(emptyList(), "", custom = false))
    }

    @Test
    fun discoverableBaseUrls() {
        assertTrue(muxAIDiscoverable("https://example.com"))
        assertTrue(muxAIDiscoverable(" https://example.com/v1/ "))
        assertTrue(muxAIDiscoverable("http://127.0.0.1:11434"))
        assertFalse(muxAIDiscoverable(""))
        assertFalse(muxAIDiscoverable("https://"))
        assertFalse(muxAIDiscoverable("example.com/v1"))
        assertFalse(muxAIDiscoverable("ftp://example.com"))
        assertFalse(muxAIDiscoverable("https://exa mple.com"))
        assertEquals(600L, MuxAIDiscoverDebounceMs)
    }

    @Test
    fun approvalCardOffersAlwaysAllowForItsGroup() {
        val a = MostJson.decodeFromString(MuxAIApproval.serializer(),
            """{"id":"a1","tool":"mux.send_message","proposal":{"id":"p1","summary":"Send to Alice","group":"send"}}""")
        assertEquals("send", a.proposal?.group)
        assertEquals("Always allow send messages and replies", alwaysAllowLabel(a.proposal!!.group))
        val old = MostJson.decodeFromString(MuxAIApproval.serializer(), """{"id":"a2","proposal":{"id":"p2"}}""")
        assertEquals(null, alwaysAllowLabel(old.proposal!!.group))
    }

    @Test
    fun anAlwaysCardOffersNoAlwaysAllow() {
        val feedback = MostJson.decodeFromString(MuxAIApproval.serializer(),
            """{"id":"a3","proposal":{"id":"p3","group":"send","always_card":true}}""")
        assertTrue(feedback.proposal!!.alwaysCard)
        assertNull(proposalAlwaysAllowLabel(feedback.proposal))
        val send = MostJson.decodeFromString(MuxAIApproval.serializer(), """{"id":"a4","proposal":{"id":"p4","group":"send"}}""")
        assertEquals("Always allow send messages and replies", proposalAlwaysAllowLabel(send.proposal))
        assertNull(proposalAlwaysAllowLabel(null))
    }

    @Test
    fun aGateCardSaysWhyAndOffersNoAlwaysAllow() {
        val gate = MostJson.decodeFromString(MuxAIApproval.serializer(),
            """{"id":"a5","proposal":{"id":"p5","group":"send","reason":"Discord can ban accounts for automated sends, so mux always asks here"}}""")
        assertEquals("Discord can ban accounts for automated sends, so mux always asks here", gate.proposal!!.reason)
        assertNull(proposalAlwaysAllowLabel(gate.proposal))
    }
}
