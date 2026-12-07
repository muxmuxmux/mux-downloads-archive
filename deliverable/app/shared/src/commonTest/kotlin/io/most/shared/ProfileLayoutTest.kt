package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ProfileLayoutTest {
    private val everything = ProfileContent(
        identityRows = 2, reachable = 1, graphOn = true, aboutFacts = 4, places = 2,
        contactFields = setOf(ProfileSection.Contact, ProfileSection.Work),
        googlePhotos = true,
    )

    @Test
    fun messageMeRequiresAnExistingScopedSelfChat() {
        val self = PersonDetail(id = 1, isSelf = true)
        val chat = PersonChannel(id = 10, network = "whatsapp", kind = "dm")
        assertEquals("Message me", profileMessageLabel(self.copy(channels = listOf(chat)), emptyList(), emptyList()))
        assertEquals(null, profileMessageLabel(self.copy(channels = listOf(chat.copy(kind = "event"))), emptyList(), emptyList()))
        assertEquals(null, profileMessageLabel(self.copy(newChats = listOf(NewChatOption(network = "whatsapp", available = true))),
            emptyList(), emptyList()))
        assertEquals("Message", profileMessageLabel(self.copy(isSelf = false, channels = listOf(chat)), emptyList(), emptyList()))
    }

    @Test
    fun alwaysShowIsAvailableForAnIdentifiableCaller() {
        fun actions(p: DiscoveryPreference, self: Boolean = false) =
            profileMenu(ProfileMenuState(discovery = p, isSelf = self)).flatten()
        val caller = DiscoveryPreference(hasPhone = true)
        assertTrue(ProfileAction.AlwaysShow in actions(caller))
        assertTrue(ProfileAction.AutomaticVisibility in actions(caller.copy(alwaysShow = true)))
        assertTrue(ProfileAction.AlwaysShow !in actions(DiscoveryPreference()))
        assertTrue(ProfileAction.AlwaysShow !in actions(caller, self = true))
    }

    @Test
    fun sectionsComeInTheirFixedOrder() {
        assertEquals(
            listOf(ProfileSection.Connections, ProfileSection.About, ProfileSection.Contact, ProfileSection.Work,
                ProfileSection.Places, ProfileSection.Photos, ProfileSection.Channels),
            profileSections(everything),
        )
    }

    @Test
    fun emptySectionsAreLeftOut() {
        assertEquals(emptyList(), profileSections(ProfileContent()))
        assertEquals(listOf(ProfileSection.About, ProfileSection.Channels),
            profileSections(ProfileContent(identityRows = 1)))
        assertEquals(listOf(ProfileSection.Channels), profileSections(ProfileContent(reachable = 1)))
        assertFalse(ProfileSection.Connections in profileSections(everything.copy(graphOn = false)))
        assertFalse(ProfileSection.Places in profileSections(everything.copy(places = 0)))
        assertFalse(ProfileSection.Photos in profileSections(everything.copy(googlePhotos = false)))
    }

    @Test
    fun theUsersOwnProfileGetsNoGraphSectionsButAbout() {
        val self = everything.copy(isSelf = true)
        val shown = profileSections(self)
        assertTrue(ProfileSection.About in shown)
        assertFalse(ProfileSection.Photos in shown)
        assertFalse(ProfileSection.Connections in shown)
        assertTrue(ProfileSection.About in profileSections(self.copy(aboutFacts = 0)))
        assertFalse(ProfileSection.About in profileSections(self.copy(aboutFacts = 0, identityRows = 0)))
    }

    @Test
    fun sectionsStartExpanded() {
        assertTrue(ProfileSection.entries.none(ProfileSectionPrefs::isCollapsed))
    }

    @Test
    fun menuGroupsForAnOrdinaryPerson() {
        val menu = profileMenu(ProfileMenuState(chats = 2, identityRows = 1, canShare = true))
        assertEquals(
            listOf(
                listOf(ProfileAction.Pin, ProfileAction.AllActivity),
                listOf(ProfileAction.ChooseName, ProfileAction.ChoosePhoto, ProfileAction.Merge),
                listOf(ProfileAction.Mute, ProfileAction.Snooze, ProfileAction.Archive),
                listOf(ProfileAction.Labels),
                listOf(ProfileAction.ThisIsMe),
                listOf(ProfileAction.Share, ProfileAction.Copy),
            ),
            menu,
        )
    }

    @Test
    fun menuFollowsThePersonsState() {
        val items = profileMenu(ProfileMenuState(pinned = true, chats = 1, muted = true, archived = true,
            reminder = ReminderInfo(dueTs = 100), identityRows = 3)).flatten()
        assertTrue(ProfileAction.Unpin in items && ProfileAction.Pin !in items)
        assertTrue(ProfileAction.Unmute in items && ProfileAction.Mute !in items)
        assertTrue(ProfileAction.Unarchive in items && ProfileAction.Archive !in items)
        assertTrue(ProfileAction.Unsnooze in items && ProfileAction.ClearSnooze !in items)
        assertEquals(1, items.count { it == ProfileAction.Merge })
        assertFalse(ProfileAction.Share in items)

        val due = profileMenu(ProfileMenuState(reminder = ReminderInfo(dueTs = 100, firedTs = 120))).flatten()
        assertTrue(ProfileAction.ClearSnooze in due && ProfileAction.Unsnooze !in due)
    }

    @Test
    fun anEmailOnlyPersonHasNoMute() {
        val items = profileMenu(ProfileMenuState(chats = 0)).flatten()
        assertFalse(ProfileAction.Mute in items || ProfileAction.Unmute in items)
        assertTrue(ProfileAction.Archive in items)
    }

    @Test
    fun theUsersOwnProfileHasNoThreadActions() {
        assertEquals(
            listOf(listOf(ProfileAction.AllActivity), listOf(ProfileAction.ChooseName, ProfileAction.ChoosePhoto), listOf(ProfileAction.Copy)),
            profileMenu(ProfileMenuState(isSelf = true, hasThread = false, chats = 2, identityRows = 1)),
        )
    }

    @Test
    fun ownProfileWithSeveralIdentitiesRetainsTheEditor() {
        val menu = profileMenu(ProfileMenuState(isSelf = true, hasThread = false, identityRows = 2))
        assertEquals(listOf(ProfileAction.ChooseName, ProfileAction.ChoosePhoto, ProfileAction.Merge), menu[1])
    }

    @Test
    fun preferencesAppearInTheMenuWhenAvailable() {
        val groups = profileMenu(ProfileMenuState(canTranslate = true, loadsRemoteImages = true))
        assertTrue(listOf(ProfileAction.Labels, ProfileAction.Translation, ProfileAction.RemoteImages) in groups)
        assertEquals("Archive conversation", ProfileAction.Archive.label)
        assertEquals("Unarchive conversation", ProfileAction.Unarchive.label)
    }

    @Test
    fun everyMenuItemHasAnIcon() {
        for (a in ProfileAction.entries) profileActionIcon(a)
    }

    @Test
    fun summaryJoinsWhatIsKnown() {
        val facts = listOf(
            GraphFact(predicate = "born_on", label = "Birthday", text = "4 July 1990 (36)"),
            GraphFact(predicate = "known_since", label = "Known since", text = "Mar 2015 (photos)"),
            GraphFact(predicate = "photos", label = "In your photos", text = "34 photos · last Aug 2026"),
            GraphFact(predicate = "photo_home", label = "Probably lives in", text = "Vienna"),
            GraphFact(predicate = "photo_place", label = "Places together", text = "Vienna · 14 photos · Aug 2026"),
        )
        assertEquals("Known since Mar 2015 · 34 photos · Vienna", profileSummary(facts, listOf("WhatsApp")))
    }

    @Test
    fun summaryPrefersTheirOwnCityAndLeavesOutWhatIsUnknown() {
        val facts = listOf(
            GraphFact(predicate = "photo_home", text = "Graz"),
            GraphFact(predicate = "lives_in", text = "Vienna"),
        )
        assertEquals("Vienna", profileSummary(facts, emptyList()))
        assertEquals("1 photo", profileSummary(listOf(GraphFact(predicate = "photos", text = "1 photo · last Jan 2020")), emptyList()))
    }

    @Test
    fun summaryFallsBackToNetworks() {
        assertEquals("WhatsApp · Telegram · Email", profileSummary(emptyList(), listOf("WhatsApp", "Telegram", "WhatsApp", "Email", "Signal")))
        assertEquals("", profileSummary(emptyList(), emptyList()))
    }

    @Test
    fun copyDetailsListsNameAndHandles() {
        val rows = identityRows(listOf(
            IdentityInfo(1, network = "whatsapp", nativeId = "16135550101", phones = listOf("+16135550101")),
            IdentityInfo(2, network = "gmail", nativeId = "alice@example.com", emails = listOf("alice@example.com")),
        ))
        assertEquals("Alice\n+16135550101\nalice@example.com", profileCopyText("Alice", rows))
    }

}
