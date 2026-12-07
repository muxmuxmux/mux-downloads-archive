package io.most.app

import android.content.ContentValues
import android.content.res.Resources
import android.provider.ContactsContract.CommonDataKinds.Email
import android.provider.ContactsContract.CommonDataKinds.Event
import android.provider.ContactsContract.CommonDataKinds.Nickname
import android.provider.ContactsContract.CommonDataKinds.Note
import android.provider.ContactsContract.CommonDataKinds.Organization
import android.provider.ContactsContract.CommonDataKinds.Phone
import android.provider.ContactsContract.CommonDataKinds.StructuredPostal
import android.provider.ContactsContract.CommonDataKinds.Website
import android.provider.ContactsContract.Data
import android.telephony.PhoneNumberUtils
import android.util.Patterns
import java.net.URI
import java.time.LocalDate
import java.time.MonthDay
import java.util.Locale

internal data class PhoneContactFieldValue(
    val kind: String,
    val label: String,
    val value: String,
    val normalizedValue: String? = null,
)

private const val MaxValueBytes = 2048
private const val MaxLabelBytes = 80
internal const val MaxDetailsPerCard = 64
private val SimpleDialable = Regex("[+0-9(). \\p{Zs}-]+")
private val E164 = Regex("\\+[1-9][0-9]{1,14}")
private val FullBirthday = Regex("[0-9]{4}-[0-9]{2}-[0-9]{2}")

internal enum class PhoneContactField(val kind: String, val mime: String, val column: String) {
    PhoneNumber("phone", Phone.CONTENT_ITEM_TYPE, Phone.NUMBER),
    EmailAddress("email", Email.CONTENT_ITEM_TYPE, Email.ADDRESS),
    PostalAddress("postal", StructuredPostal.CONTENT_ITEM_TYPE, StructuredPostal.FORMATTED_ADDRESS),
    Birthday("birthday", Event.CONTENT_ITEM_TYPE, Event.START_DATE),
    Company("company", Organization.CONTENT_ITEM_TYPE, Organization.COMPANY),
    Title("title", Organization.CONTENT_ITEM_TYPE, Organization.TITLE),
    Web("website", Website.CONTENT_ITEM_TYPE, Website.URL),
    Nick("nickname", Nickname.CONTENT_ITEM_TYPE, Nickname.NAME),
    Memo("note", Note.CONTENT_ITEM_TYPE, Note.NOTE);

    fun detail(value: String?, label: String, region: String, providerNumber: String? = null): PhoneContactFieldValue? {
        val field = phoneContactReadDetail(kind, value, label) ?: return null
        return if (this == PhoneNumber) field.copy(normalizedValue = contactE164(field.value, region, providerNumber)) else field
    }

    fun label(resources: Resources, type: Int?, custom: String?): String {
        if (type == null) return custom.orEmpty()
        if (type == 0) return custom.orEmpty()
        return when (this) {
            PhoneNumber -> Phone.getTypeLabel(resources, type, custom).toString()
            EmailAddress -> Email.getTypeLabel(resources, type, custom).toString()
            PostalAddress -> StructuredPostal.getTypeLabel(resources, type, custom).toString()
            Company, Title -> Organization.getTypeLabel(resources, type, custom).toString()
            Web -> when (type) {
                Website.TYPE_HOMEPAGE -> "Homepage"
                Website.TYPE_BLOG -> "Blog"
                Website.TYPE_PROFILE -> "Profile"
                Website.TYPE_HOME -> "Home"
                Website.TYPE_WORK -> "Work"
                Website.TYPE_FTP -> "FTP"
                else -> "Other"
            }
            Nick -> when (type) {
                Nickname.TYPE_INITIALS -> "Initials"
                Nickname.TYPE_MAIDEN_NAME -> "Maiden name"
                Nickname.TYPE_SHORT_NAME -> "Short name"
                Nickname.TYPE_OTHER_NAME -> "Other name"
                else -> ""
            }
            Birthday, Memo -> ""
        }
    }

