package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.encodeToJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class BatteryTest {
    private fun decision(name: String): WakeDecision =
        MostJson.decodeFromString(WakeDecision.serializer(), WakePolicyFixtures.getValue(name))

    @Test
    fun intervals() {
        assertEquals("never", formatInterval(0))
        assertEquals("30 s", formatInterval(30))
        assertEquals("60 s", formatInterval(60))
        assertEquals("90 s", formatInterval(90))
        assertEquals("8 min", formatInterval(480))
        assertEquals("10 min", formatInterval(600))
        assertEquals("1 h 30 min", formatInterval(5400))
        assertEquals("7 h", formatInterval(7 * 3600))
    }

    /** The panel's items are the policy's own factors and reasons, for several input combinations. */
    @Test
    fun rightNowMatchesThePolicy() {
        for (name in WakePolicyFixtures.keys) {
            val d = decision(name)
            val panel = rightNow(d)
            assertEquals(d.factors.map { it.id }, panel.effects.map { it.id }, name)
            assertEquals(d.factors.map { it.active }, panel.effects.map { it.active }, name)
            for ((f, row) in d.factors.zip(panel.effects)) {
                assertEquals("${f.label} → ${f.effect}", row.text, name)
            }
            assertEquals(d.connectionReason, panel.connectionReason, name)
            assertEquals(d.pollReason, panel.pollReason, name)
            assertEquals(d.levelLabel, panel.level, name)
            assertEquals(d.accounts.size, panel.accounts.size, name)
        }
    }

    @Test
    fun nightAndDoNotDisturb() {
        val panel = rightNow(decision("night_dnd"))
        assertEquals("Balanced, up to 10 min", panel.level)
        assertEquals("Connections checked every 10 min (inexact alarm)", panel.connections)
        assertEquals("Polls: on wake only", panel.polls)
        val active = panel.effects.filter { it.active }.map { it.text }
        assertTrue("Night (23:00–07:00) → ×2" in active, active.toString())
        assertTrue("Do Not Disturb on → ×2" in active, active.toString())
        assertTrue("Screen off for 3 h → ×4" in active, active.toString())
        // Signals that do not apply are listed too, inactive.
        assertTrue(panel.effects.any { !it.active && it.text == "Battery Saver off → ×4" })
    }

    @Test
    fun appOpenOverridesEverything() {
        val panel = rightNow(decision("app_open"))
        assertEquals("Connections checked every 60 s", panel.connections)
        assertEquals("Polls: when due", panel.polls)
        assertEquals(listOf("App open → every 60 s"), panel.effects.filter { it.active && it.id != "last_unlock" }.map { it.text })
    }

    @Test
    fun batterySaverAndMutedNetwork() {
        val saver = rightNow(decision("battery_saver"))
        assertTrue(saver.effects.any { it.active && it.text == "Battery Saver on → ×4" })
        assertEquals("Polls: on wake only", saver.polls)
        val muted = rightNow(decision("telegram_muted"))
        assertTrue(muted.effects.any { it.active && it.text == "All Telegram chats muted → Telegram not kept alive between checks" })
        assertEquals("Connections checked every 10 min (inexact alarm)", muted.connections)
        val charging = rightNow(decision("charging"))
        assertTrue(charging.effects.any { it.active && it.text == "Charging → no stretch" })
        assertEquals("Connections checked every 60 s", charging.connections)
    }

    @Test
    fun historySummary() {
        val hour = 3_600_000L
        val now = 100 * hour
        val wakes = listOf(
            WakeEntry(ts = now - 10 * 60_000, trigger = "keepalive"),
            WakeEntry(ts = now - 20 * 60_000, trigger = "keepalive"),
            WakeEntry(ts = now - 30 * 60_000, trigger = "timer"), // the CPU was awake anyway
            WakeEntry(ts = now - 2 * hour, trigger = "screen_on"),
            WakeEntry(ts = now - 30 * hour, trigger = "alarm"), // older than a day
        )
        val s = wakeSummary(wakes, now, since = 0)
        assertEquals(2, s.lastHour)
        assertEquals(3, s.last24h)
        // Gaps: 2 h - 20 min = 100 min, and 10 min: on average 55 min.
        assertEquals(55 * 60L, s.averageGapS)
        assertEquals(24, s.perHour.size)
        assertEquals(2, s.perHour[23])
        assertEquals(1, s.perHour[21])
        assertEquals("2 in the last hour · 3 in 24 h · on average every 55 min", summaryLine(s, 0, now))
        // Since a start 90 minutes ago, the window says so.
        val recent = wakeSummary(wakes, now, since = now - 90 * 60_000)
        assertEquals(2, recent.last24h)
        assertEquals("2 in the last hour · 2 since start (1 h 30 min ago) · on average every 10 min", summaryLine(recent, now - 90 * 60_000, now))
    }

    @Test
    fun triggersAndFeatureTimes() {
        assertEquals("Connection check", triggerLabel("keepalive"))
        assertEquals("While awake", triggerLabel("timer"))
        assertEquals("Network change", triggerLabel("network"))
        assertEquals("Doze exit", triggerLabel("idle_exit"))
        val now = 1_000_000_000L
        assertEquals("", featureTimes(BatteryFeature(id = "x"), now))
        assertEquals("next when allowed", featureTimes(BatteryFeature(nextTs = now - 1), now))
        assertTrue(featureTimes(BatteryFeature(lastTs = now - 5 * 60_000, nextTs = now + 3 * 60_000), now).startsWith("Last 5 min ago · next in 3 min"))
    }

    /** Keep nearby features on after leaving the app: the choices, their labels, and what is sent. */
    @Test
    fun nearbyGraceSetting() = runTest {
        assertEquals(listOf("Off", "1 min", "3 min", "5 min", "10 min"), NearbyGraceChoices.map { nearbyGraceLabel(it) })
        assertEquals(3, WakeSettings().nearbyMinutes)
        val sent = mutableListOf<Pair<String, JsonObject>>()
        val core = object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                sent += method to params
                return MostJson.encodeToJsonElement(BatteryStatus(settings = WakeSettings(nearbyMinutes = 5)))
            }
        }
        val st = Api(core).setBattery(nearbyMinutes = 5)
        assertEquals("battery.set", sent.single().first)
        assertEquals(JsonObject(mapOf("nearby_minutes" to JsonPrimitive(5))), sent.single().second)
        assertEquals(5, st.settings.nearbyMinutes)
    }

    /** The Right now panel shows the core's own grace reason. */
    @Test
    fun nearbyGraceReason() {
        val panel = rightNow(decision("nearby_grace"))
        assertEquals("Screen off 1 min ago → nearby features stop in 2 min", panel.nearby)
        assertTrue(panel.effects.any { it.active && it.text == "Screen off 1 min ago → nearby features stop in 2 min" })
    }
}
