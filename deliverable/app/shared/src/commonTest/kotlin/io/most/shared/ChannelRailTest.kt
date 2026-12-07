package io.most.shared

import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The channel rail's entries (views.md "Channel rail"). */
class ChannelRailTest {
    private val whatsapp = Account("whatsapp:1", "chat", "whatsapp")
    private val signal = Account("signal:abc", "chat", "signal")
    private val discord = Account("discord:9", "chat", "discord")
    private val reddit = Account("reddit:7", "chat", "reddit")

    @Test
    fun everyChatAccountGetsAnEntryKnownNetworksFirst() {
        val keys = railChannels(listOf(reddit, discord, signal, whatsapp)).map { it.key }
        assertEquals(listOf("net:whatsapp", "net:signal", "net:discord", "net:reddit"), keys)
        assertEquals("Discord", networkLabel("discord"))
    }

    @Test
    fun theChannelsComeInTheirGroupsInTheDefaultOrder() {
        val accounts = listOf(
            Account("x:1", "chat", "x"),
            Account("github:alice", "code", "github", loginId = "alice"),
            Account("outlook:alice@example.com", "email", "outlook", remoteName = "alice@example.com"),
            Account("bonjour:device", "chat", "bonjour"),
            Account("telegram:5", "chat", "telegram"),
            Account("quickshare:device", "files", "quickshare"),
            Account("gmail:alice@example.com", "email", "gmail", remoteName = "alice@example.com"),
            Account("localsend:device", "chat", "localsend"),
            Account("androidcalllog:device", "calls", "androidcalllog"),
            Account("bitchat:device", "chat", "bitchat"),
            Account("gmessages:1", "chat", "gmessages"),
            Account("kdeconnect:device", "chat", "kdeconnect"),
            whatsapp, discord,
        )
        val rail = railChannels(accounts)
        // Google Messages is a chat network: its SMS and RCS threads are conversations; Phone is calls.
        assertEquals(listOf("androidcalllog", "whatsapp", "telegram", "gmessages", "discord", "x",
            "gmail", "outlook", "github", "quickshare", "bitchat", "localsend", "kdeconnect", "bonjour"), rail.map { it.network })
        assertEquals(listOf(RailGroup.Phone, RailGroup.Chats, RailGroup.Social, RailGroup.Email, RailGroup.GitHub, RailGroup.Nearby),
            rail.map(::railGroupOf).distinct())
        // Each group is one run.
        assertEquals(rail.map(::railGroupOf).distinct(), rail.map(::railGroupOf).zipWithNext().filter { (a, b) -> a != b }
            .map { it.second }.let { listOf(railGroupOf(rail.first())) + it })
        // A Discord guild and a GitHub organization stay in their network's group.
        assertEquals(RailGroup.Chats, railGroupOf(RailChannel("space:discord:9/1", "Guild", "discord", space = "space:discord:9/1")))
        assertEquals(RailGroup.GitHub, railGroupOf(RailChannel("repo:github:alice/acme/*", "acme", "github", repo = "repo:github:alice/acme/*")))
    }

    @Test
    fun instagramAndRedditAreSocialAfterTheChats() {
        val instagram = Account("instagram:1784", "chat", "instagram")
        val messenger = Account("messenger:1000", "chat", "messenger")
        val telegram = Account("telegram:5", "chat", "telegram")
        val keys = railChannels(listOf(reddit, telegram, instagram, messenger, whatsapp)).map { it.key }
        assertEquals(listOf("net:whatsapp", "net:messenger", "net:telegram", "net:instagram", "net:reddit"), keys)
        assertEquals("Instagram", networkLabel("instagram"))
        assertEquals(BrandMarks.Instagram, networkGlyph("instagram"))
    }

    @Test
    fun aProfilesOwnAccountShowsBeforeItHasConversations() {
        val channels = railChannels(listOf(whatsapp, signal))
        val work = Profile("p1", "Work", members = listOf(ProfileMember(mode = "include", accountId = "whatsapp:1")))
        // No threads at all: a freshly linked Signal account has no conversation with messages yet.
        assertEquals(listOf("net:signal"), profileRailChannels(channels, emptyList(), GlobalProfileId, null, listOf(whatsapp, signal), listOf(work)).map { it.key })
        assertEquals(listOf("net:whatsapp"), profileRailChannels(channels, emptyList(), "p1", null, listOf(whatsapp, signal), listOf(work)).map { it.key })
    }

