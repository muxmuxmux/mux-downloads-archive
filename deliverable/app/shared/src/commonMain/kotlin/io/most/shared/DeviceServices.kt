package io.most.shared

import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.ImageBitmap

// Device services for locations, calendar events and GIF search (views.md "Attachments and emoji",
// chat-networks.md "Maps" and "GIF search").

/** A place found by address search. */
data class Place(val lat: Double, val lng: Double, val label: String)

/** One calendar event, from the device calendar, the quick form or a received .ics file. */
data class CalEvent(
    val title: String,
    val startMs: Long,
    val endMs: Long,
    val allDay: Boolean = false,
    val location: String = "",
    val description: String = "",
)

/** A GIF found by search: a preview still and the MP4 that is sent. */
data class GifResult(val id: String, val title: String, val previewUrl: String, val mp4Url: String, val width: Int, val height: Int)

interface DeviceServices {
    /** One OpenStreetMap raster tile, from the device cache or the tile server; null when unavailable. */
    suspend fun mapTile(z: Int, x: Int, y: Int): ImageBitmap?

    /** A tile already on the device. Static contact previews must not fetch tiles. */
    suspend fun cachedMapTile(z: Int, x: Int, y: Int): ImageBitmap? = null

    /** Places matching an address: the device Geocoder, then Nominatim. */
    suspend fun searchPlaces(query: String): List<Place>

    /** The address of a point, or null. */
    suspend fun addressOf(lat: Double, lng: Double): String?

    /** Upcoming events of the device calendars; needs the calendar permission. */
    suspend fun upcomingEvents(days: Int = 60): List<CalEvent>

    /** Opens the device calendar with [event] filled in, for the user to save. */
    fun addToCalendar(event: CalEvent)

    /** Writes [text] to a new scratch file named [name] and returns its path. */
    fun writeTempFile(name: String, text: String): String

    /** Reads a small text file, or null. */
    fun readText(path: String, maxBytes: Int = 256 * 1024): String?

    /** GIFs from Giphy for [query] with the user's [apiKey]. */
    suspend fun searchGifs(apiKey: String, query: String): List<GifResult>

    /** Downloads [url] to a scratch file named [name]; returns the path, or null. */
    suspend fun download(url: String, name: String): String?

    /** Fetches a web page's HTML (http/https, text/html, at most 256 KB) for its link preview, or null. */
    suspend fun fetchPage(url: String): String?

    /** Resolves a preview image and reuses downloaded bytes for [maxAgeMs] when disk storage is enabled. */
    suspend fun linkPreviewImage(url: String, maxAgeMs: Long, maxSize: Int): ImageBitmap?

    /** Resolves generated preview text with an optional local disk cache. */
    suspend fun cachedPreviewText(key: String, maxAgeMs: Long, valid: (String) -> Boolean, fetch: suspend () -> String?): String?
}

@Composable
expect fun rememberDeviceServices(): DeviceServices

/** Asks for the calendar permission when needed; [onResult] tells whether it is granted. */
@Composable
expect fun rememberCalendarPermission(onResult: (Boolean) -> Unit): () -> Unit

// ---- iCalendar (.ics) ----

private fun two(n: Int) = n.toString().padStart(2, '0')

/** Days since 1970-01-01 to (year, month, day), proleptic Gregorian (UTC). */
private fun civil(days: Long): Triple<Int, Int, Int> {
    val z = days + 719468
    val era = (if (z >= 0) z else z - 146096) / 146097
    val doe = z - era * 146097
    val yoe = (doe - doe / 1460 + doe / 36524 - doe / 146096) / 365
    val y = yoe + era * 400
    val doy = doe - (365 * yoe + yoe / 4 - yoe / 100)
    val mp = (5 * doy + 2) / 153
    val d = doy - (153 * mp + 2) / 5 + 1
    val m = if (mp < 10) mp + 3 else mp - 9
    return Triple((if (m <= 2) y + 1 else y).toInt(), m.toInt(), d.toInt())
}

/** (year, month, day) to days since 1970-01-01 (UTC). */
internal fun daysFromCivil(year: Int, month: Int, day: Int): Long {
    val y = (if (month <= 2) year - 1 else year).toLong()
    val era = (if (y >= 0) y else y - 399) / 400
    val yoe = y - era * 400
    val mp = (month + 9) % 12
    val doy = (153 * mp + 2) / 5 + day - 1
    val doe = yoe * 365 + yoe / 4 - yoe / 100 + doy
    return era * 146097 + doe - 719468
}

private fun utcStamp(ms: Long): String {
    val days = ms.floorDiv(86_400_000L)
    val (y, mo, d) = civil(days)
    val secs = ms.mod(86_400_000L) / 1000
    return "$y${two(mo)}${two(d)}T${two((secs / 3600).toInt())}${two((secs / 60 % 60).toInt())}${two((secs % 60).toInt())}Z"
}

