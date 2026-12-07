package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull

class ApprovalPolicyTest {
    @Test
    fun readLocalAndPhoneAreAllowedAndTheRestAsksByDefault() {
        for (g in approvalGroups) assertEquals(if (g.id in setOf("read", "local", "phone")) "allow" else "ask", approvalDecision(emptyMap(), g.id), g.id)
        assertEquals("never", approvalDecision(mapOf("send" to "never"), "send"))
        // An unknown stored value falls back to the default.
        assertEquals("ask", approvalDecision(mapOf("send" to "sometimes"), "send"))
    }

    @Test
    fun cardsNameTheirGroup() {
        assertEquals("Always allow send messages and replies", alwaysAllowLabel("send"))
        assertEquals("Always allow delete", alwaysAllowLabel("delete"))
        assertNull(alwaysAllowLabel(""))
    }

    @Test
    fun mcpClientsAreNeverOfferedPhoneTools() {
        assertFalse(mcpApprovalGroups.any { it.id == "phone" })
        assertEquals(approvalGroups.size - 1, mcpApprovalGroups.size)
    }
}
