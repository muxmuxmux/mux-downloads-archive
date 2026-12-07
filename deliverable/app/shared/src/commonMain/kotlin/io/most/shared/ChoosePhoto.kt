package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

// Choose photo (views.md "Choose photo"): a person's or group's picture from its identities or
// conversations, Automatic, or a photo of the user's own, cropped to a square and kept on the device.

/** The image at [path], decoded at most [maxSize] px on its long side and turned upright. */
expect fun loadImageUpright(path: String, maxSize: Int): ImageBitmap?

/**
 * Writes the square crop of the upright image at [path] (fractions of its width and height) as a
 * JPEG of [outPx] px next to it, and returns its path, or null when it cannot.
 */
expect fun writeSquareCrop(path: String, left: Float, top: Float, width: Float, height: Float, outPx: Int): String?

/**
 * A face found by on-device face detection (google-photos.md "Avatars"): its centre as fractions of
 * the upright image's width and height, and its width as a fraction of the image's shorter side.
 * Detection only: nothing about the face is kept or compared.
 */
data class FaceBox(val cx: Float, val cy: Float, val size: Float)

/**
 * The face a phone photo gives a Google Photos person as their picture (google-photos.md "Every
 * Google Photos name is a person"), from the [faces] detection found, largest first, and how many
 * people are [tagged] in it: alone, the largest face; in a group photo only a single face found
 * (the others out of the frame), never a guess among several faces.
 */
fun faceForPicture(tagged: Int, faces: List<FaceBox>): FaceBox? = when {
    faces.isEmpty() -> null
    tagged <= 1 -> faces.first()
    faces.size == 1 -> faces.single()
    else -> null
}

/**
 * One phone photo of a Google Photos person for [automaticPicture]: how many people are [tagged]
 * in it, when it was [taken], the [faces] detection found, and whether a face of it was already
 * [claimed] for someone else's picture.
 */
data class FaceSource(val photoId: Long, val tagged: Int, val taken: Long, val faces: List<FaceBox>, val claimed: Boolean = false)

/** The photo a Google Photos person's automatic picture is cut from: framed on [face], or the whole group when null ([groupCrop]). */
data class AutoPicture(val photoId: Long, val face: FaceBox?)

/**
 * A Google Photos person's automatic picture (google-photos.md "Every Google Photos name is a
 * person"), from the phone photos of them: a photo where they are tagged alone, framed on its
 * largest face; otherwise the group photo with the fewest people tagged in which detection finds a
 * single face (not already someone else's), framed on it; otherwise the photo with the fewest people
 * tagged, as a whole. Ties go to the largest face found, then the newest. Null with no photos.
 */
fun automaticPicture(sources: List<FaceSource>): AutoPicture? {
    val order = compareBy<FaceSource> { it.tagged.coerceAtLeast(1) }
        .thenByDescending { s -> s.faces.maxOfOrNull { it.size } ?: 0f }
        .thenByDescending { it.taken }
    sources.filter { it.tagged <= 1 && it.faces.isNotEmpty() }.minWithOrNull(order)?.let { s ->
        return AutoPicture(s.photoId, s.faces.maxBy { it.size })
    }
    sources.filter { it.tagged > 1 && it.faces.size == 1 && !it.claimed }.minWithOrNull(order)?.let { s ->
        return AutoPicture(s.photoId, s.faces.single())
    }
    return sources.minWithOrNull(order)?.let { AutoPicture(it.photoId, null) }
}

/**
 * The whole-group crop of an image of [w]×[h] px: the largest square, centred on the middle of the
 * [faces] found (or on the image with none) as far as the image allows.
 */
fun groupCrop(w: Int, h: Int, faces: List<FaceBox>): CropRect {
    val sw = minOf(w, h).toFloat() / w
    val sh = minOf(w, h).toFloat() / h
    val cx = if (faces.isEmpty()) 0.5f else (faces.minOf { it.cx } + faces.maxOf { it.cx }) / 2f
    val cy = if (faces.isEmpty()) 0.5f else (faces.minOf { it.cy } + faces.maxOf { it.cy }) / 2f
    return CropRect((cx - sw / 2f).coerceIn(0f, 1f - sw), (cy - sh / 2f).coerceIn(0f, 1f - sh), sw, sh)
}

/** The network order of a person's automatic picture among their identities' pictures (people.md "Person name and picture"). */
private val automaticAvatarOrder = listOf("whatsapp", "telegram", "messenger", "gmessages")

