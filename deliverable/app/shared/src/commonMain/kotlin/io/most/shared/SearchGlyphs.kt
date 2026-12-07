package io.most.shared

import androidx.compose.ui.graphics.vector.ImageVector

// The type chips' glyphs (views.md "Search and filters") that the app's set did not have, drawn
// in its style: 24-unit line icons with round ends.

object SearchGlyphs {
    /** Links: two chain links. */
    val Link: ImageVector = glyph("link") {
        stroked(1.8f) {
            moveTo(10f, 14f); lineTo(14f, 10f)
            moveTo(11f, 6.5f); lineTo(13f, 4.5f)
            curveTo(14.9f, 2.6f, 17.6f, 2.6f, 19.5f, 4.5f)
            curveTo(21.4f, 6.4f, 21.4f, 9.1f, 19.5f, 11f); lineTo(17.5f, 13f)
            moveTo(13f, 17.5f); lineTo(11f, 19.5f)
            curveTo(9.1f, 21.4f, 6.4f, 21.4f, 4.5f, 19.5f)
            curveTo(2.6f, 17.6f, 2.6f, 14.9f, 4.5f, 13f); lineTo(6.5f, 11f)
        }
    }

    /** Flights: a plane seen from above. */
    val Plane: ImageVector = glyph("plane") {
        stroked(1.8f) {
            moveTo(12f, 2.5f); curveTo(13f, 2.5f, 13.5f, 3.5f, 13.5f, 5f); lineTo(13.5f, 9.5f)
            lineTo(21f, 14f); lineTo(21f, 15.5f); lineTo(13.5f, 13.5f); lineTo(13.5f, 18f)
            lineTo(16f, 20f); lineTo(16f, 21.5f); lineTo(12f, 20.5f); lineTo(8f, 21.5f); lineTo(8f, 20f)
            lineTo(10.5f, 18f); lineTo(10.5f, 13.5f); lineTo(3f, 15.5f); lineTo(3f, 14f); lineTo(10.5f, 9.5f)
            lineTo(10.5f, 5f); curveTo(10.5f, 3.5f, 11f, 2.5f, 12f, 2.5f); close()
        }
    }

    /** Stays: a bed with a pillow. */
    val Bed: ImageVector = glyph("bed") {
        stroked(1.8f) {
            moveTo(3f, 6f); lineTo(3f, 19f)
            moveTo(3f, 15f); lineTo(21f, 15f); lineTo(21f, 19f)
            moveTo(21f, 15f); lineTo(21f, 12f); curveTo(21f, 10.3f, 19.7f, 9f, 18f, 9f); lineTo(11f, 9f); lineTo(11f, 15f)
            moveTo(5.5f, 11f); lineTo(8.5f, 11f)
        }
    }

    /** Car rentals: a car from the front. */
    val Car: ImageVector = glyph("car") {
        stroked(1.8f) {
            moveTo(4f, 17f); lineTo(4f, 12f); lineTo(6f, 6.5f); curveTo(6.3f, 5.6f, 7f, 5f, 8f, 5f)
            lineTo(16f, 5f); curveTo(17f, 5f, 17.7f, 5.6f, 18f, 6.5f); lineTo(20f, 12f); lineTo(20f, 17f); close()
            moveTo(4f, 12f); lineTo(20f, 12f)
            moveTo(5f, 17f); lineTo(5f, 19.5f); moveTo(19f, 17f); lineTo(19f, 19.5f)
            moveTo(7.5f, 14.5f); lineTo(8f, 14.5f); moveTo(16f, 14.5f); lineTo(16.5f, 14.5f)
        }
    }

    /** Rides: a taxi, a car with its roof sign. */
    val Taxi: ImageVector = glyph("taxi") {
        stroked(1.8f) {
            moveTo(4f, 18f); lineTo(4f, 13f); lineTo(6f, 8.5f); curveTo(6.3f, 7.6f, 7f, 7f, 8f, 7f)
            lineTo(16f, 7f); curveTo(17f, 7f, 17.7f, 7.6f, 18f, 8.5f); lineTo(20f, 13f); lineTo(20f, 18f); close()
            moveTo(4f, 13f); lineTo(20f, 13f)
            moveTo(10f, 7f); lineTo(10f, 4.5f); lineTo(14f, 4.5f); lineTo(14f, 7f)
            moveTo(7.5f, 15.5f); lineTo(8f, 15.5f); moveTo(16f, 15.5f); lineTo(16.5f, 15.5f)
        }
    }

    /** Bookings: a ticket with its notches. */
    val Ticket: ImageVector = glyph("ticket") {
        stroked(1.8f) {
            moveTo(3f, 7f); lineTo(21f, 7f); lineTo(21f, 10f); curveTo(19.9f, 10f, 19f, 10.9f, 19f, 12f)
            curveTo(19f, 13.1f, 19.9f, 14f, 21f, 14f); lineTo(21f, 17f); lineTo(3f, 17f); lineTo(3f, 14f)
            curveTo(4.1f, 14f, 5f, 13.1f, 5f, 12f); curveTo(5f, 10.9f, 4.1f, 10f, 3f, 10f); close()
            moveTo(14f, 8.5f); lineTo(14f, 10f); moveTo(14f, 11.3f); lineTo(14f, 12.7f); moveTo(14f, 14f); lineTo(14f, 15.5f)
        }
    }

    /** Trips: a suitcase. */
    val Suitcase: ImageVector = glyph("suitcase") {
        stroked(1.8f) {
            moveTo(4f, 8f); lineTo(20f, 8f); lineTo(20f, 20f); lineTo(4f, 20f); close()
            moveTo(9f, 8f); lineTo(9f, 5f); lineTo(15f, 5f); lineTo(15f, 8f)
            moveTo(8f, 8f); lineTo(8f, 20f); moveTo(16f, 8f); lineTo(16f, 20f)
        }
    }

    /** Moments: a small sparkle. */
    val Sparkle: ImageVector = glyph("sparkle") {
        stroked(1.8f) {
            moveTo(12f, 3f); curveTo(12.6f, 8f, 14f, 9.4f, 19f, 10f); curveTo(14f, 10.6f, 12.6f, 12f, 12f, 17f)
            curveTo(11.4f, 12f, 10f, 10.6f, 5f, 10f); curveTo(10f, 9.4f, 11.4f, 8f, 12f, 3f); close()
            moveTo(18f, 16f); lineTo(18f, 20f); moveTo(16f, 18f); lineTo(20f, 18f)
        }
    }

    /** The glyph of a chip. */
    fun of(type: String): ImageVector = when (type) {
        "photo", "media" -> Glyphs.Gallery
        "video" -> Glyphs.Video
        "file" -> Glyphs.Attach
        "audio" -> Glyphs.Mic
        "location" -> Glyphs.Place
        "link" -> Link
        "event" -> Glyphs.Event
        "call" -> Glyphs.Phone
        "deliveries" -> Glyphs.Parcel
        "flights" -> Plane
        "stays" -> Bed
        "cars" -> Car
        "rides" -> Taxi
        "bookings" -> Ticket
        "trips" -> Suitcase
        "orders" -> Glyphs.Tag
        "returns" -> Glyphs.Archive
        ChipUnread -> Glyphs.MarkUnread
        ChipMoments -> Sparkle
        else -> Glyphs.Search
    }
}
