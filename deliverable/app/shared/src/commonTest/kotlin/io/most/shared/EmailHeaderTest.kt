package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class EmailHeaderTest {
    @Test
    fun addressesIncludeOnlyPresentRecipientsAndStoredOutgoingBcc() {
        val email = EmailPayload(
            subject = "Picnic",
            from = EmailAddress("Alice", "alice@example.com"),
            to = listOf(EmailAddress(addr = "to@example.com")),
            cc = listOf(EmailAddress(addr = "bob@example.com")),
        )
        val item = Item(1)
        val bcc = listOf(EmailAddress("Carol", "carol@example.com"))
        assertEquals(
            listOf("From", "To", "Cc"),
            emailHeaderAddresses(item, email, bcc).map { it.first },
        )
        assertEquals(
            "Bcc" to bcc,
            emailHeaderAddresses(item.copy(fromMe = true), email, bcc).last(),
        )
        assertEquals(
            listOf("From" to listOf(EmailAddress(name = "Alice"))),
            emailHeaderAddresses(item.copy(senderName = "Alice"), EmailPayload(), emptyList()),
        )
    }
}
