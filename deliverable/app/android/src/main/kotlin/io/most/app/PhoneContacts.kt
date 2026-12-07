package io.most.app

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.ContactsContract
import android.provider.ContactsContract.PhoneLookup
import android.provider.ContactsContract.CommonDataKinds.Event
import android.provider.ContactsContract.CommonDataKinds.GroupMembership
import android.provider.ContactsContract.CommonDataKinds.Im
import android.provider.ContactsContract.CommonDataKinds.Relation
import android.telephony.PhoneNumberUtils
import android.telephony.TelephonyManager
import android.util.Base64
import android.util.Log
import io.most.shared.ContactsAccess
import io.most.shared.PhoneContactsHook
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.util.Locale
import java.util.concurrent.Executors

/**
 * The phone's own address book as contact cards (contacts.md "Phone contacts on Android"). It reads
 * ContactsContract only once READ_CONTACTS is granted, which most asks for only after the user taps
 * "Use phone contacts". Every sync sends the whole address book, so deleted contacts lose their card.
 */
object PhoneContacts {
    private const val TAG = "most"
    private const val LAST_SAVE_ACCOUNT = "save_account"
    private const val PREFS = "most_phone_contacts"
    private const val SYNCED = "synced"
    private const val MAX_PHOTO_BYTES = 64 * 1024

    private const val FINGERPRINT = "fingerprint"
    private const val LAST_SYNC = "last_sync"
    private const val STARTUP_SKIP_MS = 10 * 60_000L
    // Part of the fingerprint: raising it makes the first start after an update sync in full, so cards
    // pick up what a newer core keeps of them (2: numbers that are not E.164, kept as written;
    // 3: numbers read in a country the contact's address or person hints; 6: contact labels).
    private const val SYNC_FORMAT = 6

    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var observer: ContentObserver? = null
    private val pending = Runnable { syncNow(SyncRequest.Observed) }
    private val retry = Runnable { syncNow(SyncRequest.Forced) }
    // A failed sync is tried once more after this long (contacts.md "Staying current").
    private const val RETRY_MS = 60_000L
    @Volatile private var retried = false
    // One sync at a time: a request while one runs (or is queued) only marks it to run once more.
    // Normal (at start) skips when a recent sync saw the same fingerprint; Observed (a change notice)
    // skips whenever the last successful sync saw it; Forced always reads.
    private enum class SyncRequest { Normal, Observed, Forced }
    private val syncLock = Any()
    private var queued: SyncRequest? = null
    private lateinit var app: Context

    fun granted(context: Context) =
        context.checkSelfPermission(Manifest.permission.READ_CONTACTS) == PackageManager.PERMISSION_GRANTED

    /** Android's lookup is indexed but can return approximate matches. Require the exact normalized number. */
    internal suspend fun contactByDialNumber(context: Context, number: String): Pair<String, String>? =
        withContext(Dispatchers.IO) {
            if (!granted(context) || number.any { it == '*' || it == '#' }) return@withContext null
            val country = region(context)
            fun normalized(value: String): String =
                PhoneNumberUtils.formatNumberToE164(value, country) ?: PhoneNumberUtils.normalizeNumber(value)
            val expected = normalized(number)
            if (expected.isBlank()) return@withContext null
            val uri = Uri.withAppendedPath(PhoneLookup.CONTENT_FILTER_URI, Uri.encode(number))
            val matches = context.contentResolver.query(uri,
                arrayOf(PhoneLookup.LOOKUP_KEY, PhoneLookup.DISPLAY_NAME, PhoneLookup.NUMBER, PhoneLookup.NORMALIZED_NUMBER),
                null, null, null,
            )?.use { cursor ->
                buildMap {
                    while (cursor.moveToNext()) {
                        val original = cursor.getString(2).orEmpty()
                        val canonical = cursor.getString(3)
                        val key = cursor.getString(0)
                        if (!key.isNullOrBlank() && (canonical == expected || normalized(original) == expected)) {
                            put(key, cursor.getString(1).orEmpty())
                        }
                    }
                }
            }.orEmpty()
            matches.entries.singleOrNull()?.let { it.key to it.value }
        }