/**
 * The picture the Automatic tile shows: the person's own picture while Automatic is the choice
 * ([chosen] false), otherwise the identity picture Automatic would give, by network order.
 */
fun automaticAvatar(current: String, chosen: Boolean, identities: List<IdentityInfo>): String {
    if (!chosen) return current
    return identities.filter { it.avatar.isNotBlank() }
        .minByOrNull { automaticAvatarOrder.indexOf(it.network).let { r -> if (r < 0) automaticAvatarOrder.size else r } }
        ?.avatar.orEmpty()
}

/** The largest face in the upright image at [path], or null when none is found or detection is unavailable. */
expect suspend fun findFace(path: String): FaceBox?

/** Every face in the upright image at [path], largest first; empty when none is found or detection is unavailable. */
expect suspend fun findFaces(path: String): List<FaceBox>

/** Copies a picture the app may read by its content URI into the app's cache for cropping; null when it cannot. */
expect fun copyContentPhoto(uri: String): String?

/** The crop screen's starting zoom and offsets that frame [face] with a margin, in a viewport of [view] px. */
fun faceFraming(w: Int, h: Int, view: Float, face: FaceBox): Triple<Float, Float, Float> {
    val zoom = (1f / (face.size * 2.2f)).coerceIn(1f, 6f)
    val scale = view / minOf(w, h) * zoom
    val mx = ((w * scale - view) / 2f).coerceAtLeast(0f)
    val my = ((h * scale - view) / 2f).coerceAtLeast(0f)
    val ox = ((0.5f - face.cx) * w * scale).coerceIn(-mx, mx)
    val oy = ((0.5f - face.cy) * h * scale).coerceIn(-my, my)
    return Triple(zoom, ox, oy)
}

/** One candidate picture: its key for the core, its picture, its network badge and a label. */
data class PhotoCandidate(val key: String, val avatar: String, val network: String, val label: String)

/** Whether Choose photo offers Shuffle: the person's automatic picture is a face cut from Google Photos. */
fun canShuffleGooglePhotosFace(automatic: String, identities: List<IdentityInfo>): Boolean =
    automatic.isNotBlank() && identities.any { it.network == "gphotos" && it.avatar == automatic }

/** A person's candidates: each identity's picture, once per picture. */
fun personPhotoCandidates(identities: List<IdentityInfo>): List<PhotoCandidate> =
    identities.filter { it.avatar.isNotBlank() }.distinctBy { it.avatar }.map {
        PhotoCandidate("${it.network}/${it.nativeId}", it.avatar, it.network, it.displayName.ifBlank { networkLabel(it.network) })
    }

/** A group's candidates: each conversation's picture, once per picture. */
fun groupPhotoCandidates(conversations: List<PersonChannel>): List<PhotoCandidate> =
    conversations.filter { it.avatar.isNotBlank() && it.nativeId.isNotBlank() }.distinctBy { it.avatar }.map {
        PhotoCandidate(it.nativeId, it.avatar, it.network, it.title.ifBlank { networkLabel(it.network) })
    }

/** The crop's result in fractions of the image, for [writeSquareCrop]. */
data class CropRect(val left: Float, val top: Float, val width: Float, val height: Float)

/**
 * The visible square of an image of [w]×[h] px shown in a square viewport of [view] px at [zoom]
 * (1 = the image just covers the viewport) moved by ([ox], [oy]) px from centred, as fractions.
 */
fun cropRect(w: Int, h: Int, view: Float, zoom: Float, ox: Float, oy: Float): CropRect {
    val scale = view / minOf(w, h) * zoom
    val side = view / scale
    val left = (w / 2f - (view / 2f + ox) / scale).coerceIn(0f, w - side)
    val top = (h / 2f - (view / 2f + oy) / scale).coerceIn(0f, h - side)
    return CropRect(left / w, top / h, side / w, side / h)
}

/** The largest move from centred that keeps the viewport inside the image, per axis. */
private fun maxOffset(imagePx: Int, other: Int, view: Float, zoom: Float): Float {
    val scale = view / minOf(imagePx, other) * zoom
    return ((imagePx * scale - view) / 2f).coerceAtLeast(0f)
}

/** A face's ring on the crop screen: its centre and radius in viewport px. */
data class FaceRing(val x: Float, val y: Float, val r: Float)

