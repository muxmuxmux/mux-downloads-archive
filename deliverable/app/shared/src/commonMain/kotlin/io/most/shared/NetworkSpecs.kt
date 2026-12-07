package io.most.shared

import androidx.compose.ui.graphics.Color

// The one table of every network the app shows (networks.md). Each row names the network, its
// colour and rail group, and says for every optional per-network feature of the UI whether it has
// it and, when it doesn't, why. NetworkSpecsTest checks each per-network table in the app against
// this one, so a new network that is missing from a surface fails a test instead of being forgotten.

/** One optional per-network feature: supported, with how, or not, with the documented reason. */
sealed interface Feature {
    /** Supported; [how] names the link format or mechanism. */
    data class Yes(val how: String) : Feature

    /** Not supported; [reason] says why, as the docs do. */
    data class No(val reason: String) : Feature
}

val Feature.supported: Boolean get() = this is Feature.Yes

/** What kind of source a network is, for the checklist in networks.md. */
enum class NetworkKind { Chat, Email, Code, Nearby, Phone, Photos }

/**
 * One network's row. Every field is required, so adding a network means deciding every one of
 * them; the Feature fields say No with a reason rather than leaving a surface out by omission.
 */
data class NetworkSpec(
    /** The network ID: the core's network name, the account ID's prefix. */
    val id: String,
    /** The name the UI shows (networkLabel). */
    val label: String,
    val kind: NetworkKind,
    /** The accent colour of its rows in Logs and other one-colour places (networkColor). */
    val colour: Color,
    /** The channel rail group its channel joins (views.md "Channel rail"); RailGroups.kt places it. */
    val group: RailGroup,
    /** The user's own and a contact's code on the Connect page (views.md "Connect"). */
    val connectCode: Feature,
    /** Reading the network's own profile links from a scanned code (views.md "Connect"). */
    val connectScan: Feature,
    /** A Call option that opens the person's chat in the network's app (views.md "Call"). */
    val callApp: Feature,
    /**
     * Whether a received live location keeps moving in the chat and on the Map; No says what the
     * card shows instead (location-sharing.md "What each connector does"). Mirrors the core's
     * live_location_receive capability.
     */
    val liveLocation: Feature,
    /** What the network reports independently of the app’s Incognito settings (chat-networks.md "Incognito"). */
    val receiptNote: String,
    val profileAboutRefreshLabel: String? = null,
    val realtimeCustomStatus: Feature = Feature.No("Automatic custom text and emoji are unavailable."),
    val gatewayFriendStatus: Boolean = false,
    val stories: Feature = Feature.No("No story viewer source in mux"),
    /** How others' online presence reaches mux; mirrors the core's presence_receive (chat-networks.md "Contact presence"). */
    val presence: Presence,
    /** Whether mux ever sends your own presence here; mirrors presence_broadcast (safety.md "Incognito and presence"). */
    val presenceBroadcast: Feature,
    /**
     * Whether a call ringing here raises the incoming-call alert, with what Answer opens; mirrors
     * the core's incoming_calls (chat-networks.md "Incoming calls"). It decides whether the
     * account's settings offer the Incoming calls switch.
     */
    val incomingCalls: Feature = NoRinging,
    /** Which chat customizations (theme, quick reaction, nicknames) mux shows; mirrors chat_customization (chat-networks.md "Chat customizations"). */
    val chatCustomization: Feature = Feature.No("No chat customizations reach mux"),
)

/** The default incoming-calls row: the connector surfaces no ringing call (networks.md). */
val NoRinging = Feature.No("No ringing call reaches mux from this network")

/** How a network delivers others' online presence. */
sealed interface Presence {
    /** Received without any broadcast of yours. */
    data class Passive(val how: String) : Presence

    /** Received only while you announce your own presence; Incognito withholds it. */
    data class RequiresOwnBroadcast(val how: String) : Presence

    /** Not received. */
    data class No(val reason: String) : Presence
}

private val NoPresence = Presence.No("No contact presence reaches mux")
private val NoOwnPresence = Feature.No("Mux never sends your presence here")