    /** Publishes the access state, and syncs or clears as needed. Called at start and after the permission result. */
    fun start(context: Context) {
        app = context.applicationContext
        refreshWriteAccess(context)
        PhoneContactsHook.dialContactLookupKey = { number -> contactByDialNumber(app, number)?.first }
        PhoneContactsHook.writableTargets = { lookupKey ->
            withContext(Dispatchers.IO) {
                if (!granted(app)) emptyList() else PhoneContactWrites(app, region()).targets(lookupKey)
            }
        }
        PhoneContactsHook.addDetail = { target, kind, value, label ->
            withContext(Dispatchers.IO) {
                try {
                    PhoneContactWrites(app, region()).add(target, kind, value, label)
                } finally {
                    if (granted(app)) schedule()
                }
            }
        }
        PhoneContactsHook.editDetail = { target, kind, oldValue, oldLabel, value, label ->
            withContext(Dispatchers.IO) {
                try {
                    PhoneContactWrites(app, region()).edit(target, kind, oldValue, oldLabel, value, label)
                } finally {
                    if (granted(app)) schedule()
                }
            }
        }
        PhoneContactsHook.writableAccounts = {
            withContext(Dispatchers.IO) { if (!granted(app)) emptyList<io.most.shared.PhoneContactAccount>() to null else PhoneContactWrites(app, region()).accounts() }
        }
        val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        PhoneContactsHook.lastAccount = { prefs.getString(LAST_SAVE_ACCOUNT, null) }
        PhoneContactsHook.rememberAccount = { key -> prefs.edit().putString(LAST_SAVE_ACCOUNT, key).apply() }
        PhoneContactsHook.createContact = { account, draft ->
            withContext(Dispatchers.IO) {
                try {
                    PhoneContactWrites(app, region()).create(account, draft)
                } finally {
                    // Read at once, so the new contact is in mux without waiting for the change notice.
                    if (granted(app)) syncNow(SyncRequest.Forced)
                }
            }
        }
        PhoneContactsHook.currentName = { target -> withContext(Dispatchers.IO) { PhoneContactWrites(app, region()).name(target) } }
        PhoneContactsHook.editName = { target, oldGiven, oldFamily, given, family ->
            withContext(Dispatchers.IO) {
                try {
                    PhoneContactWrites(app, region()).editName(target, oldGiven, oldFamily, given, family)
                } finally {
                    if (granted(app)) syncNow(SyncRequest.Forced)
                }
            }
        }
        PhoneContactsHook.resync = { syncNow(SyncRequest.Forced) }
        val on = granted(app)
        PhoneContactsHook.access.value = if (on) ContactsAccess.On else ContactsAccess.NotGranted
        if (on) {
            if (observer == null) {
                observer = object : ContentObserver(main) {
                    override fun onChange(selfChange: Boolean) = schedule()
                }.also { app.contentResolver.registerContentObserver(ContactsContract.Contacts.CONTENT_URI, true, it) }
            }
            // At start, skip the full read when a sync ran lately and nothing changed since.
            syncNow(SyncRequest.Normal)
        } else {
            worker.execute {
                val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                try {
                    // Access was revoked: the cards go too, and Accounts says access is off.
                    prefs.edit().remove(LAST_SYNC).apply()
                    if (prefs.getBoolean(SYNCED, false)) send(emptyList(), region())
                    reportState("off", "")
                } catch (e: Exception) {
                    Log.w(TAG, "Phone contacts: could not report access off", e)
                }
            }
        }
    }

    internal fun refreshWriteAccess(context: Context) {
        PhoneContactsHook.writeAccess.value = granted(context) &&
            context.checkSelfPermission(Manifest.permission.WRITE_CONTACTS) == PackageManager.PERMISSION_GRANTED
    }

