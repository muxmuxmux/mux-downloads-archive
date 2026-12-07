package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Google Photos (google-photos.md): Takeout exports read for their metadata only. The core
// downloads and reads the parts; the platform opens the in-app browser, the watched folder and the
// file picker, and reports the network.

@Serializable
data class GPhotosStats(val photos: Int = 0, val people: Int = 0, val withGeo: Int = 0, val places: Int = 0, val local: Int = 0, val lastTs: Long = 0)

@Serializable
data class GPhotosPart(
    val id: Long = 0,
    val name: String = "",
    val size: Long = 0,
    val origin: String = "",
    val exportId: String = "",
    val index: Int = -1,
    val state: String = "",
    val bytes: Long = 0,
    val sidecars: Int = 0,
    val photos: Int = 0,
    val error: String = "",
    val attempts: Int = 0,
    val updatedTs: Long = 0,
    val doneTs: Long = 0,
    /** The bytes the download fetched: only the sidecars in precision mode ("ranges"). */
    val fetched: Long = 0,
    /** How a download was read: "ranges" (only the sidecars) or "stream". */
    val mode: String = "",
    /** In precision mode, how many sidecars the part holds: its progress is [sidecars] of these. */
    val sidecarsTotal: Int = 0,
    val resumeInBrowser: Boolean = false,
)

@Serializable
data class GPhotosExport(
    val id: String = "",
    val itemId: Long = 0,
    val conversationId: Long = 0,
    val ts: Long = 0,
    val expires: Long = 0,
    val expired: Boolean = false,
    val links: List<String> = emptyList(),
    val manage: String = "",
    val parts: Int = 0,
    val done: Int = 0,
) {
    val complete: Boolean get() = parts > 0 && done >= parts
}

@Serializable
data class GPhotosSettings(val wifiOnly: Boolean = true, val deleteAfter: Boolean = false, val parallel: Int = 3)

/** Parts at once: the next choice, 1 → 2 → 3 → 1. */
fun nextParallel(n: Int): Int = if (n >= 3) 1 else n + 1

@Serializable
data class GPhotosDeviceStats(val total: Int = 0, val withPlace: Int = 0, val placeUnread: Int = 0)

/** Whether to ask for where photos were taken: phone photos are indexed, none has a place, and access is off. */
fun needsPhotoLocation(d: GPhotosDeviceStats, locationAccess: Boolean): Boolean = !locationAccess && d.total > 0 && d.withPlace == 0

const val PhotoLocationPrompt = "Allow mux to read where your photos were taken"

/** The stored Google session as the core shows it: the account and when the schedule ends, never a cookie. */
@Serializable
data class GPhotosSession(val account: String = "", val endsTs: Long = 0)

@Serializable
data class GPhotosStatus(
    val device: GPhotosDeviceStats = GPhotosDeviceStats(),
    val stats: GPhotosStats = GPhotosStats(),
    val parts: List<GPhotosPart> = emptyList(),
    val exports: List<GPhotosExport> = emptyList(),
    val settings: GPhotosSettings = GPhotosSettings(),
    val metered: Boolean = false,
    /** Battery Saver is on, or the battery is low and not charging: downloads wait (google-photos.md "Battery"). */
    @kotlinx.serialization.SerialName("battery_low") val batteryLow: Boolean = false,
    val busy: Boolean = false,
    val waiting: Int = 0,
    /** The stored session (google-photos.md "The stored Google session"), or null when signed out. */
    val session: GPhotosSession? = null,
    /** Each export's automatic start: "started", "sign_in", "browser" or "expired". */
    val auto: Map<String, String> = emptyMap(),
    /** When the export schedule ended and its session was deleted, until a new Setup; 0 for none. */
    val scheduleEnded: Long = 0,
    /** A .tgz part had to start again from byte 0: the hint to choose .zip, until it is closed. */
    val tgzTip: Boolean = false,
)

/** The Google Photos account's sign-in trouble (login-and-health.md): the export waiting for it, or null. */
fun signInExport(s: GPhotosStatus?): GPhotosExport? {
    s ?: return null
    return s.exports.firstOrNull { e ->
        !e.expired && !e.complete &&
            (s.auto[e.id] == "sign_in" || s.parts.any { it.exportId == e.id && it.state == "sign_in" && !it.resumeInBrowser })
    }
}

/**
 * Whether Google Photos is set up: a stored sign-in, an index, an export email or a part. Before
 * that the page shows only the explanation and Set up.
 */
