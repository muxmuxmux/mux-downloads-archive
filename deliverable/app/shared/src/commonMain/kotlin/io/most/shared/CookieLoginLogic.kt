package io.most.shared

import kotlinx.serialization.Serializable

// The cookie step's decisions that need no web view (login-and-health.md "Confirming the account"):
// when to ask, which account was found, and what picking one does. CookieLogin.android.kt drives them.

/**
 * How a network's cookie step finds and picks the signed-in account. [probe] is a JavaScript
 * expression whose promise resolves to `{accounts: [{index, name, email}], current}`; [usableIndex],
 * when set, is the only account index the connector can use; [switchUrl] followed by the URL-encoded
 * [switchContinue] (with `{email}` replaced) signs the login browser out and back in to one account.
 * [isolated] runs the step in its own web view profile, apart from every other sign-in.
 */
@Serializable
data class AccountPicker(
    val probe: String = "",
    val usableIndex: String = "",
    val switchUrl: String = "",
    val switchContinue: String = "",
    val isolated: Boolean = false,
)

/** One signed-in account the page reported; shown in the UI only, never logged. */
@Serializable
data class DetectedAccount(val index: String = "", val name: String = "", val email: String = "") {
    /** The account's line in the confirmation sheet. */
    val label: String get() = when {
        name.isNotBlank() && email.isNotBlank() -> "$name ($email)"
        email.isNotBlank() -> email
        name.isNotBlank() -> name
        else -> "Account ${index.ifBlank { "?" }}"
    }
}

/** What the probe reported: the signed-in accounts and the one the page shows. */
@Serializable
data class DetectedAccounts(val accounts: List<DetectedAccount> = emptyList(), val current: String = "")

/** What picking an account in the confirmation sheet does. */
sealed interface AccountChoice {
    /** Hand the collected values to the network. */
    data object Submit : AccountChoice

    /** The connector can't use this account as it is signed in: sign in to only it, at [url]. */
    data class SwitchTo(val url: String) : AccountChoice
}

/** Decides what confirming [chosen] does, given the network's [picker]. */
fun accountChoice(picker: AccountPicker?, chosen: DetectedAccount?): AccountChoice {
    if (picker == null || chosen == null || picker.usableIndex.isBlank() || chosen.index == picker.usableIndex) return AccountChoice.Submit
    if (picker.switchUrl.isBlank()) return AccountChoice.Submit
    val cont = picker.switchContinue.replace("{email}", urlEncode(chosen.email))
    return AccountChoice.SwitchTo(picker.switchUrl + urlEncode(cont))
}

/** The account the sheet preselects: the one the page shows, else the usable one, else the first. */
fun preselectedAccount(found: DetectedAccounts, picker: AccountPicker?): DetectedAccount? =
    found.accounts.firstOrNull { it.index == found.current }
        ?: found.accounts.firstOrNull { picker != null && it.index == picker.usableIndex }
        ?: found.accounts.firstOrNull()

/**
 * Whether a cookie step asks the user to confirm now: every required value is there, the page is
 * one the step waits for, nothing was confirmed yet, and the user did not already turn down these
 * very values. A cookie step never submits without this confirmation.
 */
class CookieConfirmGate {
    private var declined: Map<String, String>? = null
    var confirmed = false
        private set

    fun shouldAsk(values: Map<String, String>, complete: Boolean, urlOk: Boolean): Boolean =
        complete && urlOk && !confirmed && values != declined

    /** The user turned these values down ("Cancel"); ask again only once they change. */
    fun decline(values: Map<String, String>) { declined = values.toMap() }

    /** The user confirmed; the caller submits once. */
    fun confirm() { confirmed = true }

    /** A failed submit lets the user confirm again. */
    fun reopen() { confirmed = false }
}

/**
 * A cookie step's failed submit, shown in the login browser (login-and-health.md "Login errors"):
 * the problem and the name of the network's other way to sign in, if it has one.
 */
data class CookieFailure(val problem: LoginProblem, val fallbackName: String = "")

/** The failure's headline: "<Network> didn't accept this sign-in." and what the network said. */
fun cookieFailureMessage(networkLabel: String, problem: LoginProblem): String {
    val network = networkLabel.ifBlank { "The network" }
    val reason = problem.message.trim().ifBlank { LoginProblem.NO_REASON }
    return "$network didn't accept this sign-in. $reason"
}

/** The fallback's button: Google Chat's paste flow is "Paste from desktop", others their flow's name. */
fun fallbackButtonLabel(flowName: String): String =
    if (flowName == "Paste from a desktop browser") "Paste from desktop" else flowName

/**
 * Whether a field source is the User-Agent request header. Such a field is the current page's user
 * agent, never one captured from an earlier request (login-and-health.md).
 */
fun isUserAgentHeader(src: CookieSource): Boolean =
    src.type == "request_header" && src.name.equals("User-Agent", ignoreCase = true)

/** The webview's own submit field: the cookie names it holds per domain (login-and-health.md). */
const val COOKIE_NAMES_FIELD = "io.most.cookie_names"

/**
 * The names, never the values, of the cookies in each domain's cookie string (as a cookie store
 * returns it, "a=1; b=2"), as "domain: a, b; other: c". A domain without cookies says "none".
 */
fun cookieNamesSummary(byDomain: List<Pair<String, String?>>): String =
    byDomain.distinctBy { it.first }.joinToString("; ") { (domain, cookies) ->
        val names = cookies.orEmpty().split(';').map { it.substringBefore('=').trim() }.filter { it.isNotEmpty() }.distinct()
        "$domain: " + names.ifEmpty { listOf("none") }.joinToString(", ")
    }

internal val messengerBrowserFlowIds = setOf("messenger", "facebook")

internal fun messengerBrowserSessionUrl(flow: String): String? = when (flow) {
    "messenger" -> "https://www.messenger.com/"
    "facebook" -> "https://www.facebook.com/"
    else -> null
}

internal fun preferredMessengerBrowserFlow(
    loginId: String,
    flows: List<LoginFlow>,
    cookiesForSite: (String) -> String?,
): String? {
    if (loginId.toLongOrNull()?.takeIf { it > 0 }?.toString() != loginId) return null
    return flows.asSequence().filter { it.id in messengerBrowserFlowIds }.sortedByDescending { it.recommended }
        .firstOrNull { flow ->
            val header = messengerBrowserSessionUrl(flow.id)?.let(cookiesForSite)
            messengerCookieValue(header, "c_user") == loginId &&
                messengerCookieValue(header, "xs") != null && messengerCookieValue(header, "datr") != null
        }?.id
}

/** A duplicate cookie name is ambiguous. Resolve nothing from that browser header in that case. */
internal fun messengerCookieValue(header: String?, name: String): String? =
    header?.split(';')?.map(String::trim)?.filter { it.substringBefore('=') == name }
        ?.singleOrNull()?.substringAfter('=', "")?.takeIf(String::isNotBlank)

private fun urlEncode(s: String): String = buildString {
    for (b in s.encodeToByteArray()) {
        val c = b.toInt() and 0xff
        val ch = c.toChar()
        if (ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' || ch in "-_.~") append(ch)
        else append('%').append("0123456789ABCDEF"[c shr 4]).append("0123456789ABCDEF"[c and 15])
    }
}
