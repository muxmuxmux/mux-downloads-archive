package io.most.app

import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test

class ProviderProbeTest {
    @Test fun missingCallbackIsUnavailableAndLateReplyCannotResumeIt() = runBlocking {
        var reply: ((String?) -> Unit)? = null
        assertNull(providerProbeValue(20) { reply = it })
        reply!!("late renderer response")
        assertEquals("verified", providerProbeValue(100) { it("verified") })
    }

    @Test fun returnedEmptyDocumentIsDistinctFromMissingCallback() = runBlocking {
        assertEquals("", providerProbeValue(100) { it("") })
        assertEquals("null", providerProbeValue(100) { it("null") })
    }
}
