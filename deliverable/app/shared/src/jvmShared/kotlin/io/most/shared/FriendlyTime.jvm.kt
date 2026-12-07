package io.most.shared

import java.util.Calendar
import java.util.TimeZone

actual fun localParts(ms: Long): LocalParts {
    val c = Calendar.getInstance()
    c.timeInMillis = ms
    val offset = TimeZone.getDefault().getOffset(ms)
    // Calendar's Sunday is 1; ours is 7.
    val weekday = (c.get(Calendar.DAY_OF_WEEK) + 5) % 7 + 1
    return LocalParts(
        year = c.get(Calendar.YEAR), month = c.get(Calendar.MONTH) + 1, day = c.get(Calendar.DAY_OF_MONTH), weekday = weekday,
        hour = c.get(Calendar.HOUR_OF_DAY), minute = c.get(Calendar.MINUTE), second = c.get(Calendar.SECOND),
        epochDay = Math.floorDiv(ms + offset, 86_400_000L),
    )
}