    @Test
    fun theTopSectionIsInItsOrderWithEveryEntryShown() {
        val all = railViews(RailViewState(drafts = 2, graphOn = true, scheduled = 1, snoozed = 3, requests = true))
        assertEquals(listOf(RailView.Inbox, RailView.Drafts, RailView.Map, RailView.Network, RailView.SendLater, RailView.Snoozed,
            RailView.Archived, RailView.Muted, RailView.Requests), all)
        assertEquals(listOf("Inbox", "Drafts", "Map", "Graph", "Send later", "Snoozed", "Archived", "Muted", "Requests"), all.map { it.label })
    }

    @Test
    fun scheduledAndSnoozedRowsStayAvailableWithZeroPendingItems() {
        val empty = railViews(RailViewState())
        assertEquals(listOf(RailView.Inbox, RailView.SendLater, RailView.Snoozed, RailView.Archived, RailView.Muted), empty)
        // Map follows Graph alone.
        assertEquals(listOf(RailView.Inbox, RailView.Map, RailView.Network, RailView.SendLater, RailView.Snoozed,
            RailView.Archived, RailView.Muted), railViews(RailViewState(graphOn = true)))
        assertEquals(empty, railViews(RailViewState(scheduled = 1, snoozed = 1)))
    }

    @Test
    fun railViewsThatSelectHubContentHaveChannels() {
        assertEquals(DraftsChannel, RailView.Drafts.channel())
        assertEquals(SnoozedChannel, RailView.Snoozed.channel())
        assertEquals(ArchivedChannel, RailView.Archived.channel())
        assertEquals(MutedChannel, RailView.Muted.channel())
        assertEquals(RequestsChannel, RailView.Requests.channel())
        assertEquals(ScheduledChannel, RailView.SendLater.channel())
        assertTrue(ScheduledChannel.scheduled)
        assertNull(railSearchFilter(ScheduledChannel))
        for (v in listOf(RailView.Inbox, RailView.Map)) {
            assertNull(v.channel(), v.name)
        }
        assertTrue(MutedChannel.apply(HubFilter()).mutedOnly)
        assertTrue(MutedChannel.matches(Thread("m", muted = true)))
        assertFalse(MutedChannel.matches(Thread("n")))
    }

    @Test
    fun graphKeepsPinsInActivityOrderUnderANetworkFilter() {
        val base = HubFilter(unreadOnly = true, profileId = "p1")
        val channel = railChannels(listOf(whatsapp)).single()
        val effective = channel.apply(base)
        assertEquals(base.copy(networks = listOf("whatsapp")), effective)
        val recent = Thread("new", kind = "group", lastActivityTs = 200)
        val pinned = Thread("old", kind = "group", lastActivityTs = 100, pinned = true)
        val rows = listOf(recent, pinned)
        val graph = GraphUiState(Api(FakeCore())).apply {
            state = "on"
            decorations = mapOf(1L to GraphDecoration(personId = 1, lift = true))
        }
        assertEquals(rows, liftRows(rows, graph, momentsOnly = false, showPins = effective.networks.isEmpty()))
        assertEquals(listOf(pinned, recent), liftRows(rows, graph, momentsOnly = false))
    }

    @Test
    fun eachRailFilterAppliesItsOwnHubFilterAndKeepsTheOthers() {
        val base = HubFilter(unreadOnly = true, profileId = "p1")
        assertEquals(base.copy(hasDraft = true), RailFilter.Drafts.apply(base))
        assertEquals(base.copy(snoozedOnly = true), RailFilter.Snoozed.apply(base))
        assertEquals(base.copy(archivedOnly = true), RailFilter.Archived.apply(base))
        assertEquals(base.copy(mutedOnly = true), RailFilter.Muted.apply(base))
        // The channel applies its filter.
        assertEquals(base.copy(archivedOnly = true), ArchivedChannel.apply(base))
    }

