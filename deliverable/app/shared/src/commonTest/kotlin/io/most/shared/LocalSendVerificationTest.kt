package io.most.shared

import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class LocalSendVerificationTest {
    @Test
    fun historicalRequestsHaveTheirOwnReadOnlyPresentation() {
        val oldRequest = Item(id = 1, accountId = "localsend:example", payload = buildJsonObject {
            put("msgtype", "io.mux.localsend.verification-request")
        })
        assertTrue(oldRequest.isHistoricalLocalSendVerification())
        assertTrue(oldRequest.copy(fromMe = true).isHistoricalLocalSendVerification())
        assertFalse(oldRequest.copy(redacted = true).isHistoricalLocalSendVerification())
        assertFalse(oldRequest.copy(accountId = "telegram:example").isHistoricalLocalSendVerification())
    }
}
