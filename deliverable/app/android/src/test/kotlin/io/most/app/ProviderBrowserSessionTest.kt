package io.most.app

import io.most.shared.AccountExportGuide
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ProviderBrowserSessionTest {
    @Test fun officialLoginRedirectsInvalidateCachedVerification() {
        assertTrue(providerBrowserRequiresLogin(AccountExportGuide.LinkedIn, "https://www.linkedin.com/uas/login"))
        assertTrue(providerBrowserRequiresLogin(AccountExportGuide.Facebook, "https://www.facebook.com/login.php"))
        assertTrue(providerBrowserRequiresLogin(AccountExportGuide.Instagram, "https://www.instagram.com/accounts/login/"))
        assertTrue(providerBrowserRequiresLogin(AccountExportGuide.Instagram, "https://www.instagram.com/challenge/fixture"))
    }

    @Test fun exportAndUnrelatedPagesCannotSupplyAFalseLoginClassification() {
        AccountExportGuide.entries.forEach { assertFalse(providerBrowserRequiresLogin(it, it.url)) }
        assertFalse(providerBrowserRequiresLogin(AccountExportGuide.Facebook, "https://example.com/login.php"))
        assertFalse(providerBrowserRequiresLogin(AccountExportGuide.LinkedIn, "https://www.linkedin.com/mypreferences/d/download-my-data"))
    }
}
