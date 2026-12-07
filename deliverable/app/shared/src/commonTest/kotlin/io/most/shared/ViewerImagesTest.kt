package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/** The media viewer's decode sizes (views.md "Media viewer"). */
class ViewerImagesTest {
    @Test
    fun aLargePhotoIsSampledToTheScreenNeverBelowIt() {
        // 8000×6000 on a 1080×2400 phone: shown 1080 wide, decoded at 2000×1500 (sample 4), not 1000.
        val s = fitSampleSize(8000, 6000, 1080, 2400)
        assertEquals(4, s)
        assertTrue(8000 / s >= 1080)
        // A photo smaller than the screen is decoded whole.
        assertEquals(1, fitSampleSize(800, 600, 1080, 2400))
        // Exactly twice the screen: half.
        assertEquals(2, fitSampleSize(2160, 4800, 1080, 2400))
    }

    @Test
    fun theDecodedCopyStaysWithinTheMemoryCap() {
        // A 50 MP picture on a huge view still stays under the cap.
        val s = fitSampleSize(8160, 6120, 20000, 20000)
        assertTrue((8160 / s).toLong() * (6120 / s) <= ViewerMaxPixels)
        assertEquals(4, s)
        val region = SourceRect(0, 0, 8160, 6120)
        assertTrue(cappedSample(region, 1).let { (8160 / it).toLong() * (6120 / it) <= ViewerMaxPixels })
        assertEquals(1, cappedSample(SourceRect(0, 0, 1000, 1000), 1))
    }

    @Test
    fun zoomingPastTheCopyAsksForDetail() {
        val fit = fitScale(8000, 6000, 1080, 2400) // 0.135
        assertFalse(needsDetail(4, fit))           // fitted: the sample-4 copy is sharp enough
        assertTrue(needsDetail(4, fit * 2.5f))     // 2.5× zoom: stretched
        assertFalse(needsDetail(1, fit * 5f))      // already full size: nothing finer
        assertEquals(2, detailSampleSize(fit * 2.5f))
        assertEquals(1, detailSampleSize(fit * 5f))
        assertEquals(1, detailSampleSize(1.5f))
    }

    @Test
    fun theVisibleRegionFollowsZoomAndPan() {
        // 4000×3000 fitted on 1000×750: the whole picture at 1×.
        assertEquals(SourceRect(0, 0, 4000, 3000), visibleSourceRect(4000, 3000, 1000, 750, 1f, 0f, 0f))
        // 2× around the centre: the middle half.
        assertEquals(SourceRect(1000, 750, 3000, 2250), visibleSourceRect(4000, 3000, 1000, 750, 2f, 0f, 0f))
        // Panned right by 500 screen px at 2×: the left half of the picture comes into view.
        val r = assertNotNull(visibleSourceRect(4000, 3000, 1000, 750, 2f, 500f, 0f))
        assertEquals(0, r.left)
        assertEquals(2000, r.right)
        // Grown by a quarter on each side, within the picture.
        assertEquals(SourceRect(500, 375, 3500, 2625), expandRect(SourceRect(1000, 750, 3000, 2250), 0.25f, 4000, 3000))
        assertEquals(SourceRect(0, 0, 2500, 1875), expandRect(SourceRect(0, 0, 2000, 1500), 0.25f, 4000, 3000))
    }

    @Test
    fun exifRotationMapsRegionsToTheStoredPicture() {
        // Stored 4000×3000, rotated 90° to show 3000×4000.
        val info = ViewerImageInfo(4000, 3000, 90)
        assertEquals(3000, info.width)
        assertEquals(4000, info.height)
        assertEquals(SourceRect(0, 0, 4000, 3000), rawRect(SourceRect(0, 0, 3000, 4000), info))
        // The upright top-left corner is the stored bottom-left.
        assertEquals(SourceRect(0, 2000, 1000, 3000), rawRect(SourceRect(0, 0, 1000, 1000), info))
        // 180°: the opposite corner.
        assertEquals(SourceRect(3000, 2000, 4000, 3000), rawRect(SourceRect(0, 0, 1000, 1000), ViewerImageInfo(4000, 3000, 180)))
        // 270°: the upright top-left corner is the stored top-right.
        assertEquals(SourceRect(3000, 0, 4000, 1000), rawRect(SourceRect(0, 0, 1000, 1000), ViewerImageInfo(4000, 3000, 270)))
        assertEquals(SourceRect(5, 6, 7, 8), rawRect(SourceRect(5, 6, 7, 8), ViewerImageInfo(10, 10, 0)))
    }
}
