package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class SignaturesTest {
    private fun s(type: String, label: String = "", state: String = "", linked: Boolean = false) =
        SignatureSuggestion(address = "bob@example.com", type = type, value = "+16135550142", label = label, confidence = 0.92,
            emails = 7, evidence = "From their email signature, seen in 7 emails", state = state, linked = linked)

    @Test
    fun labels() {
        assertEquals("Mobile", signatureLabel(s("phone", "mobile")))
        assertEquals("Fax", signatureLabel(s("phone", "fax")))
        assertEquals("Address", signatureLabel(s("location", "address")))
        assertEquals("LinkedIn", signatureLabel(s("linkedin")))
    }

    @Test
    fun actions() {
        assertEquals(listOf(SignatureAction.Link, SignatureAction.NotRight), signatureActions(s("phone", "mobile")))
        assertEquals(listOf(SignatureAction.NotRight), signatureActions(s("phone", "mobile", linked = true)))
        assertEquals(listOf(SignatureAction.Correct, SignatureAction.NotRight), signatureActions(s("phone", "fax")))
        assertEquals(listOf(SignatureAction.Undo), signatureActions(s("email", state = "accepted", linked = true)))
        assertEquals(listOf(SignatureAction.Correct, SignatureAction.NotRight), signatureActions(s("title")))
    }

    @Test
    fun lines() {
        assertEquals("From their email signature, seen in 7 emails · 92 % sure", signatureEvidence(s("phone")))
        assertEquals("From their email signature, seen in 7 emails · linked", signatureEvidence(s("phone", linked = true)))
        assertEquals("12 people · 3 linked · reading older email", signatureStatusLine(SignatureStatus(senders = 12, linked = 3, backfill = true)))
        assertEquals("Off. Nothing is read; what was read is deleted", signatureStatusLine(SignatureStatus(on = false)))
    }
}
