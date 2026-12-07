package io.most.shared

import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import kotlinx.coroutines.delay

// The one time format of the app (views.md "Times"). Every time on screen goes through
// friendlyTime / FriendlyTime; only a message's Info shows exactTime.

/** A moment in the device's time zone. [epochDay] counts local days, so day differences are exact. */
data class LocalParts(
    val year: Int, val month: Int, val day: Int, val weekday: Int,
    val hour: Int, val minute: Int, val second: Int, val epochDay: Long,
)

/** Splits [ms] into local calendar parts; weekday is 1 (Monday) to 7 (Sunday). */
expect fun localParts(ms: Long): LocalParts

private val Months = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
private val Weekdays = listOf("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")

private fun two(n: Int) = n.toString().padStart(2, '0')
private fun clock(p: LocalParts) = "${p.hour}:${two(p.minute)}"
private fun date(p: LocalParts, now: LocalParts) =
    "${Months[p.month - 1]} ${p.day}" + if (p.year != now.year) ", ${p.year}" else ""

/**
 * "now", "5 min ago", "2h ago", "Yesterday", "3 days ago", "Mar 14", "Mar 14, 2025" for the past;
 * "in 5 min", "in 2 h", "Today 18:00", "Tomorrow 9:00", "Mon 9:00", "Mar 14 9:00" for the future.
 */
fun friendlyTime(ts: Long, now: Long = nowMillis()): String {
    if (ts <= 0) return ""
    val diff = ts - now
    val t = localParts(ts)
    val n = localParts(now)
    val days = t.epochDay - n.epochDay
    if (diff <= 30_000) {
        val ago = -diff
        return when {
            ago < 60_000 -> "now"
            ago < 3_600_000 -> "${ago / 60_000} min ago"
            ago < 24 * 3_600_000L && days == 0L -> "${ago / 3_600_000}h ago"
            days == -1L -> "Yesterday"
            ago < 24 * 3_600_000L -> "${ago / 3_600_000}h ago"
            days > -7 -> "${-days} days ago"
            else -> date(t, n)
        }
    }
    return when {
        diff < 3_600_000 -> "in ${(diff + 59_999) / 60_000} min"
        diff < 6 * 3_600_000L -> "in ${diff / 3_600_000}h"
        days == 0L -> "Today ${clock(t)}"
        days == 1L -> "Tomorrow ${clock(t)}"
        days < 7 -> "${Weekdays[t.weekday - 1]} ${clock(t)}"
        else -> "${date(t, n)} ${clock(t)}"
    }
}

/** A calendar date, "Nov 25", with the year when it is not this year: "Nov 25, 2025". */
fun calendarDate(ts: Long, now: Long = nowMillis()): String = date(localParts(ts), localParts(now))

/** A day header for timelines: "Today", "Yesterday", then the friendly date. */
fun friendlyDay(ts: Long, now: Long = nowMillis()): String {
    val t = localParts(ts)
    val n = localParts(now)
    return when (n.epochDay - t.epochDay) {
        0L -> "Today"
        1L -> "Yesterday"
        else -> date(t, n)
    }
}

/**
 * A time of day, "14:30", for a moment today, as a live location's end and last update read
 * (location-sharing.md "In the chat"); any other day falls back to [friendlyTime].
 */
fun timeOfDay(ts: Long, now: Long = nowMillis()): String {
    if (ts <= 0) return ""
    val t = localParts(ts)
    return if (t.epochDay == localParts(now).epochDay) clock(t) else friendlyTime(ts, now)
}

/** The exact moment, for a message's Info only: "Mon 23 Nov 2026, 14:05:32". */
fun exactTime(ts: Long): String {
    if (ts <= 0) return ""
    val p = localParts(ts)
    return "${Weekdays[p.weekday - 1]} ${p.day} ${Months[p.month - 1]} ${p.year}, ${two(p.hour)}:${two(p.minute)}:${two(p.second)}"
}

/**
 * The current minute, ticking once a minute. Only what reads it recomposes: [FriendlyTime] and the
 * few status lines built with friendlyTime(ts, MinuteClock.now).
 */
object MinuteClock {
    var now by mutableLongStateOf(nowMillis())
        private set

    /** Runs the clock; App calls it once at its root. */
    @Composable
    fun Run() {
        LaunchedEffect(Unit) {
            while (true) {
                AppForeground.await()
                now = nowMillis()
                delay(60_000 - now % 60_000 + 50)
            }
        }
    }
}

/** A friendly time that keeps itself current. */
@Composable
fun FriendlyTime(ts: Long, modifier: Modifier = Modifier, style: TextStyle = LocalTextStyle.current, color: Color = LocalContentColor.current,
    prefix: String = "", suffix: String = "") {
    Text(prefix + friendlyTime(ts, MinuteClock.now) + suffix, modifier = modifier, style = style, color = color, maxLines = 1)
}
