package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlin.math.abs
import kotlin.math.roundToInt

// The full-screen media viewer (views.md "Media viewer").

/** One picture, GIF or sticker the viewer shows. */
data class ViewerMedia(
    val key: String,
    /** A local file, or empty to resolve [blobRef]. */
    val path: String = "",
    val blobRef: String = "",
    val mime: String = "image/*",
    val name: String = "picture",
    val sender: String = "",
    val ts: Long = 0,
    /** The message, for Forward; null for an email attachment. */
    val item: Item? = null,
    /** A photo from the Google Photos index: its place and the people tagged in it (google-photos.md). */
    val photo: GPhotosPersonPhoto? = null,
) {
    val isVideo get() = mime.startsWith("video/")
    /** A GIF sent as a looping video plays silently on repeat; other videos get playback controls. */
    val isGif get() = item?.isGif() == true
    val animated get() = isGif || mime == "image/gif" || mime == "image/webp" && item?.eventType == "m.sticker" ||
        mime.startsWith("video/") && item?.eventType == "m.sticker"
    /** A Lottie sticker (chat-networks.md "Animated emoji and stickers"). */
    val lottie get() = motionKindOf(mime, null) == MotionKind.Lottie
}

/** Whether a message opens in the viewer: pictures, stickers and GIFs stored here. */
fun Item.opensInViewer(): Boolean = !redacted && blobRef.isNotBlank() && !isArrival() && (isPicture() || isGif())

fun Item.toViewerMedia(): ViewerMedia = ViewerMedia(
    key = "i$id", blobRef = blobRef, mime = mime().ifBlank { if (isVideo() || isGif()) "video/mp4" else "image/jpeg" },
    name = fileName().ifBlank { "picture" }, sender = if (fromMe) "You" else senderName, ts = ts, item = this,
)

/** What the viewer is showing: a message (and its conversation's pictures) or one file. */
object MediaViewerState {
    var start by mutableStateOf<ViewerMedia?>(null)
        private set
    /** A given list to swipe through (an album), instead of the conversation's pictures. */
    var list by mutableStateOf<List<ViewerMedia>?>(null)
        private set

    private var onFileClosed: (() -> Unit)? = null

    fun open(item: Item) = replace(item.toViewerMedia())

    fun openList(items: List<ViewerMedia>, index: Int) {
        if (items.isNotEmpty()) replace(items[index.coerceIn(0, items.lastIndex)], items)
    }

    fun openFile(path: String, mime: String, name: String, sender: String = "", ts: Long = 0, onClose: (() -> Unit)? = null) {
        replace(ViewerMedia(key = "f$path", path = path, mime = mime, name = name, sender = sender, ts = ts), onClose = onClose)
    }

    fun close() = replace(null)

    private fun replace(first: ViewerMedia?, items: List<ViewerMedia>? = null, onClose: (() -> Unit)? = null) {
        val release = onFileClosed
        onFileClosed = onClose
        list = items
        start = first
        release?.invoke()
    }
}

/**
 * The viewer, placed once at the app's root. It sits outside the screens' providers, so the app
 * passes the active profile, which Forward sends like a chat's Forward.
 */
