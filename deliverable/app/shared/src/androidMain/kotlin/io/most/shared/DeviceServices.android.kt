package io.most.shared

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.ContentUris
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.BitmapFactory
import android.location.Address
import android.location.Geocoder
import android.os.Build
import android.provider.CalendarContract
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.ContextCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder
import java.util.Locale
import java.util.UUID
import kotlin.coroutines.resume

// OpenStreetMap tiles, geocoding, calendar and Giphy for Android (chat-networks.md "Maps", "GIF
// search").

/** Identifies the app to OpenStreetMap's servers, as their usage policies require. */
private const val UserAgent = "most/1.0 (personal unified inbox for Android)"

private const val SevenDays = 7L * 24 * 3600 * 1000

/** At most two tile downloads at once, and Nominatim at most once a second (usage policies). */
private val tileSlots = Semaphore(2)
private val nominatimLock = Mutex()
private var nominatimLast = 0L

private fun httpGet(url: String, accept: String = "*/*"): ByteArray? {
    val conn = URL(url).openConnection() as HttpURLConnection
    return try {
        conn.connectTimeout = 10_000
        conn.readTimeout = 15_000
        conn.setRequestProperty("User-Agent", UserAgent)
        conn.setRequestProperty("Accept", accept)
        if (conn.responseCode != 200) null else conn.inputStream.use { it.readBytes() }
    } catch (e: Exception) {
        null
    } finally {
        conn.disconnect()
    }
}

private fun str(o: JsonObject?, key: String): String = (o?.get(key) as? JsonPrimitive)?.content.orEmpty()

private class AndroidDeviceServices(private val context: Context) : DeviceServices {
    private val json = Json { ignoreUnknownKeys = true }

    private val storage = AndroidStorage.get(context)

    private fun CachedBytes.image() = BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()

    override suspend fun cachedMapTile(z: Int, x: Int, y: Int): ImageBitmap? = withContext(Dispatchers.IO) {
        storage.budget.read(storage.tiles, "$z/$x/$y.png").data?.image()
    }

    override suspend fun mapTile(z: Int, x: Int, y: Int): ImageBitmap? = withContext(Dispatchers.IO) {
        val name = "$z/$x/$y.png"
        val ticket = storage.budget.read(storage.tiles, name)
        val cached = ticket.data?.image()
        if (cached != null && ticket.data?.fresh(SevenDays) == true) return@withContext cached
        val bytes = tileSlots.withPermit { httpGet("https://tile.openstreetmap.org/$z/$x/$y.png", "image/png") }
            ?: return@withContext cached
        val image = BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap() ?: return@withContext cached
        storage.budget.write(storage.tiles, name, bytes, ticket)
        image
    }

    private fun label(a: Address): String =
        (0..a.maxAddressLineIndex).mapNotNull { a.getAddressLine(it) }.joinToString(", ").ifBlank { a.featureName.orEmpty() }

    @Suppress("DEPRECATION")
    private suspend fun geocoder(block: Geocoder.(cb: (List<Address>) -> Unit) -> Unit): List<Address>? {
        if (!Geocoder.isPresent()) return null
        val g = Geocoder(context, Locale.getDefault())
        return withTimeoutOrNull(8_000) {
            suspendCancellableCoroutine { cont -> runCatching { g.block { cont.resume(it) } }.onFailure { cont.resume(emptyList()) } }
        }
    }

    @Suppress("DEPRECATION")
    override suspend fun searchPlaces(query: String): List<Place> {
        val q = query.trim()
        if (q.isEmpty()) return emptyList()
        val local = geocoder { cb ->
            if (Build.VERSION.SDK_INT >= 33) getFromLocationName(q, 5) { cb(it) }
            else cb(runCatching { getFromLocationName(q, 5) }.getOrNull().orEmpty())
        }.orEmpty().filter { it.hasLatitude() && it.hasLongitude() }.map { Place(it.latitude, it.longitude, label(it)) }
        if (local.isNotEmpty()) return local
        val body = nominatim("https://nominatim.openstreetmap.org/search?format=jsonv2&limit=5&q=" + URLEncoder.encode(q, "UTF-8"))
            ?: return emptyList()
        return runCatching { json.parseToJsonElement(body) as JsonArray }.getOrNull().orEmpty().mapNotNull { e ->
            val o = e as? JsonObject ?: return@mapNotNull null
            val lat = str(o, "lat").toDoubleOrNull() ?: return@mapNotNull null
            val lng = str(o, "lon").toDoubleOrNull() ?: return@mapNotNull null
            Place(lat, lng, str(o, "display_name"))
        }
    }

