package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class DesktopLoginTest {
    @Test
    fun outlookReturnBindsTheMicrosoftRedirectAndState() {
        val start = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize" +
            "?state=fixture&redirect_uri=https%3A%2F%2Flogin.microsoftonline.com%2Fcommon%2Foauth2%2Fnativeclient"
        val base = "https://login.microsoftonline.com/common/oauth2/nativeclient"
        assertEquals(mapOf("code" to "reply", "state" to "fixture"),
            desktopRedirectFields("outlook", start, "$base?code=reply&state=fixture"))
        assertEquals(mapOf("error" to "access_denied", "state" to "fixture"),
            desktopRedirectFields("outlook", start, "$base?error=access_denied&state=fixture"))
        assertNull(desktopRedirectFields("outlook", start, "$base?code=reply&state=other"))
        assertNull(desktopRedirectFields("outlook", start, "$base?code=reply&state=fixture&state=other"))
        assertNull(desktopRedirectFields("outlook", start, "$base/extra?code=reply&state=fixture"))
        assertNull(desktopRedirectFields("outlook", start, "$base?code=reply&error=denied&state=fixture"))
    }

    @Test
    fun matrixReturnBindsTheExactHomeserverPathAndMarker() {
        val start = "https://matrix.example.com/prefix/_matrix/client/v3/login/sso/redirect?" +
            "redirectUrl=https%3A%2F%2Fmatrix.example.com%2Fprefix%2F_matrix%2Fclient%2Fversions%3Fmux%3D1"
        val base = "https://matrix.example.com/prefix/_matrix/client/versions"
        assertEquals(mapOf("login_token" to "fixture"),
            desktopRedirectFields("matrix", start, "$base?mux=1&loginToken=fixture"))
        assertNull(desktopRedirectFields("matrix", start, "$base?loginToken=fixture"))
        assertNull(desktopRedirectFields("matrix", start, "$base?mux=1&loginToken=one&loginToken=two"))
        assertNull(desktopRedirectFields("matrix", start, "$base?mux=1&loginToken=fixture".replace(".com", ".com.example.org")))
    }
}
