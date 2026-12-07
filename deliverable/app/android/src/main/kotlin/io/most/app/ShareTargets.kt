package io.most.app

import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.OpenableColumns
import androidx.core.app.Person
import androidx.core.content.pm.ShortcutInfoCompat
import androidx.core.content.pm.ShortcutManagerCompat
import androidx.core.graphics.drawable.IconCompat
import io.most.shared.PickedFile
import io.most.shared.ShareDestination
import io.most.shared.ShareHook
import io.most.shared.ShareShortcut
import io.most.shared.ShareUsage
import io.most.shared.SharedContent
import io.most.shared.recordedAt
import io.most.shared.shareRequestOf
import io.most.shared.shareShortcutId
import java.io.File
import java.util.UUID
import java.util.concurrent.Executors

/**
 * mux as a share target on Android (apps.md "Sharing to mux"): reads what another app shared into
 * the Share to chooser, and publishes the Direct Share targets. Nothing is sent from here.
 */
object ShareTargets {
    /** The category in res/xml/shortcuts.xml that makes a shortcut a Direct Share target. */
    const val CATEGORY = "io.most.app.category.SHARE_TARGET"

    /** Notification conversation shortcuts keep at least this many slots. */
    private const val NOTIFICATION_SLOTS = 4
    private const val PREFS = "share_targets"
    private const val KEY_PUBLISHED = "published"
    private const val USAGE_PREFIX = "use:"

    private val worker = Executors.newSingleThreadExecutor { r -> Thread(r, "share-targets").apply { isDaemon = true } }

    /** Connects the shared UI's ShareHook to Android; the app calls it once. */
    fun install(context: Context) {
        val app = context.applicationContext
        ShareHook.publish = { targets -> worker.execute { runCatching { publish(app, targets) } } }
        ShareHook.reportUsed = { destination ->
            runCatching { ShortcutManagerCompat.reportShortcutUsed(app, shareShortcutId(destination)) }
        }
        ShareHook.usage = { usage(app) }
        ShareHook.recordUse = { key -> worker.execute { runCatching { recordUse(app, key) } } }
    }

    /**
     * What another app shared to mux (ACTION_SEND, ACTION_SEND_MULTIPLE): the files are copied into
     * the cache at once, as the sender's read grant ends with the share, then the chooser opens, or
     * the Direct Share target the user picked.
     */
    fun onShareIntent(context: Context, intent: Intent): Boolean {
        val request = shareRequestOf(intent.action, intent.type, intent.getCharSequenceExtra(Intent.EXTRA_TEXT),
            intent.getStringExtra(Intent.EXTRA_SUBJECT), streamsOf(intent).map { it.toString() },
            intent.getStringExtra(ShortcutManagerCompat.EXTRA_SHORTCUT_ID)) ?: return intent.action == Intent.ACTION_SEND ||
            intent.action == Intent.ACTION_SEND_MULTIPLE
        val app = context.applicationContext
        // The grant belongs to this activity's intent; copy while it lasts, off the main thread.
        Thread {
            val files = request.streams.mapNotNull { copyShared(app, Uri.parse(it), request.mimeType) }
            val content = SharedContent(request.text, files, request.destination)
            if (!content.isEmpty) ShareHook.incoming.value = content
        }.start()
        return true
    }

