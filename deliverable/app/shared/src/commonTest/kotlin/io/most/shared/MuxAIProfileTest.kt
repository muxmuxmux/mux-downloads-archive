package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The mux profile (mux-ai.md "Profile"): its sections, header line, usage and entry points. Synthetic data only. */
class MuxAIProfileTest {
    @Test
    fun usageRulesAndSchedulesShowOnlyWhenPresentInThatOrder() {
        assertEquals(listOf("Conversation", "Rules", "Scheduled"), muxAIProfileSections(true, true, true).map { it.title })
        assertEquals(listOf("Conversation"), muxAIProfileSections(true, false, false).map { it.title })
        assertEquals(listOf("Scheduled"), muxAIProfileSections(false, false, true).map { it.title })
        assertEquals(listOf("Rules"), muxAIProfileSections(false, true, false).map { it.title })
        assertTrue(muxAIProfileSections(false, false, false).isEmpty())
    }

    @Test
    fun subtitleNamesTheSelectedAccountAndModel() {
        val endpoint = MuxAIProvider(id = "muxai:01", kind = "endpoint", label = "Example", model = "gpt-test", ready = true)
        val unnamed = MuxAIProvider(id = "muxai:02", kind = "chatgpt", ready = true)
        val signedOut = MuxAIProvider(id = "muxai:03", kind = "chatgpt", label = "Plan", model = "gpt-test", ready = false)
        val all = listOf(endpoint, unnamed, signedOut)
        assertEquals("", muxAIProfileSubtitle(null))
        assertEquals("No account yet", muxAIProfileSubtitle(MuxAIProviders()))
        assertEquals("Choose an account", muxAIProfileSubtitle(MuxAIProviders(all, MuxAISelection("muxai:09"))))
        assertEquals("Example · gpt-test", muxAIProfileSubtitle(MuxAIProviders(all, MuxAISelection("muxai:01", "gpt-test"))))
        // The selection reports the account's own model; the account's saved model fills in.
        assertEquals("Example · gpt-test", muxAIProfileSubtitle(MuxAIProviders(all, MuxAISelection("muxai:01"))))
        assertEquals("ChatGPT", muxAIProfileSubtitle(MuxAIProviders(all, MuxAISelection("muxai:02"))))
        assertEquals("Plan · Sign in again", muxAIProfileSubtitle(MuxAIProviders(all, MuxAISelection("muxai:03"))))
    }

    @Test
    fun usageSumsWhatProvidersReported() {
        assertEquals(listOf("No replies yet"), muxAIUsageLines(MuxAIStats()))
        assertEquals(listOf("1 reply", "Usage not reported"), muxAIUsageLines(MuxAIStats(replies = 1)))
        assertEquals(
            listOf("12 replies", "Tokens: 12,345 in · 678 out · 13,023 total", "Cached input: 1,024 tokens", "Reasoning: 32 tokens"),
            muxAIUsageLines(MuxAIStats(replies = 12, modelCalls = 14, inputTokens = 12345, outputTokens = 678,
                cachedTokens = 1024, reasoningTokens = 32)),
        )
        assertEquals("Tokens: 10 in · 2 out · 20 total",
            muxAIUsageLines(MuxAIStats(replies = 1, modelCalls = 1, inputTokens = 10, outputTokens = 2, totalTokens = 20))[1])
    }

    @Test
    fun usageDecodesCoreFieldNames() {
        val s = MostJson.decodeFromString(MuxAIStats.serializer(), """{"conversation_id":42,"replies":2,"model_calls":3,"input_tokens":40,
            "output_tokens":5,"total_tokens":45,"cached_tokens":0,"reasoning_tokens":0,"summaries":1,
            "last_summary_ts":1700000000000,"messages_after_summary":4}""")
        assertEquals(MuxAIStats(conversationId = 42, replies = 2, modelCalls = 3, inputTokens = 40, outputTokens = 5, totalTokens = 45,
            summaries = 1, lastSummaryTs = 1700000000000, messagesAfterSummary = 4), s)
    }

    @Test
    fun contextLineSaysWhenHistoryWasLastSummarized() {
        val time: (Long) -> String = { "at $it" }
        assertEquals("Nothing summarized yet · 0 messages", muxAIContextLine(MuxAIStats(), time))
        assertEquals("Nothing summarized yet · 1 message", muxAIContextLine(MuxAIStats(messagesAfterSummary = 1), time))
        assertEquals("Last summarized at 5 · 3 messages since",
            muxAIContextLine(MuxAIStats(summaries = 2, lastSummaryTs = 5, messagesAfterSummary = 3), time))
    }

    @Test
    fun theMuxAccountsSettingsRowOpensConfiguration() {
        val row = muxAIAssistantSettingsRow(MuxAINetwork)
        assertEquals("mux assistant", row?.title)
        assertEquals(Screen.SettingsPage(SettingsSection.MuxAI), row?.target)
        assertNull(muxAIAssistantSettingsRow("telegram"))
    }

    @Test
    fun onlyTheMuxChatHeaderOpensTheProfile() {
        // Even with a person attached to the thread, the mux chat opens the mux profile.
        assertTrue(Conversation(1, network = MuxAINetwork, kind = "dm", threadPersonId = 7).opensMuxProfile())
        assertFalse(Conversation(2, network = "telegram", kind = "dm", threadPersonId = 7).opensMuxProfile())
    }

    @Test
    fun theVoiceCloneShortcutUsesTheOwnerFromCore() = runTest {
        var owner: Long? = 42
        val client = object : CoreClient by FakeCore() {
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                assertEquals("people.me", method)
                assertTrue(params.isEmpty(), "the request uses neither the assistant's person ID nor its provider account")
                return buildJsonObject { owner?.let { put("person_id", it) } }
            }
        }
        val api = Api(client)
        assertEquals(Screen.VoiceClone(42), api.myVoiceDestination(forMux = false))
        val fromMux = api.myVoiceDestination(forMux = true)
        assertEquals(Screen.VoiceClone(42, forMux = true), fromMux)
        assertEquals(fromMux, MostJson.decodeFromString(Screen.serializer(),
            MostJson.encodeToString(Screen.serializer(), fromMux)))
        owner = null
        assertEquals(settingsRouteScreen("my-addresses"), api.myVoiceDestination(forMux = false))
    }

    @Test
    fun theAssistantsPersonOpensTheMuxProfile() {
        val mux = PersonDetail(id = 7, identities = listOf(IdentityInfo(id = 1, network = MuxAINetwork, nativeId = MuxAIHostAccount)))
        val alice = PersonDetail(id = 8, identities = listOf(IdentityInfo(id = 2, network = "whatsapp", nativeId = "+16135550101")))
        assertTrue(isMuxAssistantPerson(mux))
        assertFalse(isMuxAssistantPerson(alice))
    }
}
