package io.most.shared

import androidx.compose.ui.graphics.Color
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Chat customizations from the chat's network (chat-networks.md "Chat customizations"). */
class ChatCustomizationTest {
    private fun features(c: ChatCustomization?, allowed: List<String> = emptyList()) =
        ChatFeatures(react = true, allowedReactions = allowed, customization = c)

    @Test
    fun decodesTheCoresCustomization() {
        val f = MostJson.decodeFromString(ChatFeatures.serializer(), """{"react":true,"customization":{"theme":{"colors":["#112233","#445566"],
            "bubble_color":"#0084FF","label":"Ocean"},"use_network_theme":false,"quick_reaction":"🔥","nicknames":{"7":"Al"}}}""")
        val c = assertNotNull(f.customization)
        assertEquals(listOf("#112233", "#445566"), c.theme?.colors)
        assertEquals("#0084FF", c.theme?.bubbleColor)
        assertEquals("🔥", c.quickReaction)
        assertEquals("Al", f.nicknameOf(7))
        assertNull(f.nicknameOf(8))
        assertNull(f.networkTheme(), "the user turned the chat's theme off")
        assertNull(MostJson.decodeFromString(ChatFeatures.serializer(), """{"react":true}""").customization)
    }

    @Test
    fun chatsQuickReactionTakesThumbsUpsPlace() {
        assertEquals(QuickReactions, quickReactionsFor(features(null)))
        assertEquals(listOf("🔥", "❤️", "😂", "😮", "😢", "🙏"), quickReactionsFor(features(ChatCustomization(quickReaction = "🔥"))))
        assertEquals(listOf("😂", "❤️", "😮", "😢", "🙏"), quickReactionsFor(features(ChatCustomization(quickReaction = "😂"))),
            "an emoji already in the row is not repeated")
        assertEquals(listOf("🔥", "❤️"), quickReactionsFor(features(ChatCustomization(quickReaction = "🔥"), allowed = listOf("❤️", "🔥"))))
    }

    @Test
    fun themedTextKeepsContrast() {
        for (hex in listOf("#0084FF", "#FFD400", "#808080", "#000000", "#FFFFFF", "#FF5CA1")) {
            val (bubble, text) = assertNotNull(themedOwnBubble(CustomizationTheme(bubbleColor = hex)))
            assertTrue(contrastRatio(bubble, text) >= MinTextContrast, "$hex bubble text")
            for ((surface, onSurface) in listOf(Color.White to Color(0xFF1C1B1F), Color(0xFF141218) to Color(0xFFE6E0E9))) {
                val washes = assertNotNull(themeBackdrop(CustomizationTheme(colors = listOf(hex)), surface, onSurface))
                assertTrue(washes.all { contrastRatio(it, onSurface) >= MinTextContrast }, "$hex wash")
            }
        }
        val low = themedOwnBubble(CustomizationTheme(bubbleColor = "#0084FF", outgoingTextColor = "#1177FF"))
        assertEquals(Color.Black, low?.second, "a theme text colour below 4.5:1 gives way to black or white")
        assertNull(themedOwnBubble(null))
    }
}
