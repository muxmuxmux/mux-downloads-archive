package io.most.shared

import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals

class LicencesTest {
    @Test
    fun versionLineHasNameBuildAndCommit() {
        assertEquals("0.1.0 (build 1, 802c6d9)", AppBuildInfo("0.1.0", 1, "802c6d9").line)
        assertEquals("0.1.0 (build 7)", AppBuildInfo("0.1.0", 7, null).line)
    }

    @Test
    fun decodesTheGeneratedFormat() {
        val json = """{"app":{"license":"GNU AGPL-3.0","text":0,"source":"https://github.com/muxmuxmux/mux/releases"},
            "groups":[{"id":"go","title":"Go modules in the core","summary":"Compiled into libmost.so"}],
            "components":[{"g":"go","n":"maunium.net/go/mautrix","v":"v0.33.0","l":"MPL-2.0","u":"https://github.com/mautrix/go","t":[1]},
              {"g":"data","n":"GeoNames gazetteer","l":"CC-BY-4.0","t":[],"note":"Data © GeoNames contributors."}],
            "texts":["AGPL","MPL"]}"""
        val list = Json { ignoreUnknownKeys = true }.decodeFromString<LicenceList>(json)
        assertEquals(2, list.components.size)
        assertEquals("MPL", list.texts[list.components[0].texts.single()])
        assertEquals("", list.components[1].version)
        assertEquals("AGPL", list.texts[list.app.text])
    }
}
