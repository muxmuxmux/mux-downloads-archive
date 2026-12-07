package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class IncognitoConversationsTest {
    @Test
    fun showAndHideTargetOnlyEligibleConversationsAlreadyInTheRow() {
        val thread = Thread(
            id = "person:1", conversationId = 10, conversationIds = listOf(10, 20, 30),
            incognitoOptionIds = listOf(10, 20, 40, 10), incognitoConversationIds = listOf(20, 40),
        )
        assertEquals(listOf(10L), incognitoTargets(thread, show = true))
        assertEquals(listOf(20L), incognitoTargets(thread, show = false))
        assertEquals("Always use Incognito", incognitoChatAction(true))
        assertEquals("Clear chat Incognito", incognitoChatAction(false))
        assertEquals(listOf(10L, 20L), incognitoTargets(thread, show = false, updated = mapOf(10L to true, 30L to true)))
        assertEquals(emptyList(), incognitoTargets(Thread("mail", conversationId = 1), show = true))
    }

    @Test
    fun onlyPendingReceiptsInTheVisibleIncognitoChatsAppearInTheBar() {
        val pending = ChatFeatures(incognito = true, showInIncognito = true, readReceipts = true,
            receiptMode = "never", receiptBanner = true, receiptPending = true)
        val features = mapOf(
            1L to pending,
            2L to pending.copy(showInIncognito = false),
            3L to pending.copy(receiptPending = false),
            4L to pending.copy(receiptBanner = false),
            5L to pending.copy(receiptMode = "normal"),
            6L to pending,
            7L to pending.copy(readReceipts = false),
            8L to pending.copy(incognito = false),
        )
        assertEquals(listOf(1L, 2L), incognitoReceiptTargets(listOf(1, 2, 3, 4, 5, 7, 8, 1), features::getValue))
    }

    @Test
    fun scopedConversationAndHubActionsUseTheExactWire() = runTest {
        val core = RecordingCore()
        val api = Api(core)
        api.setChatIncognito(92, show = true, profileId = "work")
        api.threads(HubFilter(accountIds = listOf("signal:work"), profileId = "work"), limit = 40)
        api.markReadOnOpen(92)
        api.sendReceiptNow(92)

        assertEquals(listOf("chat.set_incognito", "hub.threads", "channel.mark_read", "channel.send_receipt"),
            core.calls.map { it.first })
        assertEquals(buildJsonObject {
            put("conversation_id", 92); put("show", true); put("profile_id", "work")
        }, core.calls[0].second)
        assertEquals(buildJsonObject {
            put("limit", 40); put("account_ids", strings(listOf("signal:work"))); put("profile_id", "work")
        }, core.calls[1].second)
        assertEquals(buildJsonObject { put("conversation_id", 92); put("auto", true) }, core.calls[2].second)
        assertEquals(buildJsonObject { put("conversation_id", 92) }, core.calls[3].second)
    }

    @Test
    fun globalIncognitoDoesNotChangeHubOrSearchRequests() = runTest {
        val core = RecordingCore()
        val api = Api(core)
        val rail = HubFilter(networks = listOf("signal"), accountIds = listOf("signal:work"))
        suspend fun browse() {
            api.threads(rail.copy(profileId = "work"))
            api.searchQuery("Alice", "hub", profileId = "work", rail = rail)
        }
        browse()
        api.setPrivacy(incognito = true)
        browse()

        assertEquals(core.calls.take(2), core.calls.takeLast(2))
        assertEquals("settings.set_privacy" to buildJsonObject { put("incognito", true) }, core.calls[2])
        val params = core.calls.last().second
        assertEquals(JsonPrimitive("work"), params["profile_id"])
        assertEquals(JsonPrimitive(true), params["live"])
        assertEquals(railJson(rail), params["rail"])
        assertTrue(rail.canBrowseContacts())
    }

    @Test
    fun switchesSaveOnlyTheirOwnSettingAndIgnoreLegacyModes() = runTest {
        val core = RecordingCore()
        val api = Api(core)
        api.setPrivacy(suppressReadReceipts = false)
        api.setPrivacy(suppressTypingIndicators = false)
        api.setPrivacy(banner = false)
        assertEquals(listOf("suppress_read_receipts", "suppress_typing_indicators", "receipt_banner"),
            core.calls.map { it.second.keys.single() })
        assertTrue(core.calls.all { it.first == "settings.set_privacy" && it.second.values.single() == JsonPrimitive(false) })

        val old = privacyOf(buildJsonObject {
            put("receipt_mode", "manual")
            put("network_receipt_modes", buildJsonObject { put("signal", "normal") })
        })
        assertTrue(old.suppressReadReceipts)
        assertTrue(old.suppressTypingIndicators)
        assertTrue(old.banner)
        assertFalse(old.incognito)
    }

    private class RecordingCore : CoreClient {
        override val events = MutableSharedFlow<JsonObject>()
        val calls = mutableListOf<Pair<String, JsonObject>>()
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return when (method) {
                "hub.threads" -> JsonArray(emptyList())
                "search.query" -> JsonObject(emptyMap())
                else -> JsonNull
            }
        }
    }
}
