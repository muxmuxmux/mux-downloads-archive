package io.most.app

import android.Manifest
import android.accounts.AccountManager
import android.content.ContentProviderOperation
import android.content.ContentResolver
import android.content.ContentUris
import android.content.Context
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.ContactsContract
import android.provider.ContactsContract.CommonDataKinds.Email
import android.provider.ContactsContract.CommonDataKinds.Event
import android.provider.ContactsContract.CommonDataKinds.Note
import android.provider.ContactsContract.CommonDataKinds.Phone
import android.provider.ContactsContract.CommonDataKinds.Photo
import android.provider.ContactsContract.CommonDataKinds.StructuredName
import android.provider.ContactsContract.Contacts
import android.provider.ContactsContract.Data
import android.provider.ContactsContract.RawContacts
import io.most.shared.PhoneContactAccount
import io.most.shared.PhoneContactDraft
import io.most.shared.PhoneContactTarget
import java.security.MessageDigest

/** Resolves only the exact local Android contact selected in the picker for a single field write. */
internal class PhoneContactWrites(private val context: Context, private val region: String) {
    private val cr get() = context.contentResolver

    private data class RawEntry(
        val id: Long,
        val contactId: Long,
        val version: Long,
        val accountName: String?,
        val accountType: String?,
        val dataSet: String?,
        val sourceId: String?,
    ) {
        fun token(lookupKey: String): String {
            val parts = listOf(lookupKey, id.toString(), contactId.toString(), accountName, accountType, dataSet, sourceId)
            val encoded = parts.joinToString("") { part -> part?.let { "${it.length}:$it" } ?: "-" }
            return MessageDigest.getInstance("SHA-256").digest(encoded.encodeToByteArray()).toHexString()
        }

        fun label(): String = listOfNotNull(
            accountName?.takeIf(String::isNotBlank),
            accountType?.takeIf(String::isNotBlank),
            dataSet?.takeIf(String::isNotBlank),
        ).joinToString(" · ").ifBlank { "On this phone" }
    }

    private data class FieldRow(
        val id: Long,
        val version: Long,
        val readOnly: Boolean,
        val value: String,
        val label: String,
        val structuredPostal: Boolean,
        val otherOrganizationField: Boolean,
    )

    fun targets(lookupKey: String): List<PhoneContactTarget> {
        val entries = rawEntries(lookupKey)
        val counts = entries.groupingBy(RawEntry::label).eachCount()
        val seen = mutableMapOf<String, Int>()
        return entries.map { entry ->
            val label = entry.label()
            val display = if (counts[label] == 1) label else {
                val n = seen.getOrDefault(label, 0) + 1
                seen[label] = n
                "$label · Entry $n"
            }
            PhoneContactTarget(lookupKey, entry.token(lookupKey), display)
        }
    }

    fun add(target: PhoneContactTarget, kind: String, value: String, label: String) {
        val field = field(kind)
        val raw = resolve(target)
        val values = field.validatedValues(value, label, context.resources, region)
        val expected = values.getAsString(field.column)
        val savedRows = rows(raw, field)
        if (savedRows.any { field.sameValue(it.value, expected, region) }) return
        values.put(Data.RAW_CONTACT_ID, raw.id)
        values.put(Data.MIMETYPE, field.mime)
        val mutation = ContentProviderOperation.newInsert(Data.CONTENT_URI).withValues(values).build()
        val saved = save(raw, target.lookupKey, mutation)
        val savedId = saved?.takeIf { it.authority == ContactsContract.AUTHORITY }
            ?.lastPathSegment?.toLongOrNull()
            ?: error("Android did not confirm the saved field. Refresh phone contacts before retrying.")
        verifySaved(raw, field, expected, values.getAsString(Data.DATA2)?.toIntOrNull(), values.getAsString(Data.DATA3), savedId)
    }

