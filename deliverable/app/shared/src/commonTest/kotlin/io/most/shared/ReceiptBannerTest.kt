package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** The receipts banner's Send read receipt says whether the receipt went out (views.md "Message bubbles"). */
class ReceiptBannerTest {
    @Test
    fun aSentReceiptSaysSo() = runTest {
        val core = FakeCore()
        val o = sendReceipts(Api(core), listOf(7L))
        assertTrue(o.ok)
        assertEquals("Read receipt sent", o.text)
        assertEquals(listOf(7L), core.receipts)
    }

    @Test
    fun aFailureShowsTheCoresError() = runTest {
        val core = FakeCore()
        core.receiptErrors[7L] = "the account is not connected"
        val o = sendReceipts(Api(core), listOf(7L))
        assertFalse(o.ok)
        assertEquals("Read receipt not sent: the account is not connected", o.text)
    }

    @Test
    fun aPartialSendCountsTheChats() = runTest {
        val core = FakeCore()
        core.receiptErrors[8L] = "no message from them to send a read receipt for"
        val o = sendReceipts(Api(core), listOf(7L, 8L))
        assertFalse(o.ok)
        assertEquals("Read receipt sent to 1 of 2 chats: no message from them to send a read receipt for", o.text)
        assertEquals(listOf(7L), core.receipts)
    }
}
