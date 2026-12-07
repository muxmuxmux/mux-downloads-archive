package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class HubMenuTest {
    @Test
    fun scheduledAndMergeSuggestionsShowOnlyWhenThereAreSomeAndAccountsAndMcpAlways() {
        assertEquals(listOf(HubMenuItem.Search, HubMenuItem.Incognito, HubMenuItem.Accounts, HubMenuItem.Diagnostics, HubMenuItem.Settings), hubMenuItems(0, 0))
        assertEquals(listOf(HubMenuItem.Search, HubMenuItem.Incognito, HubMenuItem.MergeSuggestions, HubMenuItem.Accounts, HubMenuItem.Diagnostics, HubMenuItem.Settings),
            hubMenuItems(scheduledCount = 0, suggestionCount = 3))
        assertEquals(listOf(HubMenuItem.Search, HubMenuItem.Incognito, HubMenuItem.Scheduled, HubMenuItem.Accounts, HubMenuItem.Diagnostics, HubMenuItem.Settings),
            hubMenuItems(scheduledCount = 2, suggestionCount = 0))
        assertEquals(listOf(HubMenuItem.Search, HubMenuItem.Incognito, HubMenuItem.Scheduled, HubMenuItem.MergeSuggestions, HubMenuItem.Accounts, HubMenuItem.Diagnostics, HubMenuItem.Settings),
            hubMenuItems(scheduledCount = 1, suggestionCount = 1))
    }

    @Test
    fun eachEntryCarriesItsOwnCountBadge() {
        assertEquals(MenuBadge(2, failing = true), hubMenuBadge(HubMenuItem.Accounts, failingAccounts = 2, suggestionCount = 3))
        assertEquals(MenuBadge(3, failing = false), hubMenuBadge(HubMenuItem.MergeSuggestions, failingAccounts = 2, suggestionCount = 3))
        assertNull(hubMenuBadge(HubMenuItem.Accounts, failingAccounts = 0, suggestionCount = 3))
        assertNull(hubMenuBadge(HubMenuItem.MergeSuggestions, failingAccounts = 2, suggestionCount = 0))
        for (e in listOf(HubMenuItem.Search, HubMenuItem.Incognito, HubMenuItem.Scheduled, HubMenuItem.Diagnostics, HubMenuItem.Settings)) {
            assertNull(hubMenuBadge(e, failingAccounts = 2, suggestionCount = 3), e.name)
        }
    }
}