/** Where [face] of an image of [w]×[h] px shows in a square viewport of [view] px at [zoom], moved by ([ox], [oy]). */
fun faceRing(w: Int, h: Int, view: Float, zoom: Float, ox: Float, oy: Float, face: FaceBox): FaceRing {
    val scale = view / minOf(w, h) * zoom
    val left = view / 2f + ox - w * scale / 2f
    val top = view / 2f + oy - h * scale / 2f
    return FaceRing(left + face.cx * w * scale, top + face.cy * h * scale, face.size * minOf(w, h) * scale * 0.6f)
}

/** The index of the face whose ring holds the tap at ([x], [y]) viewport px, the nearest when rings overlap; null for none. */
fun faceAt(w: Int, h: Int, view: Float, zoom: Float, ox: Float, oy: Float, faces: List<FaceBox>, x: Float, y: Float): Int? =
    faces.indices.map { it to faceRing(w, h, view, zoom, ox, oy, faces[it]) }
        .map { (i, r) -> Triple(i, (r.x - x) * (r.x - x) + (r.y - y) * (r.y - y), r.r * r.r) }
        .filter { it.second <= it.third }
        .minByOrNull { it.second }?.first

/**
 * The crop a group photo of [w]×[h] px gives when the user picks face [chosen] among the [faces]
 * detection found (views.md "Choose photo"): that face framed with a margin, as with a solo photo;
 * null when there is no such face. It does not depend on the viewport's size.
 */
fun faceCrop(w: Int, h: Int, faces: List<FaceBox>, chosen: Int): CropRect? {
    val face = faces.getOrNull(chosen) ?: return null
    val view = 1000f
    val (zoom, ox, oy) = faceFraming(w, h, view, face)
    return cropRect(w, h, view, zoom, ox, oy)
}

/** How many Google Photos photos Choose photo shows before Show all. */
const val GPHOTOS_SHOWN = 12

/** One tile, header or button of the Choose photo grid. */
sealed interface PhotoOption {
    val key: String

    /** A picture the person already has from one of their identities. */
    data class Network(val candidate: PhotoCandidate) : PhotoOption { override val key get() = candidate.key }
    /** A sender logo, or Initials. */
    data class Logo(val tile: LogoTile) : PhotoOption { override val key get() = tile.key }
    /** The user's own photo, while it is the current choice. */
    data object Own : PhotoOption { override val key get() = "own" }
    data object Members : PhotoOption { override val key get() = "members" }
    data object Automatic : PhotoOption { override val key get() = "auto" }
    data object GooglePhotosHeader : PhotoOption { override val key get() = "gphotos-header" }
    data class GooglePhoto(val photo: GPhotosLocalPhoto) : PhotoOption { override val key get() = "gp:" + photo.uri }
    data class ShowAll(val total: Int) : PhotoOption { override val key get() = "gphotos-all" }
}

/**
 * The Choose photo grid in order (views.md "Choose photo"): the pictures the person already has
 * (identity pictures, then sender logos), the user's own photo while it is chosen, Automatic,
 * Initials, then From Google Photos: solo photos first, then group photos by fewest people tagged,
 * then newest; the first [GPHOTOS_SHOWN] unless [showAll], then Show all.
 */
fun choosePhotoOptions(
    candidates: List<PhotoCandidate>,
    logoTiles: List<LogoTile>,
    ownPhoto: Boolean,
    googlePhotos: List<GPhotosLocalPhoto>,
    showAll: Boolean = false,
    includeMembers: Boolean = false,
): List<PhotoOption> {
    val initials = logoKey("initials")
    val out = mutableListOf<PhotoOption>()
    candidates.mapTo(out) { PhotoOption.Network(it) }
    logoTiles.filter { it.key != initials }.mapTo(out) { PhotoOption.Logo(it) }
    if (ownPhoto) out += PhotoOption.Own
    out += PhotoOption.Automatic
    if (includeMembers) out += PhotoOption.Members
    logoTiles.filter { it.key == initials }.mapTo(out) { PhotoOption.Logo(it) }
    val photos = googlePhotos.distinctBy { it.uri }
        .sortedWith(compareBy<GPhotosLocalPhoto> { it.tagged.coerceAtLeast(1) }.thenByDescending { it.taken })
    if (photos.isNotEmpty()) {
        out += PhotoOption.GooglePhotosHeader
        val shown = if (showAll) photos else photos.take(GPHOTOS_SHOWN)
        shown.mapTo(out) { PhotoOption.GooglePhoto(it) }
        if (shown.size < photos.size) out += PhotoOption.ShowAll(photos.size)
    }
    return out
}

