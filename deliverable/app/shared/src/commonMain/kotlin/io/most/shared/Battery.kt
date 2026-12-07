package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Card
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Settings → Battery (battery.md): the wake policy right now, every background feature, the wake
// history and the background checks. Everything the page says about the policy comes from the
// core's decision and its reason strings; the page only formats them.

@Serializable
data class WakeSettings(
    val level: String = "balanced",
    val maxMinutes: Int = 10,
    val night: String = "23:00-07:00",
    /** Keep nearby features on after leaving the app: 0 (Off), 1, 3, 5 or 10 minutes. */
    val nearbyMinutes: Int = 3,
)

@Serializable
data class WakeFactor(
    val id: String = "",
    val active: Boolean = false,
    val label: String = "",
    val effect: String = "",
    val multiplier: Int = 1,
)

@Serializable
data class WakeAccountDecision(
    val id: String = "",
    val network: String = "",
    val name: String = "",
    val muted: Boolean = false,
    val intervalS: Long = 0,
    val reason: String = "",
)

@Serializable
data class WakeDecision(
    val level: String = "",
    val levelLabel: String = "",
    val stretched: Boolean = false,
    val connectionS: Long = 0,
    val connectionReason: String = "",
    val exact: Boolean = true,
    val accounts: List<WakeAccountDecision> = emptyList(),
    val pollMode: String = "",
    val pollEveryS: Long = 0,
    val pollReason: String = "",
    val exactReason: String = "",
    val nearbyReason: String = "",
    val factors: List<WakeFactor> = emptyList(),
    val summary: String = "",
)

@Serializable
data class BatteryFeature(
    val id: String = "",
    val title: String = "",
    val on: Boolean = false,
    val state: String = "",
    val cadence: String = "",
    val lastTs: Long = 0,
    val nextTs: Long = 0,
    val link: String = "",
)

@Serializable
data class BatteryStatus(
    val settings: WakeSettings = WakeSettings(),
    val decision: WakeDecision = WakeDecision(),
    val nextWakeTs: Long = 0,
    val nextWakeExact: Boolean = true,
    val lastCheckTs: Long = 0,
    val features: List<BatteryFeature> = emptyList(),
    val sinceTs: Long = 0,
)

@Serializable
data class WakeEntry(
    val ts: Long = 0,
    val trigger: String = "",
    val ran: List<String> = emptyList(),
    val awakeMs: Long = 0,
    val reason: String = "",
)

@Serializable
data class WakeHistory(val wakes: List<WakeEntry> = emptyList(), val sinceTs: Long = 0)

suspend fun Api.batteryStatus(): BatteryStatus = client.request("battery.status")

suspend fun Api.batteryHistory(): WakeHistory = client.request("battery.history")

suspend fun Api.setBattery(level: String? = null, maxMinutes: Int? = null, night: String? = null, nearbyMinutes: Int? = null): BatteryStatus =
    client.request("battery.set", buildJsonObject {
        level?.let { put("level", it) }
        maxMinutes?.let { put("max_minutes", it) }
        night?.let { put("night", it) }
        nearbyMinutes?.let { put("nearby_minutes", it) }
    })

/** The choices of Keep nearby features on after leaving the app, in minutes; 0 is Off. */
val NearbyGraceChoices = listOf(0, 1, 3, 5, 10)

fun nearbyGraceLabel(minutes: Int): String = if (minutes <= 0) "Off" else "$minutes min"

/** The slider's stops, in order. */
val WakeLevels = listOf("instant" to "Instant", "balanced" to "Balanced", "saver" to "Battery saver")

/** An interval as the page shows it: "60 s", "90 s", "8 min", "1 h 30 min". */
fun formatInterval(seconds: Long): String = when {
    seconds <= 0 -> "never"
    seconds < 60 || (seconds < 120 && seconds % 60 != 0L) -> "$seconds s"
    seconds == 60L -> "60 s"
    seconds < 3600 -> if (seconds % 60 == 0L) "${seconds / 60} min" else "${seconds / 60} min ${seconds % 60} s"
    seconds % 3600 == 0L -> "${seconds / 3600} h"
    else -> "${seconds / 3600} h ${(seconds % 3600) / 60} min"
}