    /** Address-book changes come in bursts; sync once they settle. */
    private fun schedule(delayMs: Long = 3000) {
        main.removeCallbacks(pending)
        main.postDelayed(pending, delayMs)
    }

    /** A cheap fingerprint of the address book: the contact count and the latest change time. */
    private fun fingerprint(): String {
        val cr = app.contentResolver
        // One small column, newest first: the row count and the first row's time make the fingerprint.
        val col = ContactsContract.Contacts.CONTACT_LAST_UPDATED_TIMESTAMP
        cr.query(ContactsContract.Contacts.CONTENT_URI, arrayOf(col), null, null, "$col DESC")?.use { c ->
            return "$SYNC_FORMAT/${c.count}/" + (if (c.moveToFirst()) c.getLong(0) else 0L)
        }
        return ""
    }

    private fun syncNow(request: SyncRequest) {
        synchronized(syncLock) {
            val alreadyQueued = queued
            queued = maxOf(alreadyQueued ?: request, request)
            if (alreadyQueued != null) return
            PhoneContactsHook.syncing.value = true
        }
        worker.execute {
            val request = synchronized(syncLock) { queued.also { queued = null } }
            val prefs = app.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            var failureMessage = "Couldn't read the Android address book"
            try {
                if (!hasSyncAccess()) return@execute
                val fp = runCatching { fingerprint() }.getOrDefault("")
                val recent = System.currentTimeMillis() - prefs.getLong(LAST_SYNC, 0) < STARTUP_SKIP_MS
                val same = fp.isNotEmpty() && fp == prefs.getString(FINGERPRINT, null)
                if (same && (request == SyncRequest.Observed || request == SyncRequest.Normal && recent)) {
                    Log.i(TAG, "Phone contacts unchanged since the last sync; skipped")
                    return@execute
                }
                val country = region()
                val entries = read(country)
                if (!hasSyncAccess()) return@execute
                failureMessage = "Couldn't save phone contacts"
                send(entries, country)
                prefs.edit().putString(FINGERPRINT, fp).putLong(LAST_SYNC, System.currentTimeMillis()).apply()
                retried = false
            } catch (e: Exception) {
                // The cards may be stale now: no fingerprint may skip the next sync.
                prefs.edit().remove(LAST_SYNC).remove(FINGERPRINT).apply()
                if (!retried) {
                    retried = true
                    main.removeCallbacks(retry)
                    main.postDelayed(retry, RETRY_MS)
                }
                Log.w(TAG, "$failureMessage: ${e.javaClass.simpleName}")
                runCatching { if (hasSyncAccess()) reportState("error", failureMessage) }
                    .onFailure { Log.w(TAG, "Couldn't report the phone contacts state: ${it.javaClass.simpleName}") }
            } finally {
                synchronized(syncLock) {
                    if (queued == null) PhoneContactsHook.syncing.value = false
                }
            }
        }
    }

    private fun hasSyncAccess(): Boolean {
        if (granted(app)) return true
        PhoneContactsHook.access.value = ContactsAccess.NotGranted
        reportState("off", "")
        return false
    }

    /** Tells the core what it can't see itself: access off, or a failed sync (shown on Accounts). */
    private fun reportState(state: String, message: String) {
        AndroidCore.callBlocking("contacts.device_state", buildJsonObject {
            put("network", "androidcontacts"); put("state", state); put("message", message)
        })
    }

    private class Entry(
        val key: String,
        var name: String,
        val phones: MutableSet<String> = linkedSetOf(),
        val emails: MutableSet<String> = linkedSetOf(),
        var photoUri: String? = null,
        var legacyAddressRow: Boolean = false,
        var structured: String = "",
        var company: String = "",
        var title: String = "",
        val events: MutableList<CardEvent> = mutableListOf(),
        val addresses: MutableList<CardAddress> = mutableListOf(),
        val details: MutableSet<PhoneContactFieldValue> = linkedSetOf(),
        val groupIds: MutableSet<Long> = linkedSetOf(),
        var labels: List<String> = emptyList(),
    ) {
        fun detail(field: PhoneContactField, value: String?, label: String, region: String, providerNumber: String? = null) {
            if (details.size < MaxDetailsPerCard) field.detail(value, label, region, providerNumber)?.let(details::add)
        }

        fun readDetail(kind: String, value: String?, label: String = "") {
            if (details.size < MaxDetailsPerCard) phoneContactReadDetail(kind, value, label)?.let(details::add)
        }
    }

