package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.VerticalDivider
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

/** Where a Settings page's rows lead; the app wires each to its screen. */
class SettingsNav(
    val open: (Screen) -> Unit,
    val openHubRail: (RailChannel) -> Unit,
)

/** Follows a row, search result or route to its destination. */
fun SettingsNav.go(target: SettingsTarget) {
    val screen = target.screen()
    if (screen != null) open(screen) else target.hubChannel()?.let(openHubRail)
}

/**
 * Settings (views.md "Settings"): a search field over a list of groups on a phone; on a wide window
 * the list on the left with the selected page beside it. [embed] draws an existing screen inside the
 * wide layout.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen(
    api: Api,
    nav: SettingsNav,
    onBack: () -> Unit,
    embed: @Composable (Screen) -> Unit,
    initial: SettingsSection = SettingsSection.Accounts,
) {
    val profiles = LocalProfiles.current
    val profileId = profiles?.scopeId ?: EverythingProfileId
    val profileReady = profiles?.loaded != false
    var suggestions by remember(api, profileId) { mutableStateOf(0) }
    LaunchedEffect(api, profileId, profileReady) {
        if (!profileReady) return@LaunchedEffect
        suggestions = try { api.suggestionCardCount(profileId) } catch (e: Exception) { e.rethrowCancellation(); 0 }
    }
    val availableGroups = if (platformCapabilities.deviceSources) SettingsGroups else SettingsGroups.filterNot {
        it in setOf(SettingsSection.Storage, SettingsSection.Tracking, SettingsSection.Battery)
    }
    var query by rememberSaveable { mutableStateOf("") }
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val wide = maxWidth >= 600.dp
        var selected by rememberSaveable { mutableStateOf(initial) }
        // A search result: on a wide window a page of Settings opens beside the list; anything else opens on top.
        fun openResult(item: SettingsItem) {
            val target = item.destination()
            val section = when (target) {
                is SettingsTarget.Page -> target.section
                is SettingsTarget.Open -> SettingsGroups.firstOrNull { it.screen == target.screen }
                SettingsTarget.HubDrafts, SettingsTarget.HubScheduled -> null
            }
            if (wide && section != null) { selected = section; query = "" } else nav.go(target)
        }
        @Composable
        fun ListBody(highlight: SettingsSection?) {
            SettingsSearchField(query) { query = it }
            if (query.isBlank()) {
                for (s in availableGroups) {
                    GroupRow(s, if (s == SettingsSection.Contacts && suggestions > 0) suggestionsLine(suggestions) else null,
                        selected = s == highlight, chevron = !wide) {
                        if (wide) selected = s else nav.go(s.target)
                    }
                }
            } else {
                val results = searchSettings(query).filter { result ->
                    val target = result.destination()
                    platformCapabilities.deviceSources ||
                        result.page !in setOf(SettingsSection.Storage, SettingsSection.Tracking, SettingsSection.Battery) &&
                        (target !is SettingsTarget.Page ||
                            target.section !in setOf(SettingsSection.GooglePhotos, SettingsSection.Battery))
                }
                if (results.isEmpty()) {
                    Text("No setting matches “${query.trim()}”.", style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(16.dp))
                }
                for (r in results) SearchResultRow(r) { openResult(r) }
            }
        }
        if (!wide) {
            Scaffold(topBar = {
                TopAppBar(title = { Text("Settings") }, navigationIcon = { BackButton(onBack) })
            }) { padding ->
                Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState())) { ListBody(null) }
            }
        } else {
            Row(Modifier.fillMaxSize()) {
                Column(Modifier.width(300.dp).fillMaxHeight().background(MaterialTheme.colorScheme.surfaceContainer)) {
                    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(4.dp)) {
                        BackButton(onBack)
                        Text("Settings", style = MaterialTheme.typography.titleLarge)
                    }
                    Column(Modifier.verticalScroll(rememberScrollState())) { ListBody(selected.parentSection ?: selected) }
                }
                VerticalDivider()
                Box(Modifier.weight(1f).fillMaxHeight()) {
                    val screen = selected.screen
                    androidx.compose.runtime.key(selected) {
                        if (screen != null) embed(screen) else SettingsPage(api, selected, nav, onBack = onBack, showBack = false)
                    }
                }
            }
        }
    }
}

private fun suggestionsLine(n: Int) = if (n == 1) "1 suggested merge" else "$n suggested merges"

@Composable
private fun BackButton(onBack: () -> Unit) {
    IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) }
}

@Composable
private fun SettingsSearchField(query: String, onChange: (String) -> Unit) {
    SharedSearchField(query, onChange, "Search settings",
        modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp))
}

@Composable
private fun GroupRow(s: SettingsSection, badge: String?, selected: Boolean, chevron: Boolean, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth()
            .background(if (selected) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surface.copy(alpha = 0f))
            .clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(settingsIcon(s), contentDescription = null, modifier = Modifier.size(24.dp), tint = MaterialTheme.colorScheme.primary)
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f)) {
            Text(s.title, fontWeight = FontWeight.Medium)
            Text(s.summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (badge != null) Text(badge, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary)
        }
        if (chevron) Icon(SettingsGlyphs.Chevron, contentDescription = null, modifier = Modifier.size(18.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun SearchResultRow(item: SettingsItem, onClick: () -> Unit) {
    val group = item.page?.let { it.parentSection ?: it } ?: SettingsSection.byKey(item.key)
    Row(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically) {
        if (group != null) Icon(settingsIcon(group), contentDescription = null, modifier = Modifier.size(20.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f)) {
            Text(item.label, fontWeight = FontWeight.Medium)
            Text(item.page?.path ?: "Settings", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

// ---- The row types every Settings page uses (views.md "Settings", "Rows") ----

/** A section header inside a page. */
@Composable
internal fun SettingsHeader(text: String) {
    Text(text, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp))
}

