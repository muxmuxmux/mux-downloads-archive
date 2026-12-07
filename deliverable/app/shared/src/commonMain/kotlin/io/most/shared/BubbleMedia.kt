package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay

// Media inside a message bubble (views.md "Attachments and emoji"): pictures, video and GIF frames
// that open in the system viewer, voice notes that play in place, and files that open.

/** One audio player for every bubble on screen, so starting a note stops the last one. */
val LocalAudioPlayer = staticCompositionLocalOf<AudioPlayer?> { null }

@Composable
private fun blobPath(api: Api, item: Item): String? {
    val path by produceState<String?>(null, item.blobRef) {
        value = if (item.blobRef.isBlank()) null else runCatching { api.mediaPath("mxc://most.local/${item.blobRef}") }.getOrNull()
    }
    return path
}

/** Pictures fill the bubble edge to edge; videos and GIFs show their first frame and open on tap. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun BubbleMedia(api: Api, item: Item, onLongClick: (() -> Unit)? = null, onError: (String) -> Unit = {}) {
    val path = blobPath(api, item)
    val open = rememberFileOpener(onError)
    val frame by produceState<ImageBitmap?>(null, path) {
        value = path?.let { if (item.isPicture()) decodeImageFile(it, 720) else decodeVideoFrame(it, 720) }
    }
    val img = frame
    // Known proportions fix the height before the picture loads, so the list does not shift (the
    // unread divider stays put). Very tall pictures are cropped at 260 by 360.
    val ratio = item.aspectRatio()?.coerceAtLeast(260f / 360f)
    val sized = if (ratio != null) Modifier.fillMaxWidth().aspectRatio(ratio) else null
    // Pictures, stickers and GIFs open the media viewer; videos the system player (views.md).
    val openMedia: () -> Unit = {
        val local = path
        if (local != null) {
            if (item.opensInViewer()) MediaViewerState.open(item)
            else if (item.isVideo()) open(local, item.mime().ifBlank { "video/mp4" })
            // A Quick Share arrival opens in the app for its type (nearby-share.md).
            else if (item.isArrival()) open(local, item.mime().ifBlank { "image/*" })
        }
    }
    val touch = if (onLongClick == null) Modifier.clickable(enabled = path != null, onClick = openMedia)
    else Modifier.combinedClickable(
        onClickLabel = "Open photo".takeIf { path != null }, onClick = openMedia,
        onLongClickLabel = "Message actions", onLongClick = onLongClick,
    )
    // A sticker moves in the bubble (chat-networks.md "Animated emoji and stickers").
    val sticker = item.eventType == "m.sticker"
    val motion = rememberMotionAllowed()
    val stickerKind = if (sticker) motionKindOf(item.mime(), null) else MotionKind.Still
    val stickerBox = sized ?: Modifier.fillMaxWidth().heightIn(max = 240.dp)
    val animatedSticker = remember(path, stickerKind) {
        sticker && path != null && (stickerKind == MotionKind.Video || item.mime() == "image/gif" ||
            item.mime() == "image/webp" && motionKindOf("", readFileHeader(path, MotionHeaderBytes)) == MotionKind.AnimatedImage)
    }
    Box(
        Modifier.fillMaxWidth().then(touch),
        contentAlignment = Alignment.Center,
    ) {
        if (path != null && stickerKind == MotionKind.Lottie) {
            LottieMedia(path, motion, stickerBox.then(if (sized == null) Modifier.height(200.dp) else Modifier)) {
                Text(item.summary.ifBlank { "Sticker" }, modifier = Modifier.padding(12.dp))
            }
        } else if (path != null && motion && animatedSticker) {
            AnimatedMedia(path, stickerKind == MotionKind.Video, stickerBox.then(if (sized == null) Modifier.height(200.dp) else Modifier))
        } else if (img != null) {
            Image(img, contentDescription = item.caption().ifBlank { item.summary },
                contentScale = if (sized != null) ContentScale.Crop else ContentScale.FillWidth,
                modifier = sized ?: Modifier.fillMaxWidth().heightIn(max = 360.dp))
        } else {
            Box((sized ?: Modifier.fillMaxWidth().height(160.dp)).background(
                if (item.isVideo()) MaterialTheme.colorScheme.inverseSurface else MaterialTheme.colorScheme.surfaceDim))
        }
        if (item.isVideo()) {
            Box(Modifier.size(48.dp).clip(CircleShape).background(Color.Black.copy(alpha = 0.55f)), contentAlignment = Alignment.Center) {
                Text(if (item.isGif()) "GIF" else "▶", color = Color.White, fontSize = if (item.isGif()) 13.sp else 20.sp, fontWeight = FontWeight.Bold)
            }
            // A video's length, on its poster frame.
            val ms = item.voiceInfo().first
            if (!item.isGif() && ms > 0) {
                Text("${ms / 60000}:${((ms / 1000) % 60).toString().padStart(2, '0')}", color = Color.White, fontSize = 12.sp,
                    modifier = Modifier.align(Alignment.BottomEnd).padding(6.dp).background(Color.Black.copy(alpha = 0.55f), RoundedCornerShape(6.dp))
                        .padding(horizontal = 5.dp, vertical = 1.dp))
            }
        }
    }
}

/** A voice note: play or pause, the waveform with progress, and the length. */
@Composable
fun VoiceNotePlayer(api: Api, item: Item) {
    val path = blobPath(api, item)
    val player = LocalAudioPlayer.current ?: rememberAudioPlayer()
    val (duration, wave) = item.voiceInfo()
    var playing by remember { mutableStateOf(false) }
    val position = remember { mutableIntStateOf(0) }
    LaunchedEffect(playing, path) {
        while (playing && path != null) {
            position.intValue = player.positionMs(path)
            playing = player.isPlaying(path)
            delay(100)
        }
    }
    val accent = MaterialTheme.colorScheme.primary
    val muted = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.45f)
    Row(Modifier.padding(start = 8.dp, end = 10.dp, top = 8.dp).width(230.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(36.dp).clip(CircleShape).background(accent).clickable(enabled = path != null) {
            path?.let { player.toggle(it); playing = player.isPlaying(it) }
        }, contentAlignment = Alignment.Center) {
            Text(if (playing) "❚❚" else "▶", color = MaterialTheme.colorScheme.onPrimary, fontSize = 14.sp)
        }
        val bars = wave.ifEmpty { List(40) { 300 } }
        val progress = if (duration > 0) position.intValue.toFloat() / duration else 0f
        Canvas(Modifier.weight(1f).height(28.dp).padding(horizontal = 8.dp)) {
            val step = size.width / bars.size
            bars.forEachIndexed { i, v ->
                val h = (v.coerceIn(0, 1024) / 1024f * size.height).coerceAtLeast(2f)
                val x = i * step + step / 2
                drawLine(if (i.toFloat() / bars.size <= progress && progress > 0f) accent else muted,
                    Offset(x, (size.height - h) / 2), Offset(x, (size.height + h) / 2), strokeWidth = (step * 0.6f).coerceAtLeast(1.5f))
            }
        }
        val shown = if (playing || position.intValue > 0) position.intValue else duration
        Text("${shown / 60000}:${((shown / 1000) % 60).toString().padStart(2, '0')}", style = MaterialTheme.typography.labelSmall)
    }
}