    @Test
    fun railFiltersMatchTheirThreads() {
        val archived = Thread("a", archived = true)
        val snoozed = Thread("s", archived = true, reminder = ReminderInfo(dueTs = 2_000))
        val fired = Thread("f", reminder = ReminderInfo(dueTs = 500, firedTs = 600))
        val drafted = Thread("d", draft = "hello")
        val plain = Thread("p")
        val all = listOf(archived, snoozed, fired, drafted, plain)
        assertEquals(listOf("a", "s"), all.filter(ArchivedChannel::matches).map { it.id })
        assertEquals(listOf("s"), all.filter(SnoozedChannel::matches).map { it.id })
        assertEquals(listOf("d"), all.filter(DraftsChannel::matches).map { it.id })
        assertFalse(snoozePending(fired))
    }

    @Test
    fun railFiltersKeepTheirRememberedKeysLabelsAndEmptyTexts() {
        // The keys are stored as hub.channel, so Drafts and Muted keep theirs.
        assertEquals(listOf("drafts", "snoozed", "archived", "muted", "mentions", "requests"), railFilterChannels.map { it.key })
        assertEquals(listOf("Drafts", "Snoozed", "Archived", "Muted", "Mentions", "Requests"), railFilterChannels.map { it.label })
        assertEquals(listOf("No drafts", "Nothing snoozed", "Nothing archived", "No muted chats", "No unread mentions", "No requests"), RailFilter.entries.map { it.emptyText })
        assertTrue(DraftsChannel.drafts)
        assertFalse(ArchivedChannel.drafts)
        // Every filter is reachable from its rail entry.
        assertEquals(RailFilter.entries.toSet(), RailView.entries.mapNotNull { it.filter }.toSet())
    }

    @Test
    fun everyRailFilterScopesTheFullSearch() {
        // Search under a rail filter is the full ranked search, scoped to it (views.md "Search and filters").
        assertEquals(true, railSearchFilter(ArchivedChannel)?.archivedOnly)
        assertEquals(true, railSearchFilter(SnoozedChannel)?.snoozedOnly)
        assertEquals(true, railSearchFilter(DraftsChannel)?.hasDraft)
        assertEquals(true, railSearchFilter(MutedChannel)?.mutedOnly)
        assertEquals(true, railSearchFilter(RailFilter.Mentions.channel)?.mentionsOnly)
        assertEquals("true", railJson(railSearchFilter(RailFilter.Mentions.channel)!!)["mentions_only"].toString())
        assertEquals("true", railJson(railSearchFilter(ArchivedChannel)!!)["archived_only"].toString())
        assertEquals("true", railJson(railSearchFilter(SnoozedChannel)!!)["snoozed_only"].toString())
    }

    @Test
    fun theEmptyHubSaysWhatIsEmpty() {
        val syncing = Account("whatsapp:1", "chat", "whatsapp", state = "BACKFILLING")
        val connected = Account("whatsapp:1", "chat", "whatsapp", state = "CONNECTED")
        val label = RailChannel("label:1", "Family", network = "", labelId = 1)
        val none = HubFilter()
        // Each filter has its own words, even while an account is still syncing.
        assertEquals("No drafts", hubEmptyText(DraftsChannel, none, "", hubEmpty = true, accounts = listOf(syncing)))
        assertEquals("Nothing archived", hubEmptyText(ArchivedChannel, none, "", hubEmpty = false, accounts = listOf(connected)))
        assertEquals("No muted chats", hubEmptyText(MutedChannel, none, "", hubEmpty = false, accounts = listOf(connected)))
        assertEquals("Nothing snoozed", hubEmptyText(SnoozedChannel, none, "", hubEmpty = false, accounts = listOf(connected)))
        assertEquals("No chats on Signal", hubEmptyText(RailChannel("net:signal", "Signal", "signal"), none, "", false, listOf(connected)))
        assertEquals("No chats on Family", hubEmptyText(label, none, "", false, listOf(connected)))
        assertEquals("No results", hubEmptyText(ArchivedChannel, none, "alice", false, listOf(connected)))
        // The sync wait only while the whole hub is empty and an account is on its first sync.
        assertEquals("Waiting for chats to sync…", hubEmptyText(null, none, "", hubEmpty = true, accounts = listOf(syncing)))
        assertEquals("No chats yet", hubEmptyText(null, none, "", hubEmpty = true, accounts = listOf(connected)))
        assertNull(hubEmptyText(null, none, "", hubEmpty = true, accounts = emptyList()))
    }

