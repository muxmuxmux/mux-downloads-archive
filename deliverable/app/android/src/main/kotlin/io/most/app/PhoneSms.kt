package io.most.app

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.provider.Telephony
import android.telephony.TelephonyManager
import io.most.shared.PhoneSmsAccess
import io.most.shared.PhoneSmsHook
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.util.Locale
import java.util.concurrent.Executors

/** Reads the local SMS provider after the user enables the fallback in Accounts. */
internal object PhoneSms {
    const val PERIOD_MS = 15 * 60_000L
    private const val PAGE_SIZE = 128
    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var observer: ContentObserver? = null
    private var installedWithAccess = false
    private var permissionDenied = false
    private var pending: Runnable? = null

    @Suppress("DEPRECATION")
    fun available(context: Context): Boolean =
        context.packageManager.getPackageInfo(context.packageName, PackageManager.GET_PERMISSIONS)
            .requestedPermissions.orEmpty().contains(Manifest.permission.READ_SMS)

    fun granted(context: Context): Boolean =
        context.checkSelfPermission(Manifest.permission.READ_SMS) == PackageManager.PERMISSION_GRANTED

    fun refresh(context: Context, enable: Boolean = false, denied: Boolean = false) {
        val app = context.applicationContext
        worker.execute {
            if (!installedWithAccess) installedWithAccess = available(app)
            if (!installedWithAccess) {
                PhoneSmsHook.access.value = PhoneSmsAccess.Unavailable
                runCatching { access(false) }
                return@execute
            }
            val permission = granted(app)
            permissionDenied = !permission && (denied || permissionDenied)
            try {
                val status = access(permission, enable && permission)
                val enabled = status.flag("enabled")
                PhoneSmsHook.access.value = when {
                    enabled && permission -> PhoneSmsAccess.Enabled
                    enabled || permissionDenied -> PhoneSmsAccess.NeedsAccess
                    else -> PhoneSmsAccess.Off
                }
                val active = status.flag("active") && permission
                watch(app, active)
                if (active) copy(app, status)
            } catch (_: SecurityException) {
                PhoneSmsHook.access.value = PhoneSmsAccess.NeedsAccess
                watch(app, false)
                runCatching { access(false) }
            } catch (_: Exception) {
                runCatching { access(granted(app), providerError = true) }
            }
        }
    }

    fun stop(context: Context) {
        pending?.let(main::removeCallbacks)
        pending = null
        val app = context.applicationContext
        worker.execute { watch(app, false) }
    }

    private fun watch(context: Context, active: Boolean) {
        if (!active) {
            observer?.let { context.contentResolver.unregisterContentObserver(it) }
            observer = null
        } else if (observer == null) {
            observer = object : ContentObserver(main) {
                override fun onChange(selfChange: Boolean) {
                    pending?.let(main::removeCallbacks)
                    pending = Runnable { refresh(context) }.also { main.postDelayed(it, 1000) }
                }
            }.also { context.contentResolver.registerContentObserver(Telephony.Sms.CONTENT_URI, true, it) }
        }
    }

    private fun access(granted: Boolean, enable: Boolean = false, providerError: Boolean = false): JsonObject =
        AndroidCore.callBlocking("sms.access", buildJsonObject {
            put("granted", granted)
            put("enable", enable)
            put("provider_error", providerError)
        }) as JsonObject

    private data class ProviderRow(val id: Long, val type: Int) {
        val finished: Boolean
            get() = type == Telephony.Sms.MESSAGE_TYPE_INBOX || type == Telephony.Sms.MESSAGE_TYPE_SENT
    }