    /** A dated event on a card, for Graph (contacts.md "Graph fields"). */
    private class CardEvent(val type: String, val label: String, val date: String)

    /** A postal address on a card, as written there, for Graph. */
    private class CardAddress(val formatted: String, val city: String, val region: String, val country: String, val label: String)

    private fun words(s: String) = s.trim().split(Regex("\\s+")).count { it.isNotEmpty() }

    /**
     * The card's full name (contacts.md): the display name, or the structured name when it has more
     * words, and a single-word name followed by the company in parentheses ("Dave's (Auto Repair)").
     */
    private fun fullName(e: Entry): String {
        var name = e.name.trim()
        if (words(e.structured) > words(name)) name = e.structured.trim()
        val company = e.company.trim()
        if (words(name) <= 1 && company.isNotEmpty() && !name.contains(company, ignoreCase = true)) {
            name = if (name.isEmpty()) company else "$name ($company)"
        }
        return name
    }

    /** Reads the supported contact rows in one pass before publishing the complete address book. */
    @Suppress("DEPRECATION") // Legacy IM rows are still available in some address books.
    private fun read(region: String): List<Entry> {
        val byKey = LinkedHashMap<String, Entry>()
        val cr = app.contentResolver
        val data = ContactsContract.Data.CONTENT_URI
        val resources = app.resources
        val nameType = ContactsContract.CommonDataKinds.StructuredName.CONTENT_ITEM_TYPE
        val mimes = (PhoneContactField.entries.map { it.mime } + listOf(nameType, Relation.CONTENT_ITEM_TYPE, Im.CONTENT_ITEM_TYPE,
            GroupMembership.CONTENT_ITEM_TYPE)).distinct()
        val args = mimes.toTypedArray()
        val projection = arrayOf(
            ContactsContract.Data.LOOKUP_KEY, ContactsContract.Data.DISPLAY_NAME_PRIMARY, ContactsContract.Data.MIMETYPE,
            ContactsContract.Data.DATA1, ContactsContract.Data.PHOTO_THUMBNAIL_URI,
            ContactsContract.Data.DATA2, ContactsContract.Data.DATA3, ContactsContract.Data.DATA4,
            ContactsContract.Data.DATA5, ContactsContract.Data.DATA6,
            ContactsContract.Data.DATA7, ContactsContract.Data.DATA8, ContactsContract.Data.DATA9, ContactsContract.Data.DATA10,
        )
        val selection = "${ContactsContract.Data.MIMETYPE} IN (${mimes.joinToString(", ") { "?" }})"
        val cursor = cr.query(data, projection, selection, args, "${ContactsContract.Data._ID} ASC")
            ?: error("Android contacts are unavailable.")
        cursor.use { c ->
            while (c.moveToNext()) {
                val key = c.getString(0) ?: continue
                val e = byKey.getOrPut(key) { Entry(key, c.getString(1).orEmpty()) }
                if (e.photoUri == null) e.photoUri = c.getString(4)
                val value = c.getString(3)?.trim().orEmpty()
                val type = c.getString(5)?.toIntOrNull()
                val customLabel = c.getString(6)
                val mime = c.getString(2)
                when (mime) {
                    nameType -> {
                        val prefix = c.getString(7)
                        val given = c.getString(5)
                        val middle = c.getString(8)
                        val family = c.getString(6)
                        val suffix = c.getString(9)
                        e.structured = listOf(prefix, given, middle, family, suffix)
                            .mapNotNull { it?.trim()?.takeIf(String::isNotEmpty) }.joinToString(" ")
                        e.readDetail("name_prefix", prefix)
                        e.readDetail("given_name", given)
                        e.readDetail("middle_name", middle)
                        e.readDetail("family_name", family)
                        e.readDetail("name_suffix", suffix)
                        e.readDetail("phonetic_given_name", c.getString(10))
                        e.readDetail("phonetic_middle_name", c.getString(11))
                        e.readDetail("phonetic_family_name", c.getString(12))
                        continue
                    }
                    GroupMembership.CONTENT_ITEM_TYPE -> {
                        value.toLongOrNull()?.let(e.groupIds::add)
                        continue
                    }
                    Relation.CONTENT_ITEM_TYPE -> {
                        val label = type?.let { Relation.getTypeLabel(resources, it, customLabel).toString() }.orEmpty()
                        e.readDetail("relationship", value, label)
                        continue
                    }
                    Im.CONTENT_ITEM_TYPE -> {
                        val protocol = c.getString(8)?.toIntOrNull()?.let { Im.getProtocolLabel(resources, it, c.getString(9)).toString() }
                        val label = type?.let { Im.getTypeLabel(resources, it, customLabel).toString() }
                        e.readDetail("im", value, listOfNotNull(protocol, label).filter(String::isNotBlank).joinToString(" · "))
                        continue
                    }
                }
                val field = PhoneContactField.entries.firstOrNull { it.mime == mime } ?: continue
                val label = field.label(resources, type, customLabel)
                when (field) {
                    PhoneContactField.PhoneNumber -> {
                        e.legacyAddressRow = true
                        if (value.isNotEmpty()) e.phones += value
                        e.detail(field, value, label, region, c.getString(7))
                    }
                    PhoneContactField.EmailAddress -> {
                        e.legacyAddressRow = true
                        if (value.isNotEmpty()) e.emails += value
                        e.detail(field, value, label, region)
                    }
                    PhoneContactField.Company -> {
                        val title = c.getString(7)?.trim().orEmpty()
                        if (e.company.isEmpty()) e.company = value
                        if (e.title.isEmpty()) e.title = title
                        e.detail(field, value, label, region)
                        e.detail(PhoneContactField.Title, title, label, region)
                        e.readDetail("department", c.getString(8), label)
                        e.readDetail("occupation", c.getString(9), label)
                        e.readDetail("office_location", c.getString(12), label)
                    }
                    PhoneContactField.Birthday -> {
                        if (value.isNotEmpty()) {
                            val eventType = when (type) {
                                Event.TYPE_BIRTHDAY -> "birthday"
                                Event.TYPE_ANNIVERSARY -> "anniversary"
                                else -> "other"
                            }
                            e.events += CardEvent(eventType, customLabel?.trim().orEmpty(), value)
                            if (eventType == "birthday") {
                                e.detail(field, value, label, region)
                            } else {
                                val eventLabel = type?.let { Event.getTypeLabel(resources, it, customLabel).toString() }.orEmpty()
                                e.readDetail(if (eventType == "anniversary") "anniversary" else "contact_event", value, eventLabel)
                            }
                        }
                    }
                    PhoneContactField.PostalAddress -> {
                        val a = CardAddress(value, c.getString(10)?.trim().orEmpty(), c.getString(11)?.trim().orEmpty(),
                            c.getString(13)?.trim().orEmpty(), customLabel?.trim().orEmpty())
                        if (a.formatted.isNotEmpty() || a.city.isNotEmpty() || a.country.isNotEmpty()) e.addresses += a
                        val parts = (7..13).map(c::getString)
                        e.detail(field, contactPostalValue(value, parts), label, region)
                    }
                    else -> e.detail(field, value, label, region)
                }
            }
        }
        val titles = runCatching { userGroupTitles() }.getOrDefault(emptyMap())
        return byKey.values.filter { it.legacyAddressRow || it.details.isNotEmpty() }.onEach {
            it.name = fullName(it)
            it.labels = it.groupIds.mapNotNull(titles::get).distinct()
        }
    }

