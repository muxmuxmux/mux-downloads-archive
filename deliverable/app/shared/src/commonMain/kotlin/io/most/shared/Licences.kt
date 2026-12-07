package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

/** The repository the About page links to (views.md "About"). */
const val SOURCE_URL = "https://github.com/muxmuxmux/mux/releases"

/** The version shown on the About page: versionName, versionCode and the git commit, if known. */
data class AppBuildInfo(val versionName: String, val versionCode: Long, val commit: String?) {
    val line: String get() = buildString {
        append(versionName.ifBlank { "unknown version" })
        append(" (build ").append(versionCode)
        if (!commit.isNullOrBlank()) append(", ").append(commit)
        append(")")
    }
}

/** This build's version (versionName and versionCode from the package, the commit from the build). */
@Composable
expect fun rememberAppBuildInfo(): AppBuildInfo

/**
 * The generated licence list (scripts/gen-licenses.py) as JSON, decompressed; null when the build did
 * not bundle it. Blocking: call it off the main thread.
 */
expect fun readBundledLicences(): String?

@Serializable
data class LicenceList(
    val app: AppLicence,
    val groups: List<LicenceGroup>,
    val components: List<LicenceComponent>,
    val texts: List<String>,
)

@Serializable
data class AppLicence(val license: String, val text: Int, val source: String)

@Serializable
data class LicenceGroup(val id: String, val title: String, val summary: String = "")

@Serializable
data class LicenceComponent(
    @SerialName("g") val group: String,
    @SerialName("n") val name: String,
    @SerialName("v") val version: String = "",
    @SerialName("l") val license: String = "",
    @SerialName("u") val url: String = "",
    @SerialName("t") val texts: List<Int> = emptyList(),
    val note: String = "",
)

/** Loads and caches the bundled list; a missing or unreadable file reads as null. */
object Licences {
    private val mutex = Mutex()
    private var cached: LicenceList? = null
    private val json = Json { ignoreUnknownKeys = true }

    suspend fun load(): LicenceList? = mutex.withLock {
        cached ?: withContext(Dispatchers.Default) {
            runCatching { readBundledLicences()?.let { json.decodeFromString<LicenceList>(it) } }.getOrNull()
        }.also { cached = it }
    }
}

@Composable
private fun rememberLicences(): Pair<Boolean, LicenceList?> {
    val state by produceState<Pair<Boolean, LicenceList?>>(false to null) { value = true to Licences.load() }
    return state
}

@Composable
private fun LicenceBackButton(onBack: () -> Unit) {
    IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) }
}

/** The rows of Settings → About (views.md "About"). */
@Composable
fun AboutRows(
    onLicence: () -> Unit,
    onOpenSource: () -> Unit,
    row: @Composable (title: String, summary: String, onClick: (() -> Unit)?) -> Unit,
) {
    val build = rememberAppBuildInfo()
    val uri = LocalUriHandler.current
    row(MuxName, "A personal, on-device unified inbox. Chats, email, contacts and calendars in one list, " +
        "grouped by person. Everything stays on your devices.", null)
    row("Version", build.line, null)
    row("Licence", "mux is free software under the GNU AGPL-3.0. Tap to read the licence.", onLicence)
    row("Website", "getmux.app") { runCatching { uri.openUri("https://getmux.app") } }
    row("Android downloads", "GitHub Releases") { runCatching { uri.openUri("https://github.com/muxmuxmux/mux/releases") } }
    row("Source code on GitHub", SOURCE_URL.removePrefix("https://")) { runCatching { uri.openUri(SOURCE_URL) } }
    // Issues go to the redacted feedback report, which every edition can send (views.md "About").
    row("Report an issue", "Send a feedback report by email") { FeedbackHost.open() }
    row("Open-source licences", "The third-party components in the app, with their licences", onOpenSource)
}

