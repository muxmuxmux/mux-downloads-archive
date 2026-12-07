package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

// Custom emoji and stickers from the chat's network (chat-networks.md "Chat customizations"): an
// image reaction or an <img data-mx-emoticon> shows its image, never its mxc:// URI.

/** Whether a reaction key is an image rather than an emoji. */
fun isImageReactionKey(key: String): Boolean = key.startsWith("mxc://")

/** What stands in for an image reaction until it loads or when it cannot: its shortcode, or ◻. */
fun imageReactionFallback(shortcode: String): String = shortcode.trim().ifBlank { "◻" }

/** Pixels a custom emoji is decoded at: enough for a reaction chip or a line of text. */
private const val EmojiPx = 96

@Composable
private fun rememberEmojiBitmap(api: Api?, uri: String): ImageBitmap? {
    val bitmap by produceState<ImageBitmap?>(null, api, uri) {
        value = if (api == null || !isImageReactionKey(uri)) null
        else try { avatarBitmap(api, uri, EmojiPx) } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    return bitmap
}

/**
 * A custom emoji at [size]: animated when it moves and motion is allowed, else its first frame;
 * [fallback] while it loads or when it cannot be decoded (chat-networks.md "Animated emoji and stickers").
 */
@Composable
fun EmojiImage(api: Api?, uri: String, size: Dp, contentDescription: String, fallback: @Composable () -> Unit) {
    val file by produceState<Pair<String, MotionKind>?>(null, api, uri) {
        value = if (api == null || !isImageReactionKey(uri)) null else try {
            api.mediaPath(uri)?.let { it to motionKindOf("", readFileHeader(it, MotionHeaderBytes)) }
        } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    val motion = rememberMotionAllowed()
    val (path, kind) = file ?: (null to MotionKind.Still)
    when {
        path != null && kind == MotionKind.Lottie -> LottieMedia(path, motion, Modifier.size(size), fallback)
        path != null && motion && kind == MotionKind.AnimatedImage -> AnimatedMedia(path, false, Modifier.size(size))
        path != null && motion && kind == MotionKind.Video -> AnimatedMedia(path, true, Modifier.size(size))
        else -> {
            val bitmap = rememberEmojiBitmap(api, uri)
            if (bitmap != null) Image(bitmap, contentDescription = contentDescription, modifier = Modifier.size(size)) else fallback()
        }
    }
}

/** One reaction: the emoji, or a custom emoji's image at the emoji's size. */
@Composable
fun ReactionGlyph(api: Api?, key: String, shortcode: String = "", fontSize: TextUnit = 18.sp) {
    if (!isImageReactionKey(key)) {
        Text(key, fontSize = fontSize)
        return
    }
    EmojiImage(api, key, (fontSize.value * 1.15f).dp, shortcode.ifBlank { "Custom emoji" }) {
        Text(imageReactionFallback(shortcode), fontSize = if (shortcode.isBlank()) fontSize else fontSize * 0.7f)
    }
}

/** A text label for reactions where images cannot show (a one-line summary). */
fun reactionLabel(r: Reaction): String = if (isImageReactionKey(r.key)) imageReactionFallback(r.shortcode) else r.key

/** One `<img data-mx-emoticon>` of a message's HTML: the text it stands for and its image. */
data class Emoticon(val alt: String, val src: String)

private val imgTag = Regex("<img\\b[^>]*>", RegexOption.IGNORE_CASE)
private fun attr(tag: String, name: String): String? =
    Regex("\\b$name\\s*=\\s*(\"([^\"]*)\"|'([^']*)')", RegexOption.IGNORE_CASE).find(tag)?.let { m ->
        m.groupValues[2].ifEmpty { m.groupValues[3] }
    }

private fun unescapeHtml(s: String): String = s.replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"")
    .replace("&#39;", "'").replace("&#x27;", "'").replace("&amp;", "&")

/** The custom emoji of a message's formatted_body, in order. */
fun emoticonsOf(formattedBody: String): List<Emoticon> = imgTag.findAll(formattedBody).mapNotNull { m ->
    val tag = m.value
    if (!Regex("\\bdata-mx-emoticon\\b", RegexOption.IGNORE_CASE).containsMatchIn(tag)) return@mapNotNull null
    val src = attr(tag, "src")?.let(::unescapeHtml)?.takeIf(::isImageReactionKey) ?: return@mapNotNull null
    val alt = (attr(tag, "alt") ?: attr(tag, "title"))?.let(::unescapeHtml)?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
    Emoticon(alt, src)
}.toList()

/** The custom emoji of an item's payload, or none. */
fun Item.emoticons(): List<Emoticon> {
    val html = ((payload as? JsonObject)?.get("formatted_body") as? JsonPrimitive)?.content ?: return emptyList()
    return if (html.contains("data-mx-emoticon", ignoreCase = true)) emoticonsOf(html) else emptyList()
}

/** Inline content ID of the [i]th emoticon. */
fun emoticonId(i: Int) = "mux-emoticon-$i"

/**
 * [text] with each emoticon's alt text, found in order, replaced by inline content [emoticonId];
 * returns the emoticons placed, in the same order. Links and other annotations outside them stay.
 */
fun withEmoticons(text: AnnotatedString, emoticons: List<Emoticon>): Pair<AnnotatedString, List<Emoticon>> {
    if (emoticons.isEmpty()) return text to emptyList()
    val placed = mutableListOf<Emoticon>()
    val out = buildAnnotatedString {
        var cursor = 0
        for (e in emoticons) {
            val at = text.text.indexOf(e.alt, cursor)
            if (at < 0) continue
            append(text.subSequence(cursor, at))
            appendInlineContent(emoticonId(placed.size), e.alt)
            placed += e
            cursor = at + e.alt.length
        }
        append(text.subSequence(cursor, text.length))
    }
    return out to placed
}

/** The inline images of placed emoticons, at text height. */
@Composable
fun emoticonContent(api: Api, placed: List<Emoticon>): Map<String, InlineTextContent> = remember(api, placed) {
    placed.mapIndexed { i, e ->
        emoticonId(i) to InlineTextContent(Placeholder(1.2.em, 1.2.em, PlaceholderVerticalAlign.TextCenter)) {
            EmojiImage(api, e.src, 24.dp, e.alt) { Text(e.alt) }
        }
    }.toMap()
}

/**
 * The sender name a message carries in its per-message profile (com.beeper.per_message_profile):
 * a Discord server nickname, a webhook's or bot's name. Null without one.
 */
fun Item.perMessageName(): String? = perMessageProfileField("displayname")

/** The picture supplied for this message, kept separately from the sender's profile picture. */
fun Item.perMessageAvatar(): String? = perMessageProfileField("avatar_url")?.takeIf { it.startsWith("mxc://") }

private fun Item.perMessageProfileField(key: String): String? {
    val profile = (payload as? JsonObject)?.get("com.beeper.per_message_profile") as? JsonObject ?: return null
    val field = profile[key] as? JsonPrimitive ?: return null
    return field.takeIf { it.isString }?.contentOrNull?.trim()?.takeIf { it.isNotEmpty() }
}