/** A Google Photos tile's label: its city and date, and for a group photo how many people are tagged. */
fun googlePhotoLabel(g: GPhotosLocalPhoto): String {
    val line = listOf(g.city, calendarDate(g.taken)).filter { it.isNotBlank() }.joinToString(" · ")
    return if (g.group) "$line\n${g.tagged} people" else line
}

/** A photo open on the crop screen: the faces found, the one it starts framed on, and whether the faces are ringed. */
private data class Cropping(val path: String, val faces: List<FaceBox> = emptyList(), val start: FaceBox? = null, val rings: Boolean = false)

/**
 * The Choose photo screen. [current] is the chosen candidate key, "" for Automatic, or null with
 * [ownPhoto] set for a photo of the user's own. [onPick] gets a candidate key, "" for Automatic;
 * [onOwn] gets the cropped file. A person's picker also offers [logoTiles] (sender-logos.md), with
 * the website-icon risk note under the grid when [riskNote], and every photo of the person on the phone
 * from Google Photos, [googlePhotos]. The Automatic tile shows [automatic], the picture Automatic gives.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ChoosePhotoDialog(
    api: Api,
    title: String,
    candidates: List<PhotoCandidate>,
    current: String?,
    ownPhoto: String,
    onPick: suspend (String) -> Unit,
    onOwn: suspend (String) -> Unit,
    onDismiss: () -> Unit,
    logoTiles: List<LogoTile> = emptyList(),
    riskNote: Boolean = false,
    brandLogoNote: Boolean = false,
    onShuffle: (suspend () -> Unit)? = null,
    googlePhotos: List<GPhotosLocalPhoto> = emptyList(),
    automatic: String = "",
    groupMembers: List<AvatarMember>? = null,
) {
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var cropping by remember { mutableStateOf<Cropping?>(null) }
    var showAll by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    fun run(block: suspend () -> Unit) {
        if (busy) return
        busy = true
        scope.launch {
            try { block(); onDismiss() } catch (e: Exception) { e.rethrowCancellation(); error = e.message ?: "Could not set the photo" }
            finally { busy = false }
        }
    }
    val pick = rememberPicker(onPicked = { _, f ->
        when {
            f == null -> {}
            !f.mime.startsWith("image/") -> error = "Pick a photo, not a video."
            else -> cropping = Cropping(f.path)
        }
    }, onError = { error = it })

    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            val crop = cropping
            if (crop != null) {
                CropPhoto(crop, title, onCancel = { cropping = null }, onDone = { out -> cropping = null; run { onOwn(out) } }, onError = { error = it; cropping = null })
                return@Surface
            }
            Scaffold(topBar = {
                TopAppBar(
                    title = { Text("Choose photo") },
                    navigationIcon = { IconButton(onClick = onDismiss) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) } },
                )
            }) { padding ->
                Column(Modifier.padding(padding).fillMaxSize().padding(horizontal = 12.dp)) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(vertical = 8.dp)) {
                        OutlinedButton(onClick = { pick(PickSource.Gallery) }, enabled = !busy) { Text("Choose from gallery…") }
                        OutlinedButton(onClick = { pick(PickSource.Camera) }, enabled = !busy) { Text("Take photo") }
                    }
                    error?.let { Text(it, color = MaterialTheme.colorScheme.error, modifier = Modifier.padding(bottom = 6.dp)) }
                    LazyVerticalGrid(GridCells.Adaptive(96.dp), modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(12.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        val options = choosePhotoOptions(candidates, logoTiles, current == null && ownPhoto.isNotBlank(), googlePhotos, showAll, includeMembers = groupMembers != null)
                        items(options, key = { it.key }, span = { o ->
                            GridItemSpan(if (o is PhotoOption.GooglePhotosHeader || o is PhotoOption.ShowAll) maxLineSpan else 1)
                        }) { o ->
                            when (o) {
                                is PhotoOption.Network -> Tile(o.candidate.label, selected = current == o.key, onClick = { run { onPick(o.key) } }) {
                                    Avatar(o.candidate.label, o.candidate.network, o.candidate.avatar, api, size = 72)
                                }
                                is PhotoOption.Logo -> LogoTileView(api, title, o.tile, current) { run { onPick(o.key) } }
                                PhotoOption.Own -> Tile("Your photo", selected = true, onClick = onDismiss) { Avatar(title, "", ownPhoto, api, size = 72) }
                                // What Automatic gives now: the best network picture, else the Google Photos picture.
                                PhotoOption.Automatic -> Tile("Automatic", selected = current == "", onClick = { run { onPick("") } }) {
                                    GroupPicture(title, automatic, groupMembers.orEmpty(), api, size = 72)
                                }
                                PhotoOption.Members -> Tile("Members", selected = current == o.key, onClick = { run { onPick(o.key) } }) {
                                    MemberAvatarCollage(title, groupMembers.orEmpty(), api, size = 72)
                                }
                                PhotoOption.GooglePhotosHeader ->
                                    Text("From Google Photos", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 8.dp))
                                // Every photo of the person on the phone (google-photos.md "Avatars"), copied for
                                // cropping: a solo photo framed on its face, a group photo's faces ringed to pick from.
                                is PhotoOption.GooglePhoto -> Tile(googlePhotoLabel(o.photo), selected = false, onClick = {
                                    if (!busy) scope.launch {
                                        busy = true
                                        try {
                                            val g = o.photo
                                            val copy = withContext(Dispatchers.Default) { copyContentPhoto(g.uri) }
                                            if (copy == null) error = "Could not open this photo" else {
                                                val faces = findFaces(copy)
                                                cropping = Cropping(copy, faces, faceForPicture(g.tagged, faces), rings = g.group && faces.size > 1)
                                            }
                                        } finally { busy = false }
                                    }
                                }) { Avatar(o.photo.city, "", "mxc://most.local/" + o.photo.uri, api, size = 72) }
                                is PhotoOption.ShowAll -> TextButton(onClick = { showAll = true }) { Text("Show all (${o.total})") }
                            }
                        }
                    }
                    if (onShuffle != null) {
                        TextButton(onClick = { run { onShuffle() } }) { Text("Shuffle Google Photos picture") }
                    }
                    if (brandLogoNote) {
                        Text(BRAND_LOGO_NOTE, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(vertical = 8.dp))
                    }
                    if (riskNote) {
                        Text(WEBSITE_ICON_RISK, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(vertical = 8.dp))
                    }
                }
            }
        }
    }
}

/** A sender-logo or Initials tile (views.md "Choose photo"). */
@Composable
private fun LogoTileView(api: Api, title: String, l: LogoTile, current: String?, onPick: () -> Unit) {
    val label = when (l.state) {
        "loading" -> l.label + "\nLoading…"
        "none" -> l.label + "\nNo icon"
        else -> l.label
    }
    Tile(label, selected = current == l.key, onClick = { if (l.selectable) onPick() }) {
        Box(contentAlignment = Alignment.BottomEnd) {
            // Initials and an icon still loading show the person's initial.
            Avatar(title, "", l.avatar, api, size = 72)
            if (l.verified) VerifiedBadge(22)
        }
    }
}