    private fun copy(app: Context, status: JsonObject) {
        val scan = status["scan"] as? JsonObject
        val waiting = (scan?.get("waiting") as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.longOrNull }
        var through = scan?.long("through") ?: 0L
        val phoneRegion = region(app)
        for (ids in waiting.chunked(PAGE_SIZE)) {
            if (!granted(app)) return
            val metadata = readMetadata(app, "_id IN (${placeholders(ids.size)})", ids.map(Long::toString).toTypedArray())
            val saved = applyPage(app, phoneRegion, through, through, metadata, ids) ?: return
            if (saved != through) return
        }
        while (granted(app)) {
            val metadata = readMetadata(app, "_id > ?", arrayOf(through.toString()))
            if (metadata.isEmpty()) return
            val last = metadata.last().id
            val saved = applyPage(app, phoneRegion, through, last, metadata) ?: return
            if (saved != last || metadata.size < PAGE_SIZE) return
            through = saved
        }
    }

    private fun applyPage(
        app: Context,
        phoneRegion: String,
        base: Long,
        through: Long,
        metadata: List<ProviderRow>,
        recheck: List<Long> = emptyList(),
    ): Long? {
        val rows = readFinalized(app, metadata.filter(ProviderRow::finished).map(ProviderRow::id))
        if (!granted(app)) return null
        val copied = rows.mapNotNull { it.long("id") }.toSet()
        val response = AndroidCore.callBlocking("sms.sync", buildJsonObject {
            put("region", phoneRegion)
            put("rows", JsonArray(rows))
            put("scan", buildJsonObject {
                put("base", base)
                put("through", through)
                put("recheck", JsonArray(recheck.map { JsonPrimitive(it) }))
                put("waiting", JsonArray(metadata.filter { it.id !in copied }.map { JsonPrimitive(it.id) }))
            })
        }) as JsonObject
        return if (response.flag("active")) (response["scan"] as? JsonObject)?.long("through") else null
    }

    private fun readMetadata(app: Context, selection: String, args: Array<String>): List<ProviderRow> {
        val cursor = app.contentResolver.query(
            Telephony.Sms.CONTENT_URI, arrayOf("_id", Telephony.Sms.TYPE), selection, args, "_id ASC",
        ) ?: error("SMS provider returned no cursor")
        return cursor.use { c ->
            val rows = ArrayList<ProviderRow>(PAGE_SIZE)
            while (rows.size < PAGE_SIZE && c.moveToNext()) rows += ProviderRow(c.getLong(0), c.getInt(1))
            rows
        }
    }

    private fun readFinalized(app: Context, ids: List<Long>): List<JsonObject> {
        if (ids.isEmpty()) return emptyList()
        val columns = arrayOf("_id", Telephony.Sms.DATE, Telephony.Sms.TYPE, Telephony.Sms.ADDRESS, Telephony.Sms.BODY)
        val types = arrayOf(Telephony.Sms.MESSAGE_TYPE_INBOX.toString(), Telephony.Sms.MESSAGE_TYPE_SENT.toString())
        val cursor = app.contentResolver.query(
            Telephony.Sms.CONTENT_URI, columns, "_id IN (${placeholders(ids.size)}) AND type IN (?, ?)",
            ids.map(Long::toString).toTypedArray() + types, "_id ASC",
        ) ?: error("SMS provider returned no cursor")
        return cursor.use { c ->
            val rows = ArrayList<JsonObject>(ids.size)
            while (c.moveToNext()) {
                rows += buildJsonObject {
                    put("id", c.getLong(0))
                    put("date", c.getLong(1))
                    put("type", c.getInt(2))
                    put("address", c.getString(3).orEmpty())
                    put("body", c.getString(4).orEmpty())
                }
            }
            rows
        }
    }

    private fun placeholders(size: Int): String = List(size) { "?" }.joinToString(",")

    private fun region(app: Context): String {
        val telephony = app.getSystemService(TelephonyManager::class.java)
        val sim = telephony?.simCountryIso?.takeIf { it.length == 2 }
        val network = telephony?.networkCountryIso?.takeIf { it.length == 2 }
        return (sim ?: network ?: Locale.getDefault().country).uppercase(Locale.ROOT)
    }

    private fun JsonObject.flag(key: String): Boolean = (this[key] as? JsonPrimitive)?.booleanOrNull == true
    private fun JsonObject.long(key: String): Long? = (this[key] as? JsonPrimitive)?.longOrNull
}