    fun validatedValues(value: String, label: String, resources: Resources, region: String): ContentValues {
        val raw = boundedField(value, MaxValueBytes) ?: error("Enter a supported contact detail.")
        val custom = label.trim()
        require(custom.isEmpty() || boundedField(custom, MaxLabelBytes) != null) { "The label is too long." }
        when (this) {
            PhoneNumber -> require(raw.any(Char::isDigit)) { "Enter a phone number." }
            EmailAddress -> require(Patterns.EMAIL_ADDRESS.matcher(raw).matches()) { "Enter an email address." }
            Birthday -> require(validContactBirthday(raw)) { "Use YYYY-MM-DD or --MM-DD for a birthday." }
            Web -> require(validContactWebsite(raw)) { "Enter a website address." }
            else -> Unit
        }
        return ContentValues().apply {
            put(column, raw)
            when (this@PhoneContactField) {
                PhoneNumber -> {
                    put(Phone.NORMALIZED_NUMBER, contactE164(raw, region))
                    setContactType(resources, custom, Phone.TYPE_OTHER, listOf(Phone.TYPE_HOME, Phone.TYPE_WORK, Phone.TYPE_MOBILE, Phone.TYPE_OTHER))
                }
                EmailAddress -> setContactType(resources, custom, Email.TYPE_OTHER, listOf(Email.TYPE_HOME, Email.TYPE_WORK, Email.TYPE_MOBILE, Email.TYPE_OTHER))
                PostalAddress -> setContactType(resources, custom, StructuredPostal.TYPE_OTHER, listOf(StructuredPostal.TYPE_HOME, StructuredPostal.TYPE_WORK, StructuredPostal.TYPE_OTHER))
                Birthday -> put(Event.TYPE, Event.TYPE_BIRTHDAY)
                Company, Title -> setContactType(resources, custom, Organization.TYPE_WORK, listOf(Organization.TYPE_WORK, Organization.TYPE_OTHER))
                Web -> setContactType(resources, custom, Website.TYPE_OTHER, (Website.TYPE_HOMEPAGE..Website.TYPE_OTHER).toList())
                Nick -> setContactType(resources, custom, Nickname.TYPE_DEFAULT, listOf(Nickname.TYPE_INITIALS, Nickname.TYPE_MAIDEN_NAME, Nickname.TYPE_SHORT_NAME, Nickname.TYPE_OTHER_NAME))
                Memo -> Unit
            }
        }
    }

    private fun ContentValues.setContactType(resources: Resources, custom: String, default: Int, known: List<Int>) {
        val type = if (custom.isBlank()) default else known.firstOrNull {
            label(resources, it, null).equals(custom, ignoreCase = true)
        } ?: 0
        put(Data.DATA2, type)
        put(Data.DATA3, custom.takeIf { type == 0 })
    }

    fun sameValue(a: String, b: String, region: String): Boolean {
        if (a == b) return true
        if (this == EmailAddress) return a.equals(b, ignoreCase = true)
        if (this == PhoneNumber) {
            return contactE164(a, region)?.let { it == contactE164(b, region) } == true
        }
        return false
    }
}

/** Builds a bounded display value without adding a writable field or a matching key. */
internal fun phoneContactReadDetail(kind: String, value: String?, label: String = ""): PhoneContactFieldValue? {
    val raw = boundedField(value, MaxValueBytes) ?: return null
    return PhoneContactFieldValue(kind, boundedField(label, MaxLabelBytes).orEmpty(), raw)
}

private fun boundedField(value: String?, maxBytes: Int): String? {
    val trimmed = value?.trim()?.takeIf { it.isNotEmpty() && it.length <= maxBytes } ?: return null
    return trimmed.takeIf { '\u0000' !in it && it.encodeToByteArray().size <= maxBytes }
}

internal fun contactE164(raw: String, region: String, providerNumber: String? = null): String? {
    if (!SimpleDialable.matches(raw)) return null
    if (E164.matches(raw)) return raw
    return providerNumber?.takeIf(E164::matches) ?: PhoneNumberUtils.formatNumberToE164(raw, region.uppercase(Locale.ROOT))?.takeIf(E164::matches)
}

internal fun contactPostalValue(formatted: String?, parts: List<String?>): String {
    return formatted?.trim()?.takeIf { it.isNotEmpty() }
        ?: parts.mapNotNull { it?.trim()?.takeIf(String::isNotEmpty) }.joinToString(", ")
}

internal fun validContactBirthday(raw: String): Boolean = runCatching {
    if (raw.startsWith("--")) {
        MonthDay.parse(raw)
        true
    } else {
        FullBirthday.matches(raw) && LocalDate.parse(raw).year > 0
    }
}.getOrDefault(false)

internal fun validContactWebsite(value: String): Boolean = runCatching {
    val url = URI(if ("://" in value) value else "https://$value")
    url.scheme?.lowercase(Locale.ROOT) in setOf("http", "https") && !url.host.isNullOrBlank() && url.userInfo == null && ("://" in value || '.' in url.host)
}.getOrDefault(false)
