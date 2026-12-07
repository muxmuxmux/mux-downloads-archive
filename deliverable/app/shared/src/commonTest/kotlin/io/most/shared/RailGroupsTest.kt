package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The rail's groups, order and edit mode (views.md "Channel rail"). */
class RailGroupsTest {
    private val whatsapp = Account("whatsapp:1", "chat", "whatsapp")
    private val telegram = Account("telegram:5", "chat", "telegram")
    private val gmail = Account("gmail:alice@example.com", "email", "gmail", remoteName = "alice@example.com")
    private val outlook = Account("outlook:alice@example.com", "email", "outlook", remoteName = "alice@example.com")
    private val views = listOf(RailView.Inbox, RailView.Archived, RailView.Muted)

    private fun sections(
        accounts: List<Account>, layout: RailLayout = RailLayout(), labels: List<RailChannel> = emptyList(),
        editing: Boolean = false,
    ) = railSections(views, railChannels(accounts), labels, layout, editing)

    @Test
    fun aGroupOfOneShowsItsMemberAndAnEmptyGroupIsGone() {
        val s = sections(listOf(whatsapp, gmail, outlook))
        assertEquals(listOf(RailGroup.Chats, RailGroup.Email), s.groups.map { it.group })
        val chats = s.groups[0]
        assertTrue(chats.single)
        assertFalse(chats.grouped)
        assertEquals(listOf("net:whatsapp", "group:email"), s.networkRows.map { it.key })
        assertEquals(listOf("net:whatsapp"), chats.members.map { it.key })
        assertFalse(s.groups[1].single)
        // No Phone, Social, GitHub or Nearby accounts: those groups are not there at all.
        assertTrue(s.groups.none { it.group == RailGroup.Phone || it.group == RailGroup.Social })
    }

    @Test
    fun aGroupFiltersToAllItsMembersAndAMemberNarrows() {
        val s = sections(listOf(whatsapp, telegram, gmail, outlook))
        val email = s.groups.first { it.group == RailGroup.Email }
        val f = email.entry.apply(HubFilter(accountIds = listOf("x")))
        assertEquals(listOf("gmail", "outlook"), f.networks)
        assertEquals(emptyList<String>(), f.accountIds)
        val mail = Thread("m", networks = listOf("outlook"))
        val chat = Thread("c", networks = listOf("telegram"))
        assertTrue(email.entry.matches(mail))
        assertFalse(email.entry.matches(chat))
        // A member narrows to its account.
        val gmailMember = email.members.first { it.network == "gmail" }
        assertEquals(listOf("gmail:alice@example.com"), gmailMember.apply(HubFilter()).accountIds)
        assertFalse(gmailMember.matches(mail.copy(accountIds = listOf("outlook:alice@example.com"))))
        // Search under the group follows the same scope.
        assertEquals(listOf("gmail", "outlook"), railSearchFilter(email.entry)?.networks)
    }

    @Test
    fun tappingAGroupExpandsItAndTappingItAgainFoldsIt() {
        val s = sections(listOf(whatsapp, telegram, gmail, outlook))
        val chats = s.groups.first { it.group == RailGroup.Chats }
        val email = s.groups.first { it.group == RailGroup.Email }
        // Folded: a tap expands it and filters to the whole group.
        val first = tapRailGroup(chats, emptySet(), null, s.groups)
        assertEquals(setOf("group:chats"), first.expanded)
        assertEquals(chats.entry, first.pick)
        // Tapped again with the group selected: it folds, and the selection stays on the group.
        val second = tapRailGroup(chats, first.expanded, chats.entry, s.groups)
        assertEquals(emptySet(), second.expanded)
        assertNull(second.pick)
        assertEquals(emptySet(), railExpandedKeys(second.expanded, chats.entry, s.groups))
        // A third tap expands it again: the toggle is not undone by the selection.
        assertEquals(setOf("group:chats"), tapRailGroup(chats, second.expanded, chats.entry, s.groups).expanded)
        // Several groups can be open, and selecting elsewhere does not fold them.
        val both = tapRailGroup(email, first.expanded, chats.entry, s.groups).expanded
        assertEquals(setOf("group:chats", "group:email"), both)
        assertEquals(both, railExpandedKeys(both, null, s.groups))
        // Folding an expanded group that is not selected leaves the selection alone.
        assertNull(tapRailGroup(email, both, null, s.groups).pick)
    }