@Composable
private fun Tile(label: String, selected: Boolean, onClick: () -> Unit, picture: @Composable () -> Unit) {
    Column(
        Modifier.clip(RoundedCornerShape(12.dp)).clickable(onClick = onClick)
            .then(if (selected) Modifier.border(2.dp, MaterialTheme.colorScheme.primary, RoundedCornerShape(12.dp)) else Modifier)
            .padding(8.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        picture()
        Spacer(Modifier.height(4.dp))
        Text(label + if (selected) " ✓" else "", style = MaterialTheme.typography.labelMedium, maxLines = 2,
            overflow = TextOverflow.Ellipsis, textAlign = TextAlign.Center)
    }
}

/**
 * The crop screen: drag to move, pinch to zoom, a square frame with a circle guide. It starts framed
 * on [crop]'s start face; with rings, a group photo's faces are drawn and tapping one frames it.
 */
@Composable
private fun CropPhoto(crop: Cropping, name: String, onCancel: () -> Unit, onDone: (String) -> Unit, onError: (String) -> Unit) {
    val path = crop.path
    val face = crop.start
    val image by produceState<ImageBitmap?>(null, path) { value = withContext(Dispatchers.Default) { loadImageUpright(path, 2048) } }
    var zoom by remember { mutableFloatStateOf(1f) }
    var ox by remember { mutableFloatStateOf(0f) }
    var oy by remember { mutableFloatStateOf(0f) }
    var viewPx by remember { mutableFloatStateOf(0f) }
    var picked by remember(crop) { mutableStateOf(crop.faces.indexOf(face).takeIf { it >= 0 && crop.rings }) }
    val ringColor = MaterialTheme.colorScheme.primary
    val scope = rememberCoroutineScope()
    PlatformBackHandler(enabled = true, onBack = onCancel)
    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.Center, horizontalAlignment = Alignment.CenterHorizontally) {
        val img = image
        if (img == null) {
            Text("Loading…")
        } else {
            BoxWithConstraints(Modifier.fillMaxWidth().aspectRatio(1f).clipToBounds()) {
                // A detected face starts framed; the user can still move and zoom.
                val viewWidth = constraints.maxWidth.toFloat()
                androidx.compose.runtime.LaunchedEffect(img, face, viewWidth) {
                    if (face != null && viewWidth > 0f) {
                        val (z, x, y) = faceFraming(img.width, img.height, viewWidth, face)
                        zoom = z; ox = x; oy = y
                    }
                }
                Canvas(Modifier.fillMaxSize().pointerInput(img) {
                    detectTransformGestures { _, pan, gestureZoom, _ ->
                        zoom = (zoom * gestureZoom).coerceIn(1f, 6f)
                        val mx = maxOffset(img.width, img.height, size.width.toFloat(), zoom)
                        val my = maxOffset(img.height, img.width, size.width.toFloat(), zoom)
                        ox = (ox + pan.x).coerceIn(-mx, mx)
                        oy = (oy + pan.y).coerceIn(-my, my)
                    }
                }.pointerInput(img, crop) {
                    // A group photo: tapping a ringed face frames the crop on it.
                    if (crop.rings) detectTapGestures { tap ->
                        val view = size.width.toFloat()
                        val i = faceAt(img.width, img.height, view, zoom, ox, oy, crop.faces, tap.x, tap.y) ?: return@detectTapGestures
                        val (z, x, y) = faceFraming(img.width, img.height, view, crop.faces[i])
                        zoom = z; ox = x; oy = y; picked = i
                    }
                }) {
                    viewPx = size.width
                    val scale = size.width / minOf(img.width, img.height) * zoom
                    val w = img.width * scale
                    val h = img.height * scale
                    drawImage(img, srcOffset = IntOffset.Zero, srcSize = IntSize(img.width, img.height),
                        dstOffset = IntOffset((size.width / 2 + ox - w / 2).toInt(), (size.height / 2 + oy - h / 2).toInt()),
                        dstSize = IntSize(w.toInt(), h.toInt()))
                    // The circle the avatar shows, over a light dim outside it.
                    drawCircle(Color.White, radius = size.width / 2 - 2f, center = Offset(size.width / 2, size.height / 2), style = Stroke(width = 3f))
                    if (crop.rings) crop.faces.forEachIndexed { i, f ->
                        val r = faceRing(img.width, img.height, size.width, zoom, ox, oy, f)
                        drawCircle(if (i == picked) ringColor else Color.White.copy(alpha = 0.8f), radius = r.r, center = Offset(r.x, r.y),
                            style = Stroke(width = if (i == picked) 5f else 3f))
                    }
                }
            }
            Spacer(Modifier.height(16.dp))
            Text(if (crop.rings) "Tap the face of $name, or drag to move and pinch to zoom." else "Drag to move, pinch to zoom.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.height(16.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            TextButton(onClick = onCancel) { Text("Cancel") }
            Button(enabled = img != null && viewPx > 0f, onClick = {
                val i = img ?: return@Button
                val r = cropRect(i.width, i.height, viewPx, zoom, ox, oy)
                scope.launch {
                    val out = withContext(Dispatchers.Default) { writeSquareCrop(path, r.left, r.top, r.width, r.height, 512) }
                    if (out == null) onError("Could not crop this photo") else onDone(out)
                }
            }) { Text("Use photo") }
        }
    }
}

/** The current choice's key for [ChoosePhotoDialog]: a candidate key, "" for Automatic, null for an own photo. */
fun photoKey(photo: PhotoChoice?, group: Boolean): String? = when {
    photo == null -> ""
    photo.blob.isNotBlank() -> null
    !group && photo.logo.isNotBlank() -> logoKey(photo.logo)
    group && photo.members -> PhotoOption.Members.key
    group -> photo.conversation
    else -> photo.identity
}
