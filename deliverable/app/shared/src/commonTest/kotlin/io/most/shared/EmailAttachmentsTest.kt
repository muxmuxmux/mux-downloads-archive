package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class EmailAttachmentsTest {
    @Test
    fun fileTypeLabels() {
        assertEquals("PDF", fileTypeLabel("invoice.pdf", "application/pdf"))
        assertEquals("XLSX", fileTypeLabel("Budget 2026.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"))
        assertEquals("PNG", fileTypeLabel("", "image/png"))
        assertEquals("FILE", fileTypeLabel("README", ""))
    }

    @Test
    fun draftRecipientsSplit() {
        assertEquals(listOf("a@x.com", "b@y.com", "c@z.com"), splitAddresses("a@x.com, b@y.com;c@z.com "))
        assertEquals(emptyList(), splitAddresses("  "))
    }
}