fun gphotosSetUp(s: GPhotosStatus): Boolean =
    s.session != null || s.stats.photos > 0 || s.exports.isNotEmpty() || s.parts.isNotEmpty() || s.scheduleEnded > 0

/**
 * When the next scheduled export should arrive: a month after the newest export email, else a
 * month after Setup (a year before the session ends); null without either.
 */
fun nextExportExpected(s: GPhotosStatus): Long? {
    val month = 30L * 24 * 3600_000
    val newest = s.exports.maxOfOrNull { it.ts }?.takeIf { it > 0 }
    val setup = s.session?.endsTs?.takeIf { it > 0 }?.let { it - 365L * 24 * 3600_000 }
    val from = newest ?: setup ?: return null
    if (s.session == null) return null
    return from + month
}

/** Settings' line for the stored session: "Sign-in saved until 24 Nov 2027". */
fun sessionLine(s: GPhotosSession): String = "Sign-in saved until ${shortDate(s.endsTs)} ${localParts(s.endsTs).year}"

const val ScheduleEndedText = "Your Google Photos export schedule has ended. Set up again to keep importing."

@Serializable
data class GPhotosLocalPhoto(val uri: String = "", val taken: Long = 0, val city: String = "", val tagged: Int = 1) {
    /** Whether others are tagged in the photo with the person. */
    val group get() = tagged > 1
}

@Serializable
private data class GPhotosAvatars(val photos: List<GPhotosLocalPhoto> = emptyList())

suspend fun Api.gphotosStatus(): GPhotosStatus = client.request("gphotos.status")

suspend fun Api.gphotosSetSettings(wifiOnly: Boolean? = null, deleteAfter: Boolean? = null, parallel: Int? = null) {
    client.call("gphotos.set_settings", buildJsonObject {
        wifiOnly?.let { put("wifi_only", it) }
        deleteAfter?.let { put("delete_after", it) }
        parallel?.let { put("parallel", it) }
    })
}

suspend fun Api.gphotosForget() { client.call("gphotos.forget") }

suspend fun Api.gphotosCancel() { client.call("gphotos.cancel") }

/** Sign out: the stored Google session is deleted; new exports wait for the next sign-in. */
suspend fun Api.gphotosSignOut() { client.call("gphotos.signout") }

suspend fun Api.gphotosDismissScheduleEnded() { client.call("gphotos.schedule.dismiss") }

suspend fun Api.gphotosDismissTgzTip() { client.call("gphotos.tgz_tip.dismiss") }

const val TgzTipText = "Tip: choose .zip for future exports so downloads can resume"

/** Every photo on the phone a person is tagged in, solo photos first, each newest first (google-photos.md "Avatars"). */
suspend fun Api.gphotosAvatars(personId: Long): List<GPhotosLocalPhoto> =
    client.request<GPhotosAvatars>("gphotos.avatars", buildJsonObject { put("person_id", personId) }).photos

@kotlinx.serialization.Serializable
private data class GPhotosShuffled(val shuffled: Boolean = false)

/** Shuffle (google-photos.md "Every Google Photos name is a person"): drops the automatic face so the pass picks another photo. */
suspend fun Api.gphotosShuffleFace(personId: Long): Boolean =
    client.request<GPhotosShuffled>("gphotos.shuffle_face", buildJsonObject { put("person_id", personId) }).shuffled

/** Whether the platform can read Google Photos exports. */
enum class GPhotosAccess { Unavailable, Available }

/** The platform's side of Google Photos. Android sets it at start; elsewhere it stays unavailable. */
object GPhotosHook {
    val access = MutableStateFlow(GPhotosAccess.Unavailable)

    /** Starts a face pass now (Android, where faces are cut); null where no face pass runs. */
    var facesNow: (() -> Unit)? = null

    /** The watched folder's name, such as "Download/Takeout", or "" with none. */
    val folder = MutableStateFlow("")

    /** Whether most may read the phone's photos (Match photos on this phone). */
    val mediaAccess = MutableStateFlow(false)
    val libraryAccess = MutableStateFlow(PhotoLibraryAccess())
    var requestMediaAccess: (() -> Unit)? = null

    /** Whether most may post notifications (the Setup wizard's third permission). */
    val notificationsAccess = MutableStateFlow(true)

    /** The Setup wizard’s optional photo location and notification permissions, then [done]. */
    var requestOptionalSetupPermissions: ((done: () -> Unit) -> Unit)? = null

