package io.most.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class LinkedInArchiveHttpTest {
    private val endpoint = "https://www.linkedin.com/mysettings-api/settingsApiArchivedMemberDataDownload/"

    @Test fun recognizesOnlyAnArchiveServerFailure() {
        assertEquals("provider_error", linkedInArchiveHttpIssue(endpoint, 500))
        assertEquals("provider_error", linkedInArchiveHttpIssue(endpoint + "?format=zip", 503))
        assertNull(linkedInArchiveHttpIssue(endpoint, 200))
        assertNull(linkedInArchiveHttpIssue(endpoint, 403))
    }

    @Test fun rejectsUnrelatedSubresourcesAndUntrustedOrigins() {
        for (url in listOf(endpoint.replace("www.linkedin.com", "example.com"),
            endpoint.replace("https:", "http:"), endpoint.replace("/mysettings-api/", "/voyager/api/"),
            endpoint.replace("www.linkedin.com", "user@www.linkedin.com"), "$endpoint#fragment")) {
            assertNull(linkedInArchiveHttpIssue(url, 500))
        }
    }
}
