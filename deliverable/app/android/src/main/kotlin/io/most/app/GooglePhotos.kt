package io.most.app

import android.Manifest
import android.content.ContentUris
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.MediaStore
import android.util.Log
import androidx.core.content.ContextCompat
import io.most.shared.MediaScope
import io.most.shared.PhotoLibraryAccess
import io.most.shared.GPhotosAccess
import io.most.shared.GPhotosHook
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Google Photos Takeout exports (google-photos.md). The core downloads and reads the parts; this
 * side opens the in-app browser ([TakeoutBrowserActivity]), watches one granted folder, opens
 * picked files in place (by descriptor, never copied), tells the core whether the network is
 * metered, and lists the phone's photos for matching when the user allowed it. File names, URLs,
 * cookies and people's names are never logged.
 */
object GooglePhotos {
    private const val TAG = "most"
    const val PERIOD_MS = 15 * 60_000L
    private const val PREF_TREE = "gphotos_tree"
    private const val STORAGE_AUTHORITY = "com.android.externalstorage.documents"
    private val NAME = Regex("(?i)^takeout-.*\\.(zip|tgz|tar\\.gz)$")
    private val PARTIAL = Regex("(?i)\\.(crdownload|part|tmp)$")

    private val worker = Executors.newSingleThreadExecutor()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val main = Handler(Looper.getMainLooper())
    private val queued = AtomicBoolean(false)
    private val started = AtomicBoolean(false)
    private var observer: ContentObserver? = null
    private val pending = Runnable { scanNow() }
    /** The size of each file at the last look, so a file still being written waits. */
    private val lastSizes = HashMap<String, Long>()
    @Volatile private var app: Context? = null

    private fun prefs(c: Context) = c.getSharedPreferences("most", Context.MODE_PRIVATE)

    /** Where the folder picker opens: Download/. */
    fun initialUri(): Uri = DocumentsContract.buildDocumentUri(STORAGE_AUTHORITY, "primary:Download")

    private fun tree(c: Context): Uri? {
        val uri = prefs(c).getString(PREF_TREE, null)?.let(Uri::parse) ?: return null
        return uri.takeIf { u -> c.contentResolver.persistedUriPermissions.any { it.uri == u && it.isReadPermission } }
    }

    private const val SELECTED_MEDIA = "android.permission.READ_MEDIA_VISUAL_USER_SELECTED"

    /** Requests only the media types without full access, with Android's selected-media option. */
    fun missingMediaPermissions(c: Context): List<String> {
        val access = libraryAccess(c)
        if (Build.VERSION.SDK_INT < 33) {
            return if (access.any) emptyList() else listOf(Manifest.permission.READ_EXTERNAL_STORAGE)
        }
        return buildList {
            if (access.images != MediaScope.Full) add(Manifest.permission.READ_MEDIA_IMAGES)
            if (access.videos != MediaScope.Full) add(Manifest.permission.READ_MEDIA_VIDEO)
        }
    }

    fun mediaPermissionRequest(missing: List<String>): Array<String> =
        (if (Build.VERSION.SDK_INT >= 34) missing + SELECTED_MEDIA else missing).toTypedArray()

    private fun libraryAccess(c: Context): PhotoLibraryAccess {
        fun granted(permission: String) = ContextCompat.checkSelfPermission(c, permission) == PackageManager.PERMISSION_GRANTED
        val selected = Build.VERSION.SDK_INT >= 34 && granted(SELECTED_MEDIA)
        fun scope(permission: String): MediaScope = when {
            granted(if (Build.VERSION.SDK_INT >= 33) permission else Manifest.permission.READ_EXTERNAL_STORAGE) ->
                MediaScope.Full
            selected -> MediaScope.Selected
            else -> MediaScope.Unavailable
        }
        return PhotoLibraryAccess(scope(Manifest.permission.READ_MEDIA_IMAGES), scope(Manifest.permission.READ_MEDIA_VIDEO))
    }

    fun mediaGranted(c: Context): Boolean = libraryAccess(c).any

