package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

// people.md "Connect and add".
class PersonConnectTest {
    @Test
    fun phoneContactsOnlyWhereThereIsAnAddressBook() {
        val options = listOf(ConnectOption(kind = "add", network = "telegram"), ConnectOption(kind = "phone_contact", network = "androidcontacts"))
        assertEquals(listOf("add", "phone_contact"), visibleConnectOptions(options, hasAddressBook = true).map { it.kind })
        assertEquals(listOf("add"), visibleConnectOptions(options, hasAddressBook = false).map { it.kind })
    }

    @Test
    fun confirmationNamesTheNetwork() {
        assertEquals("Add friend — Alice on Discord?",
            connectConfirmTitle(ConnectOption(kind = "add", label = "Add friend", displayName = "Discord"), "Alice Example"))
        assertEquals("Start a chat with Bob on Matrix?",
            connectConfirmTitle(ConnectOption(kind = "start_chat", displayName = "Matrix"), "Bob"))
    }
}
