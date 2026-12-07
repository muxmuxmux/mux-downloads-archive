package io.most.shared

import androidx.compose.ui.graphics.ImageBitmap

private val artwork = mutableMapOf<EventOccasion, ImageBitmap?>()

internal actual fun calendarArtwork(occasion: EventOccasion): ImageBitmap? = synchronized(artwork) {
    artwork.getOrPut(occasion) {
        runCatching {
            EventOccasion::class.java.getResourceAsStream("/io/most/shared/calendar/${occasion.artwork}.jpg")
                ?.use { decodeImage(it.readBytes()) }
        }.getOrNull()
    }
}