    fun refreshMediaAccess(c: Context, rescan: Boolean = false) {
        val access = libraryAccess(c)
        val changed = GPhotosHook.libraryAccess.value != access
        GPhotosHook.libraryAccess.value = access
        GPhotosHook.mediaAccess.value = access.any
        if (rescan || changed) {
            // Queue the reset behind any in-flight index batch.
            worker.execute {
                newPass()
                main.post { indexNow(c) }
            }
            watchMedia(c)
            matchPhotos(c)
        }
    }

    private enum class ScanOutcome(val wire: String) {
        Complete("complete"), Selected("selected"), Unavailable("unavailable"), Failed("failed")
    }

    private data class CollectionScan<T>(val outcome: ScanOutcome, val rows: List<T>)

    private fun <T> scanCollection(
        c: Context, video: Boolean, columns: Array<String>, read: (Uri, android.database.Cursor) -> T,
    ): CollectionScan<T> {
        fun scope(): MediaScope = libraryAccess(c).let { if (video) it.videos else it.images }
        val access = scope()
        if (access == MediaScope.Unavailable) return CollectionScan(ScanOutcome.Unavailable, emptyList())
        val base = if (video) MediaStore.Video.Media.EXTERNAL_CONTENT_URI else MediaStore.Images.Media.EXTERNAL_CONTENT_URI
        val rows = try {
            c.contentResolver.query(base, columns, null, null, null)?.use { cursor ->
                buildList<T> { while (cursor.moveToNext()) add(read(base, cursor)) }
            }
        } catch (e: Exception) {
            Log.w(TAG, "MediaStore collection scan failed: ${e.javaClass.simpleName}")
            null
        }
        if (rows == null || scope() != access) return CollectionScan(ScanOutcome.Failed, emptyList())
        return CollectionScan(if (access == MediaScope.Full) ScanOutcome.Complete else ScanOutcome.Selected, rows)
    }

    private fun scanCoverage(images: CollectionScan<*>, videos: CollectionScan<*>) = buildJsonObject {
        put("images", images.outcome.wire)
        put("videos", videos.outcome.wire)
    }

