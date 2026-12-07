package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

// views.md "One-time codes": Not a code and Settings → One-time codes.
class OneTimeCodeRulesTest {
    @Test
    fun parsesDetectionReasonAndChoices() {
        val evt = Json.parseToJsonElement("""
            {"type":"item.added","conversation_id":7,"item":{"id":42},"conversation":{"id":7,"title":"Example"},
             "otp":{"code":"120934","display":"120 934","network":"gmail","expires_at":9,"confidence":"high","score":8,
              "why":"“verification code” right next to it · from no-reply@example.com · score 8",
              "choices":[{"kind":"sender","value":"no-reply@example.com","label":"This sender (no-reply@example.com)"},
                         {"kind":"subject","value":"updated invitation","label":"Emails starting “updated invitation”"}]}}
        """).jsonObject
        val c = oneTimeCodeOf(evt)!!
        assertEquals(8, c.score)
        assertTrue(c.why.startsWith("“verification code”"))
        assertEquals(listOf("sender", "subject"), c.choices.map { it.kind })
        assertEquals("No more codes from emails starting “updated invitation”", otpRuledOutText(c.choices[1]))
    }

    @Test
    fun rulesReadAsTheSettingsListShowsThem() {
        assertEquals("Sender no-reply@example.com", otpRuleText(OtpRule(kind = "sender", value = "no-reply@example.com")))
        assertEquals("Domain example.com", otpRuleText(OtpRule(kind = "domain", value = "example.com")))
        assertEquals("Subject “updated invitation”", otpRuleText(OtpRule(kind = "subject", value = "updated invitation")))
        assertEquals("Chat Alice", otpRuleText(OtpRule(kind = "chat", value = "!abc:most.local", label = "Alice")))
    }

    @Test
    fun correctionReadsChoicesBeforeSavingAnExplicitSelection() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return MostJson.parseToJsonElement(when (method) {
                    "otp.explain" -> """
                        {"text":"Code: 482913","code":{"code":"482913"},"why":"Fictional detection reason",
                         "choices":[{"kind":"domain","value":"example.com","label":"This domain (example.com)"}]}
                    """
                    "otp.rule_add" -> """{"rules":[{"id":1,"kind":"domain","value":"example.com"}]}"""
                    else -> error("Unexpected request $method")
                })
            }
        })
        val itemId = 5101L
        val choices = api.otpCorrectionOptions(itemId)
        assertEquals(listOf("otp.explain"), calls.map { it.first })
        assertEquals(JsonObject(mapOf("item_id" to JsonPrimitive(itemId))), calls.single().second)
        assertNull(choices.ruled)
        val choice = choices.choices.single()
        val previous = OneTimeCodeNotices.withdraw
        var withdrawn: Long? = null
        OneTimeCodeNotices.withdraw = { withdrawn = it }
        try {
            assertTrue(ruleOutCode(api, itemId, choice))
        } finally {
            OneTimeCodeNotices.withdraw = previous
        }
        assertEquals(itemId, withdrawn)
        assertEquals("otp.rule_add" to JsonObject(mapOf("kind" to JsonPrimitive("domain"), "item_id" to JsonPrimitive(itemId))), calls.last())
        assertEquals("No more codes from example.com", otpRuledOutText(choice))
    }

    @Test
    fun decodesAnExistingRuleAndMaskedHistory() {
        val options = MostJson.decodeFromJsonElement<OtpCorrectionOptions>(Json.parseToJsonElement("""
            {"ruled":{"id":3,"kind":"domain","value":"example.com"},
             "choices":[{"kind":"chat","value":"!fixture","label":"This chat (Bob)"}]}
        """))
        assertEquals("domain", options.ruled?.kind)
        assertEquals(1, options.choices.size)
        val ds = MostJson.decodeFromJsonElement<List<OtpDetection>>(Json.parseToJsonElement("""
            [{"id":1,"item_id":5,"conversation_id":7,"network":"gmessages","sender":"Example","masked":"•••• 34","why":"w","score":7,"ts":2}]
        """))
        assertEquals("•••• 34", ds.single().masked)
        assertEquals("w", ds.single().why)
    }

    @Test
    fun notificationCorrectionLeavesTheCurrentScreenAndIgnoresRetiredActions() {
        val existing = Screen.Channel(8, "Bob")
        val stack = BackStack(Screen.Hub, existing)
        assertNull(codeNotificationRequest("otp", 5))
        assertNull(codeNotificationRequest("otp_not", 0))
        assertNull(codeNotificationRequest("otp_not", -1))
        assertNull(codeNotificationRequest(null, 5))

        var correction: Long? = null
        val request = assertNotNull(codeNotificationRequest("otp_not", 5))
        applyNavRequest(stack, request, onCodeCorrection = { correction = it })
        assertEquals(5L, correction)
        assertEquals(listOf(Screen.Hub, existing), stack.screens)

        val tap = assertNotNull(notificationRequest(7, "Alice", null))
        applyNavRequest(stack, tap)
        assertEquals(Screen.Channel(7, "Alice"), stack.top.screen)
    }
}
