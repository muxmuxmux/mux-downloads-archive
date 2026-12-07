package io.most.shared

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNamingStrategy

// Kotlin mirrors of the core API's JSON types (deliverable/core/api, store). Field names follow the
// core's snake_case through the naming strategy below.

@OptIn(ExperimentalSerializationApi::class)
val MostJson = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    coerceInputValues = true
    namingStrategy = JsonNamingStrategy.SnakeCase
}

@Serializable
data class Conversation(
    val id: Long,
    val accountId: String = "",
    val network: String = "",
    val nativeId: String = "",
    val kind: String = "group",
    val title: String = "",
    val avatar: String = "",
    val lastActivityTs: Long = 0,
    val unreadCount: Int = 0,
    val muted: Boolean = false,
    val archived: Boolean = false,
    val archiveReadOnly: Boolean = false,
    val pinned: Boolean = false,
    val threadKind: String = "",
    val threadPersonId: Long? = null,
    val preview: String = "",
    val previewFromMe: Boolean = false,
    val previewSender: String = "",
    /** owner/name of a GitHub thread (github.md "Repositories"). */
    val githubRepo: String = "",
    val avatarMembers: List<AvatarMember> = emptyList(),
)

@Serializable
data class Reaction(val key: String, val count: Int = 1, val fromMe: Boolean = false, val myEventId: String = "", val shortcode: String = "")

@Serializable
data class Item(
    val id: Long,
    val accountId: String = "",
    val conversationId: Long = 0,
    val kind: String = "message",
    val archiveReadOnly: Boolean = false,
    val nativeId: String = "",
    val eventType: String = "",
    val senderName: String = "",
    val senderIdentityId: Long? = null,
    val fromMe: Boolean = false,
    val ts: Long = 0,
    val summary: String = "",
    val payload: JsonElement? = null,
    val blobRef: String = "",
    val sendStatus: String = "",
    val sendError: String = "",
    val canRetrySend: Boolean = false,
    val chatSendProfileId: String = "",
    val nativeSendAttempt: Long = 0,
    val edited: Boolean = false,
    /** How many times the user edited the message, for networks that limit edits. */
    val editCount: Int = 0,
    val redacted: Boolean = false,
    val hasDeletedContent: Boolean = false,
    val reactions: List<Reaction> = emptyList(),
    val reply: ReplyPreview? = null,
    /** Where a gathered item comes from, in a tracking chat or trip (tracking.md "What is in a chat"). */
    val via: ItemVia? = null,
    /** A live location's start, with its newest point (location-sharing.md). */
    val live: LiveLocation? = null,
    /** An incoming message that mentions the user or replies to them (chat-networks.md "Message features"). */
    val mentionsMe: Boolean = false,
    /** A poll's question, options and the results that arrived (chat-networks.md "Message features"). */
    val poll: Poll? = null,
)

/** A poll and its live results; mux never votes (views.md "Bubbles"). */
@Serializable
data class Poll(
    val question: String = "",
    val options: List<PollOption> = emptyList(),
    val maxSelections: Int = 0,
    val undisclosed: Boolean = false,
    val voters: Int = 0,
    val closed: Boolean = false,
)

@Serializable
data class PollOption(val id: String = "", val text: String = "", val votes: Int = 0, val mine: Boolean = false)

/** A gathered item's origin: "from Amazon email", whether it passed the authentication gate, and its own chat. */
@Serializable
data class ItemVia(val label: String = "", val authenticated: Boolean = true, val conversationId: Long = 0)

@Serializable
data class Account(
    val id: String,
    val kind: String = "chat",
    val network: String = "",
    val remoteName: String = "",
    val state: String = "",
    val stateError: String = "",
    val stateMessage: String = "",
    val updatedTs: Long = 0,
    val createdTs: Long = 0,
    val bridgeId: String = "",
    val loginId: String = "",
    val prefs: AccountPrefs = AccountPrefs(),
    val canRemove: Boolean = false,
    val canReconnect: Boolean = false,
    val outgoingSmtp: Boolean = false,
    /** Set while the account needs the user (login-and-health.md "Needs attention"). */
    val attention: AccountAttention? = null,
    val importedPlaceholder: Boolean = false,
)

/** The user's settings for one account (login-and-health.md "Account settings"). */
@Serializable
data class AccountPrefs(
    val label: String = "",
    val muted: Boolean = false,
    val contactsSync: String = "",
    /** The account's incoming-call alerts are off; they are on by default (chat-networks.md "Incoming calls"). */
    val callAlertsOff: Boolean = false,
)

@Serializable
data class LoginFlow(
    val id: String,
    val name: String = "",
    val description: String = "",
    /** The method most suggests for this network, with a one-line reason (login-and-health.md). */
    val recommended: Boolean = false,
    val reason: String = "",
)

@Serializable
data class NetworkInfo(
    val id: String,
    val displayName: String = "",
    val running: Boolean = false,
    val needsConfig: String = "",
    val startError: String = "",
    val state: String = "",
    val flows: List<LoginFlow> = emptyList(),
)