    /** Opens a photo on the phone in the phone's own viewer, full screen. */
    fun openPhoto(context: Context, uri: String) {
        val i = Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse(uri), if (uri.contains("/video/")) "video/*" else "image/*")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { context.startActivity(i) }
    }

    private var mediaObserver: ContentObserver? = null
    private val indexedThisStart = AtomicBoolean(false)
    private val indexing = AtomicBoolean(false)
    /** A first pass that stopped with items left (the app went to the background, not charging). */
    @Volatile private var indexPending = false
    private val reindex = Runnable { app?.let { indexNow(it) } }

    /**
     * New photos on the phone (google-photos.md "When"): indexed 30 seconds after the last change
     * while the app runs, and matched to Google Photos again while charging, 10 minutes after.
     * Registered once photo access is granted.
     */
    fun watchMedia(context: Context) {
        val c = context.applicationContext
        if (mediaObserver != null || !mediaGranted(c)) return
        mediaObserver = object : ContentObserver(main) {
            override fun onChange(selfChange: Boolean) {
                main.removeCallbacks(rematch)
                main.postDelayed(rematch, 10 * 60_000L)
                newPass()
                main.removeCallbacks(reindex)
                main.postDelayed(reindex, 30_000L)
            }
        }.also {
            c.contentResolver.registerContentObserver(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true, it)
            c.contentResolver.registerContentObserver(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true, it)
        }
    }

    /**
     * One pass of the phone's own photo index, on the worker; does nothing without photo access or
     * while a pass runs. A pass reads at most 300 new items; while more remain and the app is open
     * or the phone charging, the next batch follows a few seconds later, so the first full pass
     * finishes in the background of normal use without draining the battery (battery.md).
     */
    fun indexNow(context: Context) {
        val c = context.applicationContext
        app = c
        if (!mediaGranted(c) || !indexing.compareAndSet(false, true)) return
        worker.execute {
            try {
                val more = indexDevicePhotos(c)
                val carryOn = more && (Notifications.appResumed || charging(c))
                indexPending = more && !carryOn
                if (carryOn) main.post { main.removeCallbacks(reindex); main.postDelayed(reindex, 5_000L) }
            } catch (e: Exception) {
                Log.w(TAG, "Indexing the phone's photos failed: ${e.javaClass.simpleName}")
            } finally {
                indexing.set(false)
            }
        }
    }
    private val rematch = Runnable { app?.let { if (charging(it)) matchPhotos(it) } }

    private val facedThisStart = AtomicBoolean(false)
    private val facing = AtomicBoolean(false)
    private val refaces = Runnable { app?.let { facesNow(it) } }

    /**
     * The face pass (google-photos.md "Every Google Photos name is a person"), on its own: at start
     * (once per start), after every part read and every match, and in batches of 20 while the app is
     * open or the phone charging, until a batch is short or sets no picture. Each batch logs its
     * counts.
     */
    fun facesNow(context: Context) {
        val c = context.applicationContext
        app = c
        if (!mediaGranted(c) || !facing.compareAndSet(false, true)) return
        worker.execute {
            try {
                AndroidCore.ensureStarted(c)
                val more = cropFaces(c)
                if (more && (Notifications.appResumed || charging(c))) main.post { main.removeCallbacks(refaces); main.postDelayed(refaces, 5_000L) }
            } catch (e: Exception) {
                Log.w(TAG, "The Google Photos face pass failed: ${e.javaClass.simpleName}")
            } finally {
                facing.set(false)
            }
        }
    }

    private fun charging(c: Context): Boolean =
        (c.getSystemService(Context.BATTERY_SERVICE) as? android.os.BatteryManager)?.isCharging == true

    /** Publishes the state, follows the network and looks at the folder. Called at start and on resume. */
    fun start(context: Context) {
        val c = context.applicationContext
        app = c
        if (io.most.shared.AndroidContent.context == null) io.most.shared.AndroidContent.context = c
        GPhotosHook.access.value = GPhotosAccess.Available
        val t = tree(c)
        GPhotosHook.folder.value = t?.let { folderLabel(it) }.orEmpty()
        refreshMediaAccess(c)
        if (started.compareAndSet(false, true)) {
            watchNetwork(c)
            scope.launch {
                AndroidCore.events.collect { e ->
                    if ((e["type"] as? JsonPrimitive)?.content != "gphotos.changed") return@collect
                    (e["delete_uri"] as? JsonPrimitive)?.content?.let { deleteDocument(c, it) }
                    // Match the phone's photos again after every part read (google-photos.md "When"),
                    // and look for faces then too.
                    if ((e["imported"] as? JsonPrimitive)?.content == "true") { matchPhotos(c); facesNow(c) }
                }
            }
        }
        watchMedia(c)
        // The phone's own photos, whether or not Google Photos is set up: one pass per start.
        GPhotosHook.locationAccess.value = locationGranted(c)
        if (indexedThisStart.compareAndSet(false, true)) { newPass(); indexNow(c) } else if (indexPending) indexNow(c)
        if (facedThisStart.compareAndSet(false, true)) facesNow(c)
        if (t != null && observer == null) {
            observer = object : ContentObserver(main) {
                override fun onChange(selfChange: Boolean) = schedule(10_000)
            }.also { c.contentResolver.registerContentObserver(MediaStore.Files.getContentUri("external"), true, it) }
        }
        if (t != null) scanNow()
    }

    fun periodic(context: Context) {
        app = context.applicationContext
        if (tree(context) != null) scanNow()
    }

    private fun schedule(delayMs: Long) {
        main.removeCallbacks(pending)
        main.postDelayed(pending, delayMs)
    }

    /** The core's Wi-Fi only rule needs to know when the network is metered. */
    private fun watchNetwork(c: Context) {
        val cm = c.getSystemService(ConnectivityManager::class.java) ?: return
        // The default network's name goes with it: a change (lost, regained, another one) makes
        // the core drop its download connections and resume them by Range on the new network.
        fun report(network: Network?, caps: NetworkCapabilities?) {
            val metered = caps == null || !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
            val name = if (network == null || caps == null) "" else network.toString()
            worker.execute {
                runCatching {
                    AndroidCore.ensureStarted(c)
                    AndroidCore.callBlocking("gphotos.network", buildJsonObject { put("metered", metered); put("network", name) })
                }
            }
        }
        cm.activeNetwork.let { report(it, it?.let { n -> cm.getNetworkCapabilities(n) }) }
        runCatching {
            cm.registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = report(network, caps)
                override fun onLost(network: Network) = report(null, null)
            })
        }
    }

    /** The folder picker's answer. Read access to list and open; write access only to delete a part when asked. */
    fun onFolderPicked(context: Context, uri: Uri?) {
        val c = context.applicationContext
        if (uri == null) return
        try {
            c.contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
        } catch (e: SecurityException) {
            try {
                c.contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
            } catch (e2: SecurityException) {
                GPhotosHook.note.value = "Android did not let mux keep access to that folder. Pick a folder inside Download."
                return
            }
        }
        val old = prefs(c).getString(PREF_TREE, null)?.let(Uri::parse)
        if (old != null && old != uri) releaseGrant(c, old)
        prefs(c).edit().putString(PREF_TREE, uri.toString()).apply()
        GPhotosHook.note.value = ""
        start(c)
    }

    fun stopFolder(context: Context) {
        val c = context.applicationContext
        prefs(c).getString(PREF_TREE, null)?.let(Uri::parse)?.let { releaseGrant(c, it) }
        prefs(c).edit().remove(PREF_TREE).apply()
        observer?.let { c.contentResolver.unregisterContentObserver(it) }
        observer = null
        GPhotosHook.folder.value = ""
    }

    private fun releaseGrant(c: Context, uri: Uri) {
        runCatching {
            c.contentResolver.releasePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
        }
        runCatching { c.contentResolver.releasePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
    }

    /** The files that failed to open, by name, size and change time: not tried again until they change or Import now. */
    private const val PREF_FAILED = "gphotos_failed"

    private fun failedKeys(c: Context): Set<String> = prefs(c).getStringSet(PREF_FAILED, emptySet()).orEmpty()

    /**
     * Every look at the folder; [force] is Import now, which also tries again the files that failed.
     * A file that failed is otherwise tried again only once its size or change time differs.
     */
    fun scanNow(force: Boolean = false) {
        val c = app ?: return
        if (force) prefs(c).edit().remove(PREF_FAILED).apply()
        if (!queued.compareAndSet(false, true)) return
        worker.execute {
            queued.set(false)
            try {
                val t = tree(c) ?: return@execute
                val failed = failedKeys(c)
                val files = list(c, t, force).filter { it.second["key"]?.let { k -> (k as JsonPrimitive).content } !in failed }
                AndroidCore.ensureStarted(c)
                val res = AndroidCore.callBlocking("gphotos.folder", buildJsonObject {
                    put("files", JsonArray(files.map { it.second }))
                    put("force", force)
                }) as? JsonObject
                val read = (res?.get("read") as? JsonArray)?.mapNotNull { (it as? JsonPrimitive)?.content }.orEmpty()
                for (uri in read) {
                    val f = files.firstOrNull { it.first == uri }?.second ?: continue
                    val name = (f["name"] as? JsonPrimitive)?.content ?: continue
                    if (!importDocument(c, Uri.parse(uri), name, "folder")) {
                        val key = (f["key"] as JsonPrimitive).content
                        prefs(c).edit().putStringSet(PREF_FAILED, failedKeys(c) + key).apply()
                    }
                }
            } catch (e: Exception) {
                Log.w(TAG, "Google Photos folder scan failed: ${e.javaClass.simpleName}")
            }
        }
    }

    /** The folder's takeout parts, skipping files whose size changed since the last look. */
    private fun list(c: Context, tree: Uri, force: Boolean = false): List<Pair<String, JsonObject>> {
        val cols = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID, DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE, DocumentsContract.Document.COLUMN_SIZE,
            DocumentsContract.Document.COLUMN_LAST_MODIFIED,
        )
        val out = ArrayList<Pair<String, JsonObject>>()
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        c.contentResolver.query(children, cols, null, null, null)?.use { cur ->
            while (cur.moveToNext()) {
                val id = cur.getString(0) ?: continue
                val name = cur.getString(1).orEmpty()
                if (cur.getString(2) == DocumentsContract.Document.MIME_TYPE_DIR || !NAME.matches(name) || PARTIAL.containsMatchIn(name)) continue
                val size = if (cur.isNull(3)) 0 else cur.getLong(3)
                val uri = DocumentsContract.buildDocumentUriUsingTree(tree, id).toString()
                val modified = if (cur.isNull(4)) 0 else cur.getLong(4)
                val before = lastSizes.put(uri, size)
                // Seen for the first time, or still growing; Import now reads a file whose size is known.
                if (!force && (before == null || before != size)) continue
                if (size <= 0) continue
                out += uri to buildJsonObject { put("uri", uri); put("name", name); put("size", size); put("key", "$name|$size|$modified") }
            }
        }
        if (lastSizes.isNotEmpty() && out.isEmpty()) schedule(60_000)
        return out
    }

    /**
     * Hands a document to the core through its descriptor: the core takes its own duplicate of the
     * descriptor before the call returns, so this one is closed right after. Nothing is copied. The
     * path /proc/self/fd/<n> is not used: reopening it goes back to the file's path in shared
     * storage, which MediaProvider refuses to an app that holds only a document grant.
     */
    private fun importDocument(c: Context, uri: Uri, name: String, origin: String): Boolean {
        var pfd: ParcelFileDescriptor? = null
        try {
            pfd = c.contentResolver.openFileDescriptor(uri, "r")
            if (pfd == null) {
                GPhotosHook.note.value = "The file couldn't be read: Android gave mux nothing to read."
                return false
            }
            AndroidCore.ensureStarted(c)
            AndroidCore.callBlocking("gphotos.import", buildJsonObject {
                put("fd", pfd.fd)
                put("name", name)
                put("origin", origin)
                if (origin == "folder") put("uri", uri.toString())
            })
            GPhotosHook.note.value = ""
            return true
        } catch (e: SecurityException) {
            Log.w(TAG, "Google Photos import: no access to the document")
            GPhotosHook.note.value = if (origin == "folder") "Android didn't give mux access to this folder — pick it again."
            else "Android didn't give mux access to this file — pick it again."
        } catch (e: java.io.FileNotFoundException) {
            Log.w(TAG, "Google Photos import: the document is gone")
            GPhotosHook.note.value = "The file couldn't be read: it is no longer there."
        } catch (e: io.most.shared.CoreError) {
            // The core's reason names no file and no person.
            Log.w(TAG, "Google Photos import failed to open: ${e.message}")
            GPhotosHook.note.value = e.message?.takeIf { it.isNotBlank() } ?: "The file couldn't be read."
        } catch (e: Exception) {
            Log.w(TAG, "Google Photos import failed to open: ${e.javaClass.simpleName}")
            GPhotosHook.note.value = e.message?.takeIf { it.isNotBlank() } ?: "The file couldn't be read."
        } finally {
            runCatching { pfd?.close() }
        }
        return false
    }

    /** The file picker's answer: one archive part, read in place. */
    fun onFilePicked(context: Context, uri: Uri?) {
        val c = context.applicationContext
        if (uri == null) return
        worker.execute {
            var name = "takeout-picked"
            runCatching {
                c.contentResolver.query(uri, arrayOf(android.provider.OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
                    if (it.moveToFirst()) name = it.getString(0) ?: name
                }
            }
            importDocument(c, uri, name, "file")
        }
    }

    /** Delete after reading: only parts of the watched folder, only when the user turned it on. */
    private fun deleteDocument(c: Context, uri: String) {
        worker.execute {
            val ok = runCatching { DocumentsContract.deleteDocument(c.contentResolver, Uri.parse(uri)) }.getOrDefault(false)
            if (!ok) Log.w(TAG, "Couldn't delete a read Google Photos part")
        }
    }

    /** Match photos on this phone (google-photos.md): only with the photo permission. */
    fun matchPhotos(context: Context) {
        val c = context.applicationContext
        if (!mediaGranted(c)) return
        worker.execute {
            try {
                val columns = arrayOf(MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DISPLAY_NAME,
                    MediaStore.MediaColumns.SIZE, MediaStore.MediaColumns.DATE_TAKEN)
                fun scan(video: Boolean) = scanCollection(c, video, columns) { base, cursor ->
                    val id = cursor.getLong(0)
                    buildJsonObject {
                        put("id", (if (video) "v" else "i") + id)
                        put("uri", ContentUris.withAppendedId(base, id).toString())
                        put("name", cursor.getString(1).orEmpty())
                        put("size", if (cursor.isNull(2)) 0 else cursor.getLong(2))
                        put("taken", if (cursor.isNull(3)) 0 else cursor.getLong(3))
                    }
                }
                val images = scan(false)
                val videos = scan(true)
                AndroidCore.ensureStarted(c)
                AndroidCore.callBlocking("gphotos.match_local", buildJsonObject {
                    put("images", JsonArray(images.rows + videos.rows))
                    put("coverage", scanCoverage(images, videos))
                })
                // A match can bring new photos of people without a picture: look for faces again.
                main.post { facesNow(c) }
            } catch (e: Exception) {
                Log.w(TAG, "Matching the phone's photos failed: ${e.javaClass.simpleName}")
            }
        }
    }

    /**
     * Pictures for Google Photos people with none (google-photos.md "Every Google Photos name is a
     * person"): the core offers each person's phone photos, those where they are tagged alone first,
     * then group photos by fewest people. On-device detection finds the faces and automaticPicture
     * picks: a solo photo's largest face, else a group photo with a single face found, else the
     * photo with the fewest people as a whole. Group photos are only looked at when no solo photo
     * has a face. The crop goes to the core. One batch on the worker; logs counts only.
     * Reports whether another batch may find more: a full batch that set a picture.
     */
    private fun cropFaces(c: Context): Boolean {
        val res = runCatching { AndroidCore.callBlocking("gphotos.faces_needed", buildJsonObject { }) as? JsonObject }.getOrNull() ?: return false
        val jobs = (res["jobs"] as? JsonArray).orEmpty().mapNotNull { it as? JsonObject }
        var set = 0
        var fromGroup = 0
        var wholeGroup = 0
        var unreadable = 0
        for (job in jobs) {
            val native = (job["native_id"] as? JsonPrimitive)?.content ?: continue
            val cands = (job["candidates"] as? JsonArray).orEmpty().mapNotNull { it as? JsonObject }
            val copies = HashMap<Long, String>()
            val sources = ArrayList<io.most.shared.FaceSource>()
            var crop: String? = null
            try {
                fun look(cand: JsonObject) {
                    val uri = (cand["uri"] as? JsonPrimitive)?.content ?: return
                    val photoId = (cand["photo_id"] as? JsonPrimitive)?.content?.toLongOrNull() ?: return
                    val copy = io.most.shared.copyContentPhoto(uri)
                    if (copy == null) { unreadable++; return }
                    copies[photoId] = copy
                    sources += io.most.shared.FaceSource(
                        photoId = photoId,
                        tagged = (cand["tagged"] as? JsonPrimitive)?.content?.toIntOrNull() ?: 1,
                        taken = (cand["taken"] as? JsonPrimitive)?.content?.toLongOrNull() ?: 0L,
                        faces = kotlinx.coroutines.runBlocking { io.most.shared.findFaces(copy) },
                        claimed = (cand["claimed"] as? JsonPrimitive)?.content == "true",
                    )
                }
                val (solo, group) = cands.partition { ((it["tagged"] as? JsonPrimitive)?.content?.toIntOrNull() ?: 1) <= 1 }
                solo.forEach(::look)
                var pick = io.most.shared.automaticPicture(sources)
                if (pick?.face == null) {
                    group.forEach(::look)
                    pick = io.most.shared.automaticPicture(sources)
                }
                val chosen = pick ?: continue
                val path = copies[chosen.photoId] ?: continue
                val src = sources.first { it.photoId == chosen.photoId }
                val img = io.most.shared.loadImageUpright(path, 2048)
                if (img == null) { unreadable++; continue }
                val face = chosen.face
                val r = if (face != null) {
                    val (zoom, ox, oy) = io.most.shared.faceFraming(img.width, img.height, 1000f, face)
                    io.most.shared.cropRect(img.width, img.height, 1000f, zoom, ox, oy)
                } else io.most.shared.groupCrop(img.width, img.height, src.faces)
                crop = io.most.shared.writeSquareCrop(path, r.left, r.top, r.width, r.height, 256)
                if (crop == null) { unreadable++; continue }
                // Only a face claims its photo: a whole-group picture leaves the faces in it to the others.
                AndroidCore.callBlocking("gphotos.set_face", buildJsonObject {
                    put("native_id", native); put("path", crop); put("photo_id", if (face != null) chosen.photoId else 0L)
                    put("source_photo_id", chosen.photoId)
                })
                set++
                if (src.tagged > 1) { if (face != null) fromGroup++ else wholeGroup++ }
            } catch (e: Exception) {
                Log.w(TAG, "A Google Photos face crop failed: ${e.javaClass.simpleName}")
            } finally {
                copies.values.forEach { runCatching { java.io.File(it).delete() } }
                crop?.let { runCatching { java.io.File(it).delete() } }
            }
        }
        Log.i(TAG, "Google Photos pictures from faces: ${jobs.size} people tried, $set set, $fromGroup from one face in a group photo, " +
            "$wholeGroup whole group photos, $unreadable unreadable")
        return jobs.size >= 20 && set > 0
    }

    /**
     * The phone's own photos (google-photos.md "The phone's own photos"): the core gets every
     * MediaStore ID and answers which are new; the app reads at most 300 new ones a run, with their
     * time, type, folder and, for pictures, the EXIF location (needs ACCESS_MEDIA_LOCATION). The
     * core rounds the location; nothing is copied and no place is logged.
     */
    /** One MediaStore item as listed: its content URI, time taken, type and folder. */
    private class MediaItem(val uri: Uri, val taken: Long, val mime: String, val folder: String)

    /**
     * The current pass: the MediaStore listing and the IDs still to read. The full ID list goes to
     * the core once per pass (devicephotos.sync); later batches read from here. A change MediaStore
     * reports, or a new start, begins a new pass.
     */
    @Volatile private var passItems: Map<String, MediaItem>? = null
    private val passPending = ArrayDeque<String>()

    /** Forgets the pass, so the next batch lists MediaStore and syncs again. */
    private fun newPass() {
        synchronized(passPending) { passItems = null; passPending.clear() }
    }

    fun locationGranted(c: Context): Boolean =
        ContextCompat.checkSelfPermission(c, Manifest.permission.ACCESS_MEDIA_LOCATION) == PackageManager.PERMISSION_GRANTED

    /** The EXIF location of a picture, read from the original (needs ACCESS_MEDIA_LOCATION), or null. */
    private fun exifLocation(c: Context, uri: Uri): Pair<Double, Double>? = runCatching {
        c.contentResolver.openInputStream(MediaStore.setRequireOriginal(uri))?.use { input ->
            val ll = FloatArray(2)
            if (android.media.ExifInterface(input).getLatLong(ll)) ll[0].toDouble() to ll[1].toDouble() else null
        }
    }.getOrNull()

    private fun addBatch(batch: List<JsonObject>) {
        if (batch.isNotEmpty()) runCatching { AndroidCore.callBlocking("devicephotos.add", buildJsonObject { put("photos", JsonArray(batch)) }) }
    }

    /** One batch: up to 300 new items, then up to 300 pictures to read the place of again; true when more remain. */
    private fun indexDevicePhotos(c: Context): Boolean {
        val withLocation = locationGranted(c)
        GPhotosHook.locationAccess.value = withLocation
        var items = passItems
        if (items == null) {
            val columns = arrayOf(MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DATE_TAKEN, MediaStore.MediaColumns.MIME_TYPE,
                MediaStore.MediaColumns.BUCKET_DISPLAY_NAME, MediaStore.MediaColumns.DATE_MODIFIED)
            fun scan(video: Boolean) = scanCollection(c, video, columns) { base, cursor ->
                val id = cursor.getLong(0)
                val taken = if (cursor.isNull(1)) cursor.getLong(4) * 1000 else cursor.getLong(1)
                (if (video) "v" else "i") + id to MediaItem(ContentUris.withAppendedId(base, id), taken,
                    cursor.getString(2).orEmpty(), cursor.getString(3).orEmpty())
            }
            val images = scan(false)
            val videos = scan(true)
            val all = (images.rows + videos.rows).toMap()
            val res = runCatching {
                AndroidCore.callBlocking("devicephotos.sync", buildJsonObject {
                    put("ids", JsonArray(all.keys.map { JsonPrimitive(it) }))
                    put("coverage", scanCoverage(images, videos))
                }) as? JsonObject
            }.getOrNull() ?: return false
            synchronized(passPending) {
                passPending.clear()
                passPending.addAll((res["new"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.content })
                passItems = all
            }
            items = all
        }
        val fresh = synchronized(passPending) { List(minOf(300, passPending.size)) { passPending.removeFirst() } }
        val batch = ArrayList<JsonObject>()
        for (id in fresh) {
            val m = items[id] ?: continue
            val ll = if (withLocation && id.startsWith("i")) exifLocation(c, m.uri) else null
            batch += buildJsonObject {
                put("id", id); put("uri", m.uri.toString()); put("taken", m.taken); put("mime", m.mime); put("folder", m.folder)
                put("has_geo", ll != null); put("geo_read", withLocation && id.startsWith("i"))
                if (ll != null) { put("lat", ll.first); put("lon", ll.second) }
            }
            if (batch.size >= 100) { addBatch(batch.toList()); batch.clear() }
        }
        addBatch(batch)
        if (synchronized(passPending) { passPending.isNotEmpty() }) return true
        // New items are done: read again the place of pictures indexed before the permission.
        if (!withLocation) return false
        val again = runCatching { AndroidCore.callBlocking("devicephotos.needs_location", buildJsonObject { }) as? JsonObject }.getOrNull()
        val list = (again?.get("photos") as? JsonArray).orEmpty().mapNotNull { it as? JsonObject }
        val redo = ArrayList<JsonObject>()
        var reread = 0
        for (o in list) {
            val uri = (o["uri"] as? JsonPrimitive)?.content ?: continue
            val id = (o["id"] as? JsonPrimitive)?.content ?: continue
            if (id !in items) continue
            reread++
            val ll = exifLocation(c, Uri.parse(uri))
            redo += buildJsonObject {
                for ((k, v) in o) if (k !in setOf("has_geo", "lat", "lon", "geo_read")) put(k, v)
                put("has_geo", ll != null); put("geo_read", true)
                if (ll != null) { put("lat", ll.first); put("lon", ll.second) }
            }
            if (redo.size >= 100) { addBatch(redo.toList()); redo.clear() }
        }
        addBatch(redo)
        return reread == 300
    }

    /** Matches again at most once a day, at start, when the user allowed photos. */
    fun matchDaily(context: Context) {
        val c = context.applicationContext
        if (!mediaGranted(c)) return
        val last = prefs(c).getLong("gphotos_matched", 0)
        if (System.currentTimeMillis() - last < 24 * 3600_000L) return
        prefs(c).edit().putLong("gphotos_matched", System.currentTimeMillis()).apply()
        matchPhotos(c)
    }

    private fun folderLabel(tree: Uri): String =
        runCatching { DocumentsContract.getTreeDocumentId(tree).substringAfter(':') }.getOrDefault("").ifBlank { "Internal storage" }

    /** Opens the in-app browser on an export's part links. */
    fun openExport(context: Context, links: List<String>, exportId: String) {
        val i = Intent(context, TakeoutBrowserActivity::class.java)
            .putStringArrayListExtra(TakeoutBrowserActivity.EXTRA_LINKS, ArrayList(links))
            .putExtra(TakeoutBrowserActivity.EXTRA_EXPORT, exportId)
            // The stored session's account: Google's sign-in opens prefilled with it.
            .putExtra(TakeoutBrowserActivity.EXTRA_ACCOUNT, io.most.shared.GPhotosState.status.value?.session?.account.orEmpty())
        if (context !is android.app.Activity) i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(i)
    }
}
