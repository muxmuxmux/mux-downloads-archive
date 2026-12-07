package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class GraphHistoryTest {
    private val json = """
        {"enabled":true,"paused":false,"hold":"metered","sources":[
          {"account_id":"whatsapp:one","network":"whatsapp","name":"WhatsApp","job":"history","state":"done","read":40},
          {"account_id":"messenger:one","network":"messenger","name":"Messenger","job":"history","state":"waiting","read":120,"year":2019},
          {"account_id":"gmail:one","network":"gmail","name":"Gmail","job":"history","state":"running","read":600,"total":5000,"percent":12,"year":2024},
          {"account_id":"imap:one","network":"imap","name":"IMAP","job":"history","state":"error","read":0,"error":"login failed"},
          {"account_id":"outlook:one","network":"outlook","name":"Outlook","job":"history","state":"off","read":0},
          {"account_id":"gmail:two","network":"gmail","name":"Gmail","state":"brand_new"}
        ]}
    """.trimIndent()

    private fun status() = MostJson.decodeFromString(HistoryStatus.serializer(), json)

    @Test
    fun parsesHistoryStatusFromCore() {
        val st = status()
        assertTrue(st.enabled)
        assertEquals("metered", st.hold)
        assertEquals(6, st.sources.size)
        val gmail = st.sources[2]
        assertEquals("gmail:one", gmail.accountId)
        assertEquals(5000L, gmail.total)
        assertEquals(12, gmail.percent)
        assertEquals("login failed", st.sources[3].error)
        // Omitted fields default: Core leaves out zero totals, years and empty hold.
        val bare = MostJson.decodeFromString(HistoryStatus.serializer(), """{"enabled":false,"paused":true,"sources":[]}""")
        assertEquals("", bare.hold)
        assertTrue(bare.paused)
    }

    @Test
    fun holdReasonsReadAsPlainWords() {
        assertEquals("Waiting for a connection", historyHoldText("offline"))
        assertEquals("Waiting for Wi-Fi", historyHoldText("metered"))
        assertEquals("Waiting: Battery Saver is on", historyHoldText("battery_saver"))
        assertEquals("Waiting for charging (battery low)", historyHoldText("low_battery"))
        assertEquals("Waiting until the phone is charging or not in use", historyHoldText("in_use"))
        assertEquals("Waiting", historyHoldText("device"))
        assertEquals("Waiting", historyHoldText(""))
    }

    @Test
    fun eachSourceShowsItsStateAndProgress() {
        val st = status()
        val (whatsapp, messenger, gmail, imap, outlook, unknown) = st.sources
        assertEquals("Done", historyRowLine(whatsapp, st.hold))
        assertEquals("Waiting for Wi-Fi · 120 threads read, back to 2019", historyRowLine(messenger, st.hold))
        assertEquals("Running · 12%", historyRowLine(gmail, st.hold))
        assertEquals("login failed", historyRowLine(imap, st.hold))
        assertEquals("Off", historyRowLine(outlook, st.hold))
        assertEquals("Brand_new", historyStateText(unknown, st.hold))
        assertEquals("Paused", historyStateText(gmail.copy(state = "paused"), ""))
        assertEquals("Stopped on an error", historyStateText(imap.copy(error = ""), ""))
        assertEquals("600 messages read", historyProgressText(gmail.copy(total = 0, year = 0)))
    }

    @Test
    fun summaryLineNamesEachActiveSource() {
        val st = status().let { it.copy(sources = it.sources.take(3)) }
        assertEquals("Building your graph history: WhatsApp done, Messenger back to 2019, Gmail 12%", historySummaryLine(st))
        assertEquals("Paused: WhatsApp done, Messenger back to 2019, Gmail 12%", historySummaryLine(st.copy(paused = true)))
        assertEquals("Off. What was recorded is kept", historySummaryLine(st.copy(enabled = false)))
        assertEquals("No account has history to read", historySummaryLine(st.copy(sources = emptyList())))
        val done = st.copy(sources = st.sources.map { it.copy(state = "done") })
        assertEquals("Graph history built: WhatsApp done, Messenger done, Gmail done", historySummaryLine(done))
        // Off sources stay out of the line.
        val withOff = status().let { it.copy(sources = it.sources.filter { s -> s.network == "outlook" || s.network == "whatsapp" }) }
        assertEquals("Graph history built: WhatsApp done", historySummaryLine(withOff))
    }

    @Test
    fun graphHistoryIsAPageUnderPeopleAndContacts() {
        assertEquals(SettingsSection.Contacts, SettingsSection.GraphHistory.parentSection)
        assertEquals(Screen.SettingsPage(SettingsSection.GraphHistory), settingsRouteScreen("graph-history"))
        assertEquals("People & contacts › Graph history", settingsPath(settingsItem("graph-history")))
        assertTrue(searchSettings("graph history").any { it.key == "graph-history" })
    }
}

private operator fun <T> List<T>.component6(): T = this[5]
