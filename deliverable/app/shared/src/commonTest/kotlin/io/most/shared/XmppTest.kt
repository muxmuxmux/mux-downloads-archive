package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** XMPP and Bonjour in the UI (xmpp.md): names, and XMPP's Connect code. */
class XmppTest {
    @Test
    fun labels() {
        assertEquals("XMPP", networkLabel("xmpp"))
        assertEquals("Bonjour", networkLabel("bonjour"))
    }

    @Test
    fun xmppCodeIsAnXmppUri() {
        assertEquals("xmpp:alice@example.org", profileLink("xmpp", "", "alice@example.org", ""))
        assertEquals("xmpp:bob@example.net", profileLink("xmpp", "", "", "bob@example.net"))
        // A group's anonymous occupant has no address of its own.
        assertNull(profileLink("xmpp", "", "", "occ:room@conference.example.net/Bob"))
        // Bonjour peers are nearby only; they get no code.
        assertNull(profileLink("bonjour", "", "", "alice@laptop"))
    }
}