    @Test
    fun aSelectedMembersGroupStaysOpenAndFoldingItSelectsTheGroup() {
        val s = sections(listOf(whatsapp, telegram, gmail, outlook))
        val chats = s.groups.first { it.group == RailGroup.Chats }
        val member = chats.members.first()
        // Under its own selected member a group shows expanded, even if not in the saved set.
        assertEquals(setOf("group:chats"), railExpandedKeys(emptySet(), member, s.groups))
        // Folding it moves the selection to the whole group, so the filter never names a hidden tile.
        val fold = tapRailGroup(chats, setOf("group:chats"), member, s.groups)
        assertEquals(emptySet(), fold.expanded)
        assertEquals(chats.entry, fold.pick)
        assertEquals(emptySet(), railExpandedKeys(fold.expanded, fold.pick, s.groups))
        // In edit mode a tap only expands or folds, and the selection does not hold a group open.
        val edit = tapRailGroup(chats, emptySet(), member, s.groups, editing = true)
        assertEquals(setOf("group:chats"), edit.expanded)
        assertNull(edit.pick)
        assertEquals(emptySet(), railExpandedKeys(emptySet(), member, s.groups, editing = true))
        assertNull(tapRailGroup(chats, setOf("group:chats"), member, s.groups, editing = true).pick)
        // A single-member group is never shown expanded.
        val single = sections(listOf(whatsapp, gmail, outlook))
        assertEquals(emptySet(), railExpandedKeys(setOf("group:chats"), null, single.groups))
    }

    @Test
    fun theExpandedGroupsAreRemembered() {
        val keys = setOf("group:email", "group:chats")
        assertEquals("group:chats,group:email", encodeRailExpanded(keys))
        assertEquals(keys, decodeRailExpanded(encodeRailExpanded(keys)))
        assertEquals(emptySet(), decodeRailExpanded(null))
        assertEquals(emptySet(), decodeRailExpanded(""))
        // The old Deliveries group is now inside Shopping.
        assertEquals(setOf("group:shopping"), decodeRailExpanded("group:deliveries"))
    }

    @Test
    fun backGoesMemberGroupInbox() {
        val s = sections(listOf(whatsapp, telegram, gmail, outlook))
        val chats = s.groups.first { it.group == RailGroup.Chats }
        val member = chats.members.first()
        assertEquals(chats.entry, railParent(member, s.groups))
        assertNull(railParent(chats.entry, s.groups))
        // Back: member → group → Inbox → leave.
        assertEquals(HubBack.ToGroup, hubBack(false, false, member, parent = railParent(member, s.groups)))
        assertEquals(HubBack.ToInbox, hubBack(false, false, chats.entry, parent = railParent(chats.entry, s.groups)))
        assertEquals(HubBack.Exit, hubBack(false, false, null))
        // A single-member group's member has no group to go back to.
        val single = sections(listOf(whatsapp, gmail, outlook))
        val wa = single.groups.first { it.group == RailGroup.Chats }.members.single()
        assertNull(railParent(wa, single.groups))
        // Edit mode is left first, before anything else.
        assertEquals(HubBack.ExitEdit, hubBack(true, true, member, parent = chats.entry, editing = true))
    }

    @Test
    fun developerGroupsOneGitHubAccountAndKeepsItsOrganizationsWithIt() {
        val github = Account("github:alice", "code", "github", loginId = "alice")
        val org = RailChannel("repo:github:alice/acme/*", "acme", "github", accountId = "github:alice", repo = "repo:github:alice/acme/*")
        val members = railChannels(listOf(github)) + org
        val s = railSections(views, members, emptyList(), RailLayout())
        val gh = s.groups.single()
        assertTrue(gh.single)
        assertTrue(gh.grouped)
        assertEquals("Developer", gh.entry.label)
        assertEquals(listOf("group:github"), s.networkRows.map { it.key })
        assertEquals(listOf("acct:github:alice", org.key), gh.members.map { it.key })
        val flat = railSections(views, members, emptyList(), RailLayout().withGrouping(RailGroup.GitHub, RailGrouping.Ungroup))
        assertEquals(listOf("acct:github:alice"), flat.networkRows.map { it.key })
        val row = flat.networkRows.single()
        assertEquals(listOf(org), row.group.childrenOf(requireNotNull(row.member)))
        assertNull(railParent(org, flat.groups))
    }