    @Suppress("DEPRECATION")
    private fun streamsOf(intent: Intent): List<Uri> {
        val extra: List<Uri> = if (intent.action == Intent.ACTION_SEND_MULTIPLE) {
            if (Build.VERSION.SDK_INT >= 33) intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
            else intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM).orEmpty()
        } else {
            listOfNotNull(if (Build.VERSION.SDK_INT >= 33) intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
                else intent.getParcelableExtra(Intent.EXTRA_STREAM) as? Uri)
        }
        if (extra.isNotEmpty()) return extra
        // Some apps put the files only in the clip data.
        val clip: ClipData = intent.clipData ?: return emptyList()
        return (0 until clip.itemCount).mapNotNull { clip.getItemAt(it).uri }
    }

    private fun copyShared(context: Context, uri: Uri, fallbackMime: String?): PickedFile? = runCatching {
        if (uri.scheme != "content") return null
        var name = "file"
        context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
            if (c.moveToFirst() && !c.isNull(0)) name = c.getString(0)
        }
        val mime = context.contentResolver.getType(uri) ?: fallbackMime?.takeIf { !it.contains('*') } ?: "application/octet-stream"
        val dir = File(context.cacheDir, "shared").apply {
            mkdirs()
            val dayAgo = System.currentTimeMillis() - 24 * 3600_000L
            listFiles()?.filter { it.lastModified() < dayAgo }?.forEach { it.delete() }
        }
        val safe = name.replace(Regex("[/\\\\:\\u0000]"), "_").take(120).ifBlank { "file" }
        val out = File(dir, UUID.randomUUID().toString() + "-" + safe)
        context.contentResolver.openInputStream(uri)?.use { input -> out.outputStream().use { input.copyTo(it) } } ?: return null
        PickedFile(out.path, mime, name)
    }.getOrNull()

    // ---- Direct Share ----

    /** Replaces the published targets with [targets], within Android's shortcut limit. */
    private fun publish(context: Context, targets: List<ShareShortcut>) {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val previous = prefs.getStringSet(KEY_PUBLISHED, emptySet()).orEmpty()
        val others = ShortcutManagerCompat.getDynamicShortcuts(context).count { it.id !in previous }
        val room = ShortcutManagerCompat.getMaxShortcutCountPerActivity(context) - NOTIFICATION_SLOTS - others
        val chosen = targets.take(room.coerceAtLeast(0))
        val ids = chosen.map { it.id }.toSet()
        // A target of another profile, or one that dropped out, goes; pinned and cached copies stay
        // with Android, which keeps a shortcut a notification still uses.
        val stale = previous - ids
        if (stale.isNotEmpty()) runCatching { ShortcutManagerCompat.removeDynamicShortcuts(context, stale.toList()) }
        val infos = chosen.map { shortcutOf(context, it) }
        if (infos.isNotEmpty()) runCatching { ShortcutManagerCompat.addDynamicShortcuts(context, infos) }
        prefs.edit().putStringSet(KEY_PUBLISHED, ids).apply()
    }

    private fun shortcutOf(context: Context, t: ShareShortcut): ShortcutInfoCompat {
        val icon = iconOf(context, t) ?: IconCompat.createWithResource(context, R.drawable.ic_launcher)
        val builder = ShortcutInfoCompat.Builder(context, t.id)
            .setShortLabel(t.label)
            .setLongLived(true)
            .setRank(t.rank)
            .setCategories(setOf(CATEGORY))
            .setIcon(icon)
            .setIntent(openIntent(context, t.destination, t.label))
        if (t.destination is ShareDestination.Person) {
            builder.setPerson(Person.Builder().setName(t.label).setIcon(icon).setKey(t.destination.key).build())
        }
        return builder.build()
    }

    /** The picture the app shows for the target (apps.md "Avatars"), with its network badge. */
    private fun iconOf(context: Context, t: ShareShortcut): IconCompat? {
        val members = t.avatarMembers
        if (t.avatar.isBlank() && members.isNotEmpty() && t.destination is ShareDestination.Chat) {
            Notifications.conversationMemberAvatar(context, t.network, members)?.let { return it }
        }
        return Notifications.avatarIcon(context, t.avatar, t.network.ifBlank { null }, t.label)
    }

    /** Tapping the target as a launcher shortcut opens its chat or person view. */
    private fun openIntent(context: Context, d: ShareDestination, label: String): Intent = when (d) {
        is ShareDestination.Chat -> Notifications.conversationIntent(context, d.conversationId, label, tap = Notifications.TAP_SHORTCUT)
        is ShareDestination.Person -> Notifications.personIntent(context, d.personId, d.profileId)
    }

    // ---- usage, on the device only ----

    private fun usage(context: Context): Map<String, ShareUsage> {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        return prefs.all.mapNotNull { (k, v) ->
            if (!k.startsWith(USAGE_PREFIX)) return@mapNotNull null
            val parts = (v as? String)?.split(',') ?: return@mapNotNull null
            val count = parts.getOrNull(0)?.toIntOrNull() ?: return@mapNotNull null
            val ts = parts.getOrNull(1)?.toLongOrNull() ?: return@mapNotNull null
            k.removePrefix(USAGE_PREFIX) to ShareUsage(count, ts)
        }.toMap()
    }

    private fun recordUse(context: Context, key: String) {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val now = System.currentTimeMillis()
        val next = usage(context)[key].recordedAt(now)
        val edit = prefs.edit().putString(USAGE_PREFIX + key, "${next.count},${next.lastTs}")
        // Uses older than the 30-day window no longer count; drop them.
        for ((k, u) in usage(context)) if (now - u.lastTs > 30 * 24 * 3600_000L) edit.remove(USAGE_PREFIX + k)
        edit.apply()
    }
}
