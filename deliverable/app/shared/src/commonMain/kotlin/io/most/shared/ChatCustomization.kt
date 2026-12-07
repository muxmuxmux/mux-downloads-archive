package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.luminance
import kotlinx.serialization.Serializable

// Chat customizations from the chat's network (chat-networks.md "Chat customizations"): the theme
// washes the chat's background and colours own bubbles, the quick reaction leads the reaction row,
// and nicknames name members in that chat.

/** A chat's theme; colours are #RRGGBB, [colors] top to bottom. */
@Serializable
data class CustomizationTheme(
    val colors: List<String> = emptyList(),
    val bubbleColor: String = "",
    val incomingTextColor: String = "",
    val outgoingTextColor: String = "",
    val label: String = "",
)

/** What the chat's network customized, with the conversation's features. */
@Serializable
data class ChatCustomization(
    val theme: CustomizationTheme? = null,
    val useNetworkTheme: Boolean = true,
    val quickReaction: String = "",
    /** Identity ID to the nickname set in this chat. */
    val nicknames: Map<Long, String> = emptyMap(),
)

/** The chat preference that turns the network's theme off ("off"). */
const val NetworkThemePref = "network_theme"

/** Minimum contrast for text on a themed surface (WCAG AA for body text). */
const val MinTextContrast = 4.5

/** The theme to draw, or null when the chat has none or the user turned it off. */
fun ChatFeatures.networkTheme(): CustomizationTheme? =
    customization?.takeIf { it.useNetworkTheme }?.theme?.takeIf { it.colors.isNotEmpty() || it.bubbleColor.isNotBlank() }

/** The nickname set in this chat for a member, if any. */
fun ChatFeatures.nicknameOf(identityId: Long?): String? =
    identityId?.let { customization?.nicknames?.get(it) }?.takeIf { it.isNotBlank() }

/**
 * The quick-reaction row: the chat's own quick reaction takes 👍's place, without repeating an
 * emoji already in the row (views.md "Message actions"); a chat's allowed list filters it.
 */
fun quickReactionsFor(features: ChatFeatures): List<String> {
    val own = features.customization?.quickReaction?.trim().orEmpty()
    val row = if (own.isEmpty()) QuickReactions else listOf(own) + QuickReactions.drop(1).filter { it != own }
    return if (features.allowedReactions.isEmpty()) row else row.filter { it in features.allowedReactions }
}

/** WCAG contrast ratio of two opaque colours. */
fun contrastRatio(a: Color, b: Color): Double {
    val la = a.luminance().toDouble() + 0.05
    val lb = b.luminance().toDouble() + 0.05
    return if (la > lb) la / lb else lb / la
}

/** Black or white, whichever reads better on [background]; always at least 4.5:1 on an opaque colour. */
fun readableTextOn(background: Color): Color =
    if (contrastRatio(Color.Black, background) >= contrastRatio(Color.White, background)) Color.Black else Color.White

/**
 * A light wash of [color] over [surface]: the strongest of a few washes at which [text] still has
 * [MinTextContrast] against it, or the plain surface.
 */
fun themeWash(color: Color, surface: Color, text: Color): Color {
    for (alpha in floatArrayOf(0.22f, 0.16f, 0.1f, 0.05f)) {
        val washed = color.copy(alpha = alpha).compositeOver(surface)
        if (contrastRatio(text, washed) >= MinTextContrast) return washed
    }
    return surface
}

/** The background washes of a theme, top to bottom, or null without one. */
fun themeBackdrop(theme: CustomizationTheme, surface: Color, text: Color): List<Color>? {
    val colors = theme.colors.mapNotNull(::parseHexColor).ifEmpty { listOfNotNull(parseHexColor(theme.bubbleColor)) }
    return colors.takeIf { it.isNotEmpty() }?.map { themeWash(it, surface, text) }
}

/** Own bubbles' colour and its text colour under a theme, or null to keep mux's own. */
fun themedOwnBubble(theme: CustomizationTheme?): Pair<Color, Color>? {
    val bubble = theme?.let { parseHexColor(it.bubbleColor) ?: it.colors.lastOrNull()?.let(::parseHexColor) } ?: return null
    val preferred = parseHexColor(theme.outgoingTextColor)?.takeIf { contrastRatio(it, bubble) >= MinTextContrast }
    return bubble to (preferred ?: readableTextOn(bubble))
}

/** The chat's theme behind its timeline (views.md "Chat menu"), or nothing without one. */
@Composable
fun Modifier.chatThemeBackground(features: ChatFeatures): Modifier {
    val theme = features.networkTheme() ?: return this
    val washes = themeBackdrop(theme, MaterialTheme.colorScheme.background, MaterialTheme.colorScheme.onBackground) ?: return this
    return if (washes.size == 1) background(washes[0]) else background(Brush.verticalGradient(washes))
}

/** The chat menu's **Use network theme** check item, for a chat whose network sent a theme. */
@Composable
fun NetworkThemeMenuItem(features: ChatFeatures, onToggle: (Boolean) -> Unit) {
    val custom = features.customization ?: return
    if (custom.theme == null) return
    DropdownMenuItem(leadingIcon = menuCheck(custom.useNetworkTheme), text = { Text("Use network theme") },
        onClick = { onToggle(!custom.useNetworkTheme) })
}

/** Tells the core the user opened a direct chat, so it may read the chat's theme from the network. */
suspend fun Api.openedChatLook(conversationId: Long) {
    client.call("conversation.opened_look", kotlinx.serialization.json.buildJsonObject {
        put("conversation_id", kotlinx.serialization.json.JsonPrimitive(conversationId))
    })
}
