package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class CurrentArchiveScreenTest {
    @Test
    fun emailHeadersShowRecipientsAndOnlyShowBccForSentMail() {
        val participants = listOf(
            ImportedParticipant(1, "Alice", "from", 42),
            ImportedParticipant(2, "Bob", "to", 43),
            ImportedParticipant(3, "", "cc"),
            ImportedParticipant(4, "Casey", "bcc"),
        )
        val received = archivedEmailHeaders(participants, outgoing = false)
        assertEquals(listOf("From", "To", "Cc"), received.map { it.first })
        assertEquals("Unknown participant", received.last().second.single().label)
        assertEquals(43L, received[1].second.single().contactId)
        val sent = archivedEmailHeaders(participants, outgoing = true)
        assertEquals(listOf("From", "To", "Cc", "Bcc"), sent.map { it.first })
        assertEquals("Casey", sent.last().second.single().label)
        assertEquals(emptyList(), archivedEmailHeaders(emptyList(), outgoing = false))
    }
}