/** One line of the Active effects list: the policy's own label and effect, and whether it applies. */
data class EffectRow(val id: String, val text: String, val active: Boolean)

/** The "Right now" panel, built only from the policy's decision. */
data class RightNow(
    val level: String,
    val connections: String,
    val connectionReason: String,
    val polls: String,
    val pollReason: String,
    val exact: String,
    val nearby: String,
    val effects: List<EffectRow>,
    val accounts: List<String>,
)

fun rightNow(d: WakeDecision): RightNow = RightNow(
    level = d.levelLabel,
    connections = if (d.connectionS > 0) "Connections checked every ${formatInterval(d.connectionS)}" +
        (if (d.exact) "" else " (inexact alarm)") else "No connection needs a check",
    connectionReason = d.connectionReason,
    polls = "Polls: " + when (d.pollMode) {
        "when_due" -> "when due"
        "throttle" -> "at most every ${formatInterval(d.pollEveryS)}"
        "on_wake" -> "on wake only"
        else -> d.pollMode
    },
    pollReason = d.pollReason,
    exact = "Snoozes, send later and reminders: on time",
    nearby = d.nearbyReason,
    effects = d.factors.map { EffectRow(it.id, effectText(it), it.active) },
    accounts = d.accounts.map { "${it.name}: every ${formatInterval(it.intervalS)} · ${it.reason}" },
)

/** "Battery Saver on → ×4"; an informational signal without an effect shows its label alone. */
fun effectText(f: WakeFactor): String = if (f.effect.isBlank()) f.label else "${f.label} → ${f.effect}"

/** What a history row calls its trigger. */
fun triggerLabel(trigger: String): String = when (trigger) {
    "alarm" -> "Alarm"
    "keepalive" -> "Connection check"
    "timer" -> "While awake"
    "screen_on" -> "Screen on"
    "unlock" -> "Unlock"
    "network" -> "Network change"
    "idle_exit" -> "Doze exit"
    "service_start" -> "Service start"
    else -> trigger.replace('_', ' ').replaceFirstChar { it.uppercase() }
}

/** The history's summary: wake-ups in the last hour and 24 h, the average gap, and per-hour counts. */
data class WakeSummary(val lastHour: Int, val last24h: Int, val averageGapS: Long, val perHour: List<Int>, val countingFrom: Long)

/** Wake-ups that woke the phone; timer passes while the CPU was already awake do not count. */
private fun WakeEntry.wokePhone() = trigger != "timer"

fun wakeSummary(wakes: List<WakeEntry>, now: Long, since: Long): WakeSummary {
    val woke = wakes.filter { it.wokePhone() }.sortedBy { it.ts }
    val hour = 3_600_000L
    val from24 = maxOf(now - 24 * hour, since)
    val in24 = woke.filter { it.ts >= from24 }
    val gaps = in24.zipWithNext { a, b -> b.ts - a.ts }
    val perHour = MutableList(24) { 0 }
    for (w in in24) {
        val bucket = 23 - ((now - w.ts) / hour).toInt()
        if (bucket in 0..23) perHour[bucket]++
    }
    return WakeSummary(
        lastHour = woke.count { it.ts >= now - hour },
        last24h = in24.size,
        averageGapS = if (gaps.isEmpty()) 0 else gaps.sum() / gaps.size / 1000,
        perHour = perHour,
        countingFrom = from24,
    )
}

fun summaryLine(s: WakeSummary, since: Long, now: Long): String {
    val window = if (s.countingFrom > now - 24 * 3_600_000L) "since start (${formatInterval((now - since) / 1000)} ago)" else "in 24 h"
    val avg = if (s.averageGapS > 0) " · on average every ${formatInterval(s.averageGapS)}" else ""
    return "${s.lastHour} in the last hour · ${s.last24h} $window$avg"
}

