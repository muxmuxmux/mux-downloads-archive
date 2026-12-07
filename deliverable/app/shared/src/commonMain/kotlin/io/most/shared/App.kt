package io.most.shared

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.Color
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable

@Serializable
sealed interface Screen {
    @Serializable
    data object Hub : Screen
    @Serializable
    data class Channel(
        val conversationId: Long,
        val title: String,
        val blastReply: BlastReply? = null,
        val scheduledId: Long? = null,
        val muxLink: String? = null,
    ) : Screen
    @Serializable
    data object Accounts : Screen
    @Serializable
    data class EmailExportImport(val itemId: Long) : Screen
    @Serializable
    data object MuxAccount : Screen
    @Serializable
    data object MuxImport : Screen
    @Serializable
    data class ImportedArchive(val conversationId: Long? = null, val title: String? = null) : Screen
    @Serializable
    data class Login(val network: String, val flowId: String, val flowName: String, val reconnectAccountId: String = "") : Screen
    @Serializable
    data object TelegramSetup : Screen
    @Serializable
    data class TelegramAddSetup(val hasAccount: Boolean) : Screen
    @Serializable
    data class Person(val personId: Long, val networks: List<String> = emptyList(), val accountIds: List<String> = emptyList(),
        val steamAccount: String = "", val steamIdentity: Long = 0, val preferredEmail: String = "", val typedEmail: String = "") : Screen
    @Serializable
    data class Profile(val personId: Long) : Screen
    @Serializable
    data class DialContactProfile(val number: String) : Screen
    @Serializable
    data class ComparePeople(val personIds: List<Long>, val openPicker: Boolean = false) : Screen
    @Serializable
    data class Activity(val personId: Long) : Screen
    @Serializable
    data class VoiceClone(val personId: Long, val forMux: Boolean = false) : Screen
    @Serializable
    data object NewConversation : Screen
    @Serializable
    data class CalendarDate(val day: Long) : Screen
    @Serializable
    data class CalendarEventDetails(val profileId: String?, val event: CalendarEventReference) : Screen
    @Serializable
    data class CalendarEventForm(
        val profileId: String?, val date: Long, val zone: String, val target: CalendarEventTarget? = null,
        val gridDraft: CalendarGridDraft? = null,
    ) : Screen {
        @kotlinx.serialization.Transient
        internal var initialSettings: CalendarWorkspace? = null
        @kotlinx.serialization.Transient
        internal var initialEdit: CalendarEditOption? = null
    }
    @Serializable
    data class Group(val conversationId: Long, val networks: List<String> = emptyList(), val accountIds: List<String> = emptyList()) : Screen
    @Serializable
    data class GroupProfile(val conversationId: Long) : Screen
    @Serializable
    data class LocalSendVerification(val conversationId: Long, val profileId: String) : Screen
    data class ThreadProfile(val conversationId: Long, val title: String) : Screen
    @Serializable
    data class EditGroup(val conversationId: Long) : Screen
    @Serializable
    data class EditPerson(val personId: Long) : Screen
    @Serializable
    data class Merge(val preselect: List<Long> = emptyList()) : Screen
    @Serializable
    data object Suggestions : Screen
    @Serializable
    data object Logs : Screen
    @Serializable
    data object LiveShares : Screen
    data object Diagnostics : Screen
    @Serializable
    data object McpServer : Screen
    @Serializable
    data object McpActivityLog : Screen
    @Serializable
    data class McpClient(val clientId: String) : Screen
    /** The mux assistant's profile (mux-ai.md "Profile"). */
    @Serializable
    data object MuxAssistantProfile : Screen
    @Serializable
    data class AccountSettings(val accountId: String) : Screen
    @Serializable
    data object Labels : Screen
    @Serializable
    data object Broadcasts : Screen
    @Serializable
    data object NewBroadcast : Screen
    @Serializable
    data class Broadcast(val broadcastId: Long) : Screen
    @Serializable
    data class Blast(val id: Long, val firstItemId: Long = 0) : Screen
    @Serializable
    data class EditBlast(val id: Long) : Screen
    @Serializable
    data object VoiceSettings : Screen
    @Serializable
    data object TalkSettings : Screen
    @Serializable
    data object People : Screen
    /** Search everyone: the People directory on its own page (views.md "People directory"). */
    @Serializable
    data object PeopleDirectory : Screen
    @Serializable
    data object GraphSettings : Screen
    /** Graph's world map, centred on [query] (a city) when given (graph.md "Map"). */
    @Serializable
    /** The Map; with [photos] its Photos layer is on, filtered to [photoPerson] when set (google-photos.md). */
    data class GraphMap(val query: String? = null, val photos: Boolean = false, val photoPerson: Long = 0, val photoPersonName: String = "",
        /** Picking a place for this person's location (graph.md "Where people live"). */
        val pickFor: Long = 0, val focusPerson: Long = 0, val focusPlace: String = "") : Screen {
        @kotlinx.serialization.Transient
        internal var preview: PersonMapFocus? = null
        @kotlinx.serialization.Transient
        internal var previewProfile: String? = null
    }
    @Serializable
    data class GraphNetwork(val focusPerson: Long = 0) : Screen


