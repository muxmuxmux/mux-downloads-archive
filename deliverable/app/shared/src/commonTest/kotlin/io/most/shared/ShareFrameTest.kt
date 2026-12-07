package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** Sharing a picture's frame and branding, and the map's blobs of faces (graph.md). */
class ShareFrameTest {
    private val viewW = 1080f
    private val viewH = 1900f
    private val margin = 48f
    private val top = 132f
    private val bottom = 252f

    /** The frame starts square, as wide as the view allows, centred above the controls. */
    @Test
    fun frameStartsSquare() {
        val f = ShareFrameGeometry.initial(viewW, viewH, margin, top, bottom)
        assertEquals(f.width, f.height)
        assertEquals(viewW - 2 * margin, f.width)
        assertEquals(viewW / 2, f.centerX)
        assertEquals((top + viewH - bottom) / 2, f.top + f.height / 2)
        // Landscape: the height limits the square.
        val wide = ShareFrameGeometry.initial(1900f, 1000f, margin, top, bottom)
        assertEquals(1000f - top - bottom, wide.width)
        assertEquals(wide.width, wide.height)
    }

    /**
     * Dragging either edge moves both, so the frame stays centred; its height stays within a third
     * of its width and the space available.
     */
    @Test
    fun frameResizesSymmetrically() {
        val f = ShareFrameGeometry.initial(viewW, viewH, margin, top, bottom)
        val centre = f.top + f.height / 2
        fun centred(r: FrameRect) = assertEquals(centre, r.top + r.height / 2, 0.01f)
        // Top handle up 100: both edges move out 100.
        val taller = ShareFrameGeometry.dragEdge(f, topEdge = true, dy = -100f, viewH, top, bottom)
        assertEquals(f.height + 200f, taller.height, 0.01f)
        assertEquals(f.bottom + 100f, taller.bottom, 0.01f)
        assertEquals(f.width, taller.width)
        centred(taller)
        // Bottom handle down 50: the same, from the other edge.
        val down = ShareFrameGeometry.dragEdge(f, topEdge = false, dy = 50f, viewH, top, bottom)
        assertEquals(f.top - 50f, down.top, 0.01f)
        centred(down)
        // Bottom handle up shrinks from both edges.
        val shorter = ShareFrameGeometry.dragEdge(f, topEdge = false, dy = -100f, viewH, top, bottom)
        assertEquals(f.height - 200f, shorter.height, 0.01f)
        centred(shorter)
        // Limits: the space available (the nearer of the two reserves), and a third of the width.
        val maxed = ShareFrameGeometry.dragEdge(f, topEdge = true, dy = -5000f, viewH, top, bottom)
        assertEquals(2 * minOf(centre - top, viewH - bottom - centre), maxed.height, 0.01f)
        assertTrue(maxed.top >= top - 0.01f && maxed.bottom <= viewH - bottom + 0.01f)
        centred(maxed)
        val squashed = ShareFrameGeometry.dragEdge(f, topEdge = true, dy = 5000f, viewH, top, bottom)
        assertEquals(f.width / 3, squashed.height, 0.01f)
        centred(squashed)
    }

    /** The Names chip: checked shows names; names are only ever hidden while framing with it off. */
    @Test
    fun namesToggle() {
        val s = ShareState()
        assertTrue(s.showNames)
        assertTrue(!s.namesHidden)
        s.start()
        assertTrue(!s.namesHidden, "names show by default while framing")
        s.toggleNames()
        assertTrue(!s.showNames && s.namesHidden)
        s.stop()
        assertTrue(!s.namesHidden, "the live page shows names again after framing")
        s.start()
        assertTrue(s.namesHidden, "the choice is kept for the next framing")
        s.toggleNames()
        assertTrue(s.showNames && !s.namesHidden)
    }

    /** The export is exactly the framed pixels, inside the view, drawn up to twice as large. */
    @Test
    fun frameToCrop() {
        val f = FrameRect(48.4f, 300.6f, 983.2f, 655.0f)
        val c = exportCrop(f, viewW, viewH)
        assertEquals(PixelCrop(48, 301, 984, 655), c)
        // A frame past the view's edge is cut to the view.
        assertEquals(PixelCrop(0, 1800, 100, 100), exportCrop(FrameRect(-20f, 1800f, 120f, 300f), viewW, viewH))
        assertEquals(2f, exportScale(PixelCrop(0, 0, 984, 655)))
        assertEquals(1f, exportScale(PixelCrop(0, 0, 3000, 1000)))
        assertEquals(2048f / 1400f, exportScale(PixelCrop(0, 0, 1400, 700)), 1e-4f)
    }

    /** The mark and wordmark sit in the bottom right corner, inside the picture, the wordmark rightmost. */
    @Test
    fun brandingBottomRight() {
        for ((w, h) in listOf(1968f to 1310f, 600f to 300f, 4000f to 4000f)) {
            val textW = 120f; val textH = brandMarkSize(w, h) * 0.7f
            val b = brandLayout(w, h, textW, textH)
            val mark = brandMarkSize(w, h)
            assertTrue(mark in 32f..160f)
            assertEquals(mark, b.mark.width, 0.01f)
            // Bottom right: the wordmark ends half a mark from the right edge, the mark half a mark above the bottom.
            assertEquals(w - mark / 2, b.textLeft + textW, 0.01f)
            assertEquals(h - mark / 2, b.mark.bottom, 0.01f)
            assertTrue(b.mark.right <= b.textLeft, "mark left of the wordmark")
            assertTrue(b.mark.left > w / 2 && b.mark.top > h / 2, "in the bottom right quarter")
            assertTrue(b.textTop >= b.mark.top && b.textTop + textH <= b.mark.bottom + 0.01f, "wordmark centred on the mark")
        }
        assertEquals("mux", ShareBrand.Wordmark)
    }
}