    /**
     * The contact groups the user made, by row ID: their labels for Graph (contacts.md "Graph
     * fields"). System groups ("My Contacts", "Starred in Android"), groups that add every contact,
     * and deleted groups are left out.
     */
    private fun userGroupTitles(): Map<Long, String> {
        val out = HashMap<Long, String>()
        val g = ContactsContract.Groups.CONTENT_URI
        val projection = arrayOf(ContactsContract.Groups._ID, ContactsContract.Groups.TITLE)
        val selection = "${ContactsContract.Groups.SYSTEM_ID} IS NULL AND ${ContactsContract.Groups.AUTO_ADD} = 0 AND " +
            "${ContactsContract.Groups.DELETED} = 0"
        app.contentResolver.query(g, projection, selection, null, null)?.use { c ->
            while (c.moveToNext()) {
                val title = c.getString(1)?.trim().orEmpty()
                if (title.isNotEmpty()) out[c.getLong(0)] = title
            }
        }
        return out
    }

    private fun photo(uri: String?): String? {
        if (uri == null) return null
        return try {
            app.contentResolver.openInputStream(Uri.parse(uri))?.use { input ->
                val bytes = input.readBytes()
                if (bytes.size in 1..MAX_PHOTO_BYTES) Base64.encodeToString(bytes, Base64.NO_WRAP) else null
            }
        } catch (e: Exception) {
            null
        }
    }