    /** A person's photo timeline (google-photos.md "Photos with a person"). */
    data class GPhotosTimeline(val personId: Long, val name: String) : Screen
    @Serializable
    data object Profiles : Screen
    @Serializable
    data class ProfileEdit(val profileId: String) : Screen
    @Serializable
    data object Qa : Screen
    @Serializable
    data object Settings : Screen
    /** A page of Settings by itself; route keys map to it through settingsRoute (SettingsRoutes.kt). */
    @Serializable
    data class SettingsPage(val section: SettingsSection) : Screen
    /** Open-source licences (views.md "About"). */
    @Serializable
    data object Licences : Screen
    /** One component's licence by its index in the list, or -1 for most's own GNU AGPL-3.0. */
    @Serializable
    data class LicenceText(val component: Int) : Screen
    /** Connect (views.md "Connect"): the user's codes and the scanner, or a contact's codes to share. */
    @Serializable
    data class Connect(val sharePersonId: Long? = null) : Screen
}

/** The app root: a back stack of screens over the hub (views.md "Opening screens"). */
@Composable
fun App(client: CoreClient, startScreen: Screen? = null, qaChecklist: QaChecklist? = null) {
    val api = remember(client) { Api(client) }
    MinuteClock.Run() // keeps every friendly time current (views.md "Times")
    // Feedback (login-and-health.md "Feedback"): the sheet, and on Android the shake that opens it.
    androidx.compose.runtime.LaunchedEffect(api) { FeedbackSettings.load(api) }
    androidx.compose.runtime.LaunchedEffect(api) { api.typingStore.run(api.client.events) }
    ShakeToFeedback(FeedbackSettings.shake)
    val diagnosticsSource = remember(api) { coreDiagnosticsSnapshot(api) }
    FeedbackSheetHost(api, buildId = qaChecklist?.buildId, diagnostics = { diagnosticsSource.snapshot() })
    DocumentViewerHost() // the PDF and text viewers
    AlbumGridHost(api) // the album grid (views.md "Albums")
    // Nothing here reads the stack while composing, so a push or pop does not recompose the app.
    val stack = rememberBackStack(*listOfNotNull(Screen.Hub, startScreen?.takeIf { it != Screen.Hub }).toTypedArray())
    fun push(s: Screen) { stack.push(s) }
    fun pop() { stack.pop() }
    fun replace(s: Screen) { stack.replace(s) }
    val developerFlags = rememberDeveloperFlags(api)
    val visibleUpdates = developerFlags.whatsNew(qaChecklist)
    val accounts = rememberAccounts(api)
    // The hub's query, filters, channel, rail and search area outlive the hub screen (views.md).
    val hubChrome = rememberHubChrome(api)
    fun selectHubRail(channel: RailChannel) {
        if (channel.scheduled) hubChrome.searchSession.exit()
        hubChrome.pick(channel)
    }
    // The active profile scopes the hub; the switcher sits in the rail (views.md "Profiles").
    val profiles = rememberProfileState(api)
    // The full-screen media viewer (views.md "Media viewer"); its Forward is scoped to the active profile.
    MediaViewerHost(api, profiles.scopeId)
    profiles.onEditProfiles = { id -> push(if (id == null) Screen.Profiles else Screen.ProfileEdit(id)) }
    // Opening a person: their person view while there is a way to message them in the active
    // profile, else their profile, so a person known only from Google Photos never lands on an
    // empty chat (views.md).
    val navScope = androidx.compose.runtime.rememberCoroutineScope()
    fun openPerson(id: Long, replaceTop: Boolean = false, fromSplitHub: Boolean = false) {
        val profileId = profiles.scopeId ?: EverythingProfileId
        navScope.launch {
            val screen = try {
                personEntryScreen(api.person(id, profileId), try { api.emailAddresses(id, profileId) } catch (e: Exception) { e.rethrowCancellation(); emptyList() })
            } catch (e: Exception) { e.rethrowCancellation(); Screen.Person(id) }
            if (replaceTop) replace(screen) else stack.openHubConversation(screen, fromSplitHub)
        }
    }
    // Graph (graph.md): its rail entry and settings show only while the core says it is on.
    val graph = rememberGraphState(api, profiles.scopeId) { profiles.loaded }
    // The colour or one-colour network icons, as last chosen (views.md "Network branding").
    androidx.compose.runtime.LaunchedEffect(api) { NetworkLogos.observe(api) }
    // Google Photos exports: the hub chips, the import bars and Settings share one status.
    GPhotosStatusSync(api)
    // The mux assistant's live status on its hub row (views.md "Hub list").
    MuxAIStatusSync(api)
    // The Direct Share targets follow the active profile and its chats (apps.md "Sharing to mux").
    ShareShortcutsSync(api, profiles.scopeId)
    // The viewer's Show on map: the Map's Photos layer centred on the photo's place.
    androidx.compose.runtime.DisposableEffect(Unit) {
        GPhotosHook.showOnMap = { photo -> AppNavigation.request(NavRequest.PhotoMap(photo.city)) }
        onDispose { GPhotosHook.showOnMap = null }
    }
    // Which screen slow frames belong to (diagnostics.md).
    androidx.compose.runtime.LaunchedEffect(stack) {
        androidx.compose.runtime.snapshotFlow { stack.top.screen }.collect {
            DiagnosticsScreen.shown(it)
            // Opening a chat or person counts towards its Direct Share rank (apps.md "Sharing to mux").
            shareUsageKey(it)?.let { key -> ShareHook.recordUse?.invoke(key) }
        }
    }
    var correctionItemId by remember { mutableStateOf<Long?>(null) }
    // Notification taps arrive here whether the app was open, in the background or starting.
    androidx.compose.runtime.LaunchedEffect(profiles.loaded) {
        AppNavigation.requests.collect { r ->
            if (r == null) return@collect
            if (r is NavRequest.Person && r.profileId != null) {
                if (!profiles.loaded) return@collect
                if (r.profileId != GlobalProfileId && r.profileId != EverythingProfileId && profiles.profile(r.profileId) == null) {
                    AppNavigation.consumed(r)
                    return@collect
                }
                profiles.select(r.profileId)
            }
            applyNavRequest(stack, r, onCodeCorrection = { correctionItemId = it }, onHubRail = ::selectHubRail)
            if (r is NavRequest.Hub) profiles.select(r.profileId)
            // A request's notification: the hub on the Requests filter (requests.md "Notifications").
            if (r is NavRequest.Requests) hubChrome.pick(RequestsChannel)
            AppNavigation.consumed(r)
        }
    }
    val messageSpeech = androidx.compose.runtime.remember(api) { MessageSpeechState() }
    MostTheme { androidx.compose.runtime.CompositionLocalProvider(
        LocalMessageSpeech provides messageSpeech,
        LocalAccounts provides accounts, LocalProfiles provides profiles, LocalGraph provides graph,
        LocalDeveloperFlags provides developerFlags,
        LocalDiagnosticsSnapshot provides remember(api) { coreDiagnosticsSnapshot(api) },
        LocalCalendarOpenParticipantChat provides { id -> push(Screen.Person(id)) },
        LocalCalendarEventEditor provides { form -> push(form) },
        LocalOpenTalkSettings provides { push(Screen.TalkSettings) },
        LocalCalendarOpenEvent provides { event -> push(Screen.CalendarEventDetails(profiles.scopeId, event)) },
        LocalCalendarOpenSource provides { source -> push(Screen.Channel(source.conversationId, source.title)) },
    ) { SaveContactHost(api, onOpenPerson = {
        val profile = Screen.Profile(it)
        if (stack.top.screen is Screen.DialContactProfile) replace(profile) else push(profile)
    }) {
        Surface {
            LinkSheetHost(api) // every link's tap and long-press (links.md)
            // Each stack entry gets its own state, so two person views in a row never share a filter.
            // One screen by its stack entry; Settings also draws its sections' screens beside its tabs.
            lateinit var render: @Composable (Screen) -> Unit
            val settingsNav = SettingsNav(open = { push(it) }, openHubRail = { channel ->
                selectHubRail(channel)
                stack.popToRoot()
            })
            render = { screen ->
            val split = LocalPersistentHubRail.current
            fun openHubConversation(destination: Screen) = stack.openHubConversation(destination, split)
            when (val s = screen) {
                is Screen.CalendarDate -> ProfileCalendarDate(api, profiles.scopeId, s.day, onBack = { pop() })
                is Screen.CalendarEventForm -> CalendarEventPage(api, s, onBack = { pop() })
                is Screen.CalendarEventDetails -> CalendarEventDetailsPage(api, s, onBack = { pop() })
                Screen.Hub -> HubScreen(api,
                    onOpenThread = { t, networks, accounts -> openHubConversation(threadScreen(t, networks, accounts, profiles.scopeId)) },
                    onOpenConversation = { conversation ->
                        openHubConversation(if (conversation.kind == "event")
                            Screen.CalendarEventDetails(profiles.scopeId, CalendarEventReference.Timeline(conversation.id))
                        else Screen.Channel(conversation.id, conversation.title))
                    },
                    onOpenScheduled = { conversation, id -> openHubConversation(Screen.Channel(conversation.id, conversation.title, scheduledId = id)) },
                    onOpenPerson = { openPerson(it, fromSplitHub = split) },
                    onOpenContactChat = { id -> openHubConversation(Screen.Person(id)) },
                    onOpenProfile = { push(Screen.Profile(it)) },
                    onAccounts = { push(Screen.Accounts) },
                    onLabels = { push(Screen.Labels) },
                    onEditPerson = { push(Screen.EditPerson(it)) },
                    onNewConversation = { push(Screen.NewConversation) },
                    onOpenChannel = { id, title -> openHubConversation(Screen.Channel(id, title)) },
                    onEditGroup = { push(Screen.EditGroup(it)) },
                    onSettings = { push(Screen.Settings) },
                    onDiagnostics = { push(Screen.Diagnostics) },
                    onOpenSearchDestination = settingsNav::go,
                    onQa = visibleUpdates?.let { { push(Screen.Qa) } },
                    pendingQa = visibleUpdates?.pending?.size ?: 0,
                    onSuggestions = { push(Screen.Suggestions) },
                    onConnect = { push(Screen.Connect()) },
                    onOpenMe = {
                        navScope.launch {
                            val id = try { api.primarySelfPersonId() }
                                catch (e: Exception) { e.rethrowCancellation(); null }
                            push(id?.let { Screen.Profile(it) } ?: settingsRouteScreen("my-addresses"))
                        }
                    },
                    chrome = hubChrome,
                    railBottomContent = {
                        ProfileSwitcher(profiles) { id ->
                            if (id != profiles.active) {
                                profiles.select(id)
                                if (hubChrome.channel?.calendar != true) hubChrome.pick(null)
                            }
                        }
                    },
                    onRailView = { v ->
                        when (v) {
                            RailView.Map -> push(Screen.GraphMap())
                            RailView.Network -> push(Screen.GraphNetwork())
                            else -> {} // Inbox and the rail filters narrow the hub in place
                        }
                    },
                    onOpenPhotos = { id, name -> push(Screen.GPhotosTimeline(id, name)) },
                    profileSwipe = profiles.swipe(), onOpenBlast = { push(Screen.Blast(it)) })
                is Screen.Group -> GroupScreen(api, s.conversationId, onBack = { pop() }, initialNetworks = s.networks, initialAccountIds = s.accountIds,
                    onOpenProfile = { push(Screen.GroupProfile(it)) },
                    onOpenConversation = { id, title -> push(Screen.Channel(id, title)) },
                    onOpenPerson = { push(Screen.Profile(it)) })
                is Screen.GroupProfile -> GroupProfileScreen(api, s.conversationId, onBack = { pop() },
                    onMerge = { push(Screen.EditGroup(it)) },
                    onOpenConversation = { id, title -> push(Screen.Channel(id, title)) },
                    onOpenPerson = { push(Screen.Profile(it)) })
                is Screen.ThreadProfile -> ThreadProfileScreen(api, s.conversationId, s.title,
                    onBack = { pop() }, onOpenPerson = { push(Screen.Profile(it)) })
                is Screen.LocalSendVerification -> LocalSendVerificationSheet(api, s.conversationId, s.profileId, onDismiss = { pop() })
                is Screen.EditGroup -> EditGroupScreen(api, s.conversationId, onBack = { pop() },
                    onDone = { pop() })
                is Screen.EditPerson -> EditPersonScreen(api, s.personId, onBack = { pop() },
                    onDone = { pop() })
                is Screen.Person -> androidx.compose.runtime.key(s.typedEmail.takeIf { it.isNotEmpty() }?.let { profiles.scopeId }) {
                    PersonScreen(api, s.personId, onBack = { pop() },
                        preferredSteamAccount = s.steamAccount, preferredSteamIdentity = s.steamIdentity,
                        preferredEmail = s.preferredEmail, typedEmail = s.typedEmail,
                        onOpenConversation = { id, title -> push(Screen.Channel(id, title)) },
                        onOpenProfile = { push(Screen.Profile(it)) })
                }
                is Screen.DialContactProfile -> DialContactProfileScreen(api, s.number, onBack = { pop() },
                    onResolved = { replace(Screen.Profile(it)) })
                is Screen.Profile -> ProfileScreen(api, s.personId, onBack = { pop() },
                    onOpenMuxProfile = { replace(Screen.MuxAssistantProfile) },
                    onDeviceOwnerChanged = { replace(Screen.Profile(it)) },
                    onPersonRegrouped = { replace(Screen.Profile(it)) },
                    onVerifyLocalSend = { id, profile -> push(Screen.LocalSendVerification(id, profile)) },
                    onMessage = { id -> stack.openChatFromProfile(id) },
                    onMessageSteam = { id, option -> push(Screen.Person(id, steamAccount = option.accountId, steamIdentity = option.identityId)) },
                    onAllActivity = { push(Screen.Activity(it)) },
                    onVoiceClone = { push(Screen.VoiceClone(it)) },
                    onEdit = { push(Screen.EditPerson(it)) },
                    onShare = { push(Screen.Connect(sharePersonId = it)) },
                    onOpenProfile = { push(Screen.Profile(it)) },
                    onOpenMap = { push(Screen.GraphMap(it)) },
                    onOpenAddressMap = { focus, place ->
                        push(Screen.GraphMap(focusPerson = focus.personId, focusPlace = place.id).also {
                            it.preview = focus.onlyPlace(place.id)
                            it.previewProfile = profiles.active
                        })
                    },
                    onOpenEmail = { id, address -> push(Screen.Person(id, preferredEmail = address)) },
                    onOpenDate = { push(Screen.CalendarDate(it)) },
                    onPickLocation = { push(Screen.GraphMap(pickFor = it)) },
                    onOpenPersonMap = { preview ->
                        push(Screen.GraphMap(focusPerson = preview.personId).also {
                            it.preview = preview
                            it.previewProfile = profiles.active
                        })
                    },
                    onOpenPersonGraph = { push(Screen.GraphNetwork(focusPerson = it)) },
                    onOpenPhotoMap = { city, id, name -> push(Screen.GraphMap(city, photos = true, photoPerson = id, photoPersonName = name)) },
                    onOpenPhotos = { id, name -> push(Screen.GPhotosTimeline(id, name)) },
                    onOpenConversation = { id, title -> push(Screen.Channel(id, title)) },
                    onCompare = { push(Screen.ComparePeople(listOf(it), openPicker = true)) })
                is Screen.ComparePeople -> androidx.compose.runtime.key(api, profiles.activeProfile.id) {
                    ComparePeopleScreen(api, s.personIds, s.openPicker, profiles.activeProfile.id, onBack = { pop() },
                        onOpenProfile = { push(Screen.Profile(it)) },
                        onOpenGroup = { id, title -> push(Screen.Channel(id, title)) })
                }
                is Screen.VoiceClone -> VoiceClonePage(api, s.personId, onBack = { pop() }, forMux = s.forMux)
                is Screen.Activity -> ActivityScreen(api, s.personId, onBack = { pop() },
                    onOpenConversation = { id, title -> push(Screen.Channel(id, title)) })
                Screen.NewConversation, Screen.NewBroadcast -> androidx.compose.runtime.key(profiles.active, s) {
                    NewConversationScreen(
                        api, onBack = { pop() },
                        onOpenConversation = { id, title -> replace(Screen.Channel(id, title)) },
                        onOpenPerson = { replace(Screen.Person(it)) },
                        onOpenTypedEmail = { push(it) },
                        onOpenGroup = { replace(Screen.Group(it)) },
                        onOpenProfile = { replace(Screen.Profile(it)) },
                        onOpenBlast = { replace(Screen.Blast(it)) },
                        initialMode = if (s == Screen.NewBroadcast) NewChatMode.Blast else null,
                    )
                }
                is Screen.Merge -> MergeScreen(api, s.preselect, onBack = { pop() },
                    onDone = { openPerson(it, replaceTop = true) })
                Screen.Suggestions -> SuggestionsScreen(api, onBack = { pop() },
                    onOpenPerson = { push(suggestionCandidateScreen(it)) },
                    onOpenGroup = { push(Screen.Channel(it, "")) })
                is Screen.Channel -> ChannelScreen(api, s.conversationId, s.title, onBack = { pop() }, blastReply = s.blastReply, scheduledId = s.scheduledId,
                    muxLink = s.muxLink, onOpenMuxLink = { link, dest -> push(dest.toScreen(link, profiles.scopeId)) },
                    onOpenProfile = { push(Screen.Profile(it)) },
                    onOpenGroup = { push(Screen.GroupProfile(it)) },
                    onOpenThreadProfile = { id, title -> push(Screen.ThreadProfile(id, title)) },
                    onOpenConversation = { push(Screen.Channel(it, "")) },
                    onVerifyLocalSend = { id, profile -> push(Screen.LocalSendVerification(id, profile)) },
                    onOpenMuxProfile = { push(Screen.MuxAssistantProfile) },
                    onOpenMuxSettings = { push(settingsRouteScreen("mux-ai")) })
                Screen.MuxAssistantProfile -> MuxAssistantProfileScreen(api, onBack = { pop() },
                    onConfiguration = { push(settingsRouteScreen("mux-ai")) },
                    onVoiceClone = { navScope.launch { push(api.myVoiceDestination(forMux = true)) } })
                Screen.MuxAccount, Screen.MuxImport, is Screen.ImportedArchive ->
                    MuxArchiveScreen(api.client, onBack = { pop() })
                is Screen.EmailExportImport -> EmailExportImportScreen(api, s.itemId, onBack = { pop() })
                Screen.Accounts -> AccountsScreen(api,
                    onBack = { pop() },
                    onLogin = { network, flow -> push(Screen.Login(network, flow.id, flow.name)) },
                    onTelegramSetup = { hasAccount -> push(Screen.TelegramAddSetup(hasAccount)) },
                    onAccount = { push(Screen.AccountSettings(it)) },
                    onGlobalSettings = { settingsNav.go(SettingsSection.AccountsGlobal.target) },
                    onMuxAccount = { push(Screen.MuxAccount) })
                is Screen.AccountSettings -> AccountSettingsScreen(api, s.accountId, onBack = { pop() },
                    onLogin = { network, flow -> push(Screen.Login(network, flow.id, flow.name)) },
                    onTrackingSettings = { push(settingsRouteScreen("tracking")) },
                    onTelegramSetup = { push(Screen.TelegramSetup) },
                    onOpen = { push(it) })
                is Screen.Login -> LoginScreen(api, s.network, s.flowId, s.flowName, onDone = { pop() },
                    onSwitchFlow = { replace(Screen.Login(s.network, it.id, it.name, s.reconnectAccountId)) },
                    reconnectAccountId = s.reconnectAccountId)
                Screen.TelegramSetup -> TelegramSetupScreen(api, onDone = { pop() })
                is Screen.TelegramAddSetup -> TelegramSetupScreen(api, onDone = { pop() }, hasAccount = s.hasAccount,
                    onSignIn = { flow -> replace(Screen.Login("telegram", flow.id, flow.name)) })
                Screen.Logs -> LogsScreen(api, onBack = { pop() })
                Screen.LiveShares -> LiveSharesScreen(api, onBack = { pop() })
                Screen.Diagnostics -> DiagnosticsScreen(onBack = { pop() }, onLogs = { push(Screen.Logs) },
                    onPerformance = { push(Screen.SettingsPage(SettingsSection.Performance)) })
                Screen.McpServer -> McpServerScreen(api, onBack = { pop() },
                    onOpenClient = { push(Screen.McpClient(it.id)) }, onOpenActivityLog = { push(Screen.McpActivityLog) })
                Screen.McpActivityLog -> McpActivityLogScreen(api, onBack = { pop() })
                is Screen.McpClient -> McpClientScreen(api, s.clientId, onBack = { pop() })
                Screen.Labels -> LabelsScreen(api, onBack = { pop() })
                Screen.Broadcasts -> BroadcastsScreen(api, onBack = { pop() }, onNew = { push(Screen.NewBroadcast) },
                    onOpen = { push(Screen.Broadcast(it)) }, onOpenBlast = { push(Screen.Blast(it)) })
                is Screen.EditBlast -> BlastAudienceScreen(api, s.id, onBack = { pop() }, onSaved = { pop() })
                is Screen.Blast -> BlastScreen(api, s.id, s.firstItemId, onBack = { pop() }, onEdit = { push(Screen.EditBlast(s.id)) },
                    onOpenSource = { id, title, reply -> push(Screen.Channel(id, title, blastReply = reply)) })
                is Screen.Broadcast -> BroadcastScreen(api, s.broadcastId, onBack = { pop() }, onOpenConversation = { id, title -> push(Screen.Channel(id, title)) })
                Screen.VoiceSettings -> VoiceSettingsScreen(api, onBack = { pop() })
                Screen.TalkSettings -> TalkSettingsScreen(api, onBack = { pop() },
                    onMyVoice = { navScope.launch { push(api.myVoiceDestination()) } })
                Screen.People -> PeoplePage(api, onBack = { pop() },
                    onOpenPerson = { push(suggestionCandidateScreen(it)) },
                    onOpenGroup = { push(Screen.Channel(it, "")) })
                Screen.PeopleDirectory -> PeopleDirectoryScreen(api, onBack = { pop() },
                    onOpenPerson = { push(Screen.Profile(it)) },
                    onOpenChannel = { id, title -> push(Screen.Channel(id, title)) },
                    onAccounts = { push(Screen.Accounts) },
                    onAddTo = { push(Screen.Merge(preselect = listOf(it))) },
                    onMerged = { openPerson(it) })
                is Screen.GraphNetwork -> androidx.compose.runtime.key(api, profiles.active) {
                    GraphNetworkScreen(api, onBack = { pop() }, onOpenProfile = { push(Screen.Profile(it)) },
                        onOpenNameGroup = { id, title, merged ->
                            push(if (merged) Screen.Group(id) else Screen.Channel(id, title))
                        }, focusPerson = s.focusPerson, profileScope = profiles.scopeId,
                        onCompare = { push(Screen.ComparePeople(it)) })
                }
                is Screen.GPhotosTimeline -> GPhotosTimelineScreen(api, s.personId, s.name, onBack = { pop() },
                    onOpenProfile = { push(Screen.Profile(it)) })
                is Screen.GraphMap -> androidx.compose.runtime.key(api, profiles.active) {
                    val preview = remember(s) { s.preview.takeIf { s.previewProfile == profiles.active } }
                    androidx.compose.runtime.SideEffect { s.preview = null }
                    WorldMapScreen(api, onBack = { pop() }, onOpenProfile = { push(Screen.Profile(it)) }, query = s.query,
                        photosOn = s.photos, photoPerson = s.photoPerson, photoPersonName = s.photoPersonName, pickFor = s.pickFor,
                        focusPerson = s.focusPerson, focusPlace = s.focusPlace, preview = preview,
                        onOpenPhotos = { id, name -> push(Screen.GPhotosTimeline(id, name)) })
                }
                Screen.GraphSettings -> GraphSettingsScreen(api, onBack = { pop() },
                    onNotifications = { push(settingsRouteScreen("notifications")) },
                    onStorage = { push(settingsRouteScreen("storage")) })
                Screen.Profiles -> ProfilesScreen(api, onBack = { pop() }, onOpen = { push(Screen.ProfileEdit(it)) },
                    onQuietHours = { push(settingsRouteScreen("quiet-hours")) })
                is Screen.Connect -> ConnectScreen(api, s.sharePersonId, onBack = { pop() },
                    onOpenConversation = { id, title -> replace(Screen.Channel(id, title)) },
                    onOpenPerson = { push(Screen.Profile(it)) })
                is Screen.ProfileEdit -> ProfileEditScreen(api, s.profileId, onBack = { pop() },
                    onOpenThread = { push(threadScreen(it, profileId = profiles.scopeId)) })
                Screen.Qa -> if (visibleUpdates != null) {
                    QaChecklistScreen(visibleUpdates, onBack = { pop() }, onOpen = { destination ->
                        when (val target = destination.screen()) {
                            Screen.Hub -> {
                                hubChrome.pick(
                                    if (destination == QaDestination.Calendar) CalendarChannel else null,
                                    rememberChannel = false,
                                )
                                stack.popToRoot()
                            }
                            Screen.Qa -> Unit
                            else -> push(target)
                        }
                    })
                } else if (developerFlags.loaded) {
                    androidx.compose.runtime.LaunchedEffect(stack) {
                        if (stack.top.screen == Screen.Qa) pop()
                    }
                } else Unit
                Screen.Settings -> SettingsScreen(api, settingsNav, onBack = { pop() }, embed = { render(it) })
                is Screen.SettingsPage -> SettingsPage(api, s.section, settingsNav, onBack = { pop() })
                Screen.Licences -> OpenSourceLicencesScreen(onBack = { pop() }, onOpen = { push(Screen.LicenceText(it)) })
                is Screen.LicenceText -> LicenceTextScreen(s.component, onBack = { pop() })
            } }
            androidx.compose.foundation.layout.Box(androidx.compose.ui.Modifier.fillMaxSize()) {
                // Back pops; the screens slide, and the hub stays alive under the others.
                NavHost(stack) { render(it) }
                MessageSpeechPlayback(api, messageSpeech, profiles.scopeId)
                // A fresh one-time code shows above every screen (views.md "One-time codes").
                OneTimeCodeBanner(api, onOpen = { id, title -> push(Screen.Channel(id, title)) })
                correctionItemId?.let { OneTimeCodeCorrectionDialog(api, it, onDismiss = { correctionItemId = null }) }
                // LocalSend's explicit share-sheet entry point (localsend.md).
                LocalSendHost(api) { id, title -> push(Screen.Channel(id, title)) }
                // What another app shared: the Share to chooser, or straight to a Direct Share target.
                ShareHost(api)
            }
        }
    } } }
}