private const val FollowsMode = "Follows the mode."
/** A Call option that opens the chat, whose header calls in one tap: "Open chat in app to call" (views.md "Call"). */
private fun viaChat(link: String) = Feature.Yes("opens the chat to call from: $link")
private val NotAChat = Feature.No("not a chat network")
private val NoLive = Feature.No("no live location reaches mux")
private fun startOnly(app: String) = Feature.No("only the start is bridged: the card says to follow it in $app")

/**
 * Every network, in the order a person's profile lists their identities (ProfileScreen.kt). The
 * address books come first there; they are sources, not networks, and are named in [sourceLabel].
 */
val NetworkSpecs: List<NetworkSpec> = listOf(
    NetworkSpec("whatsapp", "WhatsApp", NetworkKind.Chat, Color(0xFF25D366), RailGroup.Chats,
        connectCode = Feature.Yes("https://wa.me/<number>"), connectScan = Feature.Yes("wa.me, api.whatsapp.com/send?phone="),
        callApp = Feature.Yes("https://wa.me/<number>"),
        liveLocation = startOnly("WhatsApp"), receiptNote = "Marks the chat read whenever you send anything in it. While mux is open and Incognito is off, you show as online on WhatsApp, as when WhatsApp is open on your phone. Incognito keeps you offline there.", stories = Feature.Yes("Statuses delivered to the linked account"), presence = Presence.RequiresOwnBroadcast("Subscribed contacts while you are available on WhatsApp"), presenceBroadcast = Feature.Yes("While mux is open and Incognito is off, you show as online on WhatsApp"), incomingCalls = Feature.Yes("Answer opens the caller's chat in WhatsApp, else the chat in mux")),
    NetworkSpec("messenger", "Messenger", NetworkKind.Chat, Color(0xFF8A5CF6), RailGroup.Chats,
        connectCode = Feature.Yes("https://www.messenger.com/t/<id or username>"), connectScan = Feature.Yes("m.me, messenger.com/t, facebook.com/profile.php?id="),
        callApp = Feature.Yes("https://www.messenger.com/t/<id or username>"),
        liveLocation = startOnly("Messenger"), receiptNote = "Marks end-to-end encrypted chats read when you send in them.", stories = Feature.Yes("Stories from the linked account"), presence = Presence.Passive("Active status from the existing connection"), presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("the chat's theme, bubble colour, quick reaction and nicknames"), incomingCalls = Feature.No("Messenger's call events are seen only after a call is missed or ends")),
    NetworkSpec("instagram", "Instagram", NetworkKind.Chat, Color(0xFFD62976), RailGroup.Social,
        connectCode = Feature.Yes("https://www.instagram.com/<username>"), connectScan = Feature.Yes("instagram.com/<username>"),
        callApp = viaChat("https://ig.me/m/<username>"),
        liveLocation = startOnly("Instagram"), receiptNote = "Marks the chat read whenever you send anything in it.", stories = Feature.Yes("Stories from the linked account"), presence = NoPresence, presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("nicknames set in the chat")),
    NetworkSpec("telegram", "Telegram", NetworkKind.Chat, Color(0xFF2AABEE), RailGroup.Chats,
        connectCode = Feature.Yes("https://t.me/<username>, https://t.me/+<number>"), connectScan = Feature.Yes("t.me, tg://resolve"),
        callApp = Feature.Yes("https://t.me/<username>, tg://openmessage?user_id="),
        liveLocation = Feature.Yes("the core reads Telegram's live location edits"), receiptNote = "Shows you online and your last seen while mux is connected.", stories = Feature.Yes("Stories from the linked account’s contacts"), presence = Presence.Passive("Online status from the existing session"), presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("custom and premium emoji, and chat themes"), incomingCalls = Feature.Yes("Answer opens the caller's chat in Telegram, else the chat in mux")),
    NetworkSpec("gmessages", "Messages", NetworkKind.Chat, Color(0xFF1A73E8), RailGroup.Chats,
        connectCode = Feature.No("reached by phone number: the phone chip is its code"),
        connectScan = Feature.No("phone numbers (tel:, sms:) offer Message on Messages"),
        callApp = Feature.No("its numbers are already the Phone options"),
        liveLocation = NoLive, receiptNote = "Reads go only through receipts, so every mode covers it.", presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("imessage", "iMessage", NetworkKind.Chat, Color(0xFF318CE7), RailGroup.Chats,
        connectCode = Feature.No("start chats in Messages"),
        connectScan = Feature.No("start chats in Messages"),
        callApp = Feature.No("the local Messages source reads history"),
        liveLocation = NoLive, receiptNote = "Mux reads local history without sending receipts.", presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("androidsms", "Phone SMS", NetworkKind.Chat, Color(0xFF3F7E7A), RailGroup.Chats,
        connectCode = Feature.No("the correspondent’s number is its phone chip"),
        connectScan = Feature.No("SMS addresses are phone numbers"),
        callApp = Feature.No("numbers use the existing Phone options"),
        liveLocation = NoLive, receiptNote = "Phone SMS reads local copies and sends no receipts.", presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("muxai", MuxAIName, NetworkKind.Chat, MuxTeal, RailGroup.Chats,
        connectCode = Feature.No("the assistant has no profile link"),
        connectScan = Feature.No("the mux assistant has no code to scan"),
        callApp = Feature.No("there is nothing to call"),
        liveLocation = NoLive,
        receiptNote = "The mux assistant sends your messages, the files, photos and locations you attach, and the data its tools read to the provider of the account you pick. It sends no receipts.",
        presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("steam", "Steam", NetworkKind.Chat, Color(0xFF1B75B9), RailGroup.Chats,
        connectCode = Feature.No("Steam supplies a Friends directory without publishing profile codes"),
        connectScan = Feature.No("Steam sign-in uses a separate Steam Guard QR code"),
        callApp = Feature.No("this connector supports text only"),
        liveLocation = NoLive, receiptNote = "Steam can show your account activity while connected. Friends’ supplied activity appears on their profiles.", presence = Presence.Passive("Friends’ online state"), presenceBroadcast = NoOwnPresence),
    NetworkSpec("signal", "Signal", NetworkKind.Chat, Color(0xFF3A76F0), RailGroup.Chats,
        connectCode = Feature.Yes("https://signal.me/#eu/… username link, else https://signal.me/#p/<number>"),
        connectScan = Feature.Yes("signal.me/#p/, signal.me/#eu/"),
        callApp = Feature.Yes("https://signal.me/#p/<number>"),
        liveLocation = NoLive, receiptNote = "Marks the chat read whenever you send anything in it.", stories = Feature.Yes("Linked-device personal and group stories"), presence = NoPresence, presenceBroadcast = NoOwnPresence, incomingCalls = Feature.Yes("Answer opens Signal, else the chat in mux")),
    NetworkSpec("linkedin", "LinkedIn", NetworkKind.Chat, Color(0xFF0A66C2), RailGroup.Social,
        connectCode = Feature.Yes("https://www.linkedin.com/in/<slug>?fromQR=1"), connectScan = Feature.Yes("linkedin.com/in/<slug>"),
        callApp = Feature.No("LinkedIn messaging has no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("slack", "Slack", NetworkKind.Chat, Color(0xFF611F69), RailGroup.Chats,
        connectCode = Feature.No("Slack has no profile link that works outside a workspace (views.md \"Connect\")"),
        connectScan = Feature.No("no profile link outside a workspace"),
        callApp = viaChat("slack://user?team=<team>&id=<user>, the DM with its huddle button"), liveLocation = NoLive, receiptNote = FollowsMode,
        realtimeCustomStatus = Feature.Yes("workspace RTM status for one-to-one DM peers"), presence = NoPresence, presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("workspace custom emoji in text and reactions, and workspace icons on channels and group chats")),
    NetworkSpec("reddit", "Reddit", NetworkKind.Chat, Color(0xFFFF4500), RailGroup.Social,
        connectCode = Feature.Yes("https://www.reddit.com/user/<username>"), connectScan = Feature.Yes("reddit.com/user/, reddit.com/u/"),
        callApp = Feature.No("Reddit chat has no calls"),
        liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("matrix", "Matrix", NetworkKind.Chat, Color(0xFF000000), RailGroup.Chats,
        connectCode = Feature.Yes("https://matrix.to/#/<Matrix ID>"), connectScan = Feature.Yes("matrix.to/#/@…, matrix:u/…"),
        callApp = viaChat("https://matrix.to/#/<Matrix ID>"),
        liveLocation = Feature.Yes("MSC3489 beacons, read by mux's Matrix connector"), receiptNote = "Reads go only through receipts, so every mode covers it.", presence = Presence.Passive("Online status from sync, which keeps you offline"), presenceBroadcast = NoOwnPresence, incomingCalls = Feature.Yes("Answer opens the chat in mux; a Matrix client answers")),
    NetworkSpec("discord", "Discord", NetworkKind.Chat, Color(0xFF5865F2), RailGroup.Chats,
        connectCode = Feature.Yes("https://discord.com/users/<id>"), connectScan = Feature.Yes("discord.com/users/<id>, discord.gg invites"),
        callApp = viaChat("the 1:1 chat's Open in app link, discord.com/channels/@me/<id>"), liveLocation = NoLive, receiptNote = FollowsMode,
        gatewayFriendStatus = true, presence = Presence.Passive("Friends’ online status from the gateway"), presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("server emoji, server nicknames and avatars, and server icons on channels"), incomingCalls = Feature.Yes("Answer opens Discord, else the chat in mux")),
    NetworkSpec("x", "X", NetworkKind.Chat, Color(0xFF14171A), RailGroup.Social,
        connectCode = Feature.Yes("https://x.com/<username>, https://x.com/intent/user?user_id=<id>"),
        connectScan = Feature.Yes("x.com, twitter.com, x.com/intent/user"),
        callApp = viaChat("the 1:1 chat's Open in app link, x.com/messages/<id>"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("irc", "IRC", NetworkKind.Chat, Color(0xFF00897B), RailGroup.Chats,
        connectCode = Feature.No("a nick belongs to one server and anyone can take it once it is free (irc.md)"),
        connectScan = Feature.No("no profile links"),
        callApp = Feature.No("IRC has no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("line", "LINE", NetworkKind.Chat, Color(0xFF00C300), RailGroup.Chats,
        connectCode = Feature.No("LINE's add-friend link needs the LINE ID, which the connector doesn't know (chat-networks.md \"LINE\")"),
        connectScan = Feature.No("line.me links name a LINE ID, which no identity carries"),
        callApp = Feature.No("LINE's link to a friend needs the LINE ID, which the connector doesn't know"),
        liveLocation = NoLive, receiptNote = FollowsMode, profileAboutRefreshLabel = "LINE status", presence = NoPresence, presenceBroadcast = NoOwnPresence,
        chatCustomization = Feature.Yes("reaction images and stickers")),
    NetworkSpec("googlechat", "Google Chat", NetworkKind.Chat, Color(0xFF34A853), RailGroup.Chats,
        connectCode = Feature.Yes("the account's Google email as a bare address, \"Start a chat with me in Google Chat\": Google documents no link that opens a chat by email"),
        connectScan = Feature.No("no profile links; a scanned email offers Message on Google Chat instead (emailChatNetworks)"),
        callApp = Feature.No("no link to a person's chat: Google Chat's needs the space ID of a DM that may not exist"),
        liveLocation = NoLive, receiptNote = "May show you active while mux is connected, and may mark a chat read when you post in it.", presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("xmpp", "XMPP", NetworkKind.Chat, Color(0xFF002B5C), RailGroup.Chats,
        connectCode = Feature.Yes("xmpp:<bare JID>"),
        connectScan = Feature.Yes("xmpp:<bare JID>"),
        callApp = Feature.No("the XMPP connector has no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = Presence.RequiresOwnBroadcast("Roster contacts while you are available on XMPP"), presenceBroadcast = Feature.Yes("Outside Incognito you show as available on XMPP, also while mux is in the background; XMPP delivers messages only then. Incognito keeps you offline there.")),
    NetworkSpec("bonjour", "Bonjour", NetworkKind.Nearby, Color(0xFFF57C00), RailGroup.Nearby,
        connectCode = Feature.No("its names are local to the Wi-Fi (views.md \"Connect\")"),
        connectScan = Feature.No("no links"),
        callApp = Feature.No("no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("bitchat", "Bitchat", NetworkKind.Nearby, Color(0xFF2FB872), RailGroup.Nearby,
        connectCode = Feature.Yes("bitchat://verify?… signed verification code"), connectScan = Feature.Yes("bitchat://verify"),
        callApp = Feature.No("no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("localsend", "LocalSend", NetworkKind.Nearby, Color(0xFF008080), RailGroup.Nearby,
        connectCode = Feature.No("devices find each other on the Wi-Fi; there is no address to share"),
        connectScan = Feature.No("no links"),
        callApp = Feature.No("file sharing, no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("kdeconnect", "KDE Connect", NetworkKind.Nearby, Color(0xFF1D99F3), RailGroup.Nearby,
        connectCode = Feature.No("pairs with the user's own computers on the Wi-Fi"),
        connectScan = Feature.No("no links"),
        callApp = Feature.No("no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec(ArrivalsNetwork, "Quick Share", NetworkKind.Nearby, Color(0xFF1E88E5), RailGroup.Nearby,
        connectCode = Feature.No("arrivals only; mux sends nothing by Quick Share (nearby-share.md)"),
        connectScan = Feature.No("no links"),
        callApp = Feature.No("no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    // Google Photos Takeout exports: no chats, no sign-in kept, only the photo index (google-photos.md).
    NetworkSpec("gphotos", "Google Photos", NetworkKind.Photos, Color(0xFFFBBC04), RailGroup.Chats,
        connectCode = Feature.No("names from photos, no account to connect to"),
        connectScan = Feature.No("no links"),
        callApp = Feature.No("no calls"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("macphotos", "Apple Photos", NetworkKind.Photos, Color(0xFF8664CF), RailGroup.Chats,
        connectCode = Feature.No("authorization uses the macOS Photos permission"),
        connectScan = Feature.No("the local library has no account links"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = "A local library does not send receipts.", presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("gmail", "Gmail", NetworkKind.Email, Color(0xFFD93025), RailGroup.Email,
        connectCode = Feature.No("the address is its own email chip"), connectScan = Feature.No("mailto: reads as an email address"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("outlook", "Outlook", NetworkKind.Email, Color(0xFF0078D4), RailGroup.Email,
        connectCode = Feature.No("the address is its own email chip"), connectScan = Feature.No("mailto: reads as an email address"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("imap", "IMAP", NetworkKind.Email, Color(0xFFEA4335), RailGroup.Email,
        connectCode = Feature.No("the address is its own email chip"), connectScan = Feature.No("mailto: reads as an email address"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("pop3", "POP3", NetworkKind.Email, Color(0xFF547756), RailGroup.Email,
        connectCode = Feature.No("the address is its own email chip"), connectScan = Feature.No("mailto: reads as an email address"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec("github", "GitHub", NetworkKind.Code, Color(0xFF181717), RailGroup.GitHub,
        connectCode = Feature.Yes("https://github.com/<login>"), connectScan = Feature.Yes("github.com/<login>"),
        callApp = NotAChat, liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
    NetworkSpec(PhoneNetwork, "Phone", NetworkKind.Phone, Color(0xFF34A853), RailGroup.Phone,
        connectCode = Feature.No("the number is its own phone chip"), connectScan = Feature.No("tel: reads as a phone number"),
        callApp = Feature.No("its numbers are the Phone options"), liveLocation = NoLive, receiptNote = FollowsMode, presence = NoPresence, presenceBroadcast = NoOwnPresence),
)

/** The networks by ID. */
val NetworkSpecsById: Map<String, NetworkSpec> = NetworkSpecs.associateBy { it.id }

/** A network's row, or null for a source that is not a network (contacts, calendars, Tracking). */
fun networkSpec(network: String): NetworkSpec? = NetworkSpecsById[network]

/** The name of a source that is not a network, or null. */
fun sourceLabel(source: String): String? = when (source) {
    "androidcontacts", "maccontacts", "qrcontacts" -> "Contacts"
    // The names people were given in Google Photos, from a Takeout export (people.md).
    "gphotos" -> "Google Photos"
    "fbexport" -> "Facebook"
    "igexport" -> "Instagram"
    "linkedinexport" -> "LinkedIn"
    // The details read from a sender's email signatures (people.md "Email signatures").
    "emailsig" -> "Email signature"
    TrackingNetwork -> "Tracking"
    "androidcalendar", "maccalendar", "gcal" -> "Calendar"
    else -> null
}
