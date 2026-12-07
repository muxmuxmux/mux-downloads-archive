package io.most.shared

import androidx.compose.runtime.Composable

// Open in maps and Directions (graph.md "Directions"): a place handed to the device's maps app as an
// intent and nothing else. No request is made and nothing is sent anywhere by most itself.

/**
 * A place to show or go to: a point ([lat], [lng], when known), the [address] as written (preferred
 * when there is one), a [label] for the pin, and whether it is only [approximate] (a city, such as
 * an inferred home).
 */
data class MapsTarget(val lat: Double? = null, val lng: Double? = null, val address: String = "", val label: String = "",
    val approximate: Boolean = false) {
    /** What a maps app searches for or navigates to: the address, else the point. */
    val destination: String
        get() = address.trim().ifBlank { if (lat != null && lng != null) "$lat,$lng" else label.trim() }

    val usable: Boolean get() = destination.isNotBlank()
}

/** One way to open the maps app: a URI, and the app it must go to (null: let the user choose). */
data class MapsIntent(val uri: String, val packageName: String? = null)

/** Google Maps' package, asked for by name only to navigate; never required. */
const val GoogleMapsPackage = "com.google.android.apps.maps"

/** Percent-encodes [s] for a URI query (RFC 3986 unreserved characters kept). */
fun mapsEncode(s: String): String = buildString {
    for (b in s.encodeToByteArray()) {
        val c = b.toInt() and 0xff
        val ch = c.toChar()
        if (ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' || ch in "-_.~") append(ch)
        else append('%').append("0123456789ABCDEF"[c shr 4]).append("0123456789ABCDEF"[c and 15])
    }
}

/**
 * Show a place: `geo:0,0?q=<address>` when there is an address, else `geo:0,0?q=<lat>,<lng>(<label>)`,
 * which any maps app on the phone can open (the user picks one).
 */
fun placeUri(t: MapsTarget): String {
    val address = t.address.trim()
    if (address.isNotEmpty() || t.lat == null || t.lng == null) return "geo:0,0?q=" + mapsEncode(t.destination)
    val label = t.label.replace(Regex("[()]"), " ").trim()
    return "geo:0,0?q=${t.lat},${t.lng}" + if (label.isNotEmpty()) "(" + mapsEncode(label) + ")" else ""
}

/**
 * Directions, tried in order until one opens: Google Maps' navigation (`google.navigation:q=`) when
 * Google Maps is installed, else the `geo:` intent any maps app opens, else Google Maps on the web.
 */
fun directionsIntents(t: MapsTarget): List<MapsIntent> {
    val d = mapsEncode(t.destination)
    return listOf(
        MapsIntent("google.navigation:q=$d", GoogleMapsPackage),
        MapsIntent(placeUri(t)),
        MapsIntent("https://www.google.com/maps/dir/?api=1&destination=$d"),
    )
}

/** Directions on macOS: Apple Maps (`maps://?daddr=`). */
fun appleMapsDirections(t: MapsTarget): String = "maps://?daddr=" + mapsEncode(t.destination)

/** The words next to Directions for a place known only to its city. */
const val ApproximateNote = "Approximate: city only"

/**
 * Where a person on the Map lives, for Directions: their exact address when it was found, else
 * their card's address, else their city. An inferred home ("Probably lives in") is only its city
 * and is approximate, as is a city with no address.
 */
fun mapPersonTarget(p: GraphMapPerson): MapsTarget {
    val point = if (p.exact) p.exactLat to p.exactLon else p.lat to p.lon
    val known = point.first != 0.0 || point.second != 0.0
    return when {
        p.address.isBlank() || p.inferred || p.tier == "guess" -> MapsTarget(address = listOf(p.city, p.country).filter { it.isNotBlank() }.distinct().joinToString(", "),
            label = p.name, approximate = true)
        p.address.isNotBlank() -> MapsTarget(if (known) point.first else null, if (known) point.second else null, p.address, p.name)
        else -> MapsTarget(if (known) point.first else null, if (known) point.second else null,
            listOf(p.city, p.country).filter { it.isNotBlank() }.joinToString(", "), p.name, approximate = true)
    }
}

/** A person tapped on the Map: their card's words and where Directions goes. */
data class MapPersonCard(val personId: Long, val name: String, val avatar: String, val line: String, val target: MapsTarget,
    val live: Boolean = false)

/** The card for a person at their home. */
fun mapPersonCard(p: GraphMapPerson): MapPersonCard =
    MapPersonCard(p.id, p.name, p.avatar,
        if (p.address.isBlank() || p.tier != "certain") listOf(p.city, p.tier.takeIf { it != "certain" }.orEmpty()).filter { it.isNotBlank() }.joinToString(" · ")
        else p.address, mapPersonTarget(p))

/** The card for a live location: Directions go to its current point. */
fun livePersonCard(l: LivePosition, now: Long): MapPersonCard {
    val mins = ((now - l.updatedTs) / 60_000).coerceAtLeast(0)
    val line = "Live · updated " + if (mins < 1) "just now" else "$mins min ago"
    return MapPersonCard(l.personId, l.name, l.avatar, line, MapsTarget(l.lat, l.lng, label = l.name), live = true)
}

/**
 * Directions from a profile's fact row (graph.md "Directions"): an address (lives_at), a city
 * (lives_in), an inferred city (photo_home, approximate) or a place together (photo_place, a city);
 * null for any other fact.
 */
fun factTarget(predicate: String, text: String, name: String): MapsTarget? {
    val place = text.substringBefore(" · ").trim()
    if (place.isEmpty()) return null
    return when (predicate) {
        "lives_at" -> MapsTarget(address = place, label = name)
        "lives_in", "photo_place" -> MapsTarget(address = place, label = name)
        "photo_home" -> MapsTarget(address = place, label = name, approximate = true)
        else -> null
    }
}

/** Opens places in the device's maps app; each returns a note for the user when nothing could open it. */
interface MapsOpener {
    fun show(t: MapsTarget): String?
    fun directions(t: MapsTarget): String?
}

@Composable
expect fun rememberMapsOpener(): MapsOpener