    @Test
    fun automaticGroupingCountsVisibleMembersAndExplicitChoicesSurviveProfiles() {
        val old = RailLayout.decode("""{"order":["group:email","group:chats"],"hidden":["net:telegram"]}""")
        val accounts = listOf(whatsapp, telegram, gmail, outlook)
        assertEquals(RailGrouping.Automatic, old.groupingFor(RailGroup.Chats))
        assertEquals(listOf("group:email", "net:whatsapp"), sections(accounts, old).networkRows.map { it.key })
        val forced = RailLayout.decode(old.withGrouping(RailGroup.Chats, RailGrouping.Group).encode())
        val one = sections(listOf(whatsapp), forced)
        assertEquals(listOf("group:chats"), one.networkRows.map { it.key })
        assertEquals(setOf("group:chats"), railExpandedKeys(emptySet(), one.groups.single().members.single(), one.groups))
        assertFalse(sections(accounts, forced).showsChannel("net:telegram"))
        assertTrue(sections(accounts, forced, editing = true).showsChannel("net:telegram"))
        val flat = sections(accounts, forced.withGrouping(RailGroup.Chats, RailGrouping.Ungroup))
        assertEquals("net:whatsapp", railSelectedGroup(RailGroup.Chats, flat.groups)?.key)
        val unhidden = forced.show("net:telegram").withGrouping(RailGroup.Chats, RailGrouping.Ungroup)
        assertEquals(listOf("group:email", "net:whatsapp", "net:telegram"), sections(accounts, unhidden).networkRows.map { it.key })
        assertNull(railSelectedGroup(RailGroup.Chats, sections(accounts, unhidden).groups))
        assertEquals(listOf("group:email", "group:chats"),
            sections(accounts, unhidden.withGrouping(RailGroup.Chats, RailGrouping.Automatic)).networkRows.map { it.key })
    }

    @Test
    fun independentNetworksCanMoveAndRegroupWithoutLosingTheirMemberOrder() {
        val accounts = listOf(whatsapp, telegram, gmail, outlook)
        val base = RailLayout(order = listOf("group:email", "group:chats"),
            members = mapOf("group:chats" to listOf("net:telegram", "net:whatsapp")))
            .withGrouping(RailGroup.Chats, RailGrouping.Ungroup)
        val rows = sections(accounts, base).networkRows
        assertEquals(listOf("group:email", "net:telegram", "net:whatsapp"), rows.map { it.key })
        val moved = RailLayout.decode(base.movedNetworks(rows, 2, 0).encode())
        assertEquals(listOf("net:whatsapp", "group:email", "net:telegram"), sections(accounts, moved).networkRows.map { it.key })

        val grouped = moved.withGrouping(RailGroup.Chats, RailGrouping.Group)
        val inGroup = sections(accounts, grouped)
        assertEquals(listOf("group:chats", "group:email"), inGroup.networkRows.map { it.key })
        val members = inGroup.groups.first().primary.map { it.key }
        assertEquals(listOf("net:whatsapp", "net:telegram"), members)
        assertEquals(moved, grouped.withGrouping(RailGroup.Chats, RailGrouping.Ungroup))
        val reordered = grouped.movedMember("group:chats", members, 1, 0).withGrouping(RailGroup.Chats, RailGrouping.Ungroup)
        assertEquals(listOf("net:telegram", "net:whatsapp", "group:email"), sections(accounts, reordered).networkRows.map { it.key })

        val smallerProfile = sections(listOf(telegram, gmail, outlook), moved).networkRows
        val profileMove = moved.movedNetworks(smallerProfile, 1, 0)
        assertEquals(moved.members["group:chats"], profileMove.members["group:chats"])
        assertTrue("net:whatsapp" in profileMove.order)
    }

