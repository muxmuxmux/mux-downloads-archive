package io.most.app

import android.app.DownloadManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.database.ContentObserver
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.provider.DocumentsContract
import android.provider.MediaStore
import android.provider.Settings
import android.util.Log
import androidx.core.app.NotificationManagerCompat
import io.most.shared.AndroidContent
import io.most.shared.ArrivalsAccess
import io.most.shared.ArrivalsHook
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.put
import java.util.concurrent.ConcurrentLinkedQueue
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Quick Share arrivals (nearby-share.md). most reads only the one folder the user granted through
 * the folder picker, and copies nothing: each file is sent to the core by its document URI. It looks
 * at start, on resume, when MediaStore reports a change, when Quick Share posts a notification
 * (QuickShareListener) and every 15 minutes while the service runs. File names, device names and
 * notification text are never logged.
 */
object Arrivals {
    private const val TAG = "most"
    const val PERIOD_MS = 15 * 60_000L
    private const val HOLD_RESCAN_MS = 125_000L
    private const val MAX_FILES = 2000
    private const val MAX_DEPTH = 2
    private const val PREF_TREE = "arrivals_tree"
    private const val STORAGE_AUTHORITY = "com.android.externalstorage.documents"

    /** The folder One UI's Quick Share saves to (nearby-share.md; unverified on the user's version). */
    const val QUICK_SHARE_DOC_ID = "primary:Download/Quick Share"

    /** The packages whose notifications name arrivals; the core keeps the same list. */
    val PACKAGES = setOf("com.samsung.android.app.sharelive", "com.google.android.gms")

    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var observer: ContentObserver? = null
    private val pending = Runnable { scanNow() }
    private val queued = AtomicBoolean(false)
    private val hints = ConcurrentLinkedQueue<JsonObject>()
    @Volatile private var app: Context? = null

    private fun ctx(context: Context): Context = (app ?: context.applicationContext).also {
        app = it
        if (AndroidContent.context == null) AndroidContent.context = it
    }

    private fun prefs(c: Context) = c.getSharedPreferences("most", Context.MODE_PRIVATE)

    /** Where the folder picker opens: Quick Share's folder. */
    fun initialUri(): Uri = DocumentsContract.buildDocumentUri(STORAGE_AUTHORITY, QUICK_SHARE_DOC_ID)

    /** The granted folder, while most still holds its persisted read grant. */
    private fun tree(c: Context): Uri? {
        val uri = prefs(c).getString(PREF_TREE, null)?.let(Uri::parse) ?: return null
        return uri.takeIf { u -> c.contentResolver.persistedUriPermissions.any { it.uri == u && it.isReadPermission } }
    }

    /** Whether the user turned on notification access for most (device names). */
    fun namesOn(context: Context): Boolean =
        NotificationManagerCompat.getEnabledListenerPackages(context).contains(context.packageName)

    /** Publishes the state and scans when a folder is granted. Called at start and on resume. */
    fun start(context: Context) {
        val c = ctx(context)
        val t = tree(c)
        ArrivalsHook.folder.value = t?.let { folderLabel(it) }.orEmpty()
        ArrivalsHook.names.value = namesOn(c)
        ArrivalsHook.access.value = if (t != null) ArrivalsAccess.On else ArrivalsAccess.Off
        if (t == null) {
            // A grant revoked outside most turns the account red rather than leaving it stale.
            if (prefs(c).getString(PREF_TREE, null) != null) worker.execute { runCatching { reportState(c, "off") } }
            return
        }
        if (observer == null) {
            observer = object : ContentObserver(main) {
                override fun onChange(selfChange: Boolean) = schedule(4000)
            }.also { c.contentResolver.registerContentObserver(MediaStore.Files.getContentUri("external"), true, it) }
        }
        scanNow()
    }

    /** The folder picker's answer. A pick of the root of Download is refused by Android itself. */
    fun onFolderPicked(context: Context, uri: Uri?) {
        val c = ctx(context)
        if (uri == null) return
        try {
            c.contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        } catch (e: SecurityException) {
            ArrivalsHook.note.value = "Android did not let mux keep access to that folder. Pick the Quick Share folder inside Download."
            return
        }
        val old = prefs(c).getString(PREF_TREE, null)?.let(Uri::parse)
        if (old != null && old != uri) releaseGrant(c, old)
        prefs(c).edit().putString(PREF_TREE, uri.toString()).apply()
        ArrivalsHook.note.value = ""
        start(c)
    }

    /** Stop using arrivals: release the grant and stop watching. The core removes the account. */
    fun stop(context: Context) {
        val c = ctx(context)
        prefs(c).getString(PREF_TREE, null)?.let(Uri::parse)?.let { releaseGrant(c, it) }
        prefs(c).edit().remove(PREF_TREE).apply()
        observer?.let { c.contentResolver.unregisterContentObserver(it) }
        observer = null
        ArrivalsHook.folder.value = ""
        ArrivalsHook.access.value = ArrivalsAccess.Off
    }