    @Suppress("DEPRECATION")
    override suspend fun addressOf(lat: Double, lng: Double): String? {
        val local = geocoder { cb ->
            if (Build.VERSION.SDK_INT >= 33) getFromLocation(lat, lng, 1) { cb(it) }
            else cb(runCatching { getFromLocation(lat, lng, 1) }.getOrNull().orEmpty())
        }?.firstOrNull()?.let { label(it) }
        if (!local.isNullOrBlank()) return local
        val body = nominatim("https://nominatim.openstreetmap.org/reverse?format=jsonv2&lat=$lat&lon=$lng") ?: return null
        return runCatching { str(json.parseToJsonElement(body) as JsonObject, "display_name") }.getOrNull()?.ifBlank { null }
    }

    /** One Nominatim request, never more than one a second. */
    private suspend fun nominatim(url: String): String? = nominatimLock.withLock {
        val wait = 1_100 - (System.currentTimeMillis() - nominatimLast)
        if (wait > 0) delay(wait)
        try {
            withContext(Dispatchers.IO) { httpGet(url, "application/json")?.decodeToString() }
        } finally {
            nominatimLast = System.currentTimeMillis()
        }
    }

    override suspend fun upcomingEvents(days: Int): List<CalEvent> = withContext(Dispatchers.IO) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.READ_CALENDAR) != PackageManager.PERMISSION_GRANTED) {
            return@withContext emptyList()
        }
        val now = System.currentTimeMillis()
        val uri = CalendarContract.Instances.CONTENT_URI.buildUpon().also {
            ContentUris.appendId(it, now - 12 * 3600_000L)
            ContentUris.appendId(it, now + days * 24 * 3600_000L)
        }.build()
        val cols = arrayOf(CalendarContract.Instances.TITLE, CalendarContract.Instances.BEGIN, CalendarContract.Instances.END,
            CalendarContract.Instances.ALL_DAY, CalendarContract.Instances.EVENT_LOCATION, CalendarContract.Instances.DESCRIPTION,
            CalendarContract.Instances.EVENT_ID, CalendarContract.Instances.ORIGINAL_ID)
        val resolver = context.contentResolver
        val workingLocations = CalendarWorkingLocations.read(resolver)
        val out = mutableListOf<CalEvent>()
        resolver.query(uri, cols, null, null, "${CalendarContract.Instances.BEGIN} ASC")?.use { c ->
            while (c.moveToNext() && out.size < 200) {
                val originalId = if (c.isNull(7)) null else c.getLong(7)
                if (workingLocations.excludes(c.getLong(6), originalId)) continue
                val allDay = c.getInt(3) == 1
                // All-day instances are stored at UTC midnight; show them on that local day.
                fun local(ms: Long) = if (allDay) localDateTime(ms, 0, 0) else ms
                out += CalEvent(c.getString(0).orEmpty().ifBlank { "Event" }, local(c.getLong(1)), local(c.getLong(2)), allDay,
                    c.getString(4).orEmpty(), c.getString(5).orEmpty())
            }
        }
        out
    }

    override fun addToCalendar(event: CalEvent) {
        val intent = Intent(Intent.ACTION_INSERT).setData(CalendarContract.Events.CONTENT_URI)
            .putExtra(CalendarContract.EXTRA_EVENT_BEGIN_TIME, event.startMs)
            .putExtra(CalendarContract.EXTRA_EVENT_END_TIME, event.endMs)
            .putExtra(CalendarContract.EXTRA_EVENT_ALL_DAY, event.allDay)
            .putExtra(CalendarContract.Events.TITLE, event.title)
            .putExtra(CalendarContract.Events.EVENT_LOCATION, event.location)
            .putExtra(CalendarContract.Events.DESCRIPTION, event.description)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        try {
            context.startActivity(intent)
        } catch (_: ActivityNotFoundException) {
        }
    }

    private fun scratch(name: String): File {
        val dir = File(context.cacheDir, "picked").apply { mkdirs() }
        return File(dir, UUID.randomUUID().toString() + "-" + name.replace(Regex("[/\\\\:]"), "_").take(100))
    }

    override fun writeTempFile(name: String, text: String): String = scratch(name).also { it.writeText(text) }.path

    override fun readText(path: String, maxBytes: Int): String? = runCatching {
        val f = File(path)
        if (!f.isFile || f.length() > maxBytes) null else f.readText()
    }.getOrNull()

    override suspend fun searchGifs(apiKey: String, query: String): List<GifResult> = withContext(Dispatchers.IO) {
        val url = "https://api.giphy.com/v1/gifs/search?limit=24&rating=pg-13&api_key=" + URLEncoder.encode(apiKey, "UTF-8") +
            "&q=" + URLEncoder.encode(query, "UTF-8")
        val body = httpGet(url, "application/json")?.decodeToString() ?: return@withContext emptyList()
        val data = runCatching { (json.parseToJsonElement(body) as JsonObject)["data"] as JsonArray }.getOrNull().orEmpty()
        data.mapNotNull { e ->
            val o = e as? JsonObject ?: return@mapNotNull null
            val images = o["images"] as? JsonObject ?: return@mapNotNull null
            val preview = images["fixed_width_still"] as? JsonObject
            val full = (images["original"] as? JsonObject) ?: return@mapNotNull null
            val mp4 = str(full, "mp4").ifBlank { return@mapNotNull null }
            GifResult(str(o, "id"), str(o, "title"), str(preview, "url"), mp4,
                str(full, "width").toIntOrNull() ?: 0, str(full, "height").toIntOrNull() ?: 0)
        }
    }

    override suspend fun fetchPage(url: String): String? = withContext(Dispatchers.IO) {
        if (!url.startsWith("https://") && !url.startsWith("http://")) return@withContext null
        val conn = runCatching { URL(url).openConnection() as HttpURLConnection }.getOrNull() ?: return@withContext null
        try {
            conn.connectTimeout = 8_000
            conn.readTimeout = 10_000
            conn.instanceFollowRedirects = true
            conn.setRequestProperty("User-Agent", UserAgent)
            conn.setRequestProperty("Accept", "text/html")
            if (conn.responseCode != 200 || conn.contentType?.contains("html", ignoreCase = true) != true) return@withContext null
            val buf = ByteArray(256 * 1024)
            var n = 0
            conn.inputStream.use { input ->
                while (n < buf.size) {
                    val r = input.read(buf, n, buf.size - n)
                    if (r < 0) break
                    n += r
                }
            }
            String(buf, 0, n, Charsets.UTF_8)
        } catch (e: Exception) {
            null
        } finally {
            conn.disconnect()
        }
    }

    override suspend fun linkPreviewImage(url: String, maxAgeMs: Long, maxSize: Int): ImageBitmap? = withContext(Dispatchers.IO) {
        if (!url.startsWith("https://") && !url.startsWith("http://")) return@withContext null
        val name = url.hashCode().toUInt().toString(16) + "-" + url.length
        val ticket = storage.budget.read(storage.linkImages, name)
        fun decode(bytes: ByteArray) = loadSampledImage(maxSize) { BitmapFactory.decodeByteArray(bytes, 0, bytes.size, it) }
        ticket.data?.takeIf { it.fresh(maxAgeMs) }?.let { decode(it.bytes) }?.let { return@withContext it }
        val bytes = httpGet(url, "image/*")?.takeIf { it.size <= 5 * MiB } ?: return@withContext null
        decode(bytes)?.also { storage.budget.write(storage.linkImages, name, bytes, ticket) }
    }

    override suspend fun cachedPreviewText(key: String, maxAgeMs: Long, valid: (String) -> Boolean, fetch: suspend () -> String?): String? =
        withContext(Dispatchers.IO) {
            val ticket = storage.budget.read(storage.previews, key)
            val cached = ticket.data?.takeIf { it.fresh(maxAgeMs) }?.bytes?.decodeToString()
            if (cached != null && valid(cached)) return@withContext cached
            fetch()?.also { storage.budget.write(storage.previews, key, it.encodeToByteArray(), ticket) }
        }

    override suspend fun download(url: String, name: String): String? = withContext(Dispatchers.IO) {
        val bytes = httpGet(url) ?: return@withContext null
        scratch(name).also { it.writeBytes(bytes) }.path
    }
}

@Composable
actual fun rememberDeviceServices(): DeviceServices {
    val context = LocalContext.current.applicationContext
    return remember(context) { AndroidDeviceServices(context) }
}

@Composable
actual fun rememberCalendarPermission(onResult: (Boolean) -> Unit): () -> Unit {
    val context = LocalContext.current
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { onResult(it) }
    return {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.READ_CALENDAR) == PackageManager.PERMISSION_GRANTED) onResult(true)
        else launcher.launch(Manifest.permission.READ_CALENDAR)
    }
}