    fun edit(target: PhoneContactTarget, kind: String, oldValue: String, oldLabel: String, value: String, label: String) {
        val field = field(kind)
        val raw = resolve(target)
        val values = field.validatedValues(value, label, context.resources, region)
        val expected = values.getAsString(field.column)
        val savedRows = rows(raw, field)
        val original = savedRows.singleOrNull { it.value == oldValue.trim() && it.label == oldLabel.trim() }
            ?: error("The original phone contact field changed or is ambiguous.")
        check(!original.readOnly) { "That phone contact field is read-only." }
        check(!original.structuredPostal) { "Edit the structured address in Android Contacts." }
        if (savedRows.any { it.id != original.id && field.sameValue(it.value, expected, region) }) {
            error("This value is already saved in that phone contact.")
        }
        val preserveLabel = label.trim() == oldLabel.trim()
        if (preserveLabel && expected == original.value) return
        if (preserveLabel) {
            values.remove(Data.DATA2)
            values.remove(Data.DATA3)
        } else {
            check(!original.otherOrganizationField) { "The company and job title share a label in Android Contacts." }
        }
        val mutation = ContentProviderOperation.newUpdate(ContentUris.withAppendedId(Data.CONTENT_URI, original.id))
            .withSelection(
                "${Data.RAW_CONTACT_ID} = ? AND ${Data.DATA_VERSION} = ? AND ${Data.MIMETYPE} = ? AND ${Data.IS_READ_ONLY} = 0",
                arrayOf(raw.id.toString(), original.version.toString(), field.mime),
            )
            .withValues(values).withExpectedCount(1).build()
        save(raw, target.lookupKey, mutation)
        verifySaved(raw, field, expected, values.getAsString(Data.DATA2)?.toIntOrNull(), values.getAsString(Data.DATA3), original.id,
            if (preserveLabel) original.label else null)
    }

    /**
     * The accounts a new contact can be saved in (contacts.md "Saving and editing phone contacts"):
     * contact accounts whose sync adapter uploads, and accounts already holding writable contacts,
     * plus this phone. Messaging apps' contact accounts, which do not upload, are left out.
     */
    fun accounts(): Pair<List<PhoneContactAccount>, String?> {
        val uploading = writableContactAccountTypes()
        val counts = linkedMapOf<Pair<String?, String?>, Int>()
        cr.query(RawContacts.CONTENT_URI, arrayOf(RawContacts.ACCOUNT_NAME, RawContacts.ACCOUNT_TYPE),
            "${RawContacts.DELETED} = 0 AND ${RawContacts.RAW_CONTACT_IS_READ_ONLY} = 0", null, null)?.use { c ->
            while (c.moveToNext()) {
                val key = c.getString(0) to c.getString(1)
                counts[key] = (counts[key] ?: 0) + 1
            }
        }
        // On Android 8+, only accounts visible to mux (including those explicitly chosen) appear.
        runCatching { AccountManager.get(context).accounts }.getOrDefault(emptyArray())
            .filter { it.type in uploading }.forEach { counts.putIfAbsent(it.name to it.type, 0) }
        val accounts = counts.entries
            .filter { (key, _) -> key.second == null || key.second in uploading }
            .sortedByDescending { it.value }
            .map { (key, _) -> PhoneContactAccount(key.first, key.second, key.first?.takeIf(String::isNotBlank) ?: "On this phone") }
            .toMutableList()
        if (accounts.none { it.type == null }) accounts += PhoneContactAccount(null, null, "On this phone")
        val default = systemDefaultAccount()?.let { d -> accounts.firstOrNull { it.name == d.first && it.type == d.second } }
        return accounts to (default ?: accounts.firstOrNull())?.key
    }

    private fun systemDefaultAccount(): Pair<String?, String?>? {
        if (Build.VERSION.SDK_INT < 34) return null
        return runCatching {
            val account = ContactsContract.Settings.getDefaultAccount(cr) ?: return@runCatching null
            account.name to account.type
        }.getOrNull()
    }

