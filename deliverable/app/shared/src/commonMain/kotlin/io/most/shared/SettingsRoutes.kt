package io.most.shared

// The shape of Settings (views.md "Settings"): its groups, the pages under them, every row with
// where it leads, the route table that deep links use, and the search over all of it. Pure data and
// functions, so the shape is tested without drawing anything.

/**
 * A page of Settings. A page with a [screen] is that existing screen; the others are built in
 * SettingsScreen.kt. [parent] is the group a sub-page sits under; a group has none.
 */
enum class SettingsSection(
    val key: String,
    val title: String,
    val summary: String,
    val screen: Screen? = null,
    val parent: String? = null,
) {
    Accounts("accounts", "Accounts", "Networks, sign-ins, sync, history and calendars", Screen.Accounts),
    MuxAI("mux-ai", "Mux AI", "Accounts, models, approvals, rules and schedules"),
    McpServer("mcp-server", "MCP server", "Client access, authorization requests and activity", Screen.McpServer),
    Notifications("notifications", "Notifications", "Android permission, live updates, quiet hours, profiles, accounts, requests, codes and Graph"),
    Messaging("messaging", "Messaging", "Scheduled, broadcasts, drafts, suggested replies, voice and translation, labels"),
    /** People and contacts: merging, Search everyone, and the contact sources (its key is "people"). */
    Contacts("people", "People & contacts", "Merge suggestions, Search everyone, phone contacts and each account's directory"),
    Profiles("profiles", "Profiles", "Work, Personal and other slices of the hub, and what each notifies", Screen.Profiles),
    Graph("graph", "Graph", "What Graph may read, your city and calendar feeds", Screen.GraphSettings),
    Storage("storage", "Storage", "Local usage, map tiles and link-preview cache"),
    Tracking("tracking", "Tracking", "Deliveries and flights found in your mail and texts, and their services"),
    Privacy("privacy", "Privacy & security", "Incognito, screen sharing, links, remote images and sender logos"),
    Battery("battery", "Battery & background", "How often mux wakes the phone, background features and system checks"),
    Appearance("appearance", "Appearance", "Colour or one-colour network icons"),
    Developer("developer", "Developer", "Experimental features and logs"),
    About("about", "About", "Version, licence, source code and open-source licences"),

    // Sub-pages: reached from a row of their group.
    Logs("logs", "Logs", "App and network logs and the debug level", Screen.Logs, parent = "developer"),
    /** The on-device health recorder (diagnostics.md); the "diagnostics" route stays the Logs alias. */
    Performance("app-health", "Performance & battery", "Slow calls and frames, crashes, reconnects and battery drain", parent = "developer"),
    AccountsGlobal("account-global-settings", "Global settings", "Inbox sync and default chat history", parent = "accounts"),
    Codes("codes", "One-time codes", "Copying codes, what is never a code, and recent detections", parent = "notifications"),
    Replies("replies", "Suggested replies", "Smart replies in chats and notifications, learned on this device", parent = "messaging"),
    GooglePhotos("google-photos", "Google Photos", "Takeout exports: names, places and dates for merges and Graph", parent = "accounts"),
    /** The user's own identities and the "Is this you?" candidates (people.md "Marking yourself"). */
    MyAddresses("my-addresses", "My addresses", "Your own addresses and aliases, and ones that look like yours", parent = "people"),
    /** People the user hid or blocked in mux (people.md "Hiding, blocking and forgetting"). */
    HiddenPeople("hidden-people", "Hidden and blocked", "People you hid or blocked in mux, to undo", parent = "people"),
    /** The graph history pass's progress and controls (directory.md "History pass"). */
    GraphHistory("graph-history", "Graph history", "Who was in your past chats and email, read slowly into the graph", parent = "people"),
    ;

    val parentSection: SettingsSection? get() = parent?.let { p -> entries.first { it.key == p } }

    /** "Notifications › One-time codes": where the page is, for search results and shortcut notes. */
    val path: String get() = parentSection?.let { "${it.title} › $title" } ?: title

    /** Where opening the page leads: its own screen, or the page built by Settings. */
    val target: SettingsTarget get() = if (screen != null) SettingsTarget.Open(screen) else SettingsTarget.Page(this)

    companion object {
        fun byKey(key: String): SettingsSection? = entries.firstOrNull { it.key == key }
    }
}