/**
 * A row: a title, at most one line under it, an optional current [value] on the right, and a
 * chevron when it opens another page. [trailing] replaces the chevron (a switch).
 */
@Composable
internal fun SettingsRow(
    title: String,
    summary: String = "",
    onClick: (() -> Unit)? = null,
    value: String? = null,
    icon: ImageVector? = null,
    trailingIcon: ImageVector? = if (onClick != null) SettingsGlyphs.Chevron else null,
    enabled: Boolean = true,
    iconTint: Color = MaterialTheme.colorScheme.onSurfaceVariant,
    trailing: @Composable (() -> Unit)? = null,
) {
    val faded = MaterialTheme.colorScheme.onSurface.copy(alpha = 0.45f)
    Row(
        Modifier.fillMaxWidth().let { if (onClick != null && enabled) it.clickable(onClick = onClick) else it }
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (icon != null) {
            Icon(icon, contentDescription = null, modifier = Modifier.size(22.dp), tint = iconTint)
            Spacer(Modifier.width(16.dp))
        }
        Column(Modifier.weight(1f)) {
            Text(title, color = if (enabled) MaterialTheme.colorScheme.onSurface else faded)
            if (summary.isNotBlank()) {
                Text(summary, style = MaterialTheme.typography.bodySmall,
                    color = if (enabled) MaterialTheme.colorScheme.onSurfaceVariant else faded)
            }
        }
        if (value != null) {
            Text(value, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(start = 8.dp))
        }
        if (trailing != null) trailing()
        else if (trailingIcon != null) Icon(trailingIcon, contentDescription = null, modifier = Modifier.padding(start = 8.dp).size(18.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** A switch row: tapping the row flips the switch unless it has its own [onClick]. */
@Composable
internal fun SettingsSwitchRow(
    title: String,
    summary: String,
    checked: Boolean,
    enabled: Boolean = true,
    onClick: (() -> Unit)? = null,
    onChange: (Boolean) -> Unit,
) {
    SettingsRow(title, summary, onClick = onClick ?: { onChange(!checked) }, enabled = enabled, trailing = {
        Switch(checked = checked, enabled = enabled, onCheckedChange = onChange)
    })
}

/**
 * A row from the route table: its label is the destination's, so it says where it goes. A shortcut
 * to a setting kept elsewhere says where that is under its summary and carries the shortcut icon.
 */
@Composable
internal fun SettingsLinkRow(key: String, nav: SettingsNav, summary: String = "", value: String? = null, enabled: Boolean = true) {
    val item = settingsItem(key)
    val target = item.destination()
    val shortcut = item.shortcutTo
    SettingsRow(
        item.label,
        if (shortcut != null) listOf(summary, "Set in $shortcut").filter { it.isNotBlank() }.joinToString(" · ") else summary,
        onClick = { nav.go(target) }, value = value, enabled = enabled,
        trailingIcon = if (shortcut != null) SettingsGlyphs.Shortcut else SettingsGlyphs.Chevron,
    )
}

/** A page of Settings that is not a single existing screen (views.md "Settings"). */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsPage(api: Api, section: SettingsSection, nav: SettingsNav, onBack: () -> Unit, showBack: Boolean = true) {
    Scaffold(topBar = {
        TopAppBar(title = { Text(section.title) }, navigationIcon = { if (showBack) BackButton(onBack) })
    }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState())) {
            when (section) {
                SettingsSection.AccountsGlobal -> {
                    GitHubInboxSyncControls(api)
                    AccountHistoryControls(api)
                }
                SettingsSection.MuxAI -> MuxAIConfiguration(api)
                SettingsSection.Notifications -> NotificationsPage(api, nav)
                // One-time codes (views.md "One-time codes").
                SettingsSection.Codes -> OneTimeCodesPage(api)
                SettingsSection.Messaging -> MessagingPage(api, nav)
                SettingsSection.Replies -> SuggestedRepliesPage(api)
                SettingsSection.Contacts -> PeopleAndContactsPage(api, nav)
                // Google Photos (google-photos.md "Settings").
                SettingsSection.GooglePhotos -> GooglePhotosPage(api)
                // The user's own identities (people.md "Marking yourself").
                SettingsSection.MyAddresses -> MyAddressesPage(api)
                // Hidden and blocked people (people.md "Hiding, blocking and forgetting").
                SettingsSection.HiddenPeople -> HiddenAndBlockedPage(api) { nav.open(Screen.Profile(it)) }
                // The graph history pass (directory.md "History pass").
                SettingsSection.GraphHistory -> GraphHistoryPage(api)
                // Tracking's settings (tracking.md "What the user sees").
                SettingsSection.Storage -> StorageSettings(
                    onModels = { nav.open(Screen.VoiceSettings) },
                )
                SettingsSection.Tracking -> Box(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) { TrackingSettingsSection(api) }
                SettingsSection.Privacy -> PrivacyPage(api, nav)
                SettingsSection.Battery -> BatteryPage(api, nav)
                SettingsSection.Appearance -> {
                    val scope = rememberCoroutineScope()
                    // One switch between the colour and one-colour network icons (views.md "Network branding").
                    SettingsSwitchRow(settingsItem("colour-icons").label,
                        if (NetworkLogos.colour) "Each network's mark in white on its brand colour" else "Each network's mark in the text colour",
                        NetworkLogos.colour) { want -> scope.launch { NetworkLogos.set(api, want) } }
                }
                SettingsSection.Developer -> DeveloperSettingsRows(api, nav)
                SettingsSection.Performance -> DiagnosticsPage(api)
                SettingsSection.About -> {
                    // Direct Android updates (apps.md "Direct Android updates"); nothing in other editions.
                    AppUpdateRows(
                        row = { title, summary, onClick -> SettingsRow(title, summary, onClick = onClick) },
                        switchRow = { title, summary, checked, onChange -> SettingsSwitchRow(title, summary, checked, onChange = onChange) },
                    )
                    AboutRows(
                        onLicence = { nav.go(settingsItem("licence").destination()) },
                        onOpenSource = { nav.go(settingsItem("open-source").destination()) },
                    ) { title, summary, onClick -> SettingsRow(title, summary, onClick = onClick) }
                }
                // A page that is its own screen never opens here; say where it is instead of a blank page.
                SettingsSection.Accounts, SettingsSection.McpServer, SettingsSection.Profiles, SettingsSection.Graph, SettingsSection.Logs ->
                    SettingsRow(section.title, section.summary, onClick = { nav.go(section.target) })
            }
        }
    }
}

/** Messaging: sending, help with writing and reading, and organising threads. */
@Composable
private fun MessagingPage(api: Api, nav: SettingsNav) {
    var drafts by remember { mutableStateOf<Int?>(null) }
    var replies by remember { mutableStateOf<ReplySettings?>(null) }
    LaunchedEffect(api) {
        drafts = try { api.threads(HubFilter(hasDraft = true)).size } catch (e: Exception) { e.rethrowCancellation(); null }
        replies = try { api.replySettings() } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    SettingsHeader("Sending")
    SettingsLinkRow("scheduled", nav, "Messages waiting to be sent later")
    SettingsLinkRow("broadcasts", nav, "One message to many people, each sent separately")
    val d = drafts
    // Drafts opens the hub's Drafts entry only while there is one; with none there is nothing to open.
    if (d != null && d > 0) {
        SettingsLinkRow("drafts", nav, if (d == 1) "1 thread has a draft" else "$d threads have a draft", value = "$d")
    } else {
        SettingsRow(settingsItem("drafts").label, "No drafts. Unsent text is kept as a draft until it is sent", value = if (d == 0) "0" else null)
    }
    SettingsHeader("Writing and reading")
    SettingsLinkRow("replies", nav, replies?.let { r ->
        listOf(if (r.system) "System suggestions on" else "System suggestions off",
            if (r.learned) "learned replies on" else "learned replies off").joinToString(", ")
    } ?: "Smart replies in chats and notifications")
    SettingsLinkRow("voice", nav, "Transcribing voice notes, translation language and models")
    SettingsHeader("Organising")
    SettingsLinkRow("labels", nav, "Create, rename and recolour labels")
}

/** People & contacts: merging and finding people, and where contacts come from. */
@Composable
private fun PeopleAndContactsPage(api: Api, nav: SettingsNav) {
    val profiles = LocalProfiles.current
    val profileId = profiles?.scopeId ?: EverythingProfileId
    val profileReady = profiles?.loaded != false
    var suggestions by remember(api, profileId) { mutableStateOf<Int?>(null) }
    LaunchedEffect(api, profileId, profileReady) {
        if (!profileReady) return@LaunchedEffect
        suggestions = try { api.suggestionCardCount(profileId) } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    SettingsHeader("People")
    SettingsLinkRow("merge", nav, when (val n = suggestions) {
        null, 0 -> "People and groups that look like the same, to merge"
        else -> suggestionsLine(n)
    }, value = suggestions?.takeIf { it > 0 }?.toString())
    SettingsLinkRow("search-everyone", nav, "Find anyone across your networks and contacts")
    SettingsLinkRow("my-addresses", nav, "Your own addresses and aliases, so they never show as someone else")
    SettingsLinkRow("hidden-people", nav, "People you hid or blocked in mux, to undo")
    // Contact settings (views.md "Contact settings"): phone contacts, live search and each account's directory.
    SettingsHeader("Contacts")
    PhoneContactsCard()
    Box(Modifier.padding(horizontal = 12.dp, vertical = 6.dp)) { ContactDirectoriesCard(api) }
    // Email signatures, for every email provider (email.md "Signatures").
    EmailSignaturesSwitch(api)
    // The graph history pass over past chats and email (directory.md "History pass").
    GraphHistoryLinkRow(api, nav)
    SettingsLinkRow("gphotos", nav, "Takeout exports: the names you gave people, when and where")
    Text("Each account's contacts sync is in that account's settings, on Accounts.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
}

/**
 * The Email section's product-pictures switch (shopping.md "Chat pictures"): order and parcel chats
 * may show the remote product pictures of authenticated shop emails. Off by default.
 */
@Composable
private fun ProductPicturesSwitch(api: Api) {
    var on by remember { mutableStateOf<Boolean?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(api) { on = try { api.trackingStatus().productPictures } catch (e: Exception) { e.rethrowCancellation(); null } }
    SettingsSwitchRow(settingsItem("product-pictures").label, PRODUCT_PICTURES_NOTE, on == true, enabled = on != null) { want ->
        scope.launch {
            try { on = api.trackingSet(productPictures = want).productPictures } catch (e: Exception) { e.rethrowCancellation() }
        }
    }
}

/** What the product-pictures switch does. */
const val PRODUCT_PICTURES_NOTE = "Order and parcel chats show the item pictures of shop emails that passed DMARC. " +
    "Fetched once from the shop's own image servers, without cookies. Off: only pictures inside the email"

/**
 * Hide mux from screen sharing (safety.md "Screen sharing"), a device setting, and on Android 14 and
 * earlier Also block screenshots. Nothing shows where the platform cannot hide mux.
 */
@Composable
private fun ScreenShareSection() {
    val kind = ScreenSharePrivacy.platform?.kind ?: return
    val settings = ScreenSharePrivacy.settings
    SettingsHeader("Screen sharing")
    SettingsSwitchRow(settingsItem("hide-screen-sharing").label, screenShareHideNote(kind), settings.hide) {
        ScreenSharePrivacy.setHide(it)
    }
    if (showsBlockScreenshots(kind)) {
        SettingsSwitchRow(settingsItem("block-screenshots").label, BLOCK_SCREENSHOTS_NOTE,
            settings.hide && settings.blockScreenshots, enabled = settings.hide) {
            ScreenSharePrivacy.setBlockScreenshots(it)
        }
    }
    HorizontalDivider()
}

/** Privacy & security: Incognito, links, email images and logos, and shortcuts to the privacy of codes and nearby networks. */
@Composable
private fun PrivacyPage(api: Api, nav: SettingsNav) {
    IncognitoSync(api)
    val scope = rememberCoroutineScope()
    IncognitoSettingsDialog(api)
    SettingsHeader("Read receipts and typing")
    SettingsRow(settingsItem("incognito").label, "Read receipts, typing indicators and story viewing",
        onClick = { IncognitoState.pageOpen = true })
    HorizontalDivider(Modifier.padding(top = 8.dp))
    SettingsSwitchRow(settingsItem("keep-deleted-messages").label,
        "Keep locally available content after supported deletes for everyone",
        IncognitoState.privacy.keepDeletedMessages) { want ->
        scope.launch {
            try { IncognitoState.privacy = api.setPrivacy(keepDeletedMessages = want) }
            catch (e: Exception) { e.rethrowCancellation() }
        }
    }
    HorizontalDivider()
    // Links (links.md "Settings").
    LinkSettingsSection(api)
    SettingsSwitchRow("Fetch link previews",
        "The site sees your IP address. Incognito and Bitchat chats never fetch previews.",
        IncognitoState.privacy.linkPreviews) { want ->
        scope.launch {
            try { IncognitoState.privacy = api.setPrivacy(linkPreviews = want) }
            catch (e: Exception) { e.rethrowCancellation() }
        }
    }
    HorizontalDivider()
    ScreenShareSection()
    SettingsHeader("Email")
    SettingsRow(settingsItem("remote-images").label, "Blocked in emails until you allow them for a sender, from the email itself")
    ProductPicturesSwitch(api)
    // Sender logos (sender-logos.md "Settings").
    SenderLogosSettings(api)
    HorizontalDivider()
    SettingsHeader("Elsewhere")
    SettingsLinkRow("codes-privacy", nav, "Copying codes, and what is never a code")
    // Bitchat's and LocalSend's own privacy controls live on their accounts: open that account, not the list.
    val accounts = LocalAccounts.current
    accounts.firstOrNull { it.network == "bitchat" }?.let { acc ->
        SettingsRow(settingsItem("bitchat-identity").label, "In the Bitchat account's settings",
            onClick = { nav.open(Screen.AccountSettings(acc.id)) }, trailingIcon = SettingsGlyphs.Shortcut)
    }
    accounts.firstOrNull { it.network == "localsend" }?.let { acc ->
        SettingsRow(settingsItem("localsend-visibility").label, "In the LocalSend account's settings",
            onClick = { nav.open(Screen.AccountSettings(acc.id)) }, trailingIcon = SettingsGlyphs.Shortcut)
    }
}
