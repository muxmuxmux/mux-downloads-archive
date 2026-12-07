package io.most.app

import io.most.shared.AccountExportGuide
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ProviderDestinationDiagnosticTest {
    private val instagram = exportPolicy(AccountExportGuide.Instagram)
    private val facebook = exportPolicy(AccountExportGuide.Facebook)

    @Test fun nonOriginClassesKeepTheirExistingLabelsWithoutOriginDetails() {
        val cases = mapOf(
            "about:blank" to ProviderDestinationDiagnostic.AboutBlank,
            "about:other" to ProviderDestinationDiagnostic.About,
            "blob:https://accountscenter.facebook.com/private-value" to ProviderDestinationDiagnostic.Blob,
            "data:text/plain,private-value" to ProviderDestinationDiagnostic.Data,
            "intent://private-value" to ProviderDestinationDiagnostic.Intent,
            "http://accountscenter.facebook.com/private-value" to ProviderDestinationDiagnostic.NonHttps,
            "https://private-value@accountscenter.facebook.com/" to ProviderDestinationDiagnostic.HttpsUserInfo,
            "https://accountscenter.facebook.com@unknown.example/" to ProviderDestinationDiagnostic.HttpsUserInfo,
            "https://scontent-fixture.fbcdn.net:8443/private-value" to ProviderDestinationDiagnostic.HttpsPort,
            "https://accountscenter.instagram.com/private-value" to ProviderDestinationDiagnostic.Allowed,
            "https://INSTAGRAM.COM:443/private-value" to ProviderDestinationDiagnostic.Allowed,
            "not a url private-value" to ProviderDestinationDiagnostic.Malformed,
            "https://[invalid]/private-value" to ProviderDestinationDiagnostic.Malformed,
            "https://fbcdn\u3002net/private-value" to ProviderDestinationDiagnostic.Malformed,
        )
        cases.forEach { (input, expected) ->
            assertEquals(ProviderDestinationLabel(expected), providerDestinationDiagnostic(input, instagram))
        }
        assertTrue(instagram.allows("https://accountscenter.instagram.com/info_and_permissions"))
        assertTrue(facebook.allows("https://accountscenter.facebook.com/info_and_permissions"))
    }

    @Test fun rejectedHostsUseOnlyExactPublicNamesAndDnsLabelBoundaries() {
        val cases = mapOf(
            "https://ACCOUNTScenter.facebook.com:443/private-value" to ProviderOriginFamily.FacebookAccountsCenter,
            "https://fbcdn.net/private-value" to ProviderOriginFamily.MetaFbcdn,
            "https://scontent-fixture.xx.fbcdn.net/private-value" to ProviderOriginFamily.MetaFbcdn,
            "https://scontent-fixture.cdninstagram.com/private-value" to ProviderOriginFamily.MetaInstagramCdn,
            "https://www.fbsbx.com/private-value" to ProviderOriginFamily.MetaFbsbx,
            "https://192.0.2.101/private-value" to ProviderOriginFamily.IpAddress,
            "https://[2001:db8::101]/private-value" to ProviderOriginFamily.IpAddress,
            "https://unknown.example/private-value" to ProviderOriginFamily.Unknown,
            "https://accountscenter.facebook.com.unknown.example/private-value" to ProviderOriginFamily.Unknown,
            "https://else.accountscenter.facebook.com/private-value" to ProviderOriginFamily.Unknown,
            "https://accountscenter.facebook.com./private-value" to ProviderOriginFamily.Unknown,
            "https://cdninstagram.com.unknown.example/private-value" to ProviderOriginFamily.Unknown,
            "https://unrelated-fbcdn.net/private-value" to ProviderOriginFamily.Unknown,
        )
        for ((input, family) in cases) {
            assertFalse(instagram.allows(input))
            assertEquals(ProviderDestinationLabel(ProviderDestinationDiagnostic.HttpsOrigin, family),
                providerDestinationDiagnostic(input, instagram))
        }
        val instagramCenter = "https://accountscenter.instagram.com/info_and_permissions"
        assertFalse(facebook.allows(instagramCenter))
        assertEquals(ProviderDestinationLabel(ProviderDestinationDiagnostic.HttpsOrigin, ProviderOriginFamily.InstagramAccountsCenter),
            providerDestinationDiagnostic(instagramCenter, facebook))
    }

    @Test fun rejectedNavigationAndFilesFormatOnlyFixedFields() {
        val classes = ProviderDestinationDiagnostic.entries.joinToString("|") { it.name }
        val origins = ProviderOriginFamily.entries.joinToString("|") { it.name }
        val browser = Regex("browser destination rejected scope=(Root|Confirmation|Other) class=($classes) " +
            "gesture=(true|false) redirect=(true|false)( origin=($origins))?")
        val file = Regex("file destination rejected class=($classes)( origin=($origins))?")
        val destinations = ProviderDestinationDiagnostic.entries.filter { it != ProviderDestinationDiagnostic.HttpsOrigin }
            .map { ProviderDestinationLabel(it) } + ProviderOriginFamily.entries.map {
            ProviderDestinationLabel(ProviderDestinationDiagnostic.HttpsOrigin, it)
        }
        for (destination in destinations) {
            assertTrue(file.matches(providerRejectedFileDestinationDiagnostic(destination)))
            for (scope in ProviderNavigationDiagnosticScope.entries) for (gesture in listOf(false, true)) {
                for (redirect in listOf(false, true)) {
                    assertTrue(browser.matches(providerRejectedNavigationDiagnostic(scope, destination, gesture, redirect)))
                }
            }
        }
        val origin = providerDestinationDiagnostic(
            "https://private-host-fixture.fbcdn.net/private-path-fixture?ticket=private-query-fixture#private-fragment-fixture",
            instagram,
        )
        assertEquals("browser destination rejected scope=Confirmation class=HttpsOrigin gesture=true redirect=false origin=MetaFbcdn",
            providerRejectedNavigationDiagnostic(ProviderNavigationDiagnosticScope.Confirmation, origin, true, false))
        assertEquals("file destination rejected class=HttpsOrigin origin=MetaFbcdn", providerRejectedFileDestinationDiagnostic(origin))
        assertEquals("browser destination rejected scope=Confirmation class=AboutBlank gesture=true redirect=false",
            providerRejectedNavigationDiagnostic(ProviderNavigationDiagnosticScope.Confirmation,
                ProviderDestinationLabel(ProviderDestinationDiagnostic.AboutBlank), true, false))
    }
}