    @Test
    fun editKeepsHiddenEntriesAndUngroupedHeadersInTheirSavedSlots() {
        val accounts = listOf(whatsapp, telegram, gmail, outlook)
        val labels = listOf(
            RailChannel("label:1", "Family", network = "", labelId = 1),
            RailChannel("label:2", "Work", network = "", labelId = 2),
        )
        val saved = RailLayout.decode("""
            {
                "order":["view:muted","view:archived","view:inbox","group:email","net:telegram","group:chats","net:whatsapp","label:2","label:1"],
                "members":{"group:chats":["net:telegram","net:whatsapp"]},
                "hidden":["view:archived","net:telegram","label:2"],
                "grouping":{"group:chats":"ungroup"}
            }
        """.trimIndent())
        val edit = sections(accounts, saved, labels, editing = true)
        val expected = listOf("group:email", "net:telegram", "group:chats", "net:whatsapp")
        assertEquals(expected, edit.networkRows.map { it.key })
        assertEquals(listOf("label:2", "label:1"), edit.labels.map { it.key })
        assertEquals(listOf(RailView.Muted, RailView.Archived, RailView.Inbox), edit.views.filter { it in views })
        val normal = sections(accounts, saved, labels)
        assertEquals(listOf("group:email", "net:whatsapp"), normal.networkRows.map { it.key })
        assertEquals(listOf("label:1"), normal.labels.map { it.key })
        assertEquals(listOf(RailView.Muted, RailView.Inbox), normal.views)

        val restored = saved.show(RailView.Archived.layoutKey).show("net:telegram").show("label:2")
        val restoredEdit = sections(accounts, restored, labels, editing = true)
        assertEquals(expected, restoredEdit.networkRows.map { it.key })
        assertEquals(edit.views, restoredEdit.views)
        assertEquals(edit.labels, restoredEdit.labels)
        assertEquals(expected.filterNot { it == "group:chats" }, sections(accounts, restored, labels).networkRows.map { it.key })
        val chats = edit.groups.first { it.group == RailGroup.Chats }
        val regrouped = saved.toggleGrouping(chats)
        val groupedEdit = sections(accounts, regrouped, labels, editing = true)
        val groupedChats = groupedEdit.groups.first { it.group == RailGroup.Chats }
        assertEquals(RailGrouping.Group, regrouped.groupingFor(RailGroup.Chats))
        assertEquals(listOf("group:email", "group:chats"), groupedEdit.networkRows.map { it.key })
        assertEquals(listOf("net:telegram", "net:whatsapp"), groupedChats.primary.map { it.key })
        assertEquals(edit, sections(accounts, regrouped.toggleGrouping(groupedChats), labels, editing = true))

        val hiddenGroup = saved.hide("group:chats")
        assertEquals(edit, sections(accounts, hiddenGroup, labels, editing = true))
        assertEquals(listOf("group:email"), sections(accounts, hiddenGroup, labels).networkRows.map { it.key })
        val moved = saved.movedNetworks(edit.networkRows, 3, 0)
        val movedRows = listOf("net:whatsapp", "group:email", "net:telegram", "group:chats")
        assertEquals(movedRows, sections(accounts, moved, labels, editing = true).networkRows.map { it.key })
        assertEquals(movedRows, sections(accounts, moved.show("net:telegram"), labels, editing = true).networkRows.map { it.key })
    }

    @Test
    fun directGroupingToggleUsesTheEffectiveLayoutAndKeepsFoldStateSeparate() {
        val accounts = listOf(whatsapp, telegram)
        val base = RailLayout()
        val expanded = setOf("group:chats")
        val auto = sections(accounts, base, editing = true).groups.single()
        assertTrue(auto.grouped)
        val flat = base.toggleGrouping(auto)
        val flatGroup = sections(accounts, flat, editing = true).groups.single()
        assertEquals(RailGrouping.Ungroup, flat.groupingFor(RailGroup.Chats))
        assertEquals(emptySet(), railExpandedKeys(expanded, null, listOf(flatGroup), editing = true))
        val grouped = flat.toggleGrouping(flatGroup)
        val groupedRows = sections(accounts, grouped, editing = true).groups
        assertEquals(RailGrouping.Group, grouped.groupingFor(RailGroup.Chats))
        assertEquals(expanded, railExpandedKeys(expanded, null, groupedRows, editing = true))
    }

