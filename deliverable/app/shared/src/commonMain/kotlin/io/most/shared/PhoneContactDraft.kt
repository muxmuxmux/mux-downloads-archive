package io.most.shared

/** A writable account a new phone contact can be saved in (contacts.md "Saving and editing phone contacts"). */
data class PhoneContactAccount(
    /** Android's account name and type; both null for a contact kept only on this phone. */
    val name: String?,
    val type: String?,
    val label: String,
) {
    val key: String get() = "${type.orEmpty()}\u0000${name.orEmpty()}"
}

/** A new phone contact as the user filled it in. */
data class PhoneContactDraft(
    val given: String = "",
    val family: String = "",
    val phones: List<String> = emptyList(),
    val emails: List<String> = emptyList(),
    val note: String = "",
    /** A photo the user picked through the system photo picker, as a local file; blank for none. */
    val photoPath: String = "",
) {
    /** A name or at least one number or address is needed; blank rows are ignored. */
    val canSave: Boolean get() = given.isNotBlank() || family.isNotBlank() || cleanPhones.isNotEmpty() || cleanEmails.isNotEmpty()
    val cleanPhones: List<String> get() = phones.map(String::trim).filter(String::isNotEmpty).distinct()
    val cleanEmails: List<String> get() = emails.map(String::trim).filter(String::isNotEmpty).distinctBy(String::lowercase)
}

/** Splits a display name into given and family names for the form: the last word is the family name. */
fun splitDisplayName(name: String): Pair<String, String> {
    val words = name.trim().split(Regex("\\s+")).filter(String::isNotEmpty)
    return when {
        words.isEmpty() -> "" to ""
        words.size == 1 -> words[0] to ""
        else -> words.dropLast(1).joinToString(" ") to words.last()
    }
}

/** Picks the account a new contact goes to: the remembered one while still writable, else the default, else the first. */
fun defaultPhoneContactAccount(accounts: List<PhoneContactAccount>, remembered: String?, systemDefault: String?): PhoneContactAccount? =
    accounts.firstOrNull { it.key == remembered } ?: accounts.firstOrNull { it.key == systemDefault } ?: accounts.firstOrNull()
