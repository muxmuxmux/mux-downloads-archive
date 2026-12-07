package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** The host supplies a private copy and removes it after review. */
interface ArchiveInput {
    val path: String
    fun remove()
}

interface ArchiveTransferHost {
    suspend fun chooseImport(): ArchiveInput?
    suspend fun export(): Boolean
    fun protectKey(on: Boolean)
    suspend fun copyExportKey(key: String): Boolean
}

object ArchiveTransferHook {
    var host by mutableStateOf<ArchiveTransferHost?>(null)
}

internal val archiveCategories = linkedMapOf("contacts" to "Contacts", "history" to "Message history", "graph" to "Graph & Map")

internal fun archiveDestination(profile: String): String =
    if (profile == EverythingProfileId) GlobalProfileId else profile

@Serializable
internal data class ArchiveSelection(val categories: Set<String>)

@Serializable
internal data class ArchiveReview(
    val token: String,
    val sha256: String,
    val profileId: String,
    val profileName: String,
    val selection: ArchiveSelection,
    val counts: Map<String, Long>,
    val unsupported: Map<String, Long> = emptyMap(),
)

@Serializable
internal data class ArchiveApplied(val added: Map<String, Long>, val skipped: Map<String, Long>)

private fun selectionJson(categories: Set<String>) = buildJsonObject {
    put("categories", JsonArray(categories.sorted().map(::JsonPrimitive)))
}

internal suspend fun CoreClient.reviewArchive(input: ArchiveInput, key: String, profile: String, categories: Set<String>): ArchiveReview =
    request("archive.current.preview", buildJsonObject {
        put("path", input.path)
        if (key.isNotBlank()) put("encryption_key", key)
        put("profile_id", profile)
        put("selection", selectionJson(categories))
    })

internal suspend fun CoreClient.applyArchive(review: ArchiveReview, profile: String, selected: Set<String>): ArchiveApplied {
    require(review.profileId == profile && review.selection.categories == selected)
    return request("archive.current.apply", buildJsonObject {
        put("token", review.token)
        put("sha256", review.sha256)
        put("profile_id", review.profileId)
        put("selection", selectionJson(selected))
    })
}

internal suspend fun CoreClient.discardArchive(review: ArchiveReview) {
    call("archive.current.discard", buildJsonObject { put("token", review.token) })
}

/** Contains only stage and error labels safe to display or log. */
class ArchiveExportFailure(message: String) : Exception(message)
