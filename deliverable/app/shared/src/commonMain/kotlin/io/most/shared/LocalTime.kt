package io.most.shared

// Local wall-clock helpers for reminder times (views.md "Reminders and snooze").

/** The local time [plusDays] days after [nowMs]'s date, at [hour]:[minute]. */
expect fun localTimeOf(nowMs: Long, plusDays: Int, hour: Int, minute: Int): Long

/** The local hour of day (0–23) at [ms]. */
expect fun localHourOf(ms: Long): Int

/** The local ISO day of week at [ms]: 1 is Monday, 7 is Sunday. */
expect fun localDayOfWeek(ms: Long): Int

/** A date picker's day ([utcDateMs], UTC midnight) at local [hour]:[minute]. */
expect fun localDateTime(utcDateMs: Long, hour: Int, minute: Int): Long

/** The current time in milliseconds. */
expect fun nowMillis(): Long

/** The device's time zone, as an IANA ID such as "Europe/Bratislava". */
expect fun localZoneId(): String

/** [ms] split into calendar parts in [zone] (an IANA ID); weekday is 1 (Monday) to 7 (Sunday). */
expect fun zoneParts(ms: Long, zone: String): LocalParts

/**
 * The moment of [hour]:[minute] on local day [epochDay] in [zone]. A time skipped by a daylight
 * saving jump moves forward by the gap; a repeated time takes its first occurrence.
 */
expect fun zoneMillis(epochDay: Long, hour: Int, minute: Int, zone: String): Long
