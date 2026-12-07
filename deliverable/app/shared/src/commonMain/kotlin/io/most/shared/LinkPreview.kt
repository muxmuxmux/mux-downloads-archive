package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// Link preview cards (views.md "Attachments and emoji", chat-networks.md "Link previews").

/** One link's preview. [imageMxc] is a picture the bridge stored; [imageUrl] one on the web. */
data class LinkCard(
    val url: String,
    val title: String = "",
    val description: String = "",
    val site: String = "",
    val imageMxc: String = "",
    val imageUrl: String = "",
    val youtubeId: String? = null,
)

private fun JsonObject.str(key: String) = (this[key] as? JsonPrimitive)?.content.orEmpty()

/** The previews the network sent with a message (`com.beeper.linkpreviews`, MSC4095). */
fun networkPreviews(item: Item): List<LinkCard> {
    val list = (item.payload as? JsonObject)?.get("com.beeper.linkpreviews") as? JsonArray ?: return emptyList()
    return list.mapNotNull { e ->
        val o = e as? JsonObject ?: return@mapNotNull null
        val url = o.str("matched_url").ifBlank { o.str("og:url") }
        if (url.isBlank()) return@mapNotNull null
        val image = o.str("og:image")
        LinkCard(url, o.str("og:title"), o.str("og:description"), o.str("og:site_name"),
            imageMxc = image.takeIf { it.startsWith("mxc://") }.orEmpty(), youtubeId = youtubeId(url))
    }
}

/** A YouTube video's id from its watch, short or youtu.be link, or null. */
fun youtubeId(url: String): String? {
    val patterns = listOf(
        Regex("^https?://(?:www\\.|m\\.|music\\.)?youtube\\.com/watch\\?(?:[^#]*&)?v=([A-Za-z0-9_-]{11})"),
        Regex("^https?://(?:www\\.|m\\.)?youtube\\.com/(?:shorts|embed|live)/([A-Za-z0-9_-]{11})"),
        Regex("^https?://youtu\\.be/([A-Za-z0-9_-]{11})"),
    )
    return patterns.firstNotNullOfOrNull { it.find(url)?.groupValues?.get(1) }
}

/** "example.com" from a link. */
fun domainOf(url: String): String = url.substringAfter("://").substringBefore('/').substringBefore('?').removePrefix("www.").lowercase()

private fun unescapeHtml(s: String): String = s.replace("&amp;", "&").replace("&quot;", "\"").replace("&#39;", "'").replace("&#x27;", "'")
    .replace("&lt;", "<").replace("&gt;", ">").replace("&nbsp;", " ").trim()

/** The OpenGraph card of a page's HTML, falling back to its <title>; null when it has neither. */
fun parseOpenGraph(html: String, url: String): LinkCard? {
    val head = html.take(256 * 1024)
    val meta = HashMap<String, String>()
    for (tag in Regex("<meta\\s[^>]*>", RegexOption.IGNORE_CASE).findAll(head)) {
        val t = tag.value
        fun attr(name: String) = Regex("\\b$name\\s*=\\s*(\"([^\"]*)\"|'([^']*)')", RegexOption.IGNORE_CASE).find(t)
            ?.let { it.groupValues[2].ifEmpty { it.groupValues[3] } }
        val key = (attr("property") ?: attr("name"))?.lowercase() ?: continue
        val content = attr("content") ?: continue
        if (key !in meta) meta[key] = unescapeHtml(content)
    }
    val title = meta["og:title"] ?: meta["twitter:title"]
        ?: Regex("<title[^>]*>([^<]*)</title>", RegexOption.IGNORE_CASE).find(head)?.groupValues?.get(1)?.let { unescapeHtml(it) }
    if (title.isNullOrBlank()) return null
    val image = (meta["og:image"] ?: meta["twitter:image"]).orEmpty().let {
        when {
            it.startsWith("//") -> "https:$it"
            it.startsWith("/") -> url.substringBefore("://") + "://" + url.substringAfter("://").substringBefore('/') + it
            else -> it
        }
    }.takeIf { it.startsWith("https://") || it.startsWith("http://") }.orEmpty()
    return LinkCard(url, title, (meta["og:description"] ?: meta["description"]).orEmpty(), meta["og:site_name"].orEmpty(),
        imageUrl = image, youtubeId = youtubeId(url))
}

private fun encodeCard(c: LinkCard) = listOf(c.url, c.title, c.description, c.site, c.imageUrl).joinToString("\u0001") { it.replace("\u0001", " ") }
private fun decodeCard(s: String): LinkCard? = s.split("\u0001").takeIf { it.size == 5 }
    ?.let { LinkCard(it[0], it[1], it[2], it[3], imageUrl = it[4], youtubeId = youtubeId(it[0])) }

private const val Week = 7L * 24 * 3600 * 1000

/** The preview card under a message: the network's preview, or a fetched one where allowed. */
@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
fun LinkPreviewCard(api: Api, item: Item, features: ChatFeatures) {
    val services = rememberDeviceServices()
    val fromNetwork = remember(item.id, item.payload) { networkPreviews(item).firstOrNull() }
    val link = remember(item.summary) { if (fromNetwork != null) null else findLinks(item.summary).firstOrNull()?.second }
    val fetch = features.fetchLinkPreviews
    val card by produceState(fromNetwork, item.id, link, fetch) {
        if (value != null || link == null) return@produceState
        val yt = youtubeId(link)
        if (!fetch) {
            // Without fetching, only a YouTube link gets a card, with no picture.
            value = yt?.let { LinkCard(link, "YouTube video", site = "YouTube", youtubeId = it) }
            return@produceState
        }
        val key = "og-" + link.hashCode().toUInt().toString(16)
        value = services.cachedPreviewText(key, Week, valid = { decodeCard(it) != null }) {
            services.fetchPage(link)?.let { parseOpenGraph(it, link) }?.let(::encodeCard)
        }?.let { decodeCard(it) }
            ?: yt?.let { LinkCard(link, "YouTube video", site = "YouTube", youtubeId = it) }
    }
    val c = card ?: return
    val picture by produceState<ImageBitmap?>(null, c.url, fetch) {
        value = when {
            c.imageMxc.isNotBlank() -> api.mediaPath(c.imageMxc)?.let { decodeImageFile(it, 720) }
            !fetch -> null
            c.youtubeId != null -> services.linkPreviewImage("https://i.ytimg.com/vi/${c.youtubeId}/hqdefault.jpg", Week, 720)
            c.imageUrl.isNotBlank() -> services.linkPreviewImage(c.imageUrl, Week, 720)
            else -> null
        }
    }
    Column(Modifier.padding(top = 6.dp).fillMaxWidth().clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f))
        .combinedClickable(onClick = { Links.tap(c.url) }, onLongClick = { Links.longPress(c.url) })) {
        picture?.let { img ->
            Box(contentAlignment = Alignment.Center) {
                Image(img, contentDescription = c.title, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxWidth().heightIn(max = 160.dp))
                if (c.youtubeId != null) {
                    Box(Modifier.size(44.dp).clip(CircleShape).background(Color.Black.copy(alpha = 0.6f)), contentAlignment = Alignment.Center) {
                        Text("▶", color = Color.White, fontSize = 18.sp)
                    }
                }
            }
        }
        Column(Modifier.padding(8.dp)) {
            if (c.title.isNotBlank()) Text(c.title, fontWeight = FontWeight.SemiBold, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (c.description.isNotBlank()) Text(c.description, style = MaterialTheme.typography.bodySmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(c.site.ifBlank { domainOf(c.url) }, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}