/** The groups on the Settings list, in order. */
val SettingsGroups: List<SettingsSection> = listOf(
    SettingsSection.Accounts,
    SettingsSection.MuxAI,
    SettingsSection.McpServer,
    SettingsSection.Notifications,
    SettingsSection.Messaging,
    SettingsSection.Contacts,
    SettingsSection.Profiles,
    SettingsSection.Graph,
    SettingsSection.Storage,
    SettingsSection.Tracking,
    SettingsSection.Privacy,
    SettingsSection.Battery,
    SettingsSection.Appearance,
    SettingsSection.Developer,
    SettingsSection.About,
)

/** Where a Settings row, search result or deep link leads. */
sealed interface SettingsTarget {
    /** A page built by Settings. */
    data class Page(val section: SettingsSection) : SettingsTarget

    /** An existing screen of the app. */
    data class Open(val screen: Screen) : SettingsTarget

    /** The hub on the rail's Drafts entry (views.md "Drafts"). */
    data object HubDrafts : SettingsTarget

    /** The hub on the rail’s Send later entry. */
    data object HubScheduled : SettingsTarget
}

/** The screen a target pushes, if its destination is a screen. */
fun SettingsTarget.screen(): Screen? = when (this) {
    is SettingsTarget.Page -> section.screen ?: Screen.SettingsPage(section)
    is SettingsTarget.Open -> screen
    SettingsTarget.HubDrafts, SettingsTarget.HubScheduled -> null
}

fun SettingsTarget.hubChannel(): RailChannel? = when (this) {
    SettingsTarget.HubDrafts -> DraftsChannel
    SettingsTarget.HubScheduled -> ScheduledChannel
    else -> null
}

/**
 * The title the destination shows in its top bar. A row that is not a shortcut carries exactly this
 * label, so a row never leads somewhere its name does not say.
 */
fun SettingsTarget.title(): String? = when (this) {
    is SettingsTarget.Page -> section.title
    SettingsTarget.HubDrafts -> "Drafts"
    SettingsTarget.HubScheduled -> ScheduledChannel.label
    is SettingsTarget.Open -> when (val s = screen) {
        is Screen.SettingsPage -> s.section.title
        Screen.Accounts -> "Accounts"
        Screen.McpServer -> "MCP server"
        Screen.Profiles -> "Profiles"
        Screen.GraphSettings -> "Graph"
        Screen.Logs -> "Logs"
        Screen.Broadcasts -> "Broadcasts"
        Screen.Labels -> "Labels"
        Screen.VoiceSettings -> "Voice and translation"
        Screen.TalkSettings -> "Talk mode"
        Screen.People -> "Merge suggestions"
        Screen.PeopleDirectory -> "Search everyone"
        Screen.Licences -> "Open-source licences"
        is Screen.LicenceText -> if (s.component < 0) "Licence" else null
        else -> null
    }
}

/** Where the destination is in Settings, for a shortcut's note ("Messaging › Suggested replies"). */
fun SettingsTarget.path(): String? = when (this) {
    is SettingsTarget.Page -> section.path
    else -> SettingsItems.firstOrNull { it.target == this && it.shortcutTo == null }?.let { settingsPath(it) }
}

/**
 * One row of Settings. [page] is the page it is on (null: the Settings list itself). [target] is
 * where tapping it leads; null for a control on the page itself (a switch, a value). A [shortcutTo]
 * row is a labelled shortcut to a setting whose home is elsewhere: it names that place.
 */
