package io.most.app

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

/** A collection is bound to a verified ready-card transition, never inferred from file sizes. */
internal class MetaArchiveCollection(
    val key: String,
    val manifest: String,
    val page: MetaArchivePartsPage,
    private val requested: String? = null,
    private val reimport: Boolean = false,
) {
    private var recordedHandoff = false
    private val attempt = MetaArchiveAttemptProgress(reimport)
    val completed: Set<Int> get() = attempt.completed

    fun matches(candidate: MetaArchivePartsPage, profile: String): Boolean =
        manifest == metaArchiveManifest(candidate, profile)

    suspend fun refresh(owner: String) {
        val result = try { AndroidCore.call("directory.archive_collection", buildJsonObject {
            put("account_id", owner)
            put("read_only", true)
            put("archive_key", key)
            put("manifest_digest", manifest)
            put("part_count", page.parts.size)
        }).jsonObject } catch (error: kotlinx.coroutines.CancellationException) { throw error }
        catch (_: Exception) { throw ReadyArchiveFailure("collection") }
        if (result["manifest_digest"]?.jsonPrimitive?.content != manifest ||
            result["part_count"]?.jsonPrimitive?.content?.toIntOrNull() != page.parts.size)
            throw ReadyArchiveFailure("collection")
        val durable = (result["parts"] as? JsonArray).orEmpty().mapNotNull { part ->
            val row = part.jsonObject
            val index = row["index"]?.jsonPrimitive?.content?.toIntOrNull()
            index?.takeIf { it in 1..page.parts.size &&
                row["state"]?.jsonPrimitive?.content in setOf("imported", "checked") }
        }.toSet()
        attempt.refresh(durable)
    }

    suspend fun import(
        owner: String, index: Int, url: String, cookies: String, agent: String,
        instagramDeliveryProfile: String? = null,
        archiveFD: Int? = null,
    ): String {
        if (!recordedHandoff) {
            // Persist provider dates only after a real file handoff, never while inspecting a modal.
            if (!reimport) observeProviderArchive(owner, key, "ready", requested)
            recordedHandoff = true
        }
        val result = AndroidCore.call("directory.import_ready_archive", buildJsonObject {
            put("account_id", owner)
            put("collection_key", key)
            put("archive_key", key)
            put("manifest_digest", manifest)
            put("part_index", index)
            put("part_count", page.parts.size)
            put("url", url)
            put("cookie", cookies)
            instagramDeliveryProfile?.let { put("instagram_delivery_profile", it) }
            archiveFD?.let { put("archive_fd", it) }
            put("user_agent", agent)
            put("incremental", true)
            put("keep_waiting", true)
        }).jsonObject
        if (result["status"]?.jsonPrimitive?.content != "imported")
            return result["issue"]?.jsonPrimitive?.content ?: "archive"
        refresh(owner)
        return if (attempt.confirmImported(index)) "" else "archive"
    }

    fun progress(): String = "${completed.size} of ${page.parts.size} archive files verified"
}

internal fun metaArchiveManifest(page: MetaArchivePartsPage, profile: String): String =
    linkedInArchiveKey(buildString {
        append(profile).append('\n').append(page.ownerName).append('\n')
        page.parts.forEach { append(it.index).append('/').append(it.total).append(':').append(it.sizeLabel).append('\n') }
    })
