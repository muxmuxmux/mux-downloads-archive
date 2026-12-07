package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.IntSize
import kotlin.test.Test
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

/** Jumbo emoji are drawn large and still fit a bubble's width (views.md "Jumbo emoji"). */
@OptIn(ExperimentalComposeUiApi::class)
class JumboEmojiOffscreenTest {
    private fun measure(text: String): IntSize {
        val parts = assertNotNull(jumboEmoji(text))
        var size: IntSize? = null
        val scene = ImageComposeScene(600, 400, Density(1f)) {
            MaterialTheme { JumboEmojiRow(null, parts, Modifier.onSizeChanged { size = it }) }
        }
        try {
            scene.render(0).close()
        } finally {
            scene.close()
        }
        return assertNotNull(size)
    }

    @Test
    fun oneEmojiIsTallerThanSixAndSixFitABubble() {
        val one = measure("😀")
        val six = measure("😀😀😀😀😀😀")
        assertTrue(one.height >= 56, "one emoji is ${one.height}px tall")
        assertTrue(six.height < one.height, "six emoji (${six.height}px) are smaller than one (${one.height}px)")
        assertTrue(six.width <= 300, "six emoji are ${six.width}px wide, wider than a bubble")
    }
}
