package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class PersonMultiSubmitTest {
    private val sent = PersonMultiDraft(listOf("fixture-signal", "fixture-telegram"), "hi", "", null)

    @Test
    fun submittingClearsTheComposerBeforeTheRequestReturns() {
        assertEquals(PersonComposerFields("", ""), clearSubmittedPersonMulti("hi ", "", sent))
        val mailed = sent.copy(subject = "Plans")
        assertEquals(PersonComposerFields("", ""), clearSubmittedPersonMulti("hi", "Plans", mailed))
        // A subject kept for a later email stays when no email route was selected.
        assertEquals(PersonComposerFields("", "Plans"), clearSubmittedPersonMulti("hi", "Plans", sent))
        // Text the submission does not hold stays.
        assertEquals(PersonComposerFields("hi there", ""), clearSubmittedPersonMulti("hi there", "", sent))
    }

    @Test
    fun anUnconfirmedRequestReturnsOnlyToAnUntouchedComposer() {
        assertEquals(PersonComposerFields("hi", ""), restoreUnsentPersonMulti("", "", sent))
        assertEquals(PersonComposerFields("hi", "Later"), restoreUnsentPersonMulti("", "Later", sent))
        val mailed = sent.copy(subject = "Plans")
        assertEquals(PersonComposerFields("hi", "Plans"), restoreUnsentPersonMulti("", "", mailed))
        assertNull(restoreUnsentPersonMulti("typed since", "", sent))
        assertNull(restoreUnsentPersonMulti("", "Other", mailed))
        // Restored text makes the same submission, so Send again reuses its request ID.
        val operation = personMultiOperation(null, sent)
        val restored = restoreUnsentPersonMulti("", "", sent)!!
        assertEquals(operation, personMultiOperation(operation, sent.copy(text = restored.body.trim())))
    }

    @Test
    fun transportErrorsShowAShortCause() {
        val raw = "the device is not reachable: Post \"https://192.0.2.10:53317/api/localsend/v2/prepare-upload\": " +
            "dial tcp 192.0.2.10:53317: connect: connection refused"
        assertEquals(LocalSendUnreachable, messageSendError("localsend", raw))
        assertEquals(LocalSendUnreachable, messageSendError("", raw))
        assertEquals("Couldn’t send this message", messageSendError("signal", "Post \"https://example.com/v1\": EOF"))
        assertEquals("Declined on Laptop", messageSendError("localsend", "Declined on Laptop"))
        assertEquals("", messageSendError("localsend", ""))
    }
}