@Composable
fun MostTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = mostColorScheme(isSystemInDarkTheme()), content = content)
}

/** The app's colours, light or [dark]; notifications draw their letter avatars from it too. */
fun mostColorScheme(dark: Boolean) = if (dark) {
    darkColorScheme(primary = Color(0xFF7FC8B6), secondary = Color(0xFF9CCFC2))
} else {
    lightColorScheme(primary = Color(0xFF2E6B5E), secondary = Color(0xFF4A7A70))
}

/** A network's accent colour (NetworkSpecs.kt), grey for a source that is not a network. */
fun networkColor(network: String): Color = networkSpec(network)?.colour ?: Color(0xFF888888)

/** The screen a hub row opens: the person view, a merged group, or the channel view. */
fun threadScreen(
    t: Thread, networks: List<String> = emptyList(), accountIds: List<String> = emptyList(), profileId: String? = null,
): Screen {
    val person = t.personId
    return when {
        // An MCP client's activity chat (mcp-server.md "Client activity chats").
        t.kind == McpClientThreadKind -> Screen.McpClient(t.id.removePrefix("mcp:"))
        t.archiveReadOnly -> Screen.Channel(t.conversationId, t.title)
        t.kind == "person" && person != null -> Screen.Person(person)
        t.groupId != 0L -> Screen.Group(t.groupId, networks, accountIds)
        t.conversationKind == "event" && t.conversationId > 0 -> {
            val preview = t.previewEvent
            val reference = CalendarEventReference.Timeline(t.conversationId, preview?.itemId ?: 0, preview?.start ?: 0)
            Screen.CalendarEventDetails(profileId, reference)
        }
        else -> Screen.Channel(t.conversationId, t.title)
    }
}