    /** Saves a new contact in one step and returns its lookup key. Refuses a number that is already saved. */
    fun create(account: PhoneContactAccount, draft: PhoneContactDraft): String {
        check(PhoneContacts.granted(context) &&
            context.checkSelfPermission(Manifest.permission.WRITE_CONTACTS) == PackageManager.PERMISSION_GRANTED) {
            "Allow saving phone contacts first."
        }
        check(draft.canSave) { "Add a name, number or email address." }
        check(accounts().first.any { it.key == account.key }) { "That contacts account is no longer available." }
        for (number in draft.cleanPhones) {
            savedNameFor(number)?.let { error("This number is already saved as $it.") }
        }
        val ops = arrayListOf(ContentProviderOperation.newInsert(RawContacts.CONTENT_URI)
            .withValue(RawContacts.ACCOUNT_NAME, account.name)
            .withValue(RawContacts.ACCOUNT_TYPE, account.type).build())
        fun data(mime: String) = ContentProviderOperation.newInsert(Data.CONTENT_URI)
            .withValueBackReference(Data.RAW_CONTACT_ID, 0).withValue(Data.MIMETYPE, mime)
        if (draft.given.isNotBlank() || draft.family.isNotBlank()) {
            ops += data(StructuredName.CONTENT_ITEM_TYPE)
                .withValue(StructuredName.GIVEN_NAME, draft.given.trim().ifEmpty { null })
                .withValue(StructuredName.FAMILY_NAME, draft.family.trim().ifEmpty { null }).build()
        }
        for (number in draft.cleanPhones) {
            ops += data(Phone.CONTENT_ITEM_TYPE).withValue(Phone.NUMBER, number).withValue(Phone.TYPE, Phone.TYPE_MOBILE).build()
        }
        for (address in draft.cleanEmails) {
            ops += data(Email.CONTENT_ITEM_TYPE).withValue(Email.ADDRESS, address).withValue(Email.TYPE, Email.TYPE_OTHER).build()
        }
        if (draft.note.isNotBlank()) ops += data(Note.CONTENT_ITEM_TYPE).withValue(Note.NOTE, draft.note.trim()).build()
        contactPhoto(draft.photoPath)?.let { ops += data(Photo.CONTENT_ITEM_TYPE).withValue(Photo.PHOTO, it).build() }
        val rawId = try {
            cr.applyBatch(ContactsContract.AUTHORITY, ops).firstOrNull()?.uri?.lastPathSegment?.toLongOrNull()
        } catch (_: Exception) {
            null
        } ?: error("Android could not save this contact.")
        return lookupKeyOf(rawId) ?: error("Android saved the contact but did not report it. Refresh phone contacts.")
    }

    /**
     * A picked photo as a JPEG of at most 720 px on its long side, small enough for one Android
     * contacts write; null for none or an unreadable file.
     */
    private fun contactPhoto(path: String): ByteArray? {
        if (path.isBlank()) return null
        val file = java.io.File(path)
        if (!file.isFile) return null
        val bounds = android.graphics.BitmapFactory.Options().apply { inJustDecodeBounds = true }
        android.graphics.BitmapFactory.decodeFile(path, bounds)
        val longSide = maxOf(bounds.outWidth, bounds.outHeight)
        if (longSide <= 0) return null
        var sample = 1
        while (longSide / (sample * 2) >= 720) sample *= 2
        val bitmap = android.graphics.BitmapFactory.decodeFile(path, android.graphics.BitmapFactory.Options().apply { inSampleSize = sample }) ?: return null
        val scale = 720f / maxOf(bitmap.width, bitmap.height)
        val sized = if (scale < 1f) android.graphics.Bitmap.createScaledBitmap(bitmap, (bitmap.width * scale).toInt().coerceAtLeast(1),
            (bitmap.height * scale).toInt().coerceAtLeast(1), true) else bitmap
        return java.io.ByteArrayOutputStream().use { out ->
            sized.compress(android.graphics.Bitmap.CompressFormat.JPEG, 85, out)
            out.toByteArray()
        }
    }

    /** The given and family name on the exact entry. */
    fun name(target: PhoneContactTarget): Pair<String, String> {
        val raw = resolve(target)
        return nameRow(raw)?.let { it.given to it.family } ?: ("" to "")
    }

    /** Changes the name on the exact entry when it still holds the name the user saw. */
    fun editName(target: PhoneContactTarget, oldGiven: String, oldFamily: String, given: String, family: String) {
        val raw = resolve(target)
        check(given.isNotBlank() || family.isNotBlank()) { "Add a name." }
        val row = nameRow(raw)
        val current = row?.let { it.given to it.family } ?: ("" to "")
        if (current != oldGiven.trim() to oldFamily.trim()) {
            error("This name changed in your phone contacts. Check the current name before saving.")
        }
        val mutation = if (row == null) {
            ContentProviderOperation.newInsert(Data.CONTENT_URI)
                .withValue(Data.RAW_CONTACT_ID, raw.id).withValue(Data.MIMETYPE, StructuredName.CONTENT_ITEM_TYPE)
                .withValue(StructuredName.GIVEN_NAME, given.trim().ifEmpty { null })
                .withValue(StructuredName.FAMILY_NAME, family.trim().ifEmpty { null }).build()
        } else {
            check(!row.readOnly) { "That phone contact's name is read-only." }
            // The display name is rebuilt by Android from the structured parts.
            ContentProviderOperation.newUpdate(ContentUris.withAppendedId(Data.CONTENT_URI, row.id))
                .withSelection("${Data.RAW_CONTACT_ID} = ? AND ${Data.DATA_VERSION} = ? AND ${Data.IS_READ_ONLY} = 0",
                    arrayOf(raw.id.toString(), row.version.toString()))
                .withValue(StructuredName.GIVEN_NAME, given.trim().ifEmpty { null })
                .withValue(StructuredName.FAMILY_NAME, family.trim().ifEmpty { null })
                .withValue(StructuredName.DISPLAY_NAME, null)
                .withExpectedCount(1).build()
        }
        save(raw, target.lookupKey, mutation)
        val saved = nameRow(raw)
        check(saved != null && saved.given == given.trim() && saved.family == family.trim()) {
            "Android did not confirm the saved name. Refresh phone contacts before retrying."
        }
    }