/** The Settings → Battery page's content, inside the Settings page's scrolling column. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun BatteryPage(api: Api, nav: SettingsNav) {
    var status by remember { mutableStateOf<BatteryStatus?>(null) }
    var history by remember { mutableStateOf(WakeHistory()) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    // Live while the page is open (battery.md "Settings → Battery").
    LaunchedEffect(api) {
        while (true) {
            AppForeground.await()
            try {
                status = api.batteryStatus()
                history = api.batteryHistory()
                error = null
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = e.message
            }
            delay(3_000)
        }
    }
    fun set(level: String? = null, maxMinutes: Int? = null, night: String? = null, nearbyMinutes: Int? = null) {
        scope.launch {
            try { status = api.setBattery(level, maxMinutes, night, nearbyMinutes) } catch (e: Exception) { e.rethrowCancellation(); error = e.message }
        }
    }
    val st = status
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
        if (st == null) {
            Text("Reading the wake policy…", style = MaterialTheme.typography.bodySmall)
            return@Column
        }
        val now = rightNow(st.decision)
        // 1. Right now.
        SectionTitle("Right now")
        Card(Modifier.fillMaxWidth()) {
            Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(now.level, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
                Text(now.connections, fontWeight = FontWeight.Medium)
                Small(now.connectionReason)
                Text(now.polls, fontWeight = FontWeight.Medium)
                Small(now.pollReason)
                Text(now.exact, fontWeight = FontWeight.Medium)
                Small(now.nearby)
                if (st.nextWakeTs > 0) Small("Next wake-up ${friendlyTime(st.nextWakeTs)}" + if (st.nextWakeExact) " (exact)" else " (inexact)")
                if (st.lastCheckTs > 0) Small("Last connection check ${friendlyTime(st.lastCheckTs)}")
            }
        }
        Text("Active effects", style = MaterialTheme.typography.labelLarge)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            for (e in now.effects) EffectChip(e)
        }
        if (now.accounts.isNotEmpty()) {
            Text("Per network", style = MaterialTheme.typography.labelLarge)
            for (a in now.accounts) Small(a)
        }

        // The policy's settings.
        SectionTitle("Wake-ups")
        val levelIndex = WakeLevels.indexOfFirst { it.first == st.settings.level }.coerceAtLeast(0)
        var levelDrag by remember(levelIndex) { mutableStateOf(levelIndex.toFloat()) }
        Text(WakeLevels[levelDrag.toInt().coerceIn(0, 2)].second, fontWeight = FontWeight.Medium)
        Slider(value = levelDrag, onValueChange = { levelDrag = it }, valueRange = 0f..2f, steps = 1,
            onValueChangeFinished = { set(level = WakeLevels[levelDrag.toInt().coerceIn(0, 2)].first) })
        Small("Instant: every 60 s, always. Balanced: 60 s while in use, longer while the phone rests. Battery saver: from 3 min, polls only when you wake the phone.")
        var maxDrag by remember(st.settings.maxMinutes) { mutableStateOf(st.settings.maxMinutes.toFloat()) }
        Text("Longest interval: ${maxDrag.toInt()} min", fontWeight = FontWeight.Medium)
        Slider(value = maxDrag, onValueChange = { maxDrag = it }, valueRange = 1f..10f, steps = 8,
            enabled = st.settings.level != "instant", onValueChangeFinished = { set(maxMinutes = maxDrag.toInt()) })
        Row(Modifier.fillMaxWidth()) {
            Column(Modifier.weight(1f)) {
                Text("Night", fontWeight = FontWeight.Medium)
                Small(if (st.settings.night == "off") "Off" else st.settings.night.replace("-", "–") + ": connection checks stretch, polls wait")
            }
            Switch(checked = st.settings.night != "off", onCheckedChange = { set(night = if (it) "23:00-07:00" else "off") })
        }
        if (st.settings.night != "off") {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                for (n in listOf("22:00-06:00", "23:00-07:00", "00:00-08:00", "01:00-09:00")) {
                    TextButton(onClick = { set(night = n) }) {
                        Text(n.replace("-", "–"), fontWeight = if (n == st.settings.night) FontWeight.Bold else FontWeight.Normal)
                    }
                }
            }
        }
        // battery.md "Nearby features after leaving the app".
        Text("Keep nearby features on after leaving the app", fontWeight = FontWeight.Medium)
        Small("LocalSend, KDE Connect, Bonjour, Bitchat and IRC direct connections in Only while open mode")
        FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            for (m in NearbyGraceChoices) {
                TextButton(onClick = { set(nearbyMinutes = m) }) {
                    Text(nearbyGraceLabel(m), fontWeight = if (m == st.settings.nearbyMinutes) FontWeight.Bold else FontWeight.Normal)
                }
            }
        }

        // 2. Background features.
        SectionTitle("Background features")
        for (f in st.features) FeatureRow(f) {
            when (f.link) {
                "accounts" -> nav.open(Screen.Accounts)
                "graph" -> nav.open(Screen.GraphSettings)
                "language" -> nav.open(Screen.VoiceSettings)
                "contacts" -> nav.open(Screen.SettingsPage(SettingsSection.Contacts))
                "privacy" -> nav.open(Screen.SettingsPage(SettingsSection.Privacy))
            }
        }

        // 3. Wake history.
        SectionTitle("Wake history")
        val clock = nowMillis()
        val summary = wakeSummary(history.wakes, clock, history.sinceTs)
        Text(summaryLine(summary, history.sinceTs, clock), fontWeight = FontWeight.Medium)
        Sparkline(summary.perHour)
        Small("Per hour, the last 24 h. Kept in memory since mux started; never stored.")
        var showAll by remember { mutableStateOf(false) }
        val rows = if (showAll) history.wakes else history.wakes.take(20)
        if (rows.isEmpty()) Small("No wake-ups yet")
        for (w in rows) WakeRow(w)
        if (history.wakes.size > rows.size) TextButton(onClick = { showAll = true }) { Text("Show all ${history.wakes.size}") }

        // 4. System.
        SectionTitle("System")
        BackgroundCheckList()
    }
}

@Composable
private fun SectionTitle(text: String) {
    Text(text, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(top = 12.dp))
}

@Composable
private fun Small(text: String) {
    if (text.isNotBlank()) Text(text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
private fun EffectChip(e: EffectRow) {
    val bg = if (e.active) MaterialTheme.colorScheme.secondaryContainer else MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f)
    val fg = if (e.active) MaterialTheme.colorScheme.onSecondaryContainer else MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.6f)
    Text(e.text, color = fg, style = MaterialTheme.typography.bodySmall,
        modifier = Modifier.clip(RoundedCornerShape(8.dp)).background(bg).padding(horizontal = 8.dp, vertical = 4.dp))
}

@Composable
private fun FeatureRow(f: BatteryFeature, onClick: () -> Unit) {
    Column(Modifier.fillMaxWidth().let { if (f.link.isNotEmpty()) it.clickable(onClick = onClick) else it }.padding(vertical = 6.dp)) {
        Row {
            Text(f.title, fontWeight = FontWeight.Medium, modifier = Modifier.weight(1f),
                color = if (f.on) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant)
            Text(if (f.on) "On" else "Off", style = MaterialTheme.typography.labelMedium,
                color = if (f.on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Small(f.state)
        Small(f.cadence)
        val times = featureTimes(f)
        if (times.isNotEmpty()) Small(times)
    }
    HorizontalDivider()
}

/** "Last 5 min ago · next in 3 min", or "" when the feature has neither. */
fun featureTimes(f: BatteryFeature, now: Long = nowMillis()): String = listOfNotNull(
    f.lastTs.takeIf { it > 0 }?.let { "Last ${friendlyTime(it, now)}" },
    f.nextTs.takeIf { it > 0 }?.let { if (it <= now) "next when allowed" else "next ${friendlyTime(it, now)}" },
).joinToString(" · ")

@Composable
private fun WakeRow(w: WakeEntry) {
    Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
        Text("${friendlyTime(w.ts)} · ${triggerLabel(w.trigger)} · ${w.awakeMs} ms", style = MaterialTheme.typography.bodyMedium)
        Small(listOf(w.ran.joinToString(", "), w.reason).filter { it.isNotBlank() }.joinToString(" · "))
    }
}

@Composable
private fun Sparkline(counts: List<Int>) {
    val peak = (counts.maxOrNull() ?: 0).coerceAtLeast(1)
    val bar = MaterialTheme.colorScheme.primary
    val base = MaterialTheme.colorScheme.outlineVariant
    Canvas(Modifier.fillMaxWidth().height(36.dp)) {
        val w = size.width / counts.size.coerceAtLeast(1)
        counts.forEachIndexed { i, n ->
            val h = size.height * n / peak
            drawRect(base, Offset(i * w, size.height - 1f), Size(w - 2f, 1f))
            if (n > 0) drawRect(bar, Offset(i * w, size.height - h), Size(w - 2f, h))
        }
    }
}