    @Test
    fun dragSwapsOnlyAfterCrossingAMeasuredNeighbourMidpoint() {
        assertEquals(0f, railDragStep(22f, above = 40, below = 40, gap = 4f))
        assertEquals(44f, railDragStep(23f, above = 40, below = 40, gap = 4f))
        assertEquals(-44f, railDragStep(-23f, above = 40, below = 60, gap = 4f))
        assertEquals(0f, railDragStep(-80f, above = null, below = 40, gap = 4f))
    }

    @Test
    fun anEntryAddedLaterTakesItsDefaultPlace() {
        // "c" follows "b" by default, so it goes right after "b".
        assertEquals(listOf("b", "c", "a"), applyOrder(listOf("a", "b", "c"), listOf("b", "a")))
        // "x" follows "a" by default, so it goes right after "a" in the user's order.
        assertEquals(listOf("c", "a", "x", "b"), applyOrder(listOf("a", "x", "b", "c"), listOf("c", "a", "b")))
        // First by default, first among the user's order; keys no longer there are dropped.
        assertEquals(listOf("z", "b", "a"), applyOrder(listOf("z", "a", "b"), listOf("gone", "b", "a")))
    }

    @Test
    fun reorderAndHideAreRememberedAndSurviveARestart() {
        val shown = sections(listOf(whatsapp, telegram, gmail, outlook)).groups.map { it.entry.key }
        assertEquals(listOf("group:chats", "group:email"), shown)
        var layout = RailLayout().moved(shown, 1, 0)
        layout = layout.movedMember("group:email", listOf("acct:gmail:alice@example.com", "acct:outlook:alice@example.com"), 1, 0)
        layout = layout.hide("net:telegram").hide(RailView.Archived.layoutKey)
        val restored = RailLayout.decode(layout.encode())
        assertEquals(layout, restored)
        val s = sections(listOf(whatsapp, telegram, gmail, outlook), restored)
        assertEquals(listOf(RailGroup.Email, RailGroup.Chats), s.groups.map { it.group })
        assertEquals(listOf("acct:outlook:alice@example.com", "acct:gmail:alice@example.com"), s.groups[0].members.map { it.key })
        // Telegram hidden: Chats is left with WhatsApp alone, shown as itself.
        assertTrue(s.groups[1].single)
        assertEquals(listOf(RailView.Inbox, RailView.Muted), s.views)
        assertFalse(s.showsChannel("net:telegram"))
        assertTrue(sections(listOf(whatsapp, telegram, gmail, outlook), restored, editing = true).showsChannel("net:telegram"))
        // Showing it again puts it back.
        assertEquals(listOf(RailView.Inbox, RailView.Archived, RailView.Muted), sections(listOf(whatsapp), restored.show(RailView.Archived.layoutKey)).views)
        // Inbox can't be hidden; a bad saved value is the default layout.
        assertEquals(RailLayout(), RailLayout().hide(RailLayout.InboxKey))
        assertEquals(RailLayout(), RailLayout.decode("not json"))
    }

    @Test
    fun anOrderSavedInOneProfileKeepsTheOthersEntries() {
        // Moving the two shown groups keeps a third, not shown in this profile, in the saved order.
        val layout = RailLayout(order = listOf("group:github", "group:chats", "group:email")).moved(listOf("group:chats", "group:email"), 1, 0)
        assertEquals(listOf("group:email", "group:chats", "group:github"), layout.order)
    }

