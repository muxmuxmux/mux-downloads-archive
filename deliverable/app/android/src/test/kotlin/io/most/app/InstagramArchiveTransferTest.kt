package io.most.app

import io.most.shared.AccountExportGuide
import java.net.URI
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class InstagramArchiveTransferTest {
    @Test
    fun browserHeadersAreScopedAndTheTransferRequestsTheWholeFile() {
        val source = AccountExportGuide.Instagram.url
        val signal = ArchiveDownloadSignal(
            url = "https://bigzipfiles.instagram.com/fixture",
            userAgent = "WebView fixture",
            navigationSource = source,
            navigationHeaders = mapOf(
                "accept" to "fixture-accept",
                "Cookie" to "fixture=discard",
                "Range" to "bytes=0-1",
                "Sec-Fetch-Site" to "same-site",
                "Referer" to "$source?private=fixture",
            ),
        )
        val initial = instagramArchiveRequestHeaders(signal, URI(signal.url), first = true)
        assertEquals("WebView fixture", initial["User-Agent"])
        assertEquals("fixture-accept", initial["Accept"])
        assertEquals("same-site", initial["Sec-Fetch-Site"])
        assertEquals("https://accountscenter.instagram.com/", initial["Referer"])
        assertFalse("Cookie" in initial)
        assertFalse("Range" in initial)

        val cdn = instagramArchiveRequestHeaders(signal, URI("https://files.fbcdn.net/fixture"), first = false)
        assertEquals("cross-site", cdn["Sec-Fetch-Site"])
        assertEquals(initial["Referer"], cdn["Referer"])
        assertFalse("Cookie" in cdn)
    }

    @Test
    fun recognizesFixedAuthMarkersWithoutReadingRefreshQueryValues() {
        assertEquals(
            "login" to "checkpoint",
            instagramArchivePageMarkers("""<title>log in</title><meta http-equiv="refresh" content="0; url=/checkpoint/">"""),
        )
        assertEquals(
            "none" to "none",
            instagramArchivePageMarkers("""<title>download</title><meta http-equiv="refresh" content="0; url=/file?next=/checkpoint">"""),
        )
    }

    @Test
    fun facebookReadyArchiveFollowsItsMetaHostsThroughTheBrowserTransfer() {
        val facebook = AccountExportGuide.Facebook
        // Facebook's ready export: a front-host download that redirects to bigzipfiles and then Meta's CDN.
        val hops = listOf("https://www.facebook.com/dyi/download/?fixture=1", "https://bigzipfiles.facebook.com/p/dyi/fixture.zip",
            "https://scontent.xx.fbcdn.net/v/fixture.zip", "https://cdn.fbsbx.com/v/fixture.zip")
        for (hop in hops) assertTrue(hop, isMetaArchiveDelivery(facebook, URI(hop)))
        for (rejected in listOf("https://bigzipfiles.facebook.com.example.com/fixture.zip", "http://bigzipfiles.facebook.com/fixture.zip",
            "https://bigzipfiles.facebook.com:8443/fixture.zip", "https://user@bigzipfiles.facebook.com/fixture.zip",
            "https://bigzipfiles.facebook.com/fixture.zip#part", "https://bigzipfiles.instagram.com/fixture")) {
            assertFalse(rejected, isMetaArchiveDelivery(facebook, URI(rejected)))
        }
        assertFalse(isMetaArchiveDelivery(AccountExportGuide.Instagram, URI(hops[1])))
        assertFalse(isMetaArchiveDelivery(AccountExportGuide.LinkedIn, URI(hops[1])))

        // A download reported off the front hosts, or a tapped file destination, uses the browser transfer.
        assertTrue(usesBrowserDelivery(facebook, ArchiveDownloadSignal(hops[1], "WebView fixture")))
        assertTrue(usesBrowserDelivery(facebook, ArchiveDownloadSignal(hops[0], "WebView fixture", instagramDelivery = true)))
        assertFalse(usesBrowserDelivery(facebook, ArchiveDownloadSignal(hops[0], "WebView fixture")))
        assertFalse(usesBrowserDelivery(AccountExportGuide.LinkedIn, ArchiveDownloadSignal(hops[1], "WebView fixture")))
        assertEquals("sign_in", metaArchiveSignInIssue(facebook))
        assertEquals("instagram_archive_sign_in", metaArchiveSignInIssue(AccountExportGuide.Instagram))
        assertEquals(listOf("facebook_front", "bigzipfiles", "fbcdn", "fbsbx"), hops.map { metaArchiveHostClass(URI(it)) })

        val source = "https://accountscenter.facebook.com/info_and_permissions/dyi/"
        val signal = ArchiveDownloadSignal(hops[0], "WebView fixture", instagramDelivery = true, navigationSource = source,
            navigationHeaders = mapOf("Referer" to "$source?private=fixture"))
        val first = instagramArchiveRequestHeaders(signal, URI(hops[0]), first = true, guide = facebook)
        assertEquals("same-site", first["Sec-Fetch-Site"])
        assertEquals("https://accountscenter.facebook.com/", first["Referer"])
        assertFalse("Cookie" in first)
        val bigzip = instagramArchiveRequestHeaders(signal, URI(hops[1]), first = false, guide = facebook)
        assertEquals("same-site", bigzip["Sec-Fetch-Site"])
        assertEquals("cross-site", instagramArchiveRequestHeaders(signal, URI(hops[2]), first = false, guide = facebook)["Sec-Fetch-Site"])
    }
}