    /** Whether most may read where the phone's photos were taken (ACCESS_MEDIA_LOCATION). */
    val locationAccess = MutableStateFlow(true)

    /** Asks for ACCESS_MEDIA_LOCATION, or opens the app's settings when Android no longer asks. */
    var requestLocation: (() -> Unit)? = null

    /** A note for the screen, such as a folder Android refused. */
    val note = MutableStateFlow("")

    /** Opens the in-app browser on an export's part links. Called only after the user's Continue. */
    var openExport: ((links: List<String>, exportId: String) -> Unit)? = null

    /** Opens the folder picker at Download/. */
    var chooseFolder: (() -> Unit)? = null

    /** Looks at the watched folder now (Import now). */
    var scanNow: (() -> Unit)? = null

    /** Picks one archive part with the system file picker. */
    var pickFile: (() -> Unit)? = null

    /** Releases the folder grant. */
    var stopFolder: (() -> Unit)? = null

    /** Asks for the photo permission and matches the phone's photos. */
    var matchPhotos: (() -> Unit)? = null

    /** Opens Google Photos at its People page (Name people), the app when installed, else the site. */
    var openGooglePhotosPeople: (() -> Unit)? = null

    /** Opens the Takeout browser on Takeout's start page with the setup guide (google-photos.md "Setup"). */
    var openSetup: (() -> Unit)? = null

    /** Opens a photo on the phone full screen, in the phone's photo viewer. */
    var openPhoto: ((uri: String) -> Unit)? = null

    /** The viewer's Show on map: the Map with the Photos layer, centred on this photo (set by the Map, google-photos.md). */
    var showOnMap: ((photo: GPhotosPersonPhoto) -> Unit)? = null
}

/**
 * "Google Photos export ready · 6 parts · links expire 1 Dec" (google-photos.md step 2). An email
 * that links only the export's Manage page does not say how many parts there are.
 */
fun exportLine(e: GPhotosExport, now: Long): String = when {
    e.parts > 0 && e.done >= e.parts -> "Google Photos export read · ${plural(e.parts, "part")}"
    e.expired -> "Links expired on ${shortDate(e.expires)}; ask Takeout for a new export"
    else -> "Google Photos export ready" + (if (e.parts > 0) " · ${plural(e.parts, "part")}" else "") +
        (if (e.done > 0) " · ${plural(e.done, "part")} read" else "") + " · links expire ${shortDate(e.expires)}"
}

private val takeoutArchive = Regex("^https://takeout\\.google\\.com/manage/archive/([A-Za-z0-9_-]+)")
private val takeoutDownload = Regex("^https://takeout\\.google\\.com/[^?#]*download[^?#]*\\?(.*)$")

/**
 * A Takeout link from an export email (google-photos.md step 1): the export's Manage page, directly
 * or as the continue address of Google's account chooser, or a part's download link. Gives the
 * address the Takeout browser loads and the export's ID, the same ID the core gives the export.
 */
fun takeoutLink(url: String): Pair<String, String>? {
    val u = url.trim().replace("&amp;", "&")
    if (u.startsWith("https://accounts.google.com/")) {
        val c = Regex("[?&]continue=([^&#]+)").find(u)?.groupValues?.get(1) ?: return null
        return takeoutLink(urlDecode(c))
    }
    takeoutArchive.find(u)?.let { return it.value to it.groupValues[1] }
    takeoutDownload.find(u)?.let { m ->
        val j = Regex("(?:^|&)j=([^&#]+)").find(m.groupValues[1])?.groupValues?.get(1) ?: return null
        return u to urlDecode(j)
    }
    return null
}

/**
 * The Takeout browser's part links, by part index: [known] plus [read] from the page, each read link
 * with its "i" parameter or, without one, after the last index known. A part keeps its first link.
 */
fun mergePartLinks(known: List<Pair<Int, String>>, read: List<Pair<Int?, String>>): List<Pair<Int, String>> {
    val byIndex = mutableMapOf<Int, String>()
    for ((i, link) in known) byIndex[i] = link
    val seen = known.map { it.second }.toMutableSet()
    for ((i, link) in read) {
        if (link in seen) continue
        seen += link
        val index = i ?: ((byIndex.keys.maxOrNull() ?: -1) + 1)
        byIndex.putIfAbsent(index, link)
    }
    return byIndex.entries.sortedBy { it.key }.map { it.key to it.value }
}

private fun plural(n: Int, one: String) = if (n == 1) "1 $one" else "$n ${one}s"

private val monthsShort = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")

