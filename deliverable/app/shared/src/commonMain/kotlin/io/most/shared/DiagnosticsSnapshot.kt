package io.most.shared

import androidx.compose.runtime.staticCompositionLocalOf
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put

/**
 * A diagnostics snapshot for another feature to attach, such as a feedback report (diagnostics.md
 * "Core API"). It holds counts, durations, levels, ID-free error classes and versions only: never
 * names, numbers, addresses, chat IDs or message text.
 */
fun interface DiagnosticsSnapshotSource {
    suspend fun snapshot(): JsonObject
}

/** The app's snapshot source; App provides it. Null outside the app, such as in previews. */
val LocalDiagnosticsSnapshot = staticCompositionLocalOf<DiagnosticsSnapshotSource?> { null }

/** The core's diagnostics.snapshot: `summary` and the newest [limit] `issues`. */
fun coreDiagnosticsSnapshot(api: Api, limit: Int = 100): DiagnosticsSnapshotSource = DiagnosticsSnapshotSource {
    api.client.call("diagnostics.snapshot", buildJsonObject { put("limit", limit) }).jsonObject
}