@Composable
fun MediaViewerHost(api: Api, profileId: String?) {
    val first = MediaViewerState.start ?: return
    // The conversation's pictures, oldest first, newest last; a file is shown alone.
    val given = MediaViewerState.list
    val all by produceState(given ?: listOf(first), first.key, given) {
        if (given != null) return@produceState
        val item = first.item ?: return@produceState
        value = try {
            val list = api.items(item.conversationId, limit = 300).filter { it.opensInViewer() }.map { it.toViewerMedia() }
            if (list.any { it.key == first.key }) list else listOf(first)
        } catch (e: Exception) { e.rethrowCancellation(); listOf(first) }
    }
    val startIndex = all.indexOfFirst { it.key == first.key }.coerceAtLeast(0)
    val photoGallery = first.photo != null
    val photoPlayback = remember(first.key) { PhotoVideoPlayback() }
    DisposableEffect(photoPlayback) { onDispose { photoPlayback.close() } }
    var showControls by remember(first.key) { mutableStateOf(true) }
    ViewerDialog(edgeToEdge = photoGallery, hideSystemBars = photoGallery && !showControls,
        onDismiss = { MediaViewerState.close() }) {
        Box(Modifier.fillMaxSize().background(Color.Black)) {
            val pager = rememberPagerState(initialPage = startIndex) { all.size }
            var zoomed by remember { mutableStateOf(false) }
            val photoStates = remember { mutableStateMapOf<String, PhotoAvailability>() }
            // A new list (the conversation loaded) starts at the opened picture.
            androidx.compose.runtime.LaunchedEffect(all.size) { if (pager.currentPage != startIndex) pager.scrollToPage(startIndex) }
            // The neighbours are composed too, so they are decoded at screen size before a swipe reaches them.
            HorizontalPager(pager, Modifier.fillMaxSize(), userScrollEnabled = !zoomed, key = { all[it].key }, beyondViewportPageCount = 1) { page ->
                val media = all[page]
                ViewerPage(api, media, active = page == pager.currentPage, photoPlayback = photoPlayback,
                    onZoom = { if (page == pager.currentPage) zoomed = it }, onDismiss = { MediaViewerState.close() },
                    onPhotoAvailability = { photoStates[media.key] = it }, showControls = showControls,
                    onToggleControls = { showControls = !showControls })
            }
            if (showControls) all.getOrNull(pager.currentPage)?.let { media ->
                val availability = media.photo?.let { photoStates[media.key] ?: photoAvailability(it, opened = null) }
                key(media.key) {
                    val top = Modifier.align(Alignment.TopCenter)
                    ViewerTopBar(api, media, availability, profileId, if (photoGallery) {
                        top.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
                    } else top)
                    media.photo?.let { photo ->
                        PhotoViewerDetails(photo, availability, Modifier.align(Alignment.BottomCenter)
                            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)))
                    }
                }
            }
        }
    }
}

@Composable
private fun ViewerTopBar(api: Api, media: ViewerMedia, availability: PhotoAvailability?, profileId: String?, modifier: Modifier) {
    val scope = rememberCoroutineScope()
    var note by remember { mutableStateOf<String?>(null) }
    var forwarding by remember { mutableStateOf(false) }
    var more by remember { mutableStateOf(false) }
    val actions = rememberAttachmentActions(onError = { note = it }, onDone = { note = it })
    val save = rememberGallerySaver()
    val path by produceState(media.path.ifBlank { null }, media.key) {
        if (value == null && media.blobRef.isNotBlank()) value = runCatching { api.mediaPath("mxc://most.local/${media.blobRef}") }.getOrNull()
    }
    val fileName = media.name.takeIf { '.' in it } ?: (media.name + "." + media.mime.substringAfter('/').substringBefore(';').replace("*", "jpg"))
    Column(modifier.fillMaxWidth().background(Color.Black.copy(alpha = 0.55f)).padding(horizontal = 4.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            CloseIconButton({ MediaViewerState.close() }, tint = Color.White)
            Column(Modifier.weight(1f)) {
                if (media.photo != null) Text("Photo details", color = Color.White)
                else {
                    if (media.sender.isNotBlank()) Text(media.sender, color = Color.White, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (media.ts > 0) Text(friendlyTime(media.ts, MinuteClock.now), color = Color.White.copy(alpha = 0.7f),
                        style = androidx.compose.material3.MaterialTheme.typography.labelSmall)
                }
            }
            val p = path.takeIf { availability == null || availability == PhotoAvailability.Available }
            if (media.photo == null || p != null) {
                TextButton(enabled = p != null, onClick = {
                    p?.let { source -> scope.launch {
                        actions.prepareForExternal(source, fileName)?.let { actions.share(it, media.mime, fileName) }
                    } }
                }) { Text("Share", color = Color.White) }
            }
            media.photo?.let { ph -> PhotoMenu(api, ph, canReadMedia = p != null, onNote = { note = it }) }
            if (media.photo == null || p != null) Box {
                TextButton(onClick = { more = true }) { Text("⋯", color = Color.White) }
                DropdownMenu(expanded = more, onDismissRequest = { more = false }) {
                    DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Download), text = { Text("Save to gallery") }, enabled = p != null, onClick = {
                        more = false
                        p?.let { source -> scope.launch {
                            note = when (save(media.galleryExport(source))) {
                                GallerySave.Saved -> "Saved to gallery"
                                GallerySave.AlreadySaved -> "Already saved to gallery"
                                GallerySave.Unavailable -> "Media is unavailable"
                                GallerySave.Failed -> "Could not save to gallery"
                            }
                        } }
                    })
                    DropdownMenuItem(leadingIcon = menuIcon(Glyphs.OpenExternal), text = { Text(if (media.photo != null) "Open in…" else "Open with") },
                        enabled = p != null, onClick = {
                            more = false
                            p?.let { source -> scope.launch {
                                actions.prepareForExternal(source, fileName)?.let { actions.openWith(it, media.mime) }
                            } }
                        })
                    if (media.item != null) DropdownMenuItem(leadingIcon = menuIcon(MenuGlyphs.Forward), text = { Text("Forward…") }, onClick = { more = false; forwarding = true })
                }
            }
        }
        media.photo?.let { ph -> PhotoPeopleRow(api, ph.people) }
        // Nobody tagged: who may be in it, to accept or dismiss (google-photos.md "May be in this photo").
        media.photo?.takeIf { it.people.isEmpty() && availability == PhotoAvailability.Available }?.let { ph -> PhotoSuggestionsRow(api, ph.uri) }
        note?.let { Text(it, color = Color.White, style = androidx.compose.material3.MaterialTheme.typography.labelMedium, modifier = Modifier.padding(8.dp)) }
    }
    val item = media.item
    if (forwarding && item != null) {
        ForwardDialog(api, onPick = { t ->
            forwarding = false
            scope.launch { note = runAction { api.forward(item.nativeId, t.conversationId, profileId) } ?: "Forwarded" }
        }, onDismiss = { forwarding = false })
    }
}

