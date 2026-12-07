package io.most.shared

/** The alarm the Android app holds for the core's next wake-up (apps.md "Reminders and alarms"). */
enum class AlarmKind { Cancel, Exact, Inexact }

/**
 * Which alarm to set for the core's next due time: none for 0, exact when the core asks for it and
 * Android allows exact alarms, otherwise an inexact one that still runs in Doze.
 */
fun alarmKind(dueTs: Long, exact: Boolean, exactAllowed: Boolean): AlarmKind = when {
    dueTs <= 0 -> AlarmKind.Cancel
    exact && exactAllowed -> AlarmKind.Exact
    else -> AlarmKind.Inexact
}

/** Whether falling back to an inexact alarm makes snoozes and send later late, worth a warning. */
fun exactAlarmsLost(exact: Boolean, exactAllowed: Boolean): Boolean = exact && !exactAllowed

/** The Exact alarms row's note while Android does not allow them (views.md "Notification settings"). */
const val EXACT_ALARMS_OFF_NOTE = "Snoozes, send later, reminders and mux follow-ups may come late"
