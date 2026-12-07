package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class SettingsRoutesTest {
    @Test
    fun settingsGroupTitlesAreUniqueAndSubpagesHaveAHome() {
        assertEquals(SettingsGroups.size, SettingsGroups.map { it.title }.toSet().size, "group titles are unique")
        // Every page that is not a group sits under one.
        for (s in SettingsSection.entries) assertTrue(s in SettingsGroups || s.parentSection in SettingsGroups, s.key)
    }

    @Test
    fun accountExportsAndGlobalSettingsRouteThroughAccounts() {
        assertEquals(SettingsSection.Accounts, SettingsGroups[0])
        assertEquals(SettingsSection.Accounts, SettingsSection.GooglePhotos.parentSection)
        assertEquals(Screen.SettingsPage(SettingsSection.GooglePhotos), settingsRouteScreen("gphotos"))
        assertEquals(SettingsSection.Accounts, SettingsSection.AccountsGlobal.parentSection)
        assertEquals(Screen.SettingsPage(SettingsSection.AccountsGlobal), settingsRouteScreen("account-global-settings"))
        for (key in listOf("linkedin-import", "messenger-import", "instagram-import")) {
            assertEquals(Screen.Accounts, settingsRouteScreen(key))
        }
        for (key in listOf("import", "mux-import")) {
            assertNull(settingsRoute(key))
        }
    }

    @Test
    fun muxAIAndMcpServerHaveIndependentSettingsEntries() {
        assertEquals(
            listOf(SettingsSection.Accounts, SettingsSection.MuxAI, SettingsSection.McpServer),
            SettingsGroups.take(3),
        )
        assertEquals(Screen.SettingsPage(SettingsSection.MuxAI), settingsRouteScreen("mux-ai"))
        assertEquals(Screen.McpServer, settingsRouteScreen("mcp-server"))
        assertEquals("Mux AI", settingsItem("mux-ai").label)
        assertEquals("MCP server", settingsItem("mcp-server").label)
    }

    @Test
    fun developerKeepsLogsReachableAndDoesNotAdvertiseExperimentalSwitches() {
        assertTrue(SettingsSection.Developer in SettingsGroups)
        assertTrue(SettingsSection.Logs !in SettingsGroups)
        assertEquals(SettingsSection.Developer, SettingsSection.Logs.parentSection)
        assertEquals(Screen.SettingsPage(SettingsSection.Developer), settingsRouteScreen("developer"))
        assertEquals(Screen.Logs, settingsRouteScreen("logs"))
        assertEquals(Screen.Logs, settingsRouteScreen("diagnostics"))
        assertEquals("Developer › Logs", settingsPath(settingsItem("logs")))
        assertTrue(searchSettings("what's new").isEmpty())
        assertNull(settingsRoute("developer.whats_new"))
    }

    @Test
    fun everyRouteResolves() {
        for ((key, target) in SettingsRoutes) {
            assertEquals(target, settingsRoute(key), key)
            assertNotNull(target.title(), "$key has no destination title")
            assertNotNull(target.screen() ?: target.hubChannel(), "$key opens no destination")
        }
        for (s in SettingsSection.entries) assertNotNull(settingsRoute(s.key), s.key)
        for (i in SettingsItems) assertNotNull(settingsRoute(i.key), i.key)
        // An unknown key opens Settings itself, never nothing.
        assertNull(settingsRoute("no-such-page"))
        assertEquals(Screen.Settings, settingsRouteScreen("no-such-page"))
    }

    @Test
    fun noRowLeadsSomewhereItsLabelDoesNotSay() {
        for (i in SettingsItems) {
            val target = i.target ?: continue
            if (i.shortcutTo == null) {
                assertEquals(i.label, target.title(), "row ${i.key} opens ${target.title()}")
            } else {
                // A shortcut names the canonical place it opens.
                assertEquals(target.path(), i.shortcutTo, "shortcut ${i.key}")
                assertTrue(i.page != (target as? SettingsTarget.Page)?.section?.parentSection, "shortcut ${i.key} points into its own page")
            }
        }
        // A group row opens its own page or screen.
        for (s in SettingsGroups) assertEquals(s.title, s.target.title())
        // Notifications is a page of its own, not a link to Accounts.
        assertEquals(SettingsTarget.Page(SettingsSection.Notifications), settingsRoute("notifications"))
    }

    @Test
    fun keysAndLabelsAreUniqueWherePeopleSeeThem() {
        assertEquals(SettingsItems.size, SettingsItems.map { it.key }.toSet().size)
        val paths = SettingsItems.map { settingsPath(it) }
        assertEquals(paths.size, paths.toSet().size, "two rows with the same path: ${paths.groupBy { it }.filter { it.value.size > 1 }.keys}")
    }

    @Test
    fun searchFindsSettingsByNameAndKeyword() {
        fun first(q: String) = searchSettings(q).firstOrNull()?.key
        assertEquals("quiet-hours", first("quiet"))
        assertEquals("codes", first("one-time"))
        assertTrue(searchSettings("otp").any { it.key == "codes" })
        assertEquals("incognito", first("read receipts"))
        assertTrue(searchSettings("bimi").any { it.key == "sender-logos" })
        assertTrue(searchSettings("language").any { it.key == "voice" })
        assertTrue(searchSettings("unrestricted").any { it.key == "background-checks" })
        assertTrue(searchSettings("safe browsing").any { it.key == "links" })
        assertTrue(searchSettings("send later").any { it.key == "scheduled" })
        assertTrue(searchSettings("parcel").any { it.key == "track-deliveries" })
        assertTrue(searchSettings("birthday").any { it.key == "birthdays" })
        assertTrue(searchSettings("Notifications").any { it.key == "notifications" })
        assertTrue(searchSettings("  ").isEmpty())
        assertTrue(searchSettings("zzzz").isEmpty())
    }

    @Test
    fun aSearchResultOpensThePageTheSettingIsOn() {
        assertEquals(SettingsTarget.Page(SettingsSection.Notifications), settingItemTarget("quiet-hours"))
        assertEquals(SettingsTarget.Page(SettingsSection.Privacy), settingItemTarget("links"))
        assertEquals(SettingsTarget.Open(Screen.GraphSettings), settingItemTarget("your-city"))
        assertEquals(SettingsTarget.Page(SettingsSection.Codes), settingItemTarget("codes-privacy"))
    }

    @Test
    fun hubSearchFindsSettingsAndReusesDirectDestinations() {
        fun destinations(query: String) = hubSearchDestinations(query, emptyList(), null, emptyList())
        assertEquals(Screen.Settings, destinations("settings").first().target.screen())
        assertEquals(Screen.Accounts, destinations("Accounts").first().target.screen())
        assertEquals(ScheduledChannel, destinations("send later").first().target.hubChannel())
        assertEquals(Screen.SettingsPage(SettingsSection.Codes), destinations("otp").first().target.screen())
        val notifications = destinations("notifications")
        assertEquals("Notifications", notifications.first().label)
        assertEquals(notifications.size, notifications.map { it.target }.toSet().size)
        assertTrue(destinations("count").isEmpty())
        assertTrue(destinations("me").isEmpty())
    }

    @Test
    fun hubSearchFindsExactAccountPagesWithinTheProfile() {
        val work = Account("gmail:one", network = "gmail", remoteName = "alex@example.test",
            prefs = AccountPrefs(label = "Office mailbox"))
        val personal = Account("gmail:two", network = "gmail", remoteName = "birgit@example.test", state = "DISCONNECTED")
        val placeholder = Account("gmail:three", network = "gmail", remoteName = "placeholder@example.test", state = "UNCONFIGURED")
        val profile = Profile("work", members = listOf(ProfileMember(mode = "include", accountId = work.id)))
        val accounts = listOf(work, personal, placeholder)
        fun accountIds(query: String, profileId: String?, custom: List<Profile>? = listOf(profile)) =
            hubSearchDestinations(query, accounts, profileId, custom)
                .mapNotNull { (it.target.screen() as? Screen.AccountSettings)?.accountId }

        assertEquals(listOf(work.id), accountIds("office", "work"))
        assertEquals(listOf(work.id), accountIds("gmail alex", "work"))
        assertTrue(accountIds("alex@example.test", GlobalProfileId).isEmpty())
        assertEquals(listOf(personal.id), accountIds("gmail", GlobalProfileId))
        assertEquals(setOf(work.id, personal.id), accountIds("gmail", null).toSet())
        assertTrue(accountIds("gmail", null, null).isEmpty())
    }

    private fun settingItemTarget(key: String) = settingsItem(key).destination()

    @Test
    fun deepLinksLandOnTheRightPage() {
        // Battery's background features link by these keys (battery.md "Settings → Battery & background").
        assertEquals(Screen.Accounts, settingsRouteScreen("accounts"))
        assertEquals(Screen.GraphSettings, settingsRouteScreen("graph"))
        assertEquals(Screen.VoiceSettings, settingsRouteScreen("language"))
        assertEquals(Screen.SettingsPage(SettingsSection.Contacts), settingsRouteScreen("contacts"))
        assertEquals(Screen.SettingsPage(SettingsSection.Privacy), settingsRouteScreen("privacy"))
        assertEquals(Screen.SettingsPage(SettingsSection.Battery), settingsRouteScreen("battery"))
        assertEquals(Screen.SettingsPage(SettingsSection.Codes), settingsRouteScreen("one-time-codes"))
        assertEquals(Screen.SettingsPage(SettingsSection.Tracking), settingsRouteScreen("tracking"))
        assertEquals(Screen.SettingsPage(SettingsSection.Notifications), settingsRouteScreen("quiet-hours"))
        assertEquals(Screen.SettingsPage(SettingsSection.Storage), settingsRouteScreen("storage"))

        // A notification's request: the page is pushed once, whatever is on screen.
        val stack = BackStack(Screen.Hub, Screen.Channel(1, ""))
        applyNavRequest(stack, NavRequest.Settings("codes"))
        assertEquals(Screen.SettingsPage(SettingsSection.Codes), stack.top.screen)
        applyNavRequest(stack, NavRequest.Settings("codes"))
        assertEquals(3, stack.size)
        applyNavRequest(stack, NavRequest.Settings("Battery"))
        assertEquals(Screen.SettingsPage(SettingsSection.Battery), stack.top.screen)
    }

    @Test
    fun scheduledSettingsRouteSelectsTheHubList() {
        val stack = BackStack(Screen.Hub, Screen.Settings)
        var selected: RailChannel? = null
        applyNavRequest(stack, NavRequest.Settings("scheduled")) { selected = it }
        assertEquals(ScheduledChannel, selected)
        assertEquals(Screen.Hub, stack.top.screen)
        assertEquals(1, stack.size)
    }
}
