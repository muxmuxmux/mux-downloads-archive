package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.PageSnapshot
import java.time.Instant
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MetaMonthlyExportsTest {
    private val facebook = AccountExportGuide.Facebook
    private val instagram = AccountExportGuide.Instagram
    private val schedule = MetaMonthlySchedule(
        facebook.network, "account", "Alice Example", "provider-profile", "session", true,
        "2026-01-30", "2026-02-28",
    )

    @Test fun calendarWindowIncludesUncoveredDaysAfterDelay() {
        assertNull(schedule.dueRange(LocalDate.parse("2026-02-27")))
        assertEquals(
            MetaExportDateRange(LocalDate.parse("2026-01-31"), LocalDate.parse("2026-02-27")),
            schedule.dueRange(LocalDate.parse("2026-02-28")),
        )
        assertEquals(
            MetaExportDateRange(LocalDate.parse("2026-01-31"), LocalDate.parse("2026-04-03")),
            schedule.dueRange(LocalDate.parse("2026-04-04")),
        )
    }

    @Test fun pendingAttemptCannotSubmitAndReceiptAdvancesExactlyOneWindow() {
        val attempt = MetaMonthlyAttempt("2026-02-27", "2026-02-28", 1_000L)
        val pending = schedule.copy(attempt = attempt)
        assertNull(pending.dueRange(LocalDate.parse("2026-03-01")))
        assertFalse(attempt.acceptsReceipt(LocalDate.parse("2026-02-27")))
        assertFalse(attempt.acceptsReceipt(null))
        assertTrue(attempt.awaitingReceipt(Instant.ofEpochSecond(2_799)))
        assertFalse(attempt.awaitingReceipt(Instant.ofEpochSecond(2_800)))
        val confirmed = pending.confirm(attempt)
        assertEquals("2026-02-27", confirmed.coveredThrough)
        assertEquals("2026-03-28", confirmed.nextRequest)
        assertEquals(MetaRequestedExport("2026-02-28", "2026-01-31", "2026-02-27"), confirmed.lastRequested)
        assertEquals(
            MetaExportDateRange(LocalDate.parse("2026-02-28"), LocalDate.parse("2026-03-27")),
            confirmed.dueRange(LocalDate.parse("2026-03-28")),
        )
    }

    @Test fun completedConsentStaysScheduledAndRecoveryPausesIt() {
        assertTrue(MetaCoreExportStatus("waiting", "").canSubmit)
        assertTrue(MetaCoreExportStatus("complete", "").canSubmit)
        assertFalse(MetaCoreExportStatus("", "").canSubmit)
        assertFalse(MetaCoreExportStatus("complete", "sign_in").canSubmit)
        assertFalse(MetaCoreExportStatus("waiting", "error").canSubmit)
    }

    @Test fun receiptUsesExactProfileFormatAndDateOnProviderPage() {
        val receipt = PageSnapshot(
            url = facebook.url, account = "", text = """
            Export your information
            Current activity
            Requested
            Your information is being prepared for export.
            Alice Example (Facebook)
            Available information
            Export to Device · Once · JSON
            Requested on 2/28/26
            Cancel
            """.trimIndent(), controls = emptyList(),
        )
        assertEquals(LocalDate.parse("2026-02-28"), metaRequestedDate(facebook, "Alice Example", receipt))
        assertNull(metaRequestedDate(facebook, "Bob Example", receipt))
        assertNull(metaRequestedDate(instagram, "Alice Example", receipt))
        assertNull(metaRequestedDate(facebook, "Alice Example", receipt.copy(url = "https://example.com")))
        assertNull(metaRequestedDate(facebook, "Alice Example", receipt.copy(text = receipt.text.replace("JSON", "HTML"))))
        assertNull(metaRequestedDate(facebook, "Alice Example", receipt.copy(text = receipt.text.replace("2/28", "2/30"))))
        assertNull(metaRequestedDate(facebook, "Alice Example", receipt.copy(text = receipt.text + "\nAlice Example (Facebook)")))
    }

    @Test fun sessionRequiresUniqueAuthenticatedProviderProfileAndCanIdentifyRotation() {
        assertNull(metaSession(facebook, "c_user=100; ignored=fixture"))
        assertNull(metaSession(facebook, "c_user=100; c_user=200; xs=fixture"))
        assertNull(metaSession(instagram, "c_user=100; xs=fixture"))
        val initial = metaSession(facebook, "c_user=100; xs=fixture")
        val rotated = metaSession(facebook, "xs=second-fixture; c_user=100")
        assertNotNull(initial)
        assertEquals(initial?.profile, rotated?.profile)
        assertNotEquals(initial?.session, rotated?.session)
        assertNotEquals(initial?.profile, metaSession(facebook, "c_user=200; xs=fixture")?.profile)
        assertNotEquals(initial?.profile, metaSession(instagram, "ds_user_id=100; sessionid=fixture")?.profile)
    }
}