/** "1 Dec" from Unix milliseconds, in the device's zone. */
fun shortDate(ms: Long): String {
    val d = localParts(ms)
    return "${d.day} ${monthsShort[d.month - 1]}"
}

/** One part's line: "takeout-…-001.zip · reading · 1,240 photos" or its error. */
fun partLine(p: GPhotosPart): String {
    val state = when (p.state) {
        "done" -> "read"
        "reading" -> if (p.size > 0 && p.bytes > 0) "reading ${(p.bytes * 100 / p.size).coerceIn(0, 100)}%" else "reading"
        "waiting" -> p.error.ifBlank { "waiting" }
        "sign_in" -> if (p.resumeInBrowser) "ready to resume" else "sign in again"
        "failed" -> "failed: ${p.error}"
        "queued" -> if (p.error.isNotBlank()) p.error else "queued"
        else -> p.state
    }
    val photos = if (p.sidecars > 0) " · ${p.sidecars} photos" else ""
    return "${p.name} · $state$photos"
}

/**
 * The sign-in note in the Takeout browser's first step (google-photos.md "The Takeout browser"): the
 * browser opens at once, and this one line says what happens to the sign-in.
 */
const val TakeoutSignInNote = "mux keeps this Google sign-in encrypted on the phone so new exports download by themselves. " +
    "Sign out anytime in Settings → Google Photos."

/** Why unnamed faces don't come in, and what to do (google-photos.md "People without a name"). */
const val NamePeopleText = "Google Takeout exports only the people you have named in Google Photos: faces you haven't " +
    "named leave no trace in the export, and mux doesn't recognise faces itself. Open Google Photos, go to People, tap a " +
    "face and add a name (you can pick one of your contacts). The next export brings every named person in, with their " +
    "photos, places and links, and mux suggests merging them with your contacts."

const val GPhotosPrivacyText = "mux reads only the photos' details (when, the city, the names you gave). It never copies " +
    "or uploads a photo, and downloads are read as they arrive, never saved."

