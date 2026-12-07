package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

class DeveloperSettingsTest {
    @Test
    fun updatesAppearOnlyAfterDeviceOptInAndKeepDismissals() = runTest {
        val flag = DeveloperFlag.WhatsNew
        var value: String? = null
        val api = Api(object : CoreClient {
            override val events = MutableSharedFlow<JsonObject>()
            override suspend fun call(method: String, params: JsonObject) = when (method) {
                "prefs.get" -> buildJsonObject { value?.let { put(flag.key, it) } }
                "prefs.set" -> {
                    assertEquals(flag.key, params.getValue("key").jsonPrimitive.content)
                    value = params.getValue("value").jsonPrimitive.content
                    JsonNull
                }
                else -> error("Unexpected method $method")
            }
        })
        val checklist = QaChecklist(
            """{"buildId":"developer-test","items":[
                {"id":"first","description":"First fixture update","destination":"inbox"},
                {"id":"second","description":"Second fixture update","destination":"calendar"}]}""",
            null,
        ) {}
        val flags = DeveloperFlags()
        assertNull(flags.whatsNew(checklist))
        flags.load(api)
        assertTrue(flags.loaded)
        assertNull(flags.whatsNew(checklist))
        flags.set(api, flag, true)
        assertSame(checklist, flags.whatsNew(checklist))
        checklist.dismiss("first")

        val restarted = DeveloperFlags().also { it.load(api) }
        assertEquals(listOf("second"), restarted.whatsNew(checklist)?.pending?.map { it.id })
        restarted.set(api, flag, false)
        assertNull(restarted.whatsNew(checklist))
        assertEquals(listOf("second"), checklist.pending.map { it.id })
        assertNull(DeveloperFlags().also { it.load(api) }.whatsNew(checklist))

        value = "true"
        assertNull(DeveloperFlags().also { it.load(api) }.whatsNew(checklist))
    }
}