    @Test
    fun phoneIsItsOwnGroupFirst() {
        val phone = Account("androidcalllog:device", "calls", "androidcalllog", remoteName = "Phone calls")
        val gmail = Account("gmail:alice@example.com", "email", "gmail", remoteName = "alice@example.com")
        val keys = railChannels(listOf(gmail, phone, signal, whatsapp)).map { it.key }
        assertEquals(listOf("net:androidcalllog", "net:whatsapp", "net:signal", "acct:gmail:alice@example.com"), keys)
        assertEquals(RailGroup.Phone, railGroupOf(PhoneChannel))
        assertEquals("Phone", PhoneChannel.label)
        assertEquals("Phone", networkLabel(PhoneNetwork))
        // No call history account, no Phone entry.
        assertEquals(listOf("net:whatsapp"), railChannels(listOf(whatsapp)).map { it.key })
    }

    @Test
    fun thePhoneFilterKeepsThreadsWithPhoneCalls() {
        val number = Thread("c1", networks = listOf("androidcalllog"))
        val person = Thread("p1", kind = "person", networks = listOf("androidcalllog", "whatsapp"))
        val chatOnly = Thread("p2", kind = "person", networks = listOf("whatsapp"))
        assertTrue(hasPhoneCalls(number))
        assertTrue(hasPhoneCalls(person))
        assertFalse(hasPhoneCalls(chatOnly))
        assertEquals(listOf("c1", "p1"), listOf(number, person, chatOnly).filter(PhoneChannel::matches).map { it.id })
        val f = PhoneChannel.apply(HubFilter(accountIds = listOf("whatsapp:1")))
        assertEquals(listOf("androidcalllog"), f.networks)
        assertEquals(emptyList<String>(), f.accountIds)
    }

    @Test
    fun railCountsStayNarrowAndTheSpacingIsEven() {
        assertEquals("7", railCountText(7))
        assertEquals("99", railCountText(99))
        assertEquals("99+", railCountText(100))
        assertEquals("99+", railCountText(12_345))
        // A 48 dp tile with one gap on each side.
        assertEquals(RailGap * 2 + 48.dp, RailWidth)
    }

    @Test
    fun providerArtworkFitsTheSameSizeAsNavigationGlyphs() {
        val regular = railGlyphSize().dp
        val compact = railGlyphSize(small = true).dp
        assertEquals(25.dp, regular)
        assertEquals(20.dp, compact)
        assertEquals(regular, networkTileMarkSize(48.dp, 1f, regular))
        assertEquals(compact, networkTileMarkSize(40.dp, 0.75f, compact))
        assertEquals(16.dp, networkTileMarkSize(40.dp, 0.4f, compact))
        assertEquals(36.dp, networkTileMarkSize(48.dp, 0.75f, null))
    }

    @Test
    fun backGoesKeyboardSearchInboxThenExit() {
        val whatsappChannel = railChannels(listOf(whatsapp)).single()
        // Searching on WhatsApp with the keyboard up: each Back peels one layer.
        assertEquals(HubBack.ExitSearch, hubBack(searching = true, searchClosable = true, channel = whatsappChannel))
        assertEquals(HubBack.ToInbox, hubBack(searching = false, searchClosable = false, channel = whatsappChannel))
        assertEquals(HubBack.Exit, hubBack(searching = false, searchClosable = false, channel = null))
        // A search area shown without search mode is left first too.
        assertEquals(HubBack.ExitSearch, hubBack(searching = false, searchClosable = true, channel = null))
        // Every kind of rail selection goes back to Inbox, filters included.
        for (c in railFilterChannels + PhoneChannel + RailChannel("label:1", "Family", network = "", labelId = 1)) {
            assertEquals(HubBack.ToInbox, hubBack(false, false, c), c.key)
        }
    }
}