/** Settings → Import → Google Photos (google-photos.md "Settings"). */
@Composable
fun GooglePhotosPage(api: Api) {
    var status by remember { mutableStateOf<GPhotosStatus?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var reload by remember { mutableStateOf(0) }
    var confirmForget by remember { mutableStateOf(false) }
    var naming by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val access by GPhotosHook.access.collectAsState()
    val folder by GPhotosHook.folder.collectAsState()
    val media by GPhotosHook.mediaAccess.collectAsState()
    val library by GPhotosHook.libraryAccess.collectAsState()
    val note by GPhotosHook.note.collectAsState()
    LaunchedEffect(reload) {
        status = try { api.gphotosStatus().also { GPhotosState.status.value = it } } catch (e: Exception) { e.rethrowCancellation(); error = e.message; status }
    }
    LaunchedEffect(Unit) { api.client.events.collect { if (it.type() == "gphotos.changed") reload++ } }
    fun act(block: suspend () -> Unit) {
        scope.launch { try { block(); error = null; reload++ } catch (e: Exception) { e.rethrowCancellation(); error = e.message } }
    }
    val s = status ?: GPhotosStatus()
    val now = MinuteClock.now

    var settingUp by remember { mutableStateOf(false) }
    var advanced by remember { mutableStateOf(false) }
    if (settingUp) GPhotosWizard(api, onDismiss = { settingUp = false; reload++ })

    // Before Setup: the explanation and one big Set up (google-photos.md "Settings").
    if (!gphotosSetUp(s)) {
        for (line in WizardIntro) Text(line, style = MaterialTheme.typography.bodyMedium,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
        if (GPhotosHook.openSetup != null) {
            Button(onClick = { settingUp = true }, modifier = Modifier.fillMaxWidth().padding(16.dp)) { Text("Set up") }
        }
        GPhotosHook.pickFile?.let { pick ->
            SettingsRow("Import an export file…", "Open an existing Takeout ZIP or TGZ", onClick = pick)
        }
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(16.dp)) }
        return
    }

    if (s.scheduleEnded > 0) {
        Card(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)) {
            Column(Modifier.padding(12.dp)) {
                Text(ScheduleEndedText, style = MaterialTheme.typography.bodyMedium)
                Row(Modifier.padding(top = 8.dp)) {
                    if (GPhotosHook.openSetup != null) Button(onClick = { settingUp = true }) { Text("Set up") }
                    TextButton(onClick = { act { api.gphotosDismissScheduleEnded() } }) { Text("Dismiss") }
                }
            }
        }
    }

    if (GPhotosHook.requestMediaAccess != null) {
        SettingsHeader("Phone media access")
        SettingsRow(mediaAccessAction(library),
            "Photos · ${library.images.label()}    Videos · ${library.videos.label()}",
            onClick = { GPhotosHook.requestMediaAccess?.invoke() })
    }

    // Status: the index, the last import, the next export, and an import in progress.
    SettingsHeader("Status")
    SettingsRow("${groupThousands(s.stats.photos.toLong())} photos · ${groupThousands(s.stats.people.toLong())} people · " +
        "${groupThousands(s.stats.places.toLong())} places",
        listOfNotNull(
            if (s.stats.lastTs > 0) "Last import " + friendlyTime(s.stats.lastTs, now) else "Nothing imported yet",
            nextExportExpected(s)?.let { "next export expected around ${shortDate(it)}" },
        ).joinToString(" · "))
    val running = s.parts.filter { it.isRunning() }
    if (running.isNotEmpty()) {
        val export = running.first().exportId
        val p = importProgress(if (export.isNotBlank()) s.parts.filter { it.exportId == export } else running,
            s.exports.firstOrNull { it.id == export }?.parts ?: 0)
        p.fraction?.let { f -> LinearProgressIndicator(progress = { f }, modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp)) }
            ?: LinearProgressIndicator(Modifier.fillMaxWidth().padding(horizontal = 16.dp))
        Row(Modifier.padding(horizontal = 16.dp), verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
            Text((s.downloadsWaitFor()?.let { "Waiting for $it · " } ?: "") + p.label, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
            TextButton(onClick = { act { api.gphotosCancel() } }) { Text("Stop") }
        }
    }
    // One row per part of the export being imported, or of the newest export: the same rows as the
    // email's status bar.
    (s.exports.firstOrNull { e -> s.parts.any { it.exportId == e.id && it.isRunning() } } ?: s.exports.maxByOrNull { it.ts })
        ?.takeIf { e -> s.parts.any { it.exportId == e.id } }?.let { e ->
            var showParts by remember { mutableStateOf(false) }
            val rows = gphotosPartRows(e, s.parts)
            SettingsRow("Parts", "${rows.count { it.state == "done" }} of ${rows.size} read", onClick = { showParts = !showParts },
                value = if (showParts) "Hide" else "Show")
            if (showParts) StatusRows(rows, Modifier.padding(horizontal = 16.dp))
        }
    signInExport(s)?.let { e ->
        SettingsRow("Export needs sign-in", exportLine(e, now),
            onClick = { openTakeoutExport(e) }, value = "Sign in again")
    }
    for (e in s.exports.filter {
        exportBar(it, s.parts, s.stats, s.auto[it.id].orEmpty()).kind == ExportBarKind.Paused
    }) {
        val count = s.parts.count { it.exportId == e.id && it.resumeInBrowser }
        SettingsRow("Export paused", "${exportLine(e, now)} · $count to resume",
            onClick = { openTakeoutExport(e) }, value = "Resume")
    }
    // An export that the core could not start by itself (no part links on its page): one tap.
    for (e in s.exports.filter { !it.expired && !it.complete && s.auto[it.id] == "browser" &&
        s.parts.none { p -> p.exportId == it.id } }) {
        SettingsRow(exportLine(e, now), "Open it in mux to download", onClick = { GPhotosHook.openExport?.invoke(e.links, e.id) },
            value = "Download")
    }

    if (s.tgzTip) {
        SettingsRow(TgzTipText, "A .tgz part starts again from the beginning after a restart", onClick = { act { api.gphotosDismissTgzTip() } },
            value = "Close")
    }

    // The saved account is shown independently of any export waiting for a new sign-in.
    SettingsHeader("Google account")
    when {
        s.session != null -> SettingsRow(sessionLine(s.session), s.session.account.ifBlank { "Your Google account" },
            onClick = { act { api.gphotosSignOut() } }, value = "Sign out")
        else -> SettingsRow("Signed out", "New exports wait until you sign in again", onClick = { settingUp = true }, value = "Set up")
    }

    // Name people (google-photos.md "People without a name"): Takeout carries only named people.
    SettingsRow("Name people", "${s.stats.people} named so far. Faces you haven't named in Google Photos can't come in yet",
        onClick = { naming = true })
    if (naming) {
        AlertDialog(onDismissRequest = { naming = false }, title = { Text("Name people in Google Photos") },
            text = { Text(NamePeopleText) },
            confirmButton = {
                if (GPhotosHook.openGooglePhotosPeople != null) Button(onClick = { naming = false; GPhotosHook.openGooglePhotosPeople?.invoke() }) {
                    Text("Open Google Photos → People")
                }
            },
            dismissButton = { TextButton(onClick = { naming = false }) { Text("Close") } })
    }

    SettingsRow("Forget Google Photos data", "Deletes the photo index, the names found and the Google sign-in; people you merged " +
        "keep their other identities", onClick = { confirmForget = true })
    Text(GPhotosPrivacyText, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 12.dp))
    error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(16.dp)) }

    // Advanced, collapsed: the folder, a file, matching, deleting after reading, Wi-Fi only.
    SettingsRow("Advanced", "Watch a folder, import a file, match photos, Wi-Fi only", onClick = { advanced = !advanced },
        value = if (advanced) "Hide" else "Show")
    if (advanced) {
        SettingsSwitchRow("Wi-Fi only", if (s.metered && s.settings.wifiOnly) "Waiting for Wi-Fi" else "Download exports only on Wi-Fi",
            s.settings.wifiOnly) { want -> act { api.gphotosSetSettings(wifiOnly = want) } }
        SettingsRow("Parts at once", "Parts of an export download side by side; Google often limits each connection",
            onClick = { act { api.gphotosSetSettings(parallel = nextParallel(s.settings.parallel)) } }, value = "${s.settings.parallel}")
        if (access == GPhotosAccess.Available) {
            SettingsRow(if (folder.isBlank()) "Watch a folder for exports" else "Watched folder",
                if (folder.isBlank()) "Pick a folder inside Download, such as Download/Takeout; Android doesn't allow Download itself"
                else "$folder · takeout-*.zip and .tgz parts are read automatically",
                onClick = { GPhotosHook.chooseFolder?.invoke() }, value = if (folder.isBlank()) null else "Change")
            if (note.isNotBlank()) Text(note, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                modifier = Modifier.padding(horizontal = 16.dp))
            Row(Modifier.padding(horizontal = 12.dp)) {
                if (folder.isNotBlank()) TextButton(onClick = { GPhotosHook.scanNow?.invoke() }) { Text("Import now") }
                TextButton(onClick = { GPhotosHook.pickFile?.invoke() }) { Text("Import an export file…") }
                if (folder.isNotBlank()) TextButton(onClick = { GPhotosHook.stopFolder?.invoke() }) { Text("Stop watching") }
            }
            SettingsSwitchRow("Delete after reading", "Delete a part from the watched folder once it is read", s.settings.deleteAfter) { want ->
                act { api.gphotosSetSettings(deleteAfter = want) }
            }
            val locAccess by GPhotosHook.locationAccess.collectAsState()
            if (s.device.total > 0) Text("${s.device.total} phone media items indexed · ${s.device.withPlace} with a place",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 16.dp))
            if (needsPhotoLocation(s.device, locAccess) && GPhotosHook.requestLocation != null) {
                SettingsRow(PhotoLocationPrompt, "Photos then show on the Map and in place suggestions; the place stays on this phone, rounded to about 1 km",
                    onClick = { GPhotosHook.requestLocation?.invoke() })
            }
            SettingsRow("Match photos now", if (media) "${s.stats.local} saved matches"
                else "Lets mux offer a person's photos as their picture; needs access to your photos",
                onClick = { GPhotosHook.matchPhotos?.invoke() })

        }
        for (p in s.parts.sortedByDescending { it.updatedTs }.take(12)) {
            Text(partLine(p), style = MaterialTheme.typography.bodySmall,
                color = if (p.state == "failed" || p.state == "sign_in") MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 2.dp))
        }
    }

    if (confirmForget) {
        AlertDialog(onDismissRequest = { confirmForget = false }, title = { Text("Forget Google Photos data?") },
            text = { Text("The photo index, each part's progress and every name found are deleted. Your exports stay where they are.") },
            confirmButton = { Button(onClick = { confirmForget = false; act { api.gphotosForget() } }) { Text("Forget") } },
            dismissButton = { OutlinedButton(onClick = { confirmForget = false }) { Text("Cancel") } })
    }
}

/** Why downloads wait now, as the status line names it, or null while they may run. */
fun GPhotosStatus.downloadsWaitFor(): String? = when {
    metered && settings.wifiOnly -> "Wi-Fi"
    batteryLow -> "battery"
    else -> null
}