/** Open-source licences (views.md "About"): every bundled component by group, with a filter. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun OpenSourceLicencesScreen(onBack: () -> Unit, onOpen: (Int) -> Unit) {
    val (loaded, list) = rememberLicences()
    var query by remember { mutableStateOf("") }
    Scaffold(topBar = {
        TopAppBar(title = { Text("Open-source licences") }, navigationIcon = { LicenceBackButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            when {
                !loaded -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
                list == null -> Text("This build has no licence list. Rebuild with deliverable/scripts/build-all.sh.",
                    modifier = Modifier.padding(16.dp))
                else -> {
                    SharedSearchField(query, { query = it }, "Filter by name or licence",
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp))
                    val q = query.trim()
                    val shown = remember(list, q) {
                        list.components.withIndex().filter { (_, c) ->
                            q.isEmpty() || c.name.contains(q, ignoreCase = true) || c.license.contains(q, ignoreCase = true)
                        }
                    }
                    LazyColumn(Modifier.fillMaxSize()) {
                        if (q.isEmpty()) {
                            item {
                                Text("${list.components.size} components. mux itself is under the ${list.app.license}.",
                                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
                            }
                        }
                        for (g in list.groups) {
                            val rows = shown.filter { it.value.group == g.id }
                            if (rows.isEmpty()) continue
                            item(key = "g:" + g.id) {
                                Column(Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp)) {
                                    Text("${g.title} (${rows.size})", style = MaterialTheme.typography.titleSmall,
                                        color = MaterialTheme.colorScheme.primary)
                                    if (g.summary.isNotBlank()) {
                                        Text(g.summary, style = MaterialTheme.typography.bodySmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                                    }
                                }
                            }
                            items(rows, key = { "c:" + it.index }) { (i, c) ->
                                Column(Modifier.fillMaxWidth().clickable { onOpen(i) }.padding(horizontal = 16.dp, vertical = 10.dp)) {
                                    Text(c.name, fontWeight = FontWeight.Medium)
                                    Text(listOf(c.version, c.license).filter { it.isNotBlank() }.joinToString(" · "),
                                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

/**
 * One licence in full (views.md "About"): a component's name, version, licence, link and texts, or,
 * for [component] -1, most's own GNU AGPL-3.0.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LicenceTextScreen(component: Int, onBack: () -> Unit) {
    val (loaded, list) = rememberLicences()
    val c = list?.components?.getOrNull(component)
    val uri = LocalUriHandler.current
    Scaffold(topBar = {
        TopAppBar(title = { Text(if (component < 0) "Licence" else c?.name ?: "Licence", maxLines = 1) },
            navigationIcon = { LicenceBackButton(onBack) })
    }) { padding ->
        when {
            !loaded -> Box(Modifier.padding(padding).fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
            list == null || (component >= 0 && c == null) ->
                Text("This build has no licence list. The full GNU AGPL-3.0 is at https://www.gnu.org/licenses/agpl-3.0.html.",
                    modifier = Modifier.padding(padding).padding(16.dp))
            else -> {
                val texts = if (c == null) listOf(list.app.text) else c.texts
                LazyColumn(Modifier.padding(padding).fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    item {
                        Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                            if (c == null) {
                                Text("mux is free software: you can redistribute it and/or modify it under the terms of the " +
                                    "GNU Affero General Public License, version 3. Its source code is at $SOURCE_URL.")
                                TextButton(onClick = { runCatching { uri.openUri(SOURCE_URL) } }) { Text("Source code on GitHub") }
                            } else {
                                Text(listOf(c.version, c.license).filter { it.isNotBlank() }.joinToString(" · "),
                                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                                if (c.note.isNotBlank()) Text(c.note, style = MaterialTheme.typography.bodySmall,
                                    modifier = Modifier.padding(top = 6.dp))
                                if (c.url.isNotBlank()) {
                                    TextButton(onClick = { runCatching { uri.openUri(c.url) } }) {
                                        Text(c.url.removePrefix("https://"), maxLines = 1)
                                    }
                                }
                                if (c.texts.isEmpty()) Text("No licence text was found for this component.")
                            }
                        }
                        HorizontalDivider()
                    }
                    items(texts.size) { k ->
                        val text = list.texts.getOrNull(texts[k]) ?: ""
                        Column(Modifier.padding(horizontal = 16.dp)) {
                            SelectionContainer {
                                Text(text, fontFamily = FontFamily.Monospace, fontSize = 11.sp, lineHeight = 15.sp)
                            }
                            if (k < texts.lastIndex) HorizontalDivider(Modifier.padding(top = 8.dp))
                        }
                    }
                }
            }
        }
    }
}
