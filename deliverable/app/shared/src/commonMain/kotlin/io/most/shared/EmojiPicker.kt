package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.material3.OutlinedTextField
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.background
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.key
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

// The emoji picker of the composer and of reactions (views.md "Attachments and emoji").

/** What the Stickers and GIFs tabs need: the chat's media features and how to send a pick. */
class StickerSource(
    val api: Api,
    val media: MediaFeatures,
    /** Sends a received sticker or GIF again (it points at the same stored file). */
    val onSendItem: (Item) -> Unit,
    /** Sends a GIF found by search. */
    val onSendGif: (GifResult) -> Unit,
)

suspend fun Api.setGiphyKey(key: String) {
    client.call("settings.set_giphy_key", buildJsonObject { put("text", key) })
}

suspend fun Api.giphyKey(): String =
    ((client.call("settings.get") as? JsonObject)?.get("giphy_key") as? JsonPrimitive)?.content.orEmpty()

/**
 * The one picker of the composer (views.md "Attachments and emoji"): Emoji, and with [stickers] the
 * Stickers and GIFs tabs. [allowed] non-empty limits the emoji (a chat that takes only some
 * reactions).
 */
@Composable
fun EmojiPickerDialog(
    api: Api, allowed: List<String>, onPick: (String) -> Unit, onDismiss: () -> Unit, keepOpen: Boolean = true,
    stickers: StickerSource? = null,
) {
    var section by remember { mutableIntStateOf(0) }
    AlertDialog(
        onDismissRequest = onDismiss,
        text = {
            Column {
                if (stickers != null) {
                    Row(Modifier.fillMaxWidth().padding(bottom = 6.dp)) {
                        listOf("Emoji", "Stickers", "GIFs").forEachIndexed { i, name ->
                            Text(name, style = MaterialTheme.typography.labelLarge, textAlign = TextAlign.Center,
                                modifier = Modifier.weight(1f).clip(RoundedCornerShape(10.dp))
                                    .background(if (i == section) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface)
                                    .clickable { section = i }.padding(vertical = 6.dp))
                        }
                    }
                }
                when {
                    stickers == null || section == 0 -> EmojiGrid(api, allowed) {
                        api.recentEmoji.record(it.glyph)
                        onPick(it.value)
                        if (!keepOpen) onDismiss()
                    }
                    section == 1 -> ReceivedGrid(stickers, wantStickers = true, onDismiss)
                    else -> GifTab(stickers, onDismiss)
                }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text("Done") } },
    )
}

