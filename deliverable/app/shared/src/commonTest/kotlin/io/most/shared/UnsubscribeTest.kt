package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Records the unsubscribe call the app makes. */
private class UnsubCore : CoreClient {
    val calls = mutableListOf<Pair<String, JsonObject>>()
    override val events: SharedFlow<JsonObject> = MutableSharedFlow()
    override suspend fun call(method: String, params: JsonObject): JsonElement {
        calls += method to params
        return buildJsonObject { }
    }
}

class UnsubscribeTest {
    private val news = UnsubSender(address = "digest@news.example.com", name = "Weekly News", domain = "example.com",
        method = "one_click", account = "me@example.com")

    @Test
    fun confirmationNamesTheDomainAndTheAccount() {
        assertEquals("mux will ask example.com to stop sending you these emails.", unsubscribeConfirmText(news))
        assertEquals("mux will ask example.com to stop sending you these emails. This sends an email from me@example.com.",
            unsubscribeConfirmText(news.copy(method = "mailto")))
        assertTrue(unsubscribeConfirmText(news.copy(method = "browser")).endsWith("example.com's unsubscribe page opens in the browser."))
    }

    @Test
    fun statusLine() {
        val now = 1_795_000_000_000L
        assertNull(unsubscribeStatusText(news, now))
        val day = calendarDate(now - 86_400_000L, now)
        val done = news.copy(unsubscribed = Unsubscribed(news.address, method = "one_click", ts = now - 86_400_000L))
        assertEquals("Unsubscribed on $day", unsubscribeStatusText(done, now))
        assertEquals("Unsubscribed on $day · muted", unsubscribeStatusText(done.copy(unsubscribed = done.unsubscribed!!.copy(muted = true)), now))
        assertEquals("Still receiving after unsubscribing on $day", unsubscribeStatusText(done.copy(stillReceiving = true), now))
    }

    @Test
    fun bulkSummary() {
        val list = listOf(
            news,
            UnsubSender(address = "owner@lists.example.org", name = "List", method = "mailto", account = "me@example.com"),
            UnsubSender(address = "hello@store.example.net", method = "browser"),
        )
        assertEquals("Weekly News, List, hello@store.example.net. 1 by one-click request. 1 by sending an email from me@example.com. " +
            "1 need their web page, which is not opened here; open it from their thread.", bulkUnsubscribeText(list))
        assertEquals("Unsubscribed from 2 senders, 1 failed, 1 need their web page",
            unsubscribeRunMessage(UnsubRun(listOf(UnsubResult(status = "done"), UnsubResult(status = "done"), UnsubResult(status = "failed"),
                UnsubResult(status = "skipped")), done = 2, failed = 1)))
    }

    @Test
    fun runIsAlwaysConfirmed() = runTest {
        val core = UnsubCore()
        Api(core).unsubscribe(listOf(5L), archive = true, mute = false, bulk = true)
        val (method, params) = core.calls.single()
        assertEquals("email.unsubscribe", method)
        assertEquals(JsonPrimitive(true), params["confirmed"])
        assertEquals(JsonPrimitive(true), params["archive"])
        assertEquals(JsonPrimitive(true), params["bulk"])
    }
}