    private fun releaseGrant(c: Context, uri: Uri) {
        runCatching { c.contentResolver.releasePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
    }

    /** The service's periodic scan; does nothing without a folder. */
    fun periodic(context: Context) {
        val c = ctx(context)
        if (tree(c) != null) scanNow()
    }

    /** A notification a Quick Share package posted (QuickShareListener). */
    fun onNotification(context: Context, ts: Long, pkg: String, title: String, text: String) {
        val c = ctx(context)
        if (tree(c) == null) return
        hints.add(buildJsonObject { put("ts", ts); put("package", pkg); put("title", title); put("text", text) })
        main.post { schedule(1500) }
    }

    /** Notification access changed: the listener connected or disconnected. */
    fun namesChanged(context: Context) {
        ArrivalsHook.names.value = namesOn(ctx(context))
    }

    private fun schedule(delayMs: Long) {
        main.removeCallbacks(pending)
        main.postDelayed(pending, delayMs)
    }

    private fun scanNow() {
        val c = app ?: return
        if (!queued.compareAndSet(false, true)) return
        worker.execute {
            queued.set(false)
            try {
                val t = tree(c) ?: return@execute
                val (files, complete) = list(c, t)
                val sent = ArrayList<JsonObject>()
                while (true) sent += hints.poll() ?: break
                AndroidCore.ensureStarted(c)
                val res = AndroidCore.callBlocking("arrivals.sync", buildJsonObject {
                    put("files", JsonArray(files))
                    put("hints", JsonArray(sent))
                    put("complete", complete)
                    put("names", namesOn(c))
                }) as? JsonObject
                val deferred = (res?.get("deferred") as? JsonPrimitive)?.intOrNull ?: 0
                if (deferred > 0) main.post { schedule(HOLD_RESCAN_MS) }
            } catch (e: Exception) {
                Log.w(TAG, "Quick Share arrivals scan failed: ${e.javaClass.simpleName}")
                runCatching { reportState(c, "error", "Scan failed") }
            }
        }
    }

    /** The folder's files, newest first, at most MAX_FILES, with subfolders down to MAX_DEPTH. */
    private fun list(c: Context, tree: Uri): Pair<List<JsonObject>, Boolean> {
        val cols = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID, DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE, DocumentsContract.Document.COLUMN_SIZE,
            DocumentsContract.Document.COLUMN_LAST_MODIFIED,
        )
        val out = ArrayList<Pair<Long, JsonObject>>()
        var complete = true
        fun walk(docId: String, depth: Int) {
            val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, docId)
            c.contentResolver.query(children, cols, null, null, null)?.use { cur ->
                while (cur.moveToNext()) {
                    val id = cur.getString(0) ?: continue
                    val mime = cur.getString(2).orEmpty()
                    if (mime == DocumentsContract.Document.MIME_TYPE_DIR) {
                        if (depth < MAX_DEPTH) walk(id, depth + 1) else complete = false
                        continue
                    }
                    val modified = if (cur.isNull(4)) 0 else cur.getLong(4)
                    out += modified to buildJsonObject {
                        put("uri", DocumentsContract.buildDocumentUriUsingTree(tree, id).toString())
                        put("name", cur.getString(1).orEmpty())
                        put("mime", mime)
                        put("size", if (cur.isNull(3)) 0 else cur.getLong(3))
                        put("modified", modified)
                    }
                }
            }
        }
        walk(DocumentsContract.getTreeDocumentId(tree), 0)
        out.sortByDescending { it.first }
        if (out.size > MAX_FILES) complete = false
        return out.take(MAX_FILES).map { it.second } to complete
    }

    private fun folderLabel(tree: Uri): String =
        runCatching { DocumentsContract.getTreeDocumentId(tree).substringAfter(':') }.getOrDefault("").ifBlank { "Internal storage" }

    /**
     * Opens the granted folder in a files app: Samsung's My Files at its path, then the system
     * files app at the folder, then the Downloads list (each unverified on One UI; nearby-share.md).
     */
    fun showInFiles(context: Context) {
        val c = ctx(context)
        val t = tree(c)
        val docId = t?.let { runCatching { DocumentsContract.getTreeDocumentId(it) }.getOrNull() }
        val attempts = buildList {
            if (docId != null && docId.startsWith("primary:")) {
                add(Intent("samsung.myfiles.intent.action.LAUNCH_MY_FILES").setPackage("com.sec.android.app.myfiles")
                    .putExtra("samsung.myfiles.intent.extra.START_PATH", "/storage/emulated/0/" + docId.removePrefix("primary:")))
            }
            if (t != null && docId != null) {
                add(Intent(Intent.ACTION_VIEW).setDataAndType(DocumentsContract.buildDocumentUriUsingTree(t, docId),
                    DocumentsContract.Document.MIME_TYPE_DIR).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
            }
            add(Intent(DownloadManager.ACTION_VIEW_DOWNLOADS))
        }
        for (i in attempts) {
            if (runCatching { c.startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }.isSuccess) return
        }
    }

    /** Android's notification access page for most's listener. */
    fun openNotificationAccess(context: Context) {
        val component = ComponentName(context, QuickShareListener::class.java).flattenToString()
        val detail = if (Build.VERSION.SDK_INT >= 30) {
            Intent(Settings.ACTION_NOTIFICATION_LISTENER_DETAIL_SETTINGS).putExtra(Settings.EXTRA_NOTIFICATION_LISTENER_COMPONENT_NAME, component)
        } else null
        for (i in listOfNotNull(detail, Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))) {
            if (runCatching { context.startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }.isSuccess) return
        }
    }

    private fun reportState(c: Context, state: String, message: String = "") {
        AndroidCore.ensureStarted(c)
        AndroidCore.callBlocking("arrivals.set_state", buildJsonObject { put("state", state); put("message", message) })
    }
}