data class SettingsItem(
    val key: String,
    val label: String,
    val page: SettingsSection?,
    val target: SettingsTarget? = null,
    val keywords: List<String> = emptyList(),
    val shortcutTo: String? = null,
)

/** The path of the page a row is on, then the row: "Notifications › Quiet hours". */
fun settingsPath(item: SettingsItem): String = item.page?.let { "${it.path} › ${item.label}" } ?: item.label

/** Where opening a row (or its search result) leads: its own target, or the page it is on. */
fun SettingsItem.destination(): SettingsTarget = target ?: page?.target ?: SettingsTarget.Page(SettingsSection.Notifications)

private fun si(
    key: String, label: String, page: SettingsSection?, target: SettingsTarget? = null,
    keywords: String = "", shortcutTo: String? = null,
) = SettingsItem(key, label, page, target, keywords.split(',').map { it.trim() }.filter { it.isNotEmpty() }, shortcutTo)

private val onNotifications = SettingsSection.Notifications
private val onMessaging = SettingsSection.Messaging
private val onPeople = SettingsSection.Contacts
private val onPrivacy = SettingsSection.Privacy
private val onBattery = SettingsSection.Battery

/** Every row of Settings, group rows first, with the words a search finds it by. */
val SettingsItems: List<SettingsItem> = SettingsGroups.map { s ->
    SettingsItem(s.key, s.title, null, s.target, groupKeywords[s].orEmpty())
} + listOf(
    // Accounts.
    si("account-global-settings", "Global settings", SettingsSection.Accounts, SettingsSection.AccountsGlobal.target,
        keywords = "older chat history, default history, github inbox sync, account sync, sync now, backfill"),
    // Notifications.
    si("notification-permission", "Android notification settings", onNotifications,
        keywords = "permission, allow notifications, blocked, system, full screen, calls, lock screen, sound, importance, channel"),
    si("live-updates", "Live updates", onNotifications,
        keywords = "ongoing, now bar, status bar chip, promoted, live notifications, delivery, parcel, flight, gate, ride, uber"),
    si("quiet-hours", "Quiet hours", onNotifications, keywords = "do not disturb, night, silent, summarised, sleep"),
    si("profile-notifications", "Profile notifications", onNotifications, keywords = "profile, schedule, business hours, mute for, silent, work"),
    si("account-notifications", "Account notifications", onNotifications,
        keywords = "mute, network, account, whatsapp, telegram, signal, email, sms, sound and importance"),
    si("event-reminders", "Event reminders", onNotifications, keywords = "calendar, meeting, zoom, reminder"),
    si("missed-calls", "Missed calls", onNotifications, keywords = "call history, dialer, phone"),
    si("github-team-mentions", "GitHub team mentions", onNotifications,
        keywords = "github, team, teams, organisation, organization, org, mention, team mention, noisy, ignore, silence"),
    si("incoming-calls", "Incoming calls", onNotifications,
        keywords = "ringing, ring, ringtone, call alert, full screen, whatsapp call, messenger call, telegram call, signal call"),
    si("requests", "Requests", onNotifications, keywords = "message requests, friend requests, invitations, new requests"),
    si("codes", "One-time codes", onNotifications, SettingsTarget.Page(SettingsSection.Codes),
        keywords = "otp, verification code, 2fa, sms code, login code, copy code"),
    si("birthdays", "Birthdays", onNotifications, keywords = "graph, birthday reminder"),
    si("in-town", "Someone in town", onNotifications, keywords = "graph, visit, travel, city, trip"),
    si("replies-in-notifications", "Suggested replies in notifications", onNotifications, SettingsTarget.Page(SettingsSection.Replies),
        keywords = "smart reply, reply action, quick reply", shortcutTo = SettingsSection.Replies.path),
    // One-time codes.
    si("auto-copy", "Copy codes automatically", SettingsSection.Codes, keywords = "clipboard, paste, otp"),
    si("not-a-code", "Never a code from", SettingsSection.Codes, keywords = "rules, block sender, not a code"),
    si("recent-codes", "Recent detections", SettingsSection.Codes, keywords = "history, otp, why"),
    // Messaging.
    si("scheduled", ScheduledChannel.label, onMessaging, SettingsTarget.HubScheduled, keywords = "scheduled, schedule, pending, outbox"),
    si("broadcasts", "Broadcasts", onMessaging, SettingsTarget.Open(Screen.Broadcasts), keywords = "mass message, many people, bulk"),
    si("drafts", "Drafts", onMessaging, SettingsTarget.HubDrafts, keywords = "unsent"),
    si("replies", "Suggested replies", onMessaging, SettingsTarget.Page(SettingsSection.Replies),
        keywords = "smart reply, learned replies, chips, pinned replies, confidence"),
    si("voice", "Voice and translation", onMessaging, SettingsTarget.Open(Screen.VoiceSettings),
        keywords = "language, translate, translation, transcribe, voice notes, speech, whisper, model, mongolian, gemini"),
    si("talk", "Talk mode", onMessaging, SettingsTarget.Open(Screen.TalkSettings),
        keywords = "hands-free, push to talk, speak replies, text to speech, tts, floating mux button, friends' voices, voice clone"),
    si("labels", "Labels", onMessaging, SettingsTarget.Open(Screen.Labels), keywords = "tag, colour, color, rename"),
    // Suggested replies.
    si("system-replies", "System suggestions in notifications", SettingsSection.Replies, keywords = "smart reply, android"),
    si("learned-replies", "Learned suggestions", SettingsSection.Replies,
        keywords = "confidence, rebuild, clear, half-life, candidates, pinned"),
    // People & contacts.
    si("merge", "Merge suggestions", onPeople, SettingsTarget.Open(Screen.People), keywords = "duplicates, merge, combine, same person"),
    si("search-everyone", "Search everyone", onPeople, SettingsTarget.Open(Screen.PeopleDirectory),
        keywords = "directory, find people, all people, browse"),
    si("my-addresses", "My addresses", onPeople, SettingsTarget.Page(SettingsSection.MyAddresses),
        keywords = "me, myself, this is me, alias, aliases, my email, own address, forwarding, is this you"),
    si("hidden-people", "Hidden and blocked", onPeople, SettingsTarget.Page(SettingsSection.HiddenPeople),
        keywords = "hide, hidden, block, blocked, unblock, unhide, forget, stranger"),
    si("graph-history", "Graph history", onPeople, SettingsTarget.Page(SettingsSection.GraphHistory),
        keywords = "history pass, past chats, old email, backfill, build graph history, pause, resume, rosters, correspondents"),
    si("phone-contacts", "Phone contacts", onPeople, keywords = "address book, google contacts"),
    si("search-networks", "Search networks while typing", onPeople, keywords = "live search, directory"),
    si("contact-directories", "Each account's directory", onPeople,
        keywords = "contacts sync, linkedin, messenger"),
    si("gphotos", "Google Photos", SettingsSection.Accounts, SettingsTarget.Page(SettingsSection.GooglePhotos),
        keywords = "takeout, export, photos, faces, people, import, download"),
    si("linkedin-import", "LinkedIn Import", SettingsSection.Accounts, keywords = "connections, csv, zip, archive"),
    si("messenger-import", "Messenger Import", SettingsSection.Accounts, keywords = "facebook, friends, json, zip, archive"),
    si("instagram-import", "Instagram Import", SettingsSection.Accounts, keywords = "followers, following, json, zip, archive"),
    si("gphotos-wifi", "Wi-Fi only", SettingsSection.GooglePhotos, keywords = "metered, mobile data, takeout download"),
    si("gphotos-forget", "Forget Google Photos data", SettingsSection.GooglePhotos, keywords = "delete, takeout"),
    // Graph's own screen.
    si("graph-sources", "What Graph reads", SettingsSection.Graph, keywords = "sources, forget, permissions, find exact addresses on the map, geocode"),
    si("your-city", "Your city", SettingsSection.Graph, keywords = "location, home, map"),
    si("calendar-feeds", "Calendar feeds", SettingsSection.Graph, keywords = "ics, ical, subscribe"),
    si("graph-hidden", "Hidden from Graph", SettingsSection.Graph, keywords = "show again, hide"),
    // Tracking.
    si("track-deliveries", "Track deliveries and flights", SettingsSection.Tracking,
        keywords = "parcel, package, shipment, flight, travel, order, api key, services, lookback"),
    // Privacy & security.
    si("incognito", "Incognito", onPrivacy, keywords = "read receipts, typing, invisible, send receipts now, seen, private stories, always view stories in incognito"),
    si("keep-deleted-messages", "Keep deleted messages", onPrivacy, keywords = "deleted, redaction, revoke, unsend"),
    si("links", "Links", onPrivacy, keywords = "safe browsing, suspicious, warn, browser, redirect, unwrap, phishing"),
    si("hide-screen-sharing", "Hide mux from screen sharing", onPrivacy,
        keywords = "screen share, screen recording, cast, projection, sensitive, recents, privacy screen"),
    si("block-screenshots", "Also block screenshots", onPrivacy, keywords = "screenshot, flag secure, screen recording"),
    si("remote-images", "Remote images", onPrivacy, keywords = "email pictures, tracking pixels"),
    si("product-pictures", "Product pictures from shop emails", onPrivacy, keywords = "order, parcel, chat picture, shopping, images"),
    si("sender-logos", "Sender logos", onPrivacy, keywords = "bimi, favicon, website icons, brand"),
    si("codes-privacy", "One-time codes", onPrivacy, SettingsTarget.Page(SettingsSection.Codes),
        keywords = "otp, copy, clipboard", shortcutTo = SettingsSection.Codes.path),
    si("bitchat-identity", "Bitchat nickname and identity", onPrivacy, keywords = "bluetooth, mesh"),
    si("localsend-visibility", "LocalSend name and visibility", onPrivacy, keywords = "nearby, files"),
    // Battery & background.
    si("wake-ups", "Wake-ups", onBattery, keywords = "instant, balanced, battery saver, interval, polling"),
    si("night", "Night", onBattery, keywords = "sleep, overnight"),
    si("background-features", "Background features", onBattery, keywords = "what runs, how often"),
    si("wake-history", "Wake history", onBattery, keywords = "wakes, sparkline"),
    si("background-checks", "Background checks", onBattery,
        keywords = "unrestricted, doze, samsung, sleeping apps, permissions, data saver, battery optimisation"),
    // Appearance.
    si("colour-icons", "Colour network icons", SettingsSection.Appearance, keywords = "color, logos, monochrome, theme, icons"),
    // Developer. Experimental switches are shown only within the page.
    si("logs", "Logs", SettingsSection.Developer, SettingsSection.Logs.target, keywords = "diagnostics, debug, troubleshooting"),
    si("debug-level", "Debug level", SettingsSection.Logs, keywords = "verbose, diagnostics, troubleshoot"),
    si("app-health", "Performance & battery", SettingsSection.Developer, SettingsTarget.Page(SettingsSection.Performance),
        keywords = "health, performance, jank, slow, crash, anr, battery drain, reconnects"),
    // About.
    si("version", "Version", SettingsSection.About, keywords = "build, commit"),
    si("licence", "Licence", SettingsSection.About, SettingsTarget.Open(Screen.LicenceText(-1)), keywords = "agpl, gnu, license"),
    si("source-code", "Source code on GitHub", SettingsSection.About, keywords = "github, repository"),
    si("report-issue", "Report an issue", SettingsSection.About, keywords = "bug, feedback"),
    si("open-source", "Open-source licences", SettingsSection.About, SettingsTarget.Open(Screen.Licences),
        keywords = "third-party, components, license, notice"),
)