private fun icsEscape(s: String) = s.replace("\\", "\\\\").replace(";", "\\;").replace(",", "\\,").replace("\n", "\\n")
private fun icsUnescape(s: String) = s.replace("\\n", "\n").replace("\\N", "\n").replace("\\,", ",").replace("\\;", ";").replace("\\\\", "\\")

/** An .ics file with one event. All-day events use local dates. */
fun buildIcs(e: CalEvent, uid: String): String {
    val lines = mutableListOf("BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//mux//EN", "BEGIN:VEVENT", "UID:$uid", "DTSTAMP:${utcStamp(nowMillis())}")
    if (e.allDay) {
        val s = localParts(e.startMs)
        val endDay = localParts(maxOf(e.endMs - 1, e.startMs))
        val (ey, em, ed) = civil(endDay.epochDay + 1)
        lines += "DTSTART;VALUE=DATE:${s.year}${two(s.month)}${two(s.day)}"
        lines += "DTEND;VALUE=DATE:$ey${two(em)}${two(ed)}"
    } else {
        lines += "DTSTART:${utcStamp(e.startMs)}"
        lines += "DTEND:${utcStamp(maxOf(e.endMs, e.startMs))}"
    }
    lines += "SUMMARY:${icsEscape(e.title.ifBlank { "Event" })}"
    if (e.location.isNotBlank()) lines += "LOCATION:${icsEscape(e.location)}"
    if (e.description.isNotBlank()) lines += "DESCRIPTION:${icsEscape(e.description)}"
    lines += listOf("END:VEVENT", "END:VCALENDAR")
    return lines.joinToString("\r\n", postfix = "\r\n")
}

/** A DTSTART/DTEND value: UTC ("…Z"), local ("…", any TZID read as the device's zone), or a date. */
private fun parseIcsTime(params: String, value: String): Pair<Long, Boolean>? {
    val v = value.trim()
    val date = Regex("^(\\d{4})(\\d{2})(\\d{2})").find(v) ?: return null
    val (y, mo, d) = date.destructured
    val dayMs = daysFromCivil(y.toInt(), mo.toInt(), d.toInt()) * 86_400_000L
    val time = Regex("T(\\d{2})(\\d{2})(\\d{2})?(Z?)").find(v)
    if (time == null || "VALUE=DATE" in params.uppercase() && "DATE-TIME" !in params.uppercase()) {
        return localDateTime(dayMs, 0, 0) to true
    }
    val (h, mi, s, z) = time.destructured
    val secs = s.ifBlank { "0" }.toInt()
    return if (z == "Z") (dayMs + h.toInt() * 3_600_000L + mi.toInt() * 60_000L + secs * 1000L) to false
    else (localDateTime(dayMs, h.toInt(), mi.toInt()) + secs * 1000L) to false
}

/** The first event of an .ics file, or null. */
fun parseIcs(text: String): CalEvent? {
    // Unfold continuation lines (RFC 5545 3.1).
    val lines = text.replace("\r\n", "\n").replace("\n ", "").replace("\n\t", "").split("\n")
    var inEvent = false
    var title = ""
    var location = ""
    var description = ""
    var start: Pair<Long, Boolean>? = null
    var end: Pair<Long, Boolean>? = null
    for (line in lines) {
        val upper = line.uppercase()
        when {
            upper.startsWith("BEGIN:VEVENT") -> inEvent = true
            upper.startsWith("END:VEVENT") -> break
            !inEvent -> {}
            else -> {
                val colon = line.indexOf(':').takeIf { it > 0 } ?: continue
                val head = line.substring(0, colon)
                val name = head.substringBefore(';').uppercase()
                val value = line.substring(colon + 1)
                when (name) {
                    "SUMMARY" -> title = icsUnescape(value)
                    "LOCATION" -> location = icsUnescape(value)
                    "DESCRIPTION" -> description = icsUnescape(value)
                    "DTSTART" -> start = parseIcsTime(head, value)
                    "DTEND" -> end = parseIcsTime(head, value)
                }
            }
        }
    }
    val s = start ?: return null
    val endMs = end?.first ?: (s.first + if (s.second) 86_400_000L else 3_600_000L)
    return CalEvent(title.ifBlank { "Event" }, s.first, endMs, s.second, location, description)
}

/** "Tomorrow 9:00 – 10:00", or the friendly day for all-day events. */
fun eventWhen(e: CalEvent, now: Long): String {
    if (e.allDay) {
        val days = ((e.endMs - e.startMs) / 86_400_000L).toInt()
        return friendlyDay(e.startMs, now) + if (days > 1) " · $days days" else " · all day"
    }
    val end = localParts(e.endMs)
    val sameDay = localParts(e.startMs).epochDay == end.epochDay
    val start = friendlyTime(e.startMs, now)
    return if (sameDay && e.endMs > e.startMs) "$start – ${end.hour}:${two(end.minute)}" else start
}
