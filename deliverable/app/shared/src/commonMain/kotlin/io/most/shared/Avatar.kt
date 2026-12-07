package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/**
 * Decoded thumbnails by media source and size, so lazy lists reuse frames when rows scroll away.
 */
private object MediaThumbnailCache {
    private const val MAX = 300
    private val mutex = Mutex()
    private val images = LinkedHashMap<String, ImageBitmap>(64, 0.75f, true)

    suspend fun get(key: String, decode: suspend () -> ImageBitmap?): ImageBitmap? {
        mutex.withLock { images[key]?.let { return it } }
        val image = decode() ?: return null
        mutex.withLock {
            images[key] = image
            if (images.size > MAX) images.remove(images.keys.first())
        }
        return image
    }
}

/** A person's decoded picture, from the same cache the round avatars use; null with no picture. */
suspend fun avatarBitmap(api: Api, uri: String, px: Int): ImageBitmap? =
    if (uri.isBlank()) null else MediaThumbnailCache.get("image:$px:$uri") {
        api.mediaPath(uri)?.let { decodeImageFile(it, px) }
    }

internal suspend fun localVideoThumbnail(path: String, px: Int): ImageBitmap? =
    MediaThumbnailCache.get("video:$px:$path") { decodeVideoFrame(path, px) }

/**
 * Whether [title] is a phone number: only digits, spaces, `+`, `-`, `(`, `)` and `.`, with at least
 * 7 digits. A short code such as "69877" is not one (views.md "Hub list", letter avatar).
 */
fun isPhoneTitle(title: String): Boolean {
    var digits = 0
    for (c in title) {
        when {
            c in '0'..'9' -> digits++
            c.isWhitespace() || c in "+-().\u2010\u2011\u2012\u2013" -> {}
            else -> return false
        }
    }
    return digits >= 7
}

/**
 * The text a letter avatar shows: a phone number's last 3 digits, else the title's first letter or
 * digit, upper-cased, else "?".
 */
fun avatarLetter(name: String): String =
    if (isPhoneTitle(name)) name.filter { it in '0'..'9' }.takeLast(3)
    else name.firstOrNull { it.isLetterOrDigit() }?.uppercase() ?: "?"

/**
 * The font size of a letter avatar's [text] on a circle [size] across, in the circle's unit: size / 2.4
 * for one character; three digits get size / 4.2 so they fit inside the circle.
 */
fun avatarTextSize(size: Float, text: String): Float = if (text.length > 1) size / 4.2f else size / 2.4f

/**
 * A round avatar: the picture the network provides when there is one, otherwise the letter avatar
 * ([avatarLetter]): the title's first letter, or a phone number's last 3 digits. Its badge shows the
 * network's icon, or the network cluster when [networks] has more than one network (views.md "Network branding", "Avatar badges"); an empty network shows no badge.
 */
@Composable
fun Avatar(title: String, network: String, avatarUri: String = "", api: Api? = null, size: Int = 44,
    networks: List<String> = emptyList(), preview: ImageBitmap? = null) {
    val image by key(api, avatarUri) {
        produceState<ImageBitmap?>(null) {
            value = if (api != null) avatarBitmap(api, avatarUri, size * 3) else null
        }
    }
    // Not clipped, so badges past the circle's edge stay whole.
    Box {
        Box(
            Modifier.size(size.dp).clip(CircleShape).background(MaterialTheme.colorScheme.secondaryContainer),
            contentAlignment = Alignment.Center,
        ) {
            val img = image ?: preview
            if (img != null) {
                Image(img, contentDescription = title, contentScale = ContentScale.Crop, modifier = Modifier.size(size.dp))
            } else {
                val letter = avatarLetter(title)
                Text(letter, fontSize = avatarTextSize(size.toFloat(), letter).sp, fontWeight = FontWeight.Bold, maxLines = 1, softWrap = false)
            }
        }
        AvatarBadges(if (networks.filter { it.isNotBlank() }.distinct().size > 1) networks else listOf(network), size)
    }
}
