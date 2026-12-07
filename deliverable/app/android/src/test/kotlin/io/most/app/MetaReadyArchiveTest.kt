package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.PageControl
import io.most.shared.PageSnapshot
import java.net.URI
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

class MetaReadyArchiveTest {
    private val facebook = AccountExportGuide.Facebook
    private val instagram = AccountExportGuide.Instagram
    private val control = PageControl(4, "button", "Download")

    private fun page(guide: AccountExportGuide = facebook, date: String = "") = PageSnapshot(
        controls = listOf(control, PageControl(5, "button", "Create export")),
        url = guide.url,
        dialogOpen = true,
        text = """
            Export your information
            Current activity
            Available downloads
            Alice Example (${guide.provider})
            Available information
            Export to Device · Once · JSON
            $date
            Download
            The download is available for four days.
        """.trimIndent(),
    )

    @Test fun archiveDeliveryAllowsScopedHostsOutsideGeneralBrowsing() {
        val policy = exportPolicy(instagram)
        val delivery = "https://bigzipfiles.instagram.com/fixture-part?synthetic=yes"
        assertTrue(isInstagramArchiveDelivery(URI(delivery)))
        assertFalse(policy.allows(delivery))
        listOf("https://instagram.com/fixture", "https://files.fbcdn.net/fixture",
            "https://files.cdninstagram.com/fixture", "https://bigzipfiles.instagram.com:443/fixture")
            .forEach { assertTrue(isInstagramArchiveDelivery(URI(it))) }
        assertFalse(policy.acceptsSetup("https://bigzipfiles.instagram.com/info_and_permissions/"))
        listOf(
            "https://bigzipfiles.instagram.com.evil.test/fixture",
            "https://bigzipfiles.instagram.com./fixture",
            "https://user@bigzipfiles.instagram.com/fixture",
            "https://bigzipfiles.instagram.com/fixture#",
            "https://bigzipfiles.instagram.com",
            "http://bigzipfiles.instagram.com/fixture",
        ).forEach { assertFalse(isInstagramArchiveDelivery(URI(it))) }
    }

    @Test fun actualReadyCardsVerifyImportWithoutInferringDatesOrTreatingCreateAsDownload() {
        for (guide in listOf(facebook, instagram)) {
            val ready = metaReadyArchive(guide, "Alice Example", page(guide))!!
            assertEquals(control, ready.control)
            assertNull(ready.key)
            assertNull(ready.requested)
            assertNull(metaReadyArchive(guide, "Bob Example", page(guide)))
            assertNull(metaReadyArchive(guide, "Alice Example", page(guide).copy(controls = listOf(control, control.copy(i = 5)))))
        }
        assertNull(metaReadyArchive(facebook, "Alice Example", page().copy(url = "https://facebook.invalid/info_and_permissions/")))
    }

    @Test fun passwordAndCheckpointPreserveTheOriginalOperationAndWrongAccountsAreRejected() {
        val initial = metaReadyArchive(facebook, "Alice Example", page(date = "Requested on 2/28/26"))!!
        assertNotNull(initial.key)
        assertEquals(MetaReadyPage.Password, metaReadyPage(initial, "alice", "alice", null, "password"))
        assertEquals(MetaReadyPage.Checkpoint, metaReadyPage(initial, "alice", "alice", null, "checkpoint"))
        assertEquals(MetaReadyPage.ChangedAccount, metaReadyPage(initial, "alice", "bob", null, "password"))
        assertEquals(MetaReadyPage.Continue, metaReadyPage(initial, "alice", "alice", initial, ""))
        assertEquals(MetaReadyPage.ReadyAgain, metaReadyPage(initial, "alice", "alice", initial, "", returnedFromChallenge = true))
        val other = metaReadyArchive(facebook, "Alice Example", page(date = "Requested on 3/1/26"))!!
        assertEquals(MetaReadyPage.ChangedArchive, metaReadyPage(initial, "alice", "alice", other, ""))
    }
}
