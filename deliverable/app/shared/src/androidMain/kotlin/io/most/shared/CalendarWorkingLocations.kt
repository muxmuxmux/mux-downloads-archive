package io.most.shared

import android.content.ContentResolver
import android.provider.CalendarContract.ExtendedProperties

/** Working-location entries identified by the phone provider's saved event type. */
class CalendarWorkingLocations private constructor(private val marked: Set<Long>) {
    fun excludes(eventId: Long, originalId: Long?): Boolean =
        eventId in marked || originalId?.let { it in marked } == true

    companion object {
        private const val EVENT_TYPE = "shared:calendarProviderEventType"
        private const val WORKING_LOCATION = "WORKING_LOCATION"

        fun read(resolver: ContentResolver): CalendarWorkingLocations {
            val ids = try {
                resolver.query(
                    ExtendedProperties.CONTENT_URI,
                    arrayOf(ExtendedProperties.EVENT_ID, ExtendedProperties.NAME, ExtendedProperties.VALUE),
                    "${ExtendedProperties.NAME} = ? AND ${ExtendedProperties.VALUE} = ?",
                    arrayOf(EVENT_TYPE, WORKING_LOCATION),
                    null,
                )?.use { cursor ->
                    buildSet {
                        while (cursor.moveToNext()) {
                            if (cursor.getString(1) == EVENT_TYPE && cursor.getString(2) == WORKING_LOCATION) {
                                cursor.getLong(0).takeIf { it > 0 }?.let { add(it) }
                            }
                        }
                    }
                }.orEmpty()
            } catch (_: RuntimeException) {
                // A provider that does not expose this optional evidence cannot classify an event.
                emptySet()
            }
            return CalendarWorkingLocations(ids)
        }
    }
}
