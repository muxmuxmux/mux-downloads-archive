package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

// The export guide's wording and an export of many parts (google-photos.md "Setup",
// "Many parts").
class GooglePhotosExportGuideTest {
    private val gb = 1024L * 1024 * 1024

    @Test
    fun setupStepsRecommendZipIn50GbParts() {
        assertEquals(
            listOf(
                "Tap Deselect all.",
                "Select only Google Photos, with All photo albums included.",
                "Tap Next step.",
                "Destination: Send download link via email.",
                "Frequency: Export every month for 1 year (or every 2 months, if that is the only choice).",
                "After the first export: choose Only new and updated items.",
                "File type: .zip. Size: 50 GB.",
                "Tap Create export.",
            ),
            TakeoutSetupSteps,
        )
        assertTrue(TakeoutSetupSteps.none { it.contains("tgz") })
    }

    @Test
    fun signInStepCarriesTheNote() {
        val start = takeoutPanel(TakeoutPanelInput())
        assertEquals("Pick the account that made this export\n$TakeoutSignInNote", start.steps[0].detail)
    }

    private fun part(index: Int, state: String, sidecars: Int = 0) =
        GPhotosPart(name = "takeout-x-${(index + 1).toString().padStart(3, '0')}.zip", exportId = "fake-archive", index = index,
            state = state, bytes = if (state == "done") 50 * gb else 0, size = 50 * gb, sidecars = sidecars)

    @Test
    fun aHundredAndTwentyParts() {
        // 36 parts read, the 37th reading, the rest queued.
        val parts = (0 until 120).map { i -> part(i, if (i < 36) "done" else if (i == 36) "reading" else "queued", sidecars = if (i < 36) 100 else 0) }
        val p = importProgress(parts, total = 120)
        assertTrue(p.label.startsWith("Part 37 of 120 · 1800 of 6000 GB · 3,600 photos"), p.label)
        assertEquals(0.3f, p.fraction!!, 0.001f)

        val panel = takeoutPanel(TakeoutPanelInput(signedIn = true, confirmed = true, total = 120, handed = (0 until 50).toSet(), parts = parts.take(50)))
        assertEquals("50 of 120 handed over", panel.handedLabel)
        assertEquals(50f / 120f, panel.handedFraction!!, 0.001f)

        val n = importNotice(GPhotosStatus(exports = listOf(GPhotosExport(id = "fake-archive", parts = 120, done = 36, expires = 0)), parts = parts))!!
        assertEquals(ImportNoticeKind.Running, n.kind)
        assertTrue(n.text.startsWith("Part 37 of 120"), n.text)
        // One line for the whole export, however many parts.
        assertTrue('\n' !in n.text)
    }

    @Test
    fun partLinksReadInPages() {
        val link = { i: Int -> "https://takeout.google.com/takeout/download?j=fake-job&i=$i" }
        // The first page lists parts 0-49, a later read 50-119 with the first ones again.
        val first = mergePartLinks(emptyList(), (0 until 50).map { it to link(it) })
        val all = mergePartLinks(first, (40 until 120).map { it to link(it) })
        assertEquals((0 until 120).toList(), all.map { it.first })
        assertEquals(link(119), all.last().second)
        // A link without its index goes after the last one known; a link read twice stays once.
        val extra = mergePartLinks(all, listOf(null to "https://takeout.google.com/takeout/download?j=fake-job&x=1", null to link(3)))
        assertEquals(121, extra.size)
        assertEquals(120, extra.last().first)
    }
}
