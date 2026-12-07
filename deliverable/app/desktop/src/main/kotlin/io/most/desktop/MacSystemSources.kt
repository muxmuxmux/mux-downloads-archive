package io.most.desktop

import io.most.shared.CalendarAccess
import io.most.shared.CalendarHook
import io.most.shared.CalendarOccurrence
import io.most.shared.CalendarOccurrenceDetails
import io.most.shared.EventPerson
import io.most.shared.CoreClient
import io.most.shared.PhoneContactAccount
import io.most.shared.PhoneContactTarget
import io.most.shared.PhoneContactsHook
import io.most.shared.SystemSourcesHook
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.*
import java.util.prefs.Preferences

private val macSources = setOf("maccontacts", "maccalendar", "imessage", "macphotos")

internal class MacSystemSources(
    private val core: CoreClient, private val preferences: Preferences, private val scope: CoroutineScope,
) {
    private val locks = macSources.associateWith { Mutex() }
    private var enabled = macSources.filterTo(mutableSetOf()) { preferences.getBoolean("system-source-$it", false) }

    fun bind() {
        SystemSourcesHook.states.value = enabled.associateWith { "syncing" }
        SystemSourcesHook.sync = ::request
        SystemSourcesHook.stop = ::stop
        SystemSourcesHook.openMessages = {
            runCatching { ProcessBuilder("/usr/bin/open", "-b", "com.apple.MobileSMS").start() }
        }
        CalendarHook.workspaceAvailable = true
        CalendarHook.access.value = CalendarAccess.Unavailable
        CalendarHook.occurrences = ::occurrences
        CalendarHook.details = ::details
        CalendarHook.resync = { if ("maccalendar" in enabled) scope.launch { sync("maccalendar", false) } }
        bindContactWrites()
    }

    /**
     * Saving new contacts and names to the Mac's Contacts through the host's CNContactStore calls
     * (contacts.md "Saving and editing phone contacts"). Each save reads Contacts again, so the
     * card is in mux before the app opens its person.
     */
    private fun bindContactWrites() {
        PhoneContactsHook.cardNetwork = "maccontacts"
        suspend fun contacts(method: String, params: JsonObject = buildJsonObject {}): JsonElement = core.call(method, params)
        suspend fun reread() { if ("maccontacts" in enabled) sync("maccontacts", false) }
        PhoneContactsHook.nativeNoteSupported.value = false
        suspend fun refreshNoteSupport() {
            PhoneContactsHook.nativeNoteSupported.value = contacts("desktop.contacts.capabilities").jsonObject
                .get("notes")?.jsonPrimitive?.booleanOrNull == true
        }
        scope.launch {
            try { refreshNoteSupport() } catch (e: CancellationException) { throw e } catch (_: Exception) { }
        }
        PhoneContactsHook.requestWrite = { request("maccontacts") }
        PhoneContactsHook.requestSaveAccess = {
            if (SystemSourcesHook.states.value["maccontacts"] != "ready") {
                request("maccontacts")
                // The Contacts prompt is answered in macOS; wait for its outcome, at most a minute.
                kotlinx.coroutines.withTimeoutOrNull(60_000) {
                    SystemSourcesHook.states.first { it["maccontacts"] !in setOf(null, "syncing", "waiting", "needs_access") }
                }
            }
            SystemSourcesHook.states.value["maccontacts"] == "ready"
        }
        PhoneContactsHook.writableAccounts = {
            refreshNoteSupport()
            val o = contacts("desktop.contacts.containers").jsonObject
            val list = o["containers"]?.jsonArray.orEmpty().map { c ->
                val id = c.jsonObject["id"]?.jsonPrimitive?.content.orEmpty()
                PhoneContactAccount(id, "container", c.jsonObject["name"]?.jsonPrimitive?.content.orEmpty().ifBlank { "Contacts" })
            }
            val default = o["default"]?.jsonPrimitive?.content
            list to list.firstOrNull { it.name == default }?.key
        }
        PhoneContactsHook.lastAccount = { preferences.get("contacts-save-account", null) }
        PhoneContactsHook.rememberAccount = { preferences.put("contacts-save-account", it) }
        PhoneContactsHook.createContact = { account, draft ->
            val id = contacts("desktop.contacts.create", buildJsonObject {
                put("container", account.name.orEmpty()); put("given", draft.given.trim()); put("family", draft.family.trim())
                put("phones", JsonArray(draft.cleanPhones.map(::JsonPrimitive))); put("emails", JsonArray(draft.cleanEmails.map(::JsonPrimitive)))
                put("note", draft.note.trim()); put("photo_path", draft.photoPath)
            }).jsonPrimitive.content
            reread()
            id
        }
        // A Mac contact is one entry: its identifier is both the card key and the target.
        PhoneContactsHook.writableTargets = { key -> listOf(PhoneContactTarget(key, key, "Contacts")) }
        PhoneContactsHook.addDetail = { target, kind, value, _ ->
            contacts("desktop.contacts.add", buildJsonObject { put("id", target.id); put("kind", kind); put("value", value) })
            reread()
        }
        PhoneContactsHook.editDetail = { target, kind, oldValue, _, value, _ ->
            check(kind == "note")
            contacts("desktop.contacts.edit_note", buildJsonObject {
                put("id", target.id); put("old", oldValue.trim()); put("value", value)
            })
            reread()
        }
        PhoneContactsHook.currentName = { target ->
            val o = contacts("desktop.contacts.name", buildJsonObject { put("id", target.id) }).jsonObject
            (o["given"]?.jsonPrimitive?.content.orEmpty()) to (o["family"]?.jsonPrimitive?.content.orEmpty())
        }
        PhoneContactsHook.editName = { target, oldGiven, oldFamily, given, family ->
            contacts("desktop.contacts.edit_name", buildJsonObject {
                put("id", target.id); put("old_given", oldGiven); put("old_family", oldFamily); put("given", given.trim()); put("family", family.trim())
            })
            reread()
        }
    }

    private fun unbindContactWrites() {
        PhoneContactsHook.cardNetwork = "androidcontacts"
        PhoneContactsHook.requestSaveAccess = null
        PhoneContactsHook.writableAccounts = null
        PhoneContactsHook.lastAccount = null
        PhoneContactsHook.rememberAccount = null
        PhoneContactsHook.createContact = null
        PhoneContactsHook.writableTargets = null
        PhoneContactsHook.addDetail = null
        PhoneContactsHook.editDetail = null
        PhoneContactsHook.nativeNoteSupported.value = true
        PhoneContactsHook.requestWrite = null
        PhoneContactsHook.writeAccess.value = false
        PhoneContactsHook.currentName = null
        PhoneContactsHook.editName = null
    }

    fun unbind() {
        SystemSourcesHook.states.value = emptyMap()
        SystemSourcesHook.sync = null
        SystemSourcesHook.stop = null
        SystemSourcesHook.openMessages = null
        CalendarHook.workspaceAvailable = false
        CalendarHook.access.value = CalendarAccess.Unavailable
        CalendarHook.occurrences = null
        CalendarHook.details = null
        CalendarHook.resync = null
        unbindContactWrites()
    }

    private fun request(source: String) {
        if (source !in macSources) return
        preferences.putBoolean("system-source-$source", true)
        enabled.add(source)
        SystemSourcesHook.states.value += source to "syncing"
        scope.launch { sync(source, true) }
    }

    private suspend fun stop(source: String) {
        val lock = locks[source] ?: return
        enabled.remove(source)
        preferences.remove("system-source-$source")
        lock.withLock {
            SystemSourcesHook.states.value -= source
            if (source == "macphotos") {
                try {
                    core.call("desktop.photos.stop")
                } catch (error: CancellationException) {
                    throw error
                } catch (_: Exception) {
                    // The next helper start has no enabled Photos reader.
                }
            }
            if (source == "maccalendar") CalendarHook.access.value = CalendarAccess.Unavailable
            if (source == "maccontacts") PhoneContactsHook.writeAccess.value = false
        }
    }

    suspend fun refresh() {
        for (source in enabled.toList()) sync(source, false)
    }

    fun refreshing(): Boolean = SystemSourcesHook.states.value.values.any {
        it in setOf("catching_up", "limited_catching_up", "waiting")
    }

    private suspend fun sync(source: String, request: Boolean) = locks.getValue(source).withLock {
        if (source !in enabled) return@withLock
        if (request) SystemSourcesHook.states.value += source to "syncing"
        val state = try {
            core.call("desktop.sources.run", buildJsonObject {
                put("source", source)
                put("request", request)
            }).jsonPrimitive.content
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            "core_unavailable"
        }
        if (source in enabled) {
            SystemSourcesHook.states.value += source to state
            if (source == "maccontacts") PhoneContactsHook.writeAccess.value = state == "ready"
            if (source == "maccalendar") {
                if (state == "ready") {
                    CalendarHook.access.value = CalendarAccess.On
                    CalendarHook.changed.value++
                } else if (state !in setOf("error", "core_unavailable")) {
                    CalendarHook.access.value = CalendarAccess.Unavailable
                }
            }
        }
    }

    private suspend fun details(id: String): CalendarOccurrenceDetails {
        check("maccalendar" in enabled) { "Mac Calendar is unavailable" }
        val result = core.call("desktop.calendar.details", buildJsonObject { put("event_id", id) }).jsonObject
        val attendees = result["attendees"]?.jsonArray.orEmpty().map { row ->
            val value = row.jsonObject
            EventPerson(
                name = value["name"]?.jsonPrimitive?.contentOrNull.orEmpty(),
                email = value["email"]?.jsonPrimitive?.contentOrNull.orEmpty(),
                status = attendeeStatus(value["status"]?.jsonPrimitive?.intOrNull),
                role = if (value["organizer"]?.jsonPrimitive?.booleanOrNull == true) "organizer" else "",
            )
        }
        return CalendarOccurrenceDetails(
            attendees = attendees.filterNot { it.role == "organizer" },
            organizer = attendees.firstOrNull { it.role == "organizer" },
            reminders = result["reminders"]?.jsonArray.orEmpty().mapNotNull { it.jsonPrimitive.intOrNull },
            selfStatus = attendeeStatus(result["self_status"]?.jsonPrimitive?.intOrNull).ifBlank { null },
        )
    }

    private fun attendeeStatus(status: Int?): String = when (status) {
        1 -> "accepted"
        2 -> "declined"
        3 -> "invited"
        4 -> "tentative"
        else -> ""
    }

    private suspend fun occurrences(ids: Set<String>, start: Long, end: Long, zone: String): List<CalendarOccurrence> {
        if ("maccalendar" !in enabled) return emptyList()
        return core.call("desktop.calendar.occurrences", buildJsonObject {
            put("calendar_ids", JsonArray(ids.map(::JsonPrimitive)))
            put("start", start)
            put("end", end)
        }).jsonArray.map { row ->
            val value = row.jsonObject
            fun text(key: String) = value[key]?.jsonPrimitive?.contentOrNull.orEmpty()
            CalendarOccurrence(
                eventId = text("event_id"), calendarId = text("calendar_id"),
                start = value.getValue("begin").jsonPrimitive.long,
                end = value.getValue("end").jsonPrimitive.long,
                allDay = value["all_day"]?.jsonPrimitive?.booleanOrNull == true,
                title = text("title"), location = text("location"), description = text("description"),
                organizer = text("organizer"), zone = text("tz").ifBlank { zone },
                cancelled = value["status"]?.jsonPrimitive?.intOrNull == 2, uid = text("uid"),
                recurring = value["recurring"]?.jsonPrimitive?.booleanOrNull == true,
            )
        }
    }
}