    private data class NameRow(val id: Long, val version: Long, val readOnly: Boolean, val given: String, val family: String)

    private fun nameRow(raw: RawEntry): NameRow? = cr.query(Data.CONTENT_URI,
        arrayOf(Data._ID, Data.DATA_VERSION, Data.IS_READ_ONLY, StructuredName.GIVEN_NAME, StructuredName.FAMILY_NAME),
        "${Data.RAW_CONTACT_ID} = ? AND ${Data.MIMETYPE} = ?", arrayOf(raw.id.toString(), StructuredName.CONTENT_ITEM_TYPE), "${Data._ID} ASC",
    )?.use { c ->
        if (!c.moveToFirst()) null
        else NameRow(c.getLong(0), c.getLong(1), c.getInt(2) != 0, c.getString(3)?.trim().orEmpty(), c.getString(4)?.trim().orEmpty())
    }

    /** The display name of a saved contact holding this number, or null. */
    private fun savedNameFor(number: String): String? = cr.query(
        Uri.withAppendedPath(ContactsContract.PhoneLookup.CONTENT_FILTER_URI, Uri.encode(number)),
        arrayOf(ContactsContract.PhoneLookup.DISPLAY_NAME), null, null, null,
    )?.use { c -> if (c.moveToFirst()) c.getString(0)?.ifBlank { null } ?: "a contact" else null }

    private fun lookupKeyOf(rawId: Long): String? {
        val contactId = cr.query(ContentUris.withAppendedId(RawContacts.CONTENT_URI, rawId), arrayOf(RawContacts.CONTACT_ID),
            null, null, null)?.use { c -> if (c.moveToFirst()) c.getLong(0) else null } ?: return null
        return cr.query(ContentUris.withAppendedId(Contacts.CONTENT_URI, contactId), arrayOf(Contacts.LOOKUP_KEY),
            null, null, null)?.use { c -> if (c.moveToFirst()) c.getString(0) else null }
    }

    private fun field(kind: String): PhoneContactField = PhoneContactField.entries.singleOrNull { it.kind == kind }
        ?: error("This detail cannot be saved to Android Contacts.")

    private fun resolve(target: PhoneContactTarget): RawEntry {
        check(PhoneContacts.granted(context) &&
            context.checkSelfPermission(Manifest.permission.WRITE_CONTACTS) == PackageManager.PERMISSION_GRANTED) {
            "Allow editing phone contacts before saving."
        }
        return rawEntries(target.lookupKey).singleOrNull { it.token(target.lookupKey) == target.id }
            ?: error("This phone contact changed. Choose an available entry again.")
    }

    private fun contactId(lookupKey: String): Long? {
        if (lookupKey.isBlank() || lookupKey.length > 4096 || '\u0000' in lookupKey) return null
        val cursor = cr.query(
            Contacts.CONTENT_URI, arrayOf(Contacts._ID), "${Contacts.LOOKUP_KEY} = ?", arrayOf(lookupKey), null,
        ) ?: error("Android Contacts is unavailable.")
        return cursor.use { row ->
            if (!row.moveToFirst()) return null
            val id = row.getLong(0)
            id.takeIf { id > 0 && !row.moveToNext() && !Contacts.isEnterpriseContactId(id) }
        }
    }

    private fun rawEntries(lookupKey: String): List<RawEntry> {
        val contactId = contactId(lookupKey) ?: return emptyList()
        val cursor = cr.query(
            RawContacts.CONTENT_URI,
            arrayOf(RawContacts._ID, RawContacts.CONTACT_ID, RawContacts.VERSION, RawContacts.ACCOUNT_NAME,
                RawContacts.ACCOUNT_TYPE, RawContacts.DATA_SET, RawContacts.SOURCE_ID),
            "${RawContacts.CONTACT_ID} = ? AND ${RawContacts.DELETED} = 0 AND ${RawContacts.RAW_CONTACT_IS_READ_ONLY} = 0",
            arrayOf(contactId.toString()),
            "${RawContacts._ID} ASC",
        ) ?: error("Android Contacts is unavailable.")
        return cursor.use { c ->
            if (c.count > 64) return emptyList()
            buildList {
                while (c.moveToNext()) {
                    add(RawEntry(c.getLong(0), c.getLong(1), c.getLong(2), c.getString(3),
                        c.getString(4), c.getString(5), c.getString(6)))
                }
            }
        }
    }

