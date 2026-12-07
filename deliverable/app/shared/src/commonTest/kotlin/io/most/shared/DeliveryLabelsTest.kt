package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class DeliveryLabelsTest {
    @Test
    fun belowBubbleStatusExistsOnlyForMeaningfulInformation() {
        val incoming = Item(id = 1, conversationId = 2, ts = 3)
        assertNull(messageStatus(incoming, ""))
        assertEquals(MessageStatus("signal", false, null, ""), messageStatus(incoming, "signal"))
        assertEquals(MessageStatus("", true, null, ""), messageStatus(incoming.copy(edited = true), ""))
        assertNull(messageStatus(incoming.copy(edited = true, redacted = true), ""))

        val failed = incoming.copy(fromMe = true, sendStatus = "failed", sendError = "Network unavailable")
        assertEquals(MessageStatus("telegram", false, DeliveryLabel.Failed, "Network unavailable"),
            messageStatus(failed, "telegram"))
        assertEquals(MessageStatus("", false, DeliveryLabel.Retrying, ""), messageStatus(failed.copy(sendStatus = "retrying"), ""))
        val email = failed.copy(kind = "email", sendStatus = "read")
        assertEquals(MessageStatus("gmail", false, DeliveryLabel.Sent, ""), messageStatus(email, "gmail"))
    }

    @Test
    fun labelsOnlyRecordedOutgoingChatStates() {
        val outgoing = Item(1, fromMe = true)
        val expected = mapOf(
            "pending" to DeliveryLabel.Sending,
            "retrying" to DeliveryLabel.Retrying,
            "" to DeliveryLabel.Sent,
            "sent" to DeliveryLabel.Sent,
            "delivered" to DeliveryLabel.Delivered,
            "read" to DeliveryLabel.Seen,
            "failed" to DeliveryLabel.Failed,
            "uncertain" to DeliveryLabel.Unconfirmed,
        )
        for ((state, label) in expected) {
            assertEquals(label, messageDeliveryLabel(outgoing.copy(sendStatus = state)), state)
        }
        assertEquals(DeliveryTone.Quiet, messageDeliveryLabel(outgoing.copy(sendStatus = "read"))?.tone)
        assertEquals(DeliveryTone.Error, messageDeliveryLabel(outgoing.copy(sendStatus = "failed"))?.tone)
        assertNull(messageDeliveryLabel(outgoing.copy(sendStatus = "unknown")))
        assertNull(messageDeliveryLabel(outgoing.copy(fromMe = false, sendStatus = "read")))
    }

    @Test
    fun emailUsesTheSendResultAndBlastsKeepReceiptsPerRoute() {
        val outgoing = Item(1, kind = "email", fromMe = true)
        assertEquals(DeliveryLabel.Sending, messageDeliveryLabel(outgoing.copy(sendStatus = "pending")))
        assertEquals(DeliveryLabel.Sent, messageDeliveryLabel(outgoing.copy(sendStatus = "read")))
        assertEquals(DeliveryLabel.Failed, messageDeliveryLabel(outgoing.copy(sendStatus = "failed")))
        val chat = BroadcastRecipient(id = 1, network = "telegram", status = "sent", itemStatus = "read")
        val mail = BroadcastRecipient(id = 2, network = "gmail", status = "sent", itemStatus = "read")
        assertEquals("Seen", blastRouteStatus(chat))
        assertEquals("Sent", blastRouteStatus(mail))
        assertEquals("Sending", blastRouteStatus(chat.copy(status = "accepted")))
        assertEquals("2 of 2 sent", blastSendStatus(Broadcast(id = 1, total = 2, sent = 2, recipients = listOf(chat, mail))))
    }
}
