package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class CallOptionsTest {
    private fun id(network: String, nativeId: String, phones: List<String> = emptyList(), username: String = "", name: String = "") =
        IdentityInfo(id = 0, network = network, nativeId = nativeId, phones = phones, username = username, displayName = name)

    @Test
    fun phoneNumbersOnceThenAppsInOrder() {
        val opts = callOptions(listOf(
            id("messenger", "100004", name = "Alice Example"),
            id("telegram", "42", username = "alice_example"),
            id("signal", "6f1c-uuid", phones = listOf("+1 514 555 0100")),
            id("whatsapp", "15145550100"),
            id("contacts", "c1", phones = listOf("+15145550100", "+421 900 123 456")),
        ))
        assertEquals(listOf("phone", "phone", "whatsapp", "signal", "telegram", "messenger"), opts.map { it.network })
        assertEquals(listOf("+15145550100", "+421900123456"), opts.filter { it.network == "phone" }.map { it.dial })
        val by = opts.filter { it.network != "phone" }.associateBy { it.network }
        assertEquals("https://wa.me/15145550100", by.getValue("whatsapp").link)
        assertEquals("https://signal.me/#p/+15145550100", by.getValue("signal").link)
        assertEquals("https://t.me/alice_example", by.getValue("telegram").link)
        assertEquals("@alice_example", by.getValue("telegram").handle)
        assertEquals("https://www.messenger.com/t/100004", by.getValue("messenger").link)
        assertEquals("Alice Example", by.getValue("messenger").handle)
        // An app option only opens the chat; only the dialer gets a number, and it never dials.
        assertTrue(opts.filter { it.network != "phone" }.all { it.dial.isEmpty() })
    }

    @Test
    fun nothingToCallGivesNoOptions() {
        assertEquals(emptyList(), callOptions(emptyList()))
        // A WhatsApp LID, a Signal UUID without a number, and an email are not callable.
        assertEquals(emptyList(), callOptions(listOf(
            id("whatsapp", "lid-123456789"),
            id("signal", "6f1c-uuid"),
            id("email", "a@example.com"),
        )))
    }

    @Test
    fun otherNetworksOpenTheChatToCall() {
        val chats = listOf(
            OpenInAppEntry("Open in Discord", "discord", "https://discord.com/channels/@me/1200000000000000000"),
            OpenInAppEntry("Open in X", "x", "https://x.com/messages/1000-2000"),
            OpenInAppEntry("Open in LinkedIn", "linkedin", "https://www.linkedin.com/messaging/thread/2-abc/"),
        )
        val opts = callOptions(listOf(
            id("instagram", "17840000", username = "alice.example"),
            id("matrix", "@alice:example.org"),
            id("slack", "t0001-u0001"),
            id("linkedin", "ACoAA1"),
            id("googlechat", "1100000000"),
        ), chatLinks = chats)
        assertEquals(listOf("instagram", "matrix", "slack", "discord", "x"), opts.map { it.network })
        val by = opts.associateBy { it.network }
        assertEquals("https://ig.me/m/alice.example", by.getValue("instagram").link)
        assertEquals("https://matrix.to/#/@alice:example.org", by.getValue("matrix").link)
        assertEquals("slack://user?team=T0001&id=U0001", by.getValue("slack").link)
        assertEquals("https://discord.com/channels/@me/1200000000000000000", by.getValue("discord").link)
        assertTrue(opts.all { it.handle == OpenChatToCall }, "each says it only opens the chat")
    }

    @Test
    fun telegramFallsBackToNumberThenUserId() {
        assertEquals("https://t.me/+421900123456",
            callOptions(listOf(id("telegram", "42", phones = listOf("+421900123456")))).single { it.network == "telegram" }.link)
        assertEquals("tg://openmessage?user_id=42", callOptions(listOf(id("telegram", "42"))).single().link)
    }

    @Test
    fun theChannelsNetworkComesFirst() {
        val ids = listOf(id("contacts", "c1", phones = listOf("+15145550100")), id("telegram", "42", username = "alice_example"))
        assertEquals(listOf("telegram", "phone"), callOptions(ids, preferNetwork = "telegram").map { it.network })
        assertEquals(listOf("phone", "telegram"), callOptions(ids, preferNetwork = "gmessages").map { it.network })
    }

    @Test
    fun sameAppLinkListsOnce() {
        val opts = callOptions(listOf(id("whatsapp", "15145550100"), id("whatsapp", "lid-9", phones = listOf("+15145550100"))))
        assertEquals(1, opts.count { it.network == "whatsapp" })
        assertEquals(1, opts.count { it.network == "phone" })
    }
}
