package io.most.shared

import androidx.compose.ui.unit.dp
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class RequestsTest {
    @Test
    fun groupsByNetworkInRailOrderNewestFirst() {
        val rows = listOf(
            RequestRow("req:1", network = "github", ts = 5),
            RequestRow("conv:2", network = "signal", ts = 1),
            RequestRow("conv:3", network = "messenger", ts = 2),
            RequestRow("conv:4", network = "signal", ts = 9),
            RequestRow("req:5", network = "discord", ts = 3),
        )
        val groups = groupRequests(rows)
        assertEquals(listOf("messenger", "signal", "discord", "github"), groups.map { it.first })
        assertEquals(listOf("conv:4", "conv:2"), groups[1].second.map { it.id })
    }

    @Test
    fun theRequestsFilterReplacesTheThreads() {
        // A filter like Muted, selected by its key, whose rows are the requests rather than threads.
        assertTrue(RequestsChannel.requests)
        assertEquals("Requests", RequestsChannel.label)
        assertFalse(RequestsChannel.matches(Thread("t")))
        assertEquals(HubFilter(), RequestsChannel.apply(HubFilter()))
    }

    /** A row as the core gives it for each network (requests.md "What each network offers"). */
    private fun row(network: String, kind: String = "message", accept: String = "", decline: String = "", url: String = "",
        chat: Boolean = false, dismiss: Boolean = false) =
        RequestRow("$network:$kind", kind = kind, network = network, accept = accept, decline = decline, openUrl = url,
            openChat = chat, dismiss = dismiss)

    private fun keys(r: RequestRow): Triple<String?, String?, List<String>> =
        requestRowActions(r).let { a -> Triple(a.primary?.key, a.secondary?.key, a.menu.map { it.key }) }

    @Test
    fun acceptIsThePrimaryActionWhereMostCanAccept() {
        // Messenger, Instagram, LinkedIn, X: Accept, Delete beside it, the rest in the menu.
        for (n in listOf("messenger", "instagram", "linkedin", "x")) {
            assertEquals(Triple("accept", "decline", listOf("open_app", "open_chat")),
                keys(row(n, accept = "Accept", decline = "Delete", url = "https://example.invalid/t/1", chat = true)), n)
        }
        // Signal has no link.
        assertEquals(Triple("accept", "decline", listOf("open_chat")), keys(row("signal", accept = "Accept", decline = "Delete", chat = true)))
        // A Discord message request has no decline call: Open in app is in the menu, not beside Accept.
        assertEquals(Triple("accept", null, listOf("open_app", "open_chat")),
            keys(row("discord", accept = "Accept", url = "https://discord.com/channels/@me/1", chat = true)))
        assertEquals(Triple("accept", "decline", listOf("open_app")),
            keys(row("discord", kind = "friend", accept = "Accept", decline = "Ignore", url = "https://discord.com/users/1")))
        assertEquals(Triple("accept", "decline", listOf("open_app")),
            keys(row("reddit", kind = "chat", accept = "Accept", decline = "Decline", url = "https://chat.reddit.com/room/x")))
        assertEquals(Triple("accept", "decline", listOf("open_app")),
            keys(row("github", kind = "repo_invite", accept = "Accept", decline = "Decline", url = "https://github.com/o/r/invitations")))
        assertEquals(Triple("accept", null, listOf("open_app")),
            keys(row("github", kind = "org_invite", accept = "Accept", url = "https://github.com/orgs/o/invitation")))
    }

    @Test
    fun openInAppIsThePrimaryActionOtherwise() {
        // Not in contacts: Open in app, Dismiss beside it, Open chat in the menu.
        assertEquals(Triple("open_app", "dismiss", listOf("open_chat")),
            keys(row("whatsapp", kind = "contact", url = "https://wa.me/15550000000", chat = true, dismiss = true)))
        // Without a link, the chat itself.
        assertEquals(Triple("open_chat", "dismiss", emptyList()), keys(row("telegram", kind = "contact", chat = true, dismiss = true)))
        assertEquals(Triple(null, null, emptyList()), keys(row("signal")))
    }

    @Test
    fun aRowNeverShowsAcceptAndOpenInAppTogetherNorRepeatsAnAction() {
        val r = row("messenger", accept = "Accept", decline = "Delete", url = "https://www.messenger.com/t/1", chat = true, dismiss = true)
        val a = requestRowActions(r)
        val onRow = listOfNotNull(a.primary, a.secondary).map { it.key }
        assertFalse("open_app" in onRow)
        assertEquals(5, (onRow + a.menu.map { it.key }).toSet().size)
        assertEquals(onRow.size + a.menu.size, (onRow + a.menu.map { it.key }).size)
    }

    @Test
    fun narrowListsPutTheActionsUnderTheText() {
        // A 360 dp phone with the 56 dp rail open leaves 304 dp for the list.
        assertFalse(requestActionsInline(360.dp - RailWidth))
        assertFalse(requestActionsInline(360.dp))
        assertTrue(requestActionsInline(600.dp - RailWidth))
    }

    @Test
    fun decodesTheCoreList() {
        val json = """{"requests":[{"id":"conv:7","kind":"message","network":"x","conversation_id":7,"name":"Ada",
            "preview":"hi","ts":10,"accept":"Accept","decline":"Delete","open_chat":true}],"not_in_contacts":[],"count":1,"notify":false}"""
        val l = MostJson.decodeFromString(RequestList.serializer(), json)
        assertEquals(1, l.count)
        assertEquals(false, l.notify)
        assertEquals("Delete", l.requests[0].decline)
        assertEquals(7L, l.requests[0].conversationId)
    }
}