@Composable
private fun PhotoViewerDetails(photo: GPhotosPersonPhoto, availability: PhotoAvailability?, modifier: Modifier) {
    val metadata = photoMetadataLine(photo)
    val previewOnly = availability == PhotoAvailability.PreviewOnly
    if (metadata.isBlank() && !previewOnly) return
    Column(modifier.fillMaxWidth().background(Color.Black.copy(alpha = 0.55f)).padding(horizontal = 16.dp, vertical = 10.dp)) {
        if (metadata.isNotBlank()) {
            Text(metadata, color = Color.White, style = androidx.compose.material3.MaterialTheme.typography.bodyMedium)
        }
        if (previewOnly) Text("Only the preview is available.", color = Color.White)
    }
}

/** A decoded copy of a picture: the whole of it at [sample], or the part [rect] of it. */
private class ViewerBitmap(val image: ImageBitmap, val sample: Int, val rect: SourceRect? = null)

/**
 * One picture: the thumbnail at once, then the picture decoded at the screen's size (crossfading
 * in), then, zoomed past that, the visible part at full detail; pinch, pan, double tap, swipe down.
 * Only the [active] page loads detail; every bitmap is let go when the page leaves.
 */
@Composable
private fun ViewerPage(
    api: Api, media: ViewerMedia, active: Boolean, photoPlayback: PhotoVideoPlayback, onZoom: (Boolean) -> Unit, onDismiss: () -> Unit,
    onPhotoAvailability: (PhotoAvailability) -> Unit, showControls: Boolean, onToggleControls: () -> Unit,
) {
    val path by produceState(media.path.ifBlank { null }, media.key) {
        if (value == null && media.blobRef.isNotBlank()) value = runCatching { api.mediaPath("mxc://most.local/${media.blobRef}") }.getOrNull()
    }
    val still = !media.isVideo && !media.animated
    var thumbnailRead by remember(media.key) { mutableStateOf(false) }
    var opened by remember(media.key) { mutableStateOf<Boolean?>(null) }
    // The thumbnail the strip or grid already shows (the same cache), else a small copy of the file.
    val thumb by produceState<ImageBitmap?>(null, path) {
        if (!still) return@produceState
        val uri = media.photo?.uri?.takeIf { it.isNotBlank() }
        value = if (uri != null) avatarBitmap(api, "mxc://most.local/$uri", 288)
        else path?.let { p -> withContext(Dispatchers.Default) { loadImageUpright(p, 360) ?: loadImageFile(p, 360) } }
        thumbnailRead = true
    }
    val availability = media.photo?.let {
        // The thumbnail may be decoded independently of the original.
        val result = if (still && opened == false && !thumbnailRead) null else opened
        photoAvailability(it, result, preview = thumb != null)
    }
    LaunchedEffect(availability) { availability?.let(onPhotoAvailability) }
    var viewSize by remember { mutableStateOf(IntSize.Zero) }
    var info by remember(media.key) { mutableStateOf<ViewerImageInfo?>(null) }
    var base by remember(media.key) { mutableStateOf<ViewerBitmap?>(null) }
    var detail by remember(media.key) { mutableStateOf<ViewerBitmap?>(null) }
    val regions = remember(media.key) { arrayOfNulls<ViewerRegionSource>(1) }
    val baseAlpha = remember(media.key) { Animatable(0f) }
    DisposableEffect(media.key) {
        onDispose {
            // Swiped away: the bitmaps and the region decoder go.
            regions[0]?.close(); regions[0] = null
            base = null; detail = null
        }
    }
    LaunchedEffect(path, viewSize) {
        val p = path ?: return@LaunchedEffect
        if (!still || viewSize.width <= 0) return@LaunchedEffect
        val i = info ?: withContext(Dispatchers.Default) { runCatching { viewerImageInfo(p) }.getOrNull() }
        if (i == null) {
            opened = false
            return@LaunchedEffect
        }
        info = i
        val sample = fitSampleSize(i.width, i.height, viewSize.width, viewSize.height)
        if (base?.sample == sample) return@LaunchedEffect
        base = withContext(Dispatchers.Default) { decodeViewerImage(p, i, sample) }?.let { ViewerBitmap(it, sample) }
        opened = base != null
    }
    LaunchedEffect(base != null) { if (base != null) baseAlpha.animateTo(1f, tween(220)) }
    var scale by remember { mutableFloatStateOf(1f) }
    var offset by remember { mutableStateOf(Offset.Zero) }
    var drop by remember { mutableFloatStateOf(0f) }
    // Zoomed past what the screen-size copy holds: the visible part, decoded sharper, once the gesture settles.
    LaunchedEffect(active, info, base, viewSize, path) {
        val p = path ?: return@LaunchedEffect
        val i = info ?: return@LaunchedEffect
        val b = base ?: return@LaunchedEffect
        if (!active) { detail = null; return@LaunchedEffect }
        val fit = fitScale(i.width, i.height, viewSize.width, viewSize.height)
        snapshotFlow { scale to offset }.collectLatest { (sc, off) ->
            val shown = fit * sc
            if (!needsDetail(b.sample, shown)) { detail = null; return@collectLatest }
            delay(150)
            val visible = visibleSourceRect(i.width, i.height, viewSize.width, viewSize.height, sc, off.x, off.y) ?: return@collectLatest
            val want = detailSampleSize(shown)
            val cur = detail
            if (cur?.rect != null && cur.sample == want && cur.rect.contains(visible)) return@collectLatest
            val rect = expandRect(visible, 0.25f, i.width, i.height)
            val sample = cappedSample(rect, want)
            val source = regions[0] ?: withContext(Dispatchers.Default) { openViewerRegionSource(p) }?.also { regions[0] = it } ?: return@collectLatest
            val img = withContext(Dispatchers.Default) { source.decode(i, rect, sample) } ?: return@collectLatest
            detail = ViewerBitmap(img, sample, rect)
        }
    }
    val canZoom = media.photo == null || base != null || thumb != null
    val canToggleControls = media.photo != null
    val toggleControls by rememberUpdatedState(onToggleControls)
    fun setScale(s: Float, o: Offset) {
        scale = s.coerceIn(1f, 5f)
        offset = if (scale == 1f) Offset.Zero else o
        onZoom(scale > 1f)
    }
    Box(
        Modifier.fillMaxSize()
            .onSizeChanged { viewSize = it }
            .then(if (canToggleControls) Modifier.semantics {
                onClick(label = if (showControls) "Hide photo controls" else "Show photo controls") {
                    toggleControls()
                    true
                }
            } else Modifier)
            .pointerInput(media.key, canZoom, canToggleControls) {
                detectTapGestures(
                    onTap = if (canToggleControls) { { toggleControls() } } else null,
                    onDoubleTap = if (canZoom) { { at ->
                        if (scale > 1f) setScale(1f, Offset.Zero)
                        else setScale(2.5f, (Offset(size.width / 2f, size.height / 2f) - at) * 1.5f)
                    } } else null,
                )
            }
            .pointerInput(media.key, canZoom) {
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false)
                    do {
                        val event = awaitPointerEvent()
                        val pressed = event.changes.count { it.pressed }
                        val zoom = event.calculateZoom()
                        val pan = event.calculatePan()
                        if (canZoom && (pressed > 1 || scale > 1f)) {
                            // Zooming, or panning a zoomed picture: the pager does not get this.
                            val next = (scale * zoom).coerceIn(1f, 5f)
                            val limit = Offset(size.width * (next - 1) / 2f, size.height * (next - 1) / 2f)
                            val o = offset + pan
                            setScale(next, Offset(o.x.coerceIn(-limit.x, limit.x), o.y.coerceIn(-limit.y, limit.y)))
                            event.changes.forEach { if (it.positionChanged()) it.consume() }
                        } else if (abs(pan.y) > abs(pan.x) * 1.5f && (drop != 0f || pan.y > 0)) {
                            // A downward swipe at normal size closes the viewer.
                            drop = (drop + pan.y).coerceAtLeast(0f)
                            event.changes.forEach { if (it.positionChanged()) it.consume() }
                        }
                    } while (event.changes.any { it.pressed })
                    if (drop > size.height * 0.18f) onDismiss()
                    drop = 0f
                }
            }
            .graphicsLayer {
                scaleX = scale; scaleY = scale
                translationX = offset.x; translationY = offset.y + drop
                alpha = 1f - (drop / 1200f).coerceIn(0f, 0.6f)
            },
        contentAlignment = Alignment.Center,
    ) {
        val p = path
        when {
            p != null && media.lottie -> LottieMedia(p, rememberMotionAllowed(), Modifier.fillMaxSize())
            p != null && media.animated -> AnimatedMedia(p, media.isVideo, Modifier.fillMaxSize())
            p != null && media.isVideo && availability != PhotoAvailability.Unreadable -> {
                if (media.photo == null) {
                    VideoPlayer(p, Modifier.fillMaxSize())
                } else if (active) {
                    VideoPlayer(p, Modifier.fillMaxSize(), onPlayback = { opened = it }, photoPlayback = photoPlayback)
                }
            }
            info != null && (thumb != null || base != null) -> {
                val i = info!!
                val t = thumb
                val b = base
                val d = detail
                Canvas(Modifier.fillMaxSize()) {
                    val fit = fitScale(i.width, i.height, size.width.toInt(), size.height.toInt())
                    val left = (size.width - i.width * fit) / 2f
                    val top = (size.height - i.height * fit) / 2f
                    val whole = IntSize((i.width * fit).roundToInt(), (i.height * fit).roundToInt())
                    val at = IntOffset(left.roundToInt(), top.roundToInt())
                    if (t != null && (b == null || baseAlpha.value < 1f)) drawImage(t, dstOffset = at, dstSize = whole)
                    if (b != null) drawImage(b.image, dstOffset = at, dstSize = whole, alpha = baseAlpha.value)
                    val r = d?.rect
                    if (d != null && r != null) drawImage(d.image,
                        dstOffset = IntOffset((left + r.left * fit).roundToInt(), (top + r.top * fit).roundToInt()),
                        dstSize = IntSize((r.width * fit).roundToInt(), (r.height * fit).roundToInt()))
                }
            }
            // Not read yet, or not a picture the platform decodes: the thumbnail, fitted.
            thumb != null -> Image(thumb!!, contentDescription = media.name, contentScale = ContentScale.Fit, modifier = Modifier.fillMaxSize())
            availability == PhotoAvailability.NoLocalMatch ->
                Text("No matching file was found on this phone.", color = Color.White, modifier = Modifier.padding(24.dp))
            availability == PhotoAvailability.Unreadable ->
                Text("The matched file could not be opened.", color = Color.White, modifier = Modifier.padding(24.dp))
            else -> Text("Loading…", color = Color.White)
        }
    }
}