private val groupKeywords: Map<SettingsSection, List<String>>
    get() = mapOf(
        SettingsSection.Accounts to listOf("networks", "sign in", "login", "add account", "reconnect", "calendar", "call history", "bitchat", "localsend", "kde connect"),
        SettingsSection.MuxAI to listOf("mux assistant", "models", "approvals", "rules", "follow-ups"),
        SettingsSection.McpServer to listOf("clients", "authorization", "oauth", "audit", "activity log"),
        SettingsSection.Notifications to listOf("alerts", "sound", "mute"),
        SettingsSection.Messaging to listOf("send", "compose"),
        SettingsSection.Contacts to listOf("contacts", "people"),
        SettingsSection.Profiles to listOf("work", "personal", "edit profiles"),
        SettingsSection.Graph to listOf("moments", "map"),
        SettingsSection.Tracking to listOf("deliveries", "flights", "parcels"),
        SettingsSection.Privacy to listOf("security"),
        SettingsSection.Battery to listOf("background", "power", "wake"),
        SettingsSection.Appearance to listOf("look", "theme"),
        SettingsSection.Storage to listOf("disk", "cache", "purge", "space", "size", "quota", "tiles", "previews", "backup", "portable", "history"),
        SettingsSection.Developer to listOf("experimental", "diagnostics", "debug"),
        SettingsSection.About to listOf("version", "licences"),
    )

