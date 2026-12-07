package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject

import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class McpServerTest {
    @Test
    fun activityLogAcceptsAnEmptyLegacyAuditAndShowsMetadataOnly() = runTest {
        val core = object : CoreClient by FakeCore() {
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                assertEquals("mcp.audit", method)
                return JsonNull
            }
        }
        assertTrue(Api(core).mcpAudit().isEmpty())
        val call = McpAuditEntry(event = "call", tool = "mux_list_chats", outcome = "ok", itemCount = 2)
        assertEquals("Tool call · mux_list_chats", call.activityTitle())
        assertEquals("Yesterday · Fixture client · Succeeded · 2 items",
            call.activityDetails("Fixture client", "Yesterday"))
        assertEquals("Authentication failed", McpAuditEntry(event = "auth_failure").activityTitle())
    }

    @Test
    fun configAndGrantUseCoreFieldNames() {
        // MostJson omits defaults; Core reads a missing field as its default (off, foreground, port 47630).
        val cfg = MostJson.encodeToJsonElement(McpConfig(enabled = true, lan = true, `interface` = "wlan0", lanAddress = "192.168.1.20",
            availability = "background", port = 47631)).jsonObject
        assertEquals(setOf("enabled", "lan", "interface", "lan_address", "availability", "port"), cfg.keys)
        val grant = MostJson.encodeToJsonElement(McpGrant(profiles = listOf("global"), allAccounts = true, scopes = listOf("chats"))).jsonObject
        assertTrue("all_accounts" in grant.keys && "scopes" in grant.keys && "profiles" in grant.keys)
    }

    @Test
    fun connectionProtocolDefaultsToHttpsAndHttpSurvivesStatusCopy() {
        val legacy = MostJson.decodeFromJsonElement<McpStatus>(MostJson.parseToJsonElement("{}"))
        assertEquals("https", legacy.config.scheme)
        val status = MostJson.decodeFromJsonElement<McpStatus>(MostJson.parseToJsonElement("""{"scheme":"http"}"""))
        val updated = MostJson.encodeToJsonElement(status.config.copy(enabled = true)).jsonObject
        assertEquals(MostJson.parseToJsonElement("\"http\""), updated["scheme"])
    }

    @Test
    fun legacyMcpProposalChoicesDisplayAsDenied() {
        assertFalse(mcpGroupAllowed(mapOf("read" to "ask"), "read"))
        assertFalse(mcpGroupAllowed(emptyMap(), "send"))
        assertTrue(mcpGroupAllowed(emptyMap(), "read"))
        assertTrue(mcpGroupAllowed(mapOf("send" to "allow"), "send"))
        assertFalse(mcpGroupAllowed(mapOf("phone" to "allow"), "phone"))
    }

    @Test
    fun entriesAndProposalsDecodeFromCore() {
        val raw = MostJson.parseToJsonElement("""{"id":7,"client_id":"abc","time":"2026-12-01T10:00:00Z","kind":"proposal",
            "proposal":{"operation_id":"op_1","tool":"mux_send_message","state":"pending","summary":"Send to Alice",
            "detail":{"to":"Alice"},"expires":"2026-12-01T10:10:00Z"},"status":"pending"}""")
        val e = MostJson.decodeFromJsonElement<McpEntry>(raw)
        assertEquals("op_1", e.proposal?.operationId)
        assertTrue(e.proposal!!.open())
        assertEquals("Proposal pending: Send to Alice", mcpEntryLine(e))
        val err = MostJson.decodeFromJsonElement<McpEntry>(MostJson.parseToJsonElement(
            """{"id":8,"kind":"response","tool":"mux_list_messages","error":{"class":"not_found","message":"no such chat"}}"""))
        assertEquals("← mux_list_messages: not_found", mcpEntryLine(err))
    }

    @Test
    fun clientRowsSayStateAndGrant() {
        val g = McpGrant(profiles = listOf("global"), accounts = listOf("signal:a"), scopes = listOf("chats", "messages", "chat.send"))
        assertEquals("Chats, Messages · 1 action · 1 account", mcpGrantSummary(g))
        assertEquals("No data", mcpGrantSummary(McpGrant(allAccounts = true)))
        assertEquals("Revoked", mcpClientSubtitle(McpClient("1", revoked = true, connected = true)))
        assertEquals("Connected", mcpClientSubtitle(McpClient("1", connected = true)))
        assertEquals("Not connected yet", mcpClientSubtitle(McpClient("1")))
    }

    @Test
    fun clientConfigKeepsTheCredentialOutOfTheUrl() {
        val cfg = mcpClientConfig("https://127.0.0.1:47630/mcp")
        assertTrue(cfg.contains("\${MUX_MCP_TOKEN}"))
        assertFalse(cfg.substringAfter("\"url\"").substringBefore(",").contains("token", ignoreCase = true))
    }

    @Test
    fun grantEditorOffersOnlyMuxScopes() {
        for ((s, _) in mcpReadScopes + mcpActionScopes) assertFalse(s.startsWith("phone"), s)
    }
}