@Composable
internal fun EmojiGrid(api: Api, allowed: List<String>, onPick: (EmojiChoice) -> Unit) {
    val catalog by produceState<EmojiCatalog?>(null) {
        value = withContext(Dispatchers.Default) { bundledEmojiCatalog }
    }
    val storedGlyphs by api.recentEmoji.glyphs.collectAsState()
    LaunchedEffect(api) { api.recentEmoji.load() }
    val choices = remember(catalog, allowed) { catalog?.permitted(allowed).orEmpty() }
    val recent = remember(storedGlyphs, choices) { recentEmojiChoices(storedGlyphs, choices) }
    val categories = remember(catalog, allowed, choices) {
        if (allowed.isEmpty()) catalog?.categories.orEmpty()
        else listOf(EmojiCategory("Available reactions", "✓", choices))
    }
    var tab by remember(allowed) { mutableStateOf<String?>(null) }
    var searching by remember { mutableStateOf(false) }
    var query by remember { mutableStateOf("") }
    val current = tab ?: if (recent.isNotEmpty()) RecentCategory else categories.firstOrNull()?.label
    val shown = if (current == RecentCategory) recent else categories.firstOrNull { it.label == current }?.choices.orEmpty()
    val categoryScroll = rememberScrollState()
    val choose: (EmojiChoice) -> Unit = { choice ->
        tab = current
        onPick(choice)
    }
    Column {
        if (searching) {
            SharedSearchField(query, { query = it }, "Search emoji", focus = rememberFocusOnShow(),
                onExit = { searching = false; query = "" })
        } else {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Row(Modifier.weight(1f).horizontalScroll(categoryScroll)) {
                    EmojiCategoryButton(RecentCategory, current == RecentCategory, onClick = { tab = RecentCategory }) {
                        Icon(Glyphs.Clock, null, modifier = Modifier.size(20.dp))
                    }
                    for (category in categories) {
                        EmojiCategoryButton(category.label, current == category.label, onClick = { tab = category.label }) {
                            Text(category.icon, fontSize = 21.sp)
                        }
                    }
                }
                IconButton(onClick = {
                    // Preserve the selected category, including an implicit Recent tab.
                    tab = current
                    searching = true
                }) {
                    Icon(Glyphs.Search, contentDescription = "Search emoji", modifier = Modifier.size(22.dp))
                }
            }
        }
        if (catalog == null) {
            Note("Loading emoji…")
        } else if (searching && query.isNotBlank()) {
            key(query, allowed) {
                val found by produceState<List<EmojiChoice>?>(null) {
                    value = withContext(Dispatchers.Default) { searchEmoji(choices, query) }
                }
                val results = found
                when {
                    results == null -> Unit
                    results.isEmpty() -> Note("No matching emoji")
                    else -> EmojiCells(results, choose)
                }
            }
        } else {
            if (current == RecentCategory) Text(RecentCategory, style = MaterialTheme.typography.labelMedium,
                modifier = Modifier.padding(top = 6.dp))
            when {
                current == RecentCategory && shown.isEmpty() -> Note("No recently used emoji")
                shown.isEmpty() -> Note("No emoji available")
                else -> key(current) { EmojiCells(shown, choose) }
            }
        }
    }
}

private const val RecentCategory = "Recently used"

@Composable
private fun EmojiCategoryButton(label: String, selected: Boolean, onClick: () -> Unit, content: @Composable () -> Unit) {
    Box(Modifier.size(40.dp).clip(RoundedCornerShape(10.dp))
        .background(if (selected) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface)
        .selectable(selected, onClick = onClick, role = Role.Tab)
        .semantics { contentDescription = label }, contentAlignment = Alignment.Center) {
        content()
    }
}

@Composable
private fun EmojiCells(choices: List<EmojiChoice>, onPick: (EmojiChoice) -> Unit) {
    LazyVerticalGrid(GridCells.Adaptive(44.dp), Modifier.heightIn(max = 360.dp).padding(top = 8.dp)) {
        items(choices, key = { it.value }) { emoji ->
            Box(Modifier.aspectRatio(1f).clip(RoundedCornerShape(10.dp))
                .clickable(onClickLabel = "Choose ${emoji.name}") { onPick(emoji) }
                .semantics { contentDescription = emoji.name }, contentAlignment = Alignment.Center) {
                Text(emoji.glyph, fontSize = 26.sp, maxLines = 1)
            }
        }
    }
}