/** A row by its key. */
fun settingsItem(key: String): SettingsItem = SettingsItems.first { it.key == key }

/**
 * The route table: every key a link elsewhere in the app (or a notification) may use for a place in
 * Settings, and where it lands. Old names stay as aliases, so links written before a page moved
 * still work.
 */
val SettingsRoutes: Map<String, SettingsTarget> = buildMap {
    for (s in SettingsSection.entries) put(s.key, s.target)
    for (i in SettingsItems) if (i.key !in this) put(i.key, i.destination())
    // Aliases: earlier section names and the words other features link by.
    put("contacts", SettingsSection.Contacts.target)
    put("language", SettingsTarget.Open(Screen.VoiceSettings))
    put("diagnostics", SettingsSection.Logs.target)
    put("one-time-codes", SettingsTarget.Page(SettingsSection.Codes))
    put("suggested-replies", SettingsTarget.Page(SettingsSection.Replies))
    put("background", SettingsTarget.Page(SettingsSection.Battery))
}

/** Where a route key leads, or null for an unknown key. */
fun settingsRoute(key: String): SettingsTarget? = SettingsRoutes[key.trim().lowercase()]

/** The screen a route key opens; an unknown key opens Settings itself. */
fun settingsRouteScreen(key: String): Screen = settingsRoute(key)?.screen() ?: Screen.Settings

/**
 * Settings search: every row whose label, keywords or page match all the words of [query], best
 * first (a label that starts with the query, then a label that holds it, then the rest).
 */
fun searchSettings(query: String): List<SettingsItem> {
    val words = query.trim().lowercase().split(Regex("\\s+")).filter { it.isNotEmpty() }
    if (words.isEmpty()) return emptyList()
    val q = words.joinToString(" ")
    fun haystack(i: SettingsItem) = (listOf(i.label, i.page?.path.orEmpty()) + i.keywords).joinToString(" | ").lowercase()
    return SettingsItems.filter { i -> val h = haystack(i); words.all { it in h } }
        .sortedBy { i ->
            val l = i.label.lowercase()
            when {
                l.startsWith(q) -> 0
                q in l -> 1
                i.keywords.any { it.lowercase().startsWith(q) } -> 2
                else -> 3
            }
        }
}