    /** The country numbers without a country code are read in: the SIM's, else the locale's. */
    private fun region(context: Context = app): String {
        val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as? TelephonyManager
        val sim = tm?.simCountryIso?.takeIf { it.length == 2 } ?: tm?.networkCountryIso?.takeIf { it.length == 2 }
        return (sim ?: Locale.getDefault().country).uppercase(Locale.ROOT)
    }

    private fun send(entries: List<Entry>, region: String) {
        val params = buildJsonObject {
            put("network", "androidcontacts")
            put("region", region)
            put("contacts", JsonArray(entries.map { e ->
                buildJsonObject {
                    put("key", e.key)
                    put("name", e.name)
                    put("phones", JsonArray(e.phones.map { JsonPrimitive(it) }))
                    put("emails", JsonArray(e.emails.map { JsonPrimitive(it) }))
                    put("details", JsonArray(e.details.map { detail ->
                        buildJsonObject {
                            put("kind", detail.kind)
                            if (detail.label.isNotEmpty()) put("label", detail.label)
                            put("value", detail.value)
                            detail.normalizedValue?.let { put("normalized_value", it) }
                        }
                    }))
                    photo(e.photoUri)?.let { put("photo", it) }
                    // Graph's fields (contacts.md "Graph fields"): the core discards them while Graph is off.
                    if (e.company.isNotEmpty()) put("company", e.company)
                    if (e.labels.isNotEmpty()) put("labels", JsonArray(e.labels.map { JsonPrimitive(it) }))
                    if (e.title.isNotEmpty()) put("title", e.title)
                    if (e.events.isNotEmpty()) put("events", JsonArray(e.events.map { ev ->
                        buildJsonObject { put("type", ev.type); put("date", ev.date); if (ev.label.isNotEmpty()) put("label", ev.label) }
                    }))
                    if (e.addresses.isNotEmpty()) put("addresses", JsonArray(e.addresses.map { a ->
                        buildJsonObject {
                            if (a.formatted.isNotEmpty()) put("formatted", a.formatted)
                            if (a.city.isNotEmpty()) put("city", a.city)
                            if (a.region.isNotEmpty()) put("region", a.region)
                            if (a.country.isNotEmpty()) put("country", a.country)
                            if (a.label.isNotEmpty()) put("label", a.label)
                        }
                    }))
                }
            }))
        }
        AndroidCore.callBlocking("contacts.device_sync", params)
        app.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean(SYNCED, entries.isNotEmpty()).apply()
        Log.i(TAG, "Synced ${entries.size} phone contacts")
    }
}
