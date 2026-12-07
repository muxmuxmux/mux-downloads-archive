package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals

class GroupSenderTest {
    @Test
    fun batchesUniqueIncomingChatSenders() {
        val items = listOf(
            Item(1, senderIdentityId = 11),
            Item(2, senderIdentityId = 11),
            Item(3, senderIdentityId = 12, fromMe = true),
            Item(4, senderIdentityId = 13, kind = "email"),
            Item(5),
            Item(6, senderIdentityId = 14, kind = "pending"),
            Item(7, senderIdentityId = 15, payload = buildJsonObject { put("fi.mau.whatsapp.undecryptable", true) }),
        )
        assertEquals(setOf(11L), groupSenderIds(items))
    }

    @Test
    fun avatarBadgeUsesTheMessageRouteAndAccountFallback() {
        val item = Item(1, accountId = "telegram:fixture")
        assertEquals("whatsapp", groupSenderNetwork(item, "whatsapp"))
        assertEquals("telegram", groupSenderNetwork(item, ""))
        assertEquals("", groupSenderNetwork(Item(2), null))
    }
}
