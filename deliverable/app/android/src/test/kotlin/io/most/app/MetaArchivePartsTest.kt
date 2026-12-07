package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.MostJson
import io.most.shared.PageControl
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MetaArchivePartsTest {
    private val facebook = AccountExportGuide.Facebook
    private fun page() = MetaArchivePartsPage(
        url = "https://accountscenter.facebook.com/info_and_permissions/dyi/",
        ownerName = "Alice Example",
        parts = listOf(
            MetaArchivePart(1, 2, "1.42 GB", PageControl(3, "button", "Download")),
            MetaArchivePart(2, 2, "2.33 GB", PageControl(4, "button", "Download")),
        ),
    )
    private fun verify(p: MetaArchivePartsPage) = verifiedMetaArchiveParts(p, facebook, "Alice Example")

    @Test fun completeNumberedCollectionRetainsDistinctControlsAndProviderSizes() {
        val p = page()
        assertEquals(p, verify(p))
        val encoded = MostJson.encodeToString(MetaArchivePartsPage.serializer(), p)
        assertEquals(p, decodeMetaArchiveParts(JsonPrimitive(encoded).toString(), facebook, "Alice Example"))
        assertEquals(2, decodeMetaArchivePartGesture(
            """{"page":$encoded,"part_index":2}""", facebook, "Alice Example",
        )?.partIndex)
        assertNull(decodeMetaArchivePartGesture("""{"page":$encoded,"part_index":3}""", facebook, "Alice Example"))
        assertNotNull(verify(p.copy(parts = p.parts.map { it.copy(control = it.control.copy(disabled = true)) })))
    }

    @Test fun rejectsMissingDuplicateReorderedAndInconsistentParts() {
        val p = page()
        assertNull(verify(p.copy(parts = p.parts.take(1))))
        assertNull(verify(p.copy(parts = listOf(p.parts[0], p.parts[0]))))
        assertNull(verify(p.copy(parts = p.parts.reversed())))
        assertNull(verify(p.copy(parts = p.parts.map { it.copy(total = 3) })))
        assertNull(verify(p.copy(parts = p.parts.map { it.copy(control = it.control.copy(i = 3)) })))
        assertNull(verify(p.copy(parts = emptyList())))
    }

    @Test fun rejectsWrongProfileOriginAndAmbiguousLabels() {
        val p = page()
        assertNull(verifiedMetaArchiveParts(p, facebook, "Bob Example"))
        assertNull(verify(p.copy(url = "https://accountscenter.facebook.invalid/info_and_permissions/dyi/")))
        assertNull(verify(p.copy(url = "http://accountscenter.facebook.com/info_and_permissions/dyi/")))
        assertNull(verify(p.copy(url = "https://accountscenter.facebook.com/unrelated/")))
        assertNull(verifiedMetaArchiveParts(p, AccountExportGuide.Instagram, "Alice Example"))
        assertNull(verifiedMetaArchiveParts(p, AccountExportGuide.LinkedIn, "Alice Example"))
        for (size in listOf("unknown", "-1 GB", "1 GB remaining", "1.2 MB Download")) {
            assertNull(verify(p.copy(parts = p.parts.map { it.copy(sizeLabel = size) })))
        }
        assertNull(verify(p.copy(parts = p.parts.map { it.copy(control = it.control.copy(label = "Download all")) })))
        assertNull(verify(p.copy(parts = p.parts.map { it.copy(control = it.control.copy(role = "submit")) })))
    }

    @Test fun rerenderCanChangeControlsButNotFileCollectionEvidence() {
        val p = page()
        val rerender = p.copy(parts = p.parts.map { it.copy(control = it.control.copy(i = it.control.i + 10)) })
        assertTrue(p.sameCollection(rerender))
        assertFalse(p.sameCollection(p.copy(parts = p.parts.map { it.copy(sizeLabel = "3 GB") })))
        assertFalse(p.sameCollection(p.copy(ownerName = "Bob Example")))
        assertFalse(p.sameCollection(p.copy(account = "Account: another")))
        assertFalse(p.sameCollection(p.copy(url = p.url + "other")))
    }

    @Test fun disabledFileCanBeListedButCannotBeStartedOrReportedAsGesture() {
        val p = page().let { it.copy(parts = it.parts.map { part -> part.copy(control = part.control.copy(disabled = true)) }) }
        assertNotNull(verify(p))
        assertEquals("false", MetaArchiveParts.clickScript(exportPolicy(facebook), p, 1))
        assertEquals("false", MetaArchiveParts.clickScript(exportPolicy(facebook), page().copy(url = "https://facebook.invalid/"), 1))
        val encoded = MostJson.encodeToString(MetaArchivePartsPage.serializer(), p)
        assertNull(decodeMetaArchivePartGesture("""{"page":$encoded,"part_index":1}""", facebook, "Alice Example"))
    }

    @Test fun trustedPartTapRequiresSynchronousNativePermissionAndInvalidListsAreDenied() {
        val script = MetaArchiveParts.manualGestureScript(exportPolicy(facebook), "Alice Example", "fixture-token")
        assertTrue(script.contains("if(!filePage)return;"))
        assertTrue(script.contains("line(e.innerText)==='Download your files'"))
        assertTrue(script.contains("var allowed=false;"))
        assertTrue(script.contains("page&&part?JSON.stringify({page:page,part_index:part.index}):'{}'"))
        assertTrue(script.contains("allowed=!!(page&&part&&response==='allow');"))
        assertTrue(script.contains("if(!allowed){event.preventDefault();event.stopImmediatePropagation();}"))
        assertTrue(script.indexOf("if(!filePage)return;") < script.indexOf("var allowed=false;"))
        assertTrue(script.indexOf("window.prompt(token,") < script.indexOf("event.preventDefault()"))
    }

}