// bridgev2 login steps (login-step.schema.json).

@Serializable
data class DisplayAndWait(val type: String = "nothing", val data: String = "", val imageUrl: String = "", val canCancel: Boolean = false)

@Serializable
data class InputField(
    val type: String = "",
    val id: String,
    val name: String = "",
    val description: String = "",
    val defaultValue: String = "",
    val optional: Boolean = false,
    val pattern: String = "",
    val options: List<String> = emptyList(),
)

@Serializable
data class UserInputParams(val fields: List<InputField> = emptyList())

@Serializable
data class CookieSource(val type: String = "", val name: String = "", val cookieDomain: String = "", val requestUrlRegex: String = "")

@Serializable
data class CookieField(val id: String, val required: Boolean = false, val sources: List<CookieSource> = emptyList(), val pattern: String = "")

@Serializable
data class LoginCookie(
    val name: String,
    val value: String = "",
    val domain: String = "",
    val path: String = "",
    val secure: Boolean = false,
    val httpOnly: Boolean = false,
)

@Serializable
data class CookiesParams(
    val url: String = "",
    val userAgent: String = "",
    val initialCookies: List<LoginCookie> = emptyList(),
    val fields: List<CookieField> = emptyList(),
    val extractJs: String = "",
    val waitForUrlPattern: String = "",
    val hidden: Boolean = false,
    val jsRequired: Boolean = false,
    /** Set by the login screen from the step's response, not by the connector. */
    val desktop: DesktopPages? = null,
    val accountPicker: AccountPicker? = null,
    /** The network's ID and name, for the confirmation sheet and its warning. */
    val networkId: String = "",
    val networkLabel: String = "",
    /** The existing account selected for a Messenger browser reconnect. */
    val messengerReconnect: MessengerBrowserReconnect? = null,
)

@Serializable
data class MessengerBrowserReconnect(val userLoginId: String = "", val name: String = "")

@Serializable
data class LoginStep(
    val type: String,
    val stepId: String = "",
    val instructions: String = "",
    val displayAndWait: DisplayAndWait? = null,
    val userInput: UserInputParams? = null,
    val cookies: CookiesParams? = null,
)

@Serializable
data class LoginStepResponse(
    val loginId: String = "",
    val accountId: String = "",
    val network: String = "",
    val step: LoginStep? = null,
    val qrPng: String = "",
    val done: Boolean = false,
    /** The submit came back with the same step: it did not work (login-and-health.md "Login errors"). */
    val repeated: Boolean = false,
    /** What the network said about it, if anything. */
    val error: String = "",
    /** A cookie step's pages loaded as a desktop site (login-and-health.md), or null. */
    val desktop: DesktopPages? = null,
    /** How a cookie step finds and picks the signed-in account, or null. */
    val accountPicker: AccountPicker? = null,
    /** The network's other way to sign in, offered when a cookie step fails, or null. */
    val fallback: LoginFallback? = null,
    val messengerReconnect: MessengerBrowserReconnect? = null,
)

/** A login flow a failed cookie step offers instead (login-and-health.md "Login errors"). */
@Serializable
data class LoginFallback(val id: String = "", val name: String = "")

/**
 * The pages of a cookie step the web view loads as a desktop site with [userAgent]: those whose URL
 * matches [urlPattern]. A page whose text matches [appPagePattern] offers the network's phone app
 * instead of its web client; the web view then loads [url] as a desktop site.
 */
@Serializable
data class DesktopPages(
    val urlPattern: String = "",
    val userAgent: String = "",
    val url: String = "",
    val appPagePattern: String = "",
) {
    private val urlRx by lazy { runCatching { Regex(urlPattern) }.getOrNull() }
    private val appRx by lazy { runCatching { Regex(appPagePattern) }.getOrNull() }

    /** Whether the page at [pageUrl] loads as a desktop site. */
    fun wants(pageUrl: String): Boolean = urlPattern.isNotBlank() && userAgent.isNotBlank() && urlRx?.containsMatchIn(pageUrl) == true

    /** Whether a page's text or markup is the network's offer of its phone app. */
    fun isAppPage(text: String): Boolean = appPagePattern.isNotBlank() && appRx?.containsMatchIn(text) == true
}

@Serializable
data class SearchHit(val kind: String, val ref: Long, val text: String = "", val snippet: String = "", val item: Item? = null)

/** The networks the email source runs (email.md): Gmail and Outlook. */
val ReceiveOnlyEmailNetworks = setOf("imap", "pop3")
val EmailNetworks = setOf("gmail", "outlook") + ReceiveOnlyEmailNetworks

/** The email network of an account ID ("outlook:…" or "gmail:…"), Gmail when it names neither. */
fun emailNetworkOf(accountId: String): String = accountId.substringBefore(':').takeIf { it in EmailNetworks } ?: "gmail"

/** The name the UI shows for a network or source (NetworkSpecs.kt). */
fun networkLabel(network: String): String =
    networkSpec(network)?.label ?: sourceLabel(network) ?: network.replaceFirstChar { it.uppercase() }