    private fun rows(raw: RawEntry, field: PhoneContactField, exactId: Long? = null): List<FieldRow> {
        val projection = arrayOf(Data._ID, Data.DATA_VERSION, Data.IS_READ_ONLY, Data.DATA1, Data.DATA2, Data.DATA3,
            Data.DATA4, Data.DATA5, Data.DATA6, Data.DATA7, Data.DATA8, Data.DATA9, Data.DATA10)
        val uri = exactId?.let { ContentUris.withAppendedId(Data.CONTENT_URI, it) } ?: Data.CONTENT_URI
        val cursor = cr.query(uri, projection, "${Data.RAW_CONTACT_ID} = ? AND ${Data.MIMETYPE} = ?",
            arrayOf(raw.id.toString(), field.mime), null) ?: error("Android Contacts is unavailable.")
        return cursor.use { c ->
            check(c.count <= 256) { "This phone contact contains too many matching fields." }
            buildList {
                while (c.moveToNext()) {
                    val type = c.getString(4)?.toIntOrNull()
                    if (field == PhoneContactField.Birthday && type != Event.TYPE_BIRTHDAY) continue
                    val parts = if (field == PhoneContactField.PostalAddress) (6..12).map(c::getString) else emptyList()
                    val value = when (field) {
                        PhoneContactField.Title -> c.getString(6)
                        PhoneContactField.PostalAddress -> contactPostalValue(c.getString(3), parts)
                        else -> c.getString(3)
                    }?.trim().orEmpty()
                    val sibling = when (field) {
                        PhoneContactField.Company -> !c.getString(6).isNullOrBlank()
                        PhoneContactField.Title -> !c.getString(3).isNullOrBlank()
                        else -> false
                    }
                    val label = field.label(context.resources, type, c.getString(5))
                    add(FieldRow(c.getLong(0), c.getLong(1), c.getInt(2) != 0, value, label,
                        parts.any { !it.isNullOrBlank() }, sibling))
                }
            }
        }
    }

    private fun save(raw: RawEntry, key: String, mutation: ContentProviderOperation): Uri? {
        val checkContact = ContentProviderOperation.newAssertQuery(ContentUris.withAppendedId(Contacts.CONTENT_URI, raw.contactId))
            .withSelection("${Contacts.LOOKUP_KEY} = ?", arrayOf(key)).withExpectedCount(1).build()
        val checkRaw = ContentProviderOperation.newAssertQuery(ContentUris.withAppendedId(RawContacts.CONTENT_URI, raw.id))
            .withSelection(
                "${RawContacts.CONTACT_ID} = ? AND ${RawContacts.VERSION} = ? AND ${RawContacts.DELETED} = 0 AND ${RawContacts.RAW_CONTACT_IS_READ_ONLY} = 0",
                arrayOf(raw.contactId.toString(), raw.version.toString()),
            ).withExpectedCount(1).build()
        return try {
            cr.applyBatch(ContactsContract.AUTHORITY, arrayListOf(checkContact, checkRaw, mutation)).getOrNull(2)?.uri
        } catch (_: Exception) {
            error("The selected phone contact changed or Android could not save this field. Refresh it before retrying.")
        }
    }

    private fun verifySaved(raw: RawEntry, field: PhoneContactField, expected: String, type: Int?, custom: String?,
                            id: Long, label: String? = null) {
        val saved = runCatching { rows(raw, field, id).singleOrNull() }.getOrNull()
        val expectedLabel = label ?: field.label(context.resources, type, custom)
        check(saved != null && field.sameValue(saved.value, expected, region) && saved.label == expectedLabel) {
            "Android did not confirm the saved field. Refresh phone contacts before retrying."
        }
    }
}

internal fun writableContactAccountTypes(): Set<String> = ContentResolver.getSyncAdapterTypes()
    .filter { it.authority == ContactsContract.AUTHORITY && it.supportsUploading() && it.isUserVisible }
    .map { it.accountType }.toSet()