    @Test
    fun hidingAGroupHidesItWholeAndEachLabelIsItsOwnEntry() {
        val family = RailChannel("label:1", "Family", network = "", labelId = 1)
        val work = RailChannel("label:2", "Work", network = "", labelId = 2)
        val s = sections(listOf(whatsapp, telegram), RailLayout().hide("group:chats"), listOf(family, work))
        assertTrue(s.groups.isEmpty())
        val edit = sections(listOf(whatsapp, telegram), RailLayout().hide("group:chats"), listOf(family, work), editing = true)
        assertEquals(listOf("group:chats"), edit.networkRows.map { it.key })
        assertEquals(listOf(family, work), s.labels)
        val moved = sections(listOf(whatsapp), RailLayout().moved(listOf("label:1", "label:2"), 0, 1), listOf(family, work))
        assertEquals(listOf(work, family), moved.labels)
    }

    @Test
    fun editModeIsEnteredByEditOrALongPressAndLeftByDoneOrBack() {
        val normal = RailEdit()
        assertFalse(normal.showsAdd)
        assertNull(normal.back())
        val editing = normal.toggle()
        assertTrue(editing.editing)
        assertTrue(editing.showsAdd)
        assertEquals(editing, normal.longPress())
        assertEquals(editing, editing.longPress())
        // Done and Back both leave.
        assertEquals(normal, editing.toggle())
        assertEquals(normal, editing.back())
    }

    @Test
    fun aRememberedGroupOrMemberIsRestoredFromTheAccounts() {
        val keys = railRestorable(listOf(whatsapp, telegram, gmail)).map { it.key }
        for (k in listOf("group:chats", "group:email", "net:whatsapp", "trk:deliveries", "group:travel", "trk:flights", "kind:marketplace")) {
            assertTrue(k in keys, k)
        }
    }

    @Test
    fun marketplaceIsShoppingWhenThereAreMarketplaceChats() {
        val messenger = Account("messenger:1", "chat", "messenger")
        assertEquals(listOf("net:messenger"), railChannels(listOf(messenger)).map { it.key })
        val rail = railChannels(listOf(messenger), listOf(Thread("m", kind = "marketplace")))
        assertEquals(listOf("net:messenger", "kind:marketplace"), rail.map { it.key })
        assertEquals(RailGroup.Shopping, railGroupOf(rail[1]))
        assertTrue("marketplace" in railGroupEntry(RailGroup.Shopping, listOf(rail[1])).apply(HubFilter()).trackingTypes)
        assertTrue(railGroupEntry(RailGroup.Shopping, listOf(rail[1])).matches(Thread("m", kind = "marketplace")))
    }

    @Test
    fun shoppingHoldsOrdersDeliveriesReturnsPriceWatchesAndMarketplace() {
        val threads = listOf(Thread("o", trackingType = "orders"), Thread("r", trackingType = "returns"),
            Thread("w", trackingType = "pricewatch"), Thread("k", trackingType = "marketplace"), Thread("d", trackingType = "deliveries"),
            Thread("f", trackingType = "flights"))
        val rail = railChannels(emptyList(), threads)
        assertEquals(listOf("trk:flights", "trk:orders", "trk:deliveries", "trk:returns", "trk:pricewatch", "kind:marketplace"),
            rail.map { it.key })
        assertEquals(RailGroup.Travel, railGroupOf(rail[0]))
        assertTrue(rail.drop(1).all { railGroupOf(it) == RailGroup.Shopping })
        val entry = railGroupEntry(RailGroup.Shopping, rail.drop(1))
        assertEquals(listOf("o", "r", "w", "k", "d"), threads.filter(entry::matches).map { it.id })
        assertEquals(listOf("k"), threads.filter(rail[5]::matches).map { it.id })
        assertEquals(listOf("d"), threads.filter(rail[2]::matches).map { it.id })
        assertTrue("trk:orders" in railRestorable(emptyList()).map { it.key })
        // There is no Deliveries group any more; Shopping is one group with Deliveries among its members.
        assertTrue(RailGroup.entries.none { it.key == "deliveries" })
        val s = railSections(views, rail, emptyList(), RailLayout())
        assertEquals(listOf(RailGroup.Travel, RailGroup.Shopping), s.groups.map { it.group })
        assertEquals(Glyphs.Parcel, railChannelIcon(DeliveriesChannel))
    }

