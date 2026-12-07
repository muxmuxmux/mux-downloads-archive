package io.most.shared

private val GuestAddress = Regex("^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)+$")

/** A single bare mail address. The typed spelling is preserved for the calendar provider. */
fun calendarGuestEmail(text: String): String? {
    val address = text.trim()
    val local = address.substringBefore('@')
    return address.takeIf {
        it.length <= 254 && local.length <= 64 && !local.startsWith('.') && !local.endsWith('.') &&
            ".." !in local && GuestAddress.matches(it)
    }
}

data class CalendarGuestDelta(val removed: Set<String>, val added: List<CalendarGuest>) {
    val changed get() = removed.isNotEmpty() || added.isNotEmpty()
}

fun calendarGuestDelta(
    current: List<CalendarGuest>, next: List<CalendarGuest>, protectedAddresses: Set<String>,
): CalendarGuestDelta {
    val previous = current.mapTo(mutableSetOf()) { it.email.lowercase() }
    val protected = protectedAddresses.mapTo(mutableSetOf()) { it.trim().lowercase() }
    val checked = next.map { guest ->
        val email = calendarGuestEmail(guest.email) ?: throw CalendarWriteProblem("Enter a valid email for each guest.")
        guest.copy(email = email)
    }
    val desired = checked.mapTo(mutableSetOf()) { it.email.lowercase() }
    if (desired.size != checked.size || desired.any { it in protected }) {
        throw CalendarWriteProblem("Each guest must have a distinct email address. The organizer is already on the event.")
    }
    return CalendarGuestDelta(previous - desired, checked.filterNot { it.email.lowercase() in previous })
}