/** Received stickers, or received GIFs, newest first; tapping one asks to send it. */
@Composable
private fun ReceivedGrid(src: StickerSource, wantStickers: Boolean, onDismiss: () -> Unit) {
    val all by produceState<List<Item>?>(null) {
        value = try { src.api.recentStickers() } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
    }
    val list = all?.filter { (it.eventType == "m.sticker") == wantStickers }
    val kind = if (wantStickers) "sticker" else "gif"
    val takes = src.media.kinds.containsKey(kind)
    var confirm by remember { mutableStateOf<Item?>(null) }
    Column {
        if (!takes) Note(if (wantStickers) "This chat does not take stickers." else "This chat does not take GIFs.")
        when {
            list == null -> Note("Loading…")
            list.isEmpty() -> Note(if (wantStickers) "Stickers you receive show up here." else "GIFs you receive show up here.")
            else -> LazyVerticalGrid(GridCells.Fixed(3), Modifier.heightIn(max = 360.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                items(list, key = { it.id }) { item ->
                    val bmp by produceState<ImageBitmap?>(null, item.blobRef) {
                        value = src.api.mediaPath("mxc://most.local/${item.blobRef}")?.let {
                            if (item.isVideo()) decodeVideoFrame(it, 240) else decodeImageFile(it, 240)
                        }
                    }
                    Box(Modifier.aspectRatio(1f).clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
                        .clickable(enabled = takes) { confirm = item }, contentAlignment = Alignment.Center) {
                        bmp?.let { Image(it, contentDescription = item.summary, contentScale = ContentScale.Fit, modifier = Modifier.fillMaxWidth()) }
                            ?: Text(if (wantStickers) "Sticker" else "GIF", style = MaterialTheme.typography.labelSmall)
                    }
                }
            }
        }
    }
    confirm?.let { item ->
        AlertDialog(
            onDismissRequest = { confirm = null },
            title = { Text(if (wantStickers) "Send this sticker?" else "Send this GIF?") },
            confirmButton = { TextButton(onClick = { confirm = null; onDismiss(); src.onSendItem(item) }) { Text("Send") } },
            dismissButton = { TextButton(onClick = { confirm = null }) { Text("Cancel") } },
        )
    }
}

/** Received GIFs, plus search once the user has added a Giphy key (chat-networks.md "GIF search"). */
@Composable
private fun GifTab(src: StickerSource, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    val services = rememberDeviceServices()
    var key by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) { key = try { src.api.giphyKey() } catch (e: Exception) { e.rethrowCancellation(); "" } }
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf<List<GifResult>?>(null) }
    var keyDraft by remember { mutableStateOf("") }
    var confirm by remember { mutableStateOf<GifResult?>(null) }
    val k = key
    Column {
        if (k != null && k.isNotBlank()) {
            SharedSearchField(query, { query = it }, "Search GIFs")
            LaunchedEffect(query) {
                if (query.isBlank()) { results = null; return@LaunchedEffect }
                delay(400)
                results = services.searchGifs(k, query)
            }
        }
        val found = results
        if (found != null) {
            if (found.isEmpty()) Note("No GIFs found.")
            else LazyVerticalGrid(GridCells.Fixed(3), Modifier.heightIn(max = 340.dp).padding(top = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                items(found, key = { it.id }) { g ->
                    val bmp by produceState<ImageBitmap?>(null, g.previewUrl) {
                        value = services.download(g.previewUrl, "gif-preview.gif")?.let { decodeImageFile(it, 240) }
                    }
                    Box(Modifier.aspectRatio(1f).clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceVariant)
                        .clickable(enabled = src.media.kinds.containsKey("gif")) { confirm = g }, contentAlignment = Alignment.Center) {
                        bmp?.let { Image(it, contentDescription = g.title, contentScale = ContentScale.Crop, modifier = Modifier.fillMaxWidth()) }
                            ?: Text("GIF", style = MaterialTheme.typography.labelSmall)
                    }
                }
            }
        } else {
            ReceivedGrid(src, wantStickers = false, onDismiss)
        }
        if (k != null && k.isBlank()) {
            Note("To search GIFs, add a free Giphy API key: sign in at developers.giphy.com, create an API app and paste its key here.")
            Row(verticalAlignment = Alignment.CenterVertically) {
                OutlinedTextField(keyDraft, { keyDraft = it }, singleLine = true, placeholder = { Text("Giphy API key") }, modifier = Modifier.weight(1f))
                TextButton(enabled = keyDraft.isNotBlank(), onClick = {
                    val v = keyDraft.trim()
                    scope.launch { if (runAction { src.api.setGiphyKey(v) } == null) key = v }
                }) { Text("Save") }
            }
        }
    }
    confirm?.let { g ->
        AlertDialog(
            onDismissRequest = { confirm = null },
            title = { Text("Send this GIF?") },
            confirmButton = { TextButton(onClick = { confirm = null; onDismiss(); src.onSendGif(g) }) { Text("Send") } },
            dismissButton = { TextButton(onClick = { confirm = null }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun Note(text: String) {
    Text(text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(vertical = 8.dp))
}
