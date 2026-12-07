package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class OpenInAppTest {
    @Test
    fun oneEntryPerNetworkWithALink() {
        val entries = openInAppEntries(listOf(
            OpenInAppSource("whatsapp", "whatsapp:1", 300, "https://wa.me/15550001111"),
            OpenInAppSource("telegram", "telegram:1", 200, "https://t.me/alice_example"),
            OpenInAppSource("messenger", "messenger:1", 100, "https://www.messenger.com/t/100000000000001"),
            OpenInAppSource("instagram", "instagram:1", 50, "https://ig.me/m/alice.example"),
            OpenInAppSource("gmail", "gmail:a@example.com", 400, "https://mail.google.com/mail/u/a@example.com/#all/17979cfe362a0001"),
            // No link: Signal without a number, Outlook, a plain contact card.
            OpenInAppSource("signal", "signal:1", 500, ""),
            OpenInAppSource("outlook", "outlook:b@example.com", 450, ""),
            OpenInAppSource("androidcontacts", "contacts", 600, ""),
        ))
        assertEquals(listOf("Open in Gmail", "Open in WhatsApp", "Open in Telegram", "Open in Messenger", "Open in Instagram"),
            entries.map { it.label })
        assertEquals("https://t.me/alice_example", entries.single { it.network == "telegram" }.url)
    }

    @Test
    fun theMostRecentConversationOfANetworkWins() {
        val entries = openInAppEntries(listOf(
            OpenInAppSource("gmail", "gmail:a", 100, "https://mail.google.com/mail/u/a/#all/1"),
            OpenInAppSource("gmail", "gmail:a", 300, "https://mail.google.com/mail/u/a/#all/3"),
            OpenInAppSource("gmail", "gmail:a", 200, ""),
        ))
        assertEquals(listOf(OpenInAppEntry("Open in Gmail", "gmail", "https://mail.google.com/mail/u/a/#all/3")), entries)
    }

    @Test
    fun severalAccountsOnANetworkNameTheirAccount() {
        val labels = mapOf("whatsapp:1" to "+1 555…", "whatsapp:2" to "Work")
        val entries = openInAppEntries(listOf(
            OpenInAppSource("whatsapp", "whatsapp:1", 200, "https://wa.me/15550001111"),
            OpenInAppSource("whatsapp", "whatsapp:2", 100, "https://wa.me/15550002222"),
            OpenInAppSource("telegram", "telegram:1", 50, "tg://user?id=42"),
        )) { _, id -> labels[id] }
        assertEquals(listOf("Open in WhatsApp · +1 555…", "Open in WhatsApp · Work", "Open in Telegram"), entries.map { it.label })
    }

    @Test
    fun theSameLinkListsOnce() {
        val entries = openInAppEntries(listOf(
            OpenInAppSource("whatsapp", "whatsapp:1", 200, "https://wa.me/15550001111"),
            OpenInAppSource("whatsapp", "whatsapp:2", 100, "https://wa.me/15550001111"),
        ))
        assertEquals(listOf("Open in WhatsApp"), entries.map { it.label })
    }

    @Test
    fun noLinksNoEntries() {
        assertEquals(emptyList(), openInAppEntries(listOf(OpenInAppSource("signal", "signal:1", 1, ""))))
        assertEquals(emptyList(), openInAppEntries(emptyList()))
    }
}