    @Test
    fun aLayoutSavedWithTheDeliveriesGroupIsMigratedKeepingTheUsersChoices() {
        val threads = listOf(Thread("o", trackingType = "orders"), Thread("d", trackingType = "deliveries"),
            Thread("r", trackingType = "returns"), Thread("f", trackingType = "flights"))
        val members = railChannels(listOf(whatsapp, telegram), threads)
        // The user put Deliveries first and never placed Shopping: Shopping takes Deliveries' place.
        val saved = RailLayout(order = listOf("group:deliveries", "group:chats", "group:travel"),
            members = mapOf("group:chats" to listOf("net:telegram", "net:whatsapp"), "group:deliveries" to listOf("trk:deliveries")),
            hidden = listOf("view:archived"))
        val migrated = RailLayout.decode(saved.encode())
        assertEquals(listOf("group:shopping", "group:chats", "group:travel"), migrated.order)
        assertEquals(mapOf("group:chats" to listOf("net:telegram", "net:whatsapp")), migrated.members)
        assertEquals(listOf("view:archived"), migrated.hidden)
        val s = railSections(views, members, emptyList(), migrated)
        assertEquals(listOf(RailGroup.Shopping, RailGroup.Chats, RailGroup.Travel), s.groups.map { it.group })
        // Deliveries takes its default place in Shopping, right after Orders; the user's Chats order stays.
        assertEquals(listOf("trk:orders", "trk:deliveries", "trk:returns"), s.groups[0].members.map { it.key })
        assertEquals(listOf("net:telegram", "net:whatsapp"), s.groups[1].members.map { it.key })
        // Where the user placed Shopping, it keeps its own place and the old key is dropped.
        val placed = RailLayout(order = listOf("group:deliveries", "group:shopping", "group:chats"),
            members = mapOf("group:shopping" to listOf("trk:returns", "trk:orders"))).migrated()
        assertEquals(listOf("group:shopping", "group:chats"), placed.order)
        assertEquals(listOf("trk:returns", "trk:orders", "trk:deliveries"),
            railSections(views, members, emptyList(), placed).groups.first { it.group == RailGroup.Shopping }.members.map { it.key })
        // A hidden Deliveries group stays hidden, as Shopping's Deliveries member.
        val hidden = RailLayout(hidden = listOf("group:deliveries", "net:telegram")).migrated()
        assertEquals(listOf("trk:deliveries", "net:telegram"), hidden.hidden)
        assertEquals(listOf("trk:orders", "trk:returns"),
            railSections(views, members, emptyList(), hidden).groups.first { it.group == RailGroup.Shopping }.members.map { it.key })
        // A hidden Shopping with Deliveries shown: Deliveries keeps its place and the rest of Shopping stays hidden.
        val hiddenShopping = RailLayout(order = listOf("group:chats", "group:deliveries", "group:shopping"),
            hidden = listOf("group:shopping")).migrated()
        assertEquals(listOf("group:chats", "group:shopping"), hiddenShopping.order)
        assertFalse(hiddenShopping.isHidden("group:shopping"))
        val shown = railSections(views, members, emptyList(), hiddenShopping).groups
        // Travel, never placed by the user, follows Chats by default, and Shopping (just Deliveries) comes after it.
        assertEquals(listOf(RailGroup.Chats, RailGroup.Travel, RailGroup.Shopping), shown.map { it.group })
        assertEquals(listOf("trk:deliveries"), shown[2].members.map { it.key })
        assertTrue(shown[2].single)
        // A layout without the old group is left exactly as it was.
        val current = RailLayout(order = listOf("group:email"), hidden = listOf("group:shopping"))
        assertEquals(current, current.migrated())
        // A remembered selection of the old group is the Deliveries member now.
        assertEquals("trk:deliveries", migrateRailKey("group:deliveries"))
        assertEquals("group:chats", migrateRailKey("group:chats"))
        assertTrue(migrateRailKey("group:deliveries") in railRestorable(emptyList()).map { it.key })
    }
}
