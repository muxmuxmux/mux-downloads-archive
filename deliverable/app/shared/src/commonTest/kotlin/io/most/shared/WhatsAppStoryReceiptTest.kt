package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class WhatsAppStoryReceiptTest {
    @Test
    fun storedGlobalOrStoryIncognitoIsPrivateEvenWithChatReceiptsEnabled() {
        assertFalse(privacyOf(null).storiesPrivate)
        assertTrue(privacyOf(buildJsonObject {
            put("incognito", true)
            put("suppress_read_receipts", false)
        }).storiesPrivate)
        assertTrue(privacyOf(buildJsonObject { put("story_incognito", true) }).storiesPrivate)
    }

    @Test
    fun automaticReceiptCarriesTheActiveViewerProfile() = runTest {
        var method = ""
        var received = JsonObject(emptyMap())
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(name: String, params: JsonObject): JsonObject {
                method = name
                received = params
                return buildJsonObject { put("outcome", "withheld") }
            }
        })
        assertEquals(WhatsAppStoryReceiptState.Withheld,
            api.markWhatsAppStorySeen("wa:fixture-post", "fixture-profile", automatic = true, activeProfile = "fixture-profile"))
        assertEquals("graph.story.seen", method)
        assertEquals(buildJsonObject {
            put("key", "wa:fixture-post")
            put("profile_id", "fixture-profile")
            put("active_profile_id", "fixture-profile")
            put("automatic", true)
        }, received)
    }

    @Test
    fun exactStoryAndProfileUseTruthfulOneAttemptOutcomes() = runTest {
        val cases = mapOf(
            "submitted" to WhatsAppStoryReceiptState.Submitted,
            "submitted_privately" to WhatsAppStoryReceiptState.SubmittedPrivately,
            "unavailable" to WhatsAppStoryReceiptState.Unavailable,
            "disconnected" to WhatsAppStoryReceiptState.Disconnected,
            "privacy_unavailable" to WhatsAppStoryReceiptState.PrivacyUnavailable,
            "unconfirmed" to WhatsAppStoryReceiptState.Unconfirmed,
            "unknown" to WhatsAppStoryReceiptState.Unconfirmed,
        )
        for ((outcome, expected) in cases) {
            var calls = 0
            val api = Api(object : CoreClient {
                override val events = MutableSharedFlow<JsonObject>()
                override suspend fun call(method: String, params: JsonObject): JsonObject {
                    calls++
                    assertEquals("graph.story.seen", method)
                    assertEquals(buildJsonObject {
                        put("key", "wa:fixture-post")
                        put("profile_id", "fixture-profile")
                    }, params)
                    return buildJsonObject { put("outcome", outcome) }
                }
            })
            assertEquals(expected, api.markWhatsAppStorySeen("wa:fixture-post", "fixture-profile"))
            assertEquals(1, calls)
        }
        assertTrue(WhatsAppStoryReceiptState.SubmittedPrivately.message.startsWith("Read receipts are off"))
        assertFalse(WhatsAppStoryReceiptState.Submitted.message.contains("Marked seen"))
        assertFalse(WhatsAppStoryReceiptState.Sending.canSubmit)
        assertFalse(WhatsAppStoryReceiptState.Unconfirmed.canSubmit)
        assertTrue(WhatsAppStoryReceiptState.Disconnected.canSubmit)
        assertTrue(WhatsAppStoryReceiptState.PrivacyUnavailable.canSubmit)
    }
}