/** A file or audio file: its name, opening in the system viewer on tap. */
@Composable
fun FileChip(api: Api, item: Item, onError: (String) -> Unit = {}) {
    val path = blobPath(api, item)
    val open = rememberFileOpener(onError)
    Row(Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp).clip(RoundedCornerShape(10.dp))
        .background(MaterialTheme.colorScheme.surface.copy(alpha = 0.6f))
        .clickable(enabled = path != null) { path?.let { open(it, item.mime().ifBlank { "application/octet-stream" }) } }
        .padding(horizontal = 10.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        val glyph = when {
            item.mime().startsWith("text/vcard") || item.mime().startsWith("text/x-vcard") -> "👤"
            item.mime().startsWith("text/calendar") -> "📅"
            item.msgType() == "m.audio" -> "🎵"
            else -> "📄"
        }
        Text(glyph, fontSize = 20.sp)
        Column(Modifier.padding(start = 8.dp)) {
            Text(item.fileName().ifBlank { "File" }, maxLines = 1, overflow = TextOverflow.Ellipsis, fontWeight = FontWeight.Medium)
            Text(if (path == null) "Not on this device" else "Tap to open", style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

/**
 * The way to a card's buttons, which work only in the network's app (chat-networks.md "Facebook
 * Marketplace"). most never accepts or declines anything itself.
 */
@Composable
fun CardLink(item: Item, openUrl: String) {
    val open = rememberUrlOpener {}
    Text(if (item.isOffer()) "Open in Messenger to accept or decline" else "Open in Messenger",
        style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary, fontWeight = FontWeight.SemiBold,
        modifier = Modifier.padding(top = 6.dp).clip(RoundedCornerShape(8.dp)).clickable { open(openUrl) }.padding(vertical = 4.dp))
}

/** Whether a bubble shows a file chip: files and audio that are not voice notes, stored here. */
fun Item.hasFileChip(): Boolean = !redacted && blobRef.isNotBlank() && !isEventFile() && (msgType() == "m.file" || (msgType() == "m.audio" && !isVoiceNote(this)))
