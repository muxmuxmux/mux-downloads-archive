package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

// Albums (views.md "Albums", chat-networks.md "Albums").

/** Photos and videos sent together; [notice] is WhatsApp's "Sent an album…" line, shown as part of it. */
data class Album(val items: List<Item>, val notice: Item? = null) {
    val first: Item get() = items.first()
    val hasVideo: Boolean get() = items.any { it.isVideo() }
    /** The caption of the album: its first or last item's. */
    val caption: String get() = captionItem.caption()
    internal val captionItem: Item get() = if (first.caption().isNotBlank()) first else items.last()
}

/** Which messages belong to an album. Only the album's first item is drawn; the others are hidden. */
class AlbumIndex(private val byItem: Map<Long, Album>) {
    fun albumOf(item: Item): Album? = byItem[item.id]?.takeIf { it.first.id == item.id }
    fun hides(item: Item): Boolean = byItem[item.id]?.let { it.first.id != item.id } == true
    internal fun visibleRowId(item: Item): Long = byItem[item.id]?.first?.id ?: item.id
    val albums: Collection<Album> get() = byItem.values.toSet()
}

/** Whether a message can be part of an album: a photo or video stored here (not a sticker or GIF). */
fun Item.isAlbumMedia(): Boolean = kind == "message" && !redacted && blobRef.isNotBlank() && !isArrival() && eventType != "m.sticker" &&
    !requiresOwnDeliveryStatus() &&
    !isGif() && (msgType() == "m.image" || msgType() == "m.video")

/** WhatsApp's album notice, bridged before the album's photos and videos. */
fun Item.isAlbumNotice(): Boolean = msgType() == "m.notice" && summary.startsWith("Sent an album")

private fun sameSender(a: Item, b: Item) = a.conversationId == b.conversationId && a.fromMe == b.fromMe && a.senderIdentityId == b.senderIdentityId

/**
 * Groups [items] (oldest first) into albums: at least two photos or videos in a row in one
 * conversation, from one sender, each within [windowMs] of the one before, nothing else between them,
 * and a caption only on the first or the last. A WhatsApp album notice just before belongs to it.
 */
fun groupAlbums(items: List<Item>, windowMs: Long = 60_000): AlbumIndex {
    val out = HashMap<Long, Album>()
    var run = mutableListOf<Item>()
    var notice: Item? = null
    var runNotice: Item? = null
    fun flush() {
        if (run.size >= 2) {
            val album = Album(run.toList(), runNotice)
            for (it in run) out[it.id] = album
            runNotice?.let { out[it.id] = album }
        }
        run = mutableListOf()
        runNotice = null
    }
    for (it in items) {
        when {
            it.isAlbumNotice() -> { flush(); notice = it }
            it.isAlbumMedia() -> {
                val last = run.lastOrNull()
                // A caption may sit on the first item or the last, never in the middle.
                val fits = last != null && sameSender(last, it) && it.ts - last.ts in 0..windowMs &&
                    !(run.size >= 2 && last.caption().isNotBlank())
                if (!fits) {
                    flush()
                    val n = notice
                    runNotice = if (n != null && sameSender(n, it) && it.ts - n.ts in 0..windowMs) n else null
                }
                run.add(it)
                notice = null
            }
            else -> { flush(); notice = null }
        }
    }
    flush()
    return AlbumIndex(out)
}

/** The album grid, opened from a stack; placed once at the app's root. */
object AlbumState {
    var open by mutableStateOf<Album?>(null)
}

/** The album's bubble content: a stack of up to three turned pictures with "+N" and a video mark. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun AlbumStack(api: Api, album: Album, onLongClick: () -> Unit) {
    val shown = album.items.take(3)
    val turns = listOf(-6f, 5f, 0f).takeLast(shown.size)
    Box(
        Modifier.fillMaxWidth().height(230.dp).padding(14.dp).combinedClickable(
            onClickLabel = "Open album", onClick = { AlbumState.open = album },
            onLongClickLabel = "Message actions", onLongClick = onLongClick,
        ),
        contentAlignment = Alignment.Center,
    ) {
        shown.reversed().forEachIndexed { i, item ->
            val thumb by produceState<ImageBitmap?>(null, item.blobRef) {
                value = api.mediaPath("mxc://most.local/${item.blobRef}")?.let { if (item.isVideo()) decodeVideoFrame(it, 480) else decodeImageFile(it, 480) }
            }
            val shift = (i - (shown.size - 1)) * 8
            Box(Modifier.fillMaxSize().offset(x = shift.dp, y = (-shift / 2).dp).rotate(turns[i]).clip(RoundedCornerShape(12.dp))
                .border(2.dp, Color.White, RoundedCornerShape(12.dp)).background(MaterialTheme.colorScheme.surfaceDim)) {
                thumb?.let { Image(it, contentDescription = item.summary, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize()) }
            }
        }
        Row(Modifier.align(Alignment.BottomEnd).padding(6.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (album.hasVideo) Badge("▶ Video")
            if (album.items.size > 3) Badge("+${album.items.size - 3}")
        }
    }
}

@Composable
private fun Badge(text: String) {
    Text(text, color = Color.White, fontSize = 12.sp, fontWeight = FontWeight.SemiBold,
        modifier = Modifier.background(Color.Black.copy(alpha = 0.6f), RoundedCornerShape(8.dp)).padding(horizontal = 6.dp, vertical = 2.dp))
}

/** The album grid: 2 columns (3 when wide), video lengths, sender and time on top. */
@Composable
fun AlbumGridHost(api: Api) {
    val album = AlbumState.open ?: return
    Dialog(onDismissRequest = { AlbumState.open = null }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.fillMaxSize()) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    CloseIconButton({ AlbumState.open = null })
                    Column(Modifier.weight(1f)) {
                        Text(if (album.first.fromMe) "You" else album.first.senderName.ifBlank { "Album" }, fontWeight = FontWeight.SemiBold)
                        Text("${album.items.size} items · " + friendlyTime(album.first.ts, MinuteClock.now), style = MaterialTheme.typography.labelSmall)
                    }
                }
                BoxWithConstraints(Modifier.fillMaxSize()) {
                    val columns = if (maxWidth > 600.dp) 3 else 2
                    LazyVerticalGrid(GridCells.Fixed(columns), Modifier.fillMaxSize().padding(4.dp),
                        horizontalArrangement = Arrangement.spacedBy(4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        itemsIndexed(album.items, key = { _, it -> it.id }) { i, item ->
                            val thumb by produceState<ImageBitmap?>(null, item.blobRef) {
                                value = api.mediaPath("mxc://most.local/${item.blobRef}")?.let { if (item.isVideo()) decodeVideoFrame(it, 480) else decodeImageFile(it, 480) }
                            }
                            Box(Modifier.aspectRatio(1f).clip(RoundedCornerShape(6.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
                                .clickable { MediaViewerState.openList(album.items.map { it.toViewerMedia() }, i) }) {
                                thumb?.let { Image(it, contentDescription = item.summary, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxSize()) }
                                if (item.isVideo()) {
                                    val ms = item.voiceInfo().first
                                    Box(Modifier.align(Alignment.BottomEnd).padding(4.dp)) {
                                        Badge(if (ms > 0) "▶ ${ms / 60000}:${((ms / 1000) % 60).toString().padStart(2, '0')}" else "▶")
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
