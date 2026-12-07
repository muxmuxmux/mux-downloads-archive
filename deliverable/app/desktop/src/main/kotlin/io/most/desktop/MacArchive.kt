package io.most.desktop

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import io.most.shared.BackupSelectionRow
import io.most.shared.archiveLabel
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runInterruptible
import kotlinx.serialization.json.*
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.nio.file.Path
import java.util.UUID

internal const val ArchiveCodeRequired = "Backup recovery code required"
internal const val ArchiveGenericFailure = "The backup operation could not be completed"

internal class MacArchive(
    private val executable: Path,
    private val source: Path,
    val id: String = UUID.randomUUID().toString(),
    private val savedRecoveryCode: Boolean = false,
    val verifiedReview: JsonObject? = null,
) {

    suspend fun call(
        method: String,
        fields: JsonObject = buildJsonObject {},
        manifest: ((JsonObject) -> Unit)? = null,
    ): JsonObject =
        macArchiveRequest(executable, listOf("--archive-review", id), buildJsonObject {
            put("method", method)
            if (method == "unified.stage" || method == "unified.verify") {
                put("path", source.toString())
                if (savedRecoveryCode) put("saved_recovery_code", true)
            }
            if (manifest != null) put("progress", true)
            fields.forEach { (key, value) -> put(key, value) }
        }, manifest)
}

internal suspend fun macArchiveRequest(
    executable: Path, args: List<String>, request: JsonObject, manifest: ((JsonObject) -> Unit)? = null,
): JsonObject =
    runInterruptible(Dispatchers.IO) {
        val child = ProcessBuilder(listOf(executable.toString()) + args)
            .redirectError(ProcessBuilder.Redirect.DISCARD).start()
        try {
            child.outputStream.use { it.write(request.toString().encodeToByteArray()) }
            val reply = child.inputStream.buffered().use { input ->
                var frame = input.archiveFrame()
                while (manifest != null && frame.text("event") == "manifest") {
                    manifest(frame.getValue("manifest").jsonObject)
                    frame = input.archiveFrame()
                }
                frame
            }
            check(child.waitFor() == 0)
            reply
        } finally {
            if (child.isAlive) child.destroy()
        }
    }

private fun InputStream.archiveFrame(): JsonObject {
    val frame = ByteArrayOutputStream()
    while (frame.size() < 1024 * 1024) {
        val byte = read()
        if (byte == -1 || byte == '\n'.code) break
        frame.write(byte)
    }
    check(frame.size() in 1 until 1024 * 1024)
    return Json.parseToJsonElement(frame.toByteArray().decodeToString()).jsonObject
}

@Composable
internal fun MacArchiveDialog(archive: MacArchive, client: HostClient, onClose: () -> Unit, onViewImported: () -> Unit) {
    val scope = rememberCoroutineScope()
    var receipt by remember(archive) { mutableStateOf<JsonObject?>(null) }
    var provisional by remember(archive) { mutableStateOf<JsonObject?>(null) }
    var preview by remember(archive) { mutableStateOf<JsonObject?>(null) }
    var applied by remember(archive) { mutableStateOf<JsonObject?>(null) }
    var code by remember(archive) { mutableStateOf("") }
    var needsCode by remember(archive) { mutableStateOf(false) }
    var busy by remember(archive) { mutableStateOf(true) }
    var importing by remember(archive) { mutableStateOf(false) }
    var issue by remember(archive) { mutableStateOf<String?>(null) }
    val supportedCategories = setOf("contacts", "history", "graph")
    var categories by remember(archive) { mutableStateOf(supportedCategories) }
    val manifest = receipt?.get("manifest")?.jsonObject ?: provisional
    val coverage = manifest?.get("coverage")?.jsonArray.orEmpty().map { it.jsonObject }
    val contacts = preview?.count("contacts") ?: 0L
    val conversations = preview?.count("conversations") ?: 0L
    val graphRows = preview?.count("graph_rows") ?: 0L
    val available = (if (contacts > 0) setOf("contacts") else emptySet()) +
        (if (conversations > 0) setOf("history") else emptySet()) +
        (if (graphRows > 0) setOf("graph") else emptySet())

    fun fields(verified: JsonObject, selection: Set<String>, profile: String? = null) = buildJsonObject {
        put("review_id", archive.id)
        for (key in listOf("stageToken", "bytes", "digest")) put(key, verified.getValue(key))
        put("encrypted", verified.getValue("manifest").jsonObject.getValue("encrypted"))
        put("selection", buildJsonObject { put("categories", JsonArray(selection.sorted().map(::JsonPrimitive))) })
        profile?.let { put("profile_id", it) }
    }

    suspend fun previewVerified(verified: JsonObject) {
        preview = null
        issue = null
        busy = true
        try {
            preview = client.call("desktop.archive.preview", fields(verified, supportedCategories)).jsonObject
        } catch (error: Exception) {
            if (error is kotlinx.coroutines.CancellationException) throw error
            issue = error.message ?: "Couldn’t review this archive. Try again."
        } finally {
            busy = false
        }
    }

    suspend fun verify() {
        busy = true
        issue = null
        provisional = null
        val reviewed = try {
            val response = archive.call("unified.stage", buildJsonObject {
                if (needsCode && code.isNotEmpty()) put("code", code)
            }) { announced -> scope.launch { if (busy && receipt == null) provisional = announced } }
            if (response["ok"]?.jsonPrimitive?.booleanOrNull == true) response["result"]?.jsonObject else {
                val error = response.text("error")
                needsCode = error == ArchiveCodeRequired || (needsCode && error == ArchiveGenericFailure)
                if (!needsCode) code = ""
                issue = when {
                    error == ArchiveCodeRequired -> null
                    error == ArchiveGenericFailure && needsCode -> "Couldn’t unlock this archive. Check the recovery code and try again."
                    error == ArchiveGenericFailure -> "Couldn’t verify this Mux archive. Try a complete copy or make a new backup."
                    else -> error
                }
                null
            }
        } catch (error: Exception) {
            if (error is kotlinx.coroutines.CancellationException) throw error
            issue = "The archive could not be read. Try a complete copy."
            null
        } finally {
            busy = false
            provisional = null
        }
        if (reviewed != null) {
            receipt = reviewed
            needsCode = false
            code = ""
            previewVerified(reviewed)
        }
    }

    suspend fun apply() {
        if (busy) return
        val verified = receipt ?: return
        val destination = preview?.text("active_profile")?.takeIf(String::isNotBlank) ?: return
        val selected = categories intersect available
        if (selected.isEmpty()) return
        issue = null
        busy = true
        importing = true
        try {
            applied = client.call("desktop.archive.apply", fields(verified, selected, destination)).jsonObject
            try { archive.call("archive.close") } catch (error: Exception) {
                if (error is kotlinx.coroutines.CancellationException) throw error
            }
        } catch (error: Exception) {
            if (error is kotlinx.coroutines.CancellationException) throw error
            preview = null
            issue = error.message ?: "Couldn’t finish importing. Review this archive again."
        } finally {
            importing = false
            busy = false
        }
    }

    fun close() {
        if (busy) return
        if (applied != null) onClose() else scope.launch {
            busy = true
            try { archive.call("archive.close") } catch (error: Exception) {
                if (error is kotlinx.coroutines.CancellationException) throw error
            } finally {
                onClose()
            }
        }
    }

    LaunchedEffect(archive) {
        val reviewed = archive.verifiedReview
        if (reviewed == null) verify() else {
            receipt = reviewed
            previewVerified(reviewed)
        }
    }
    AlertDialog(
        onDismissRequest = ::close,
        title = { Text(if (applied != null) "Archive imported" else "Import Mux archive") },
        text = {
            Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                if (busy) {
                    LinearProgressIndicator(Modifier.fillMaxWidth())
                    Text(when {
                        importing -> "Importing into your current library…"
                        receipt != null -> "Counting data for this library…"
                        provisional != null -> "Checking archive integrity…"
                        else -> "Reading archive…"
                    })
                }
                issue?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                val result = applied
                val review = preview
                when {
                    result != null -> {
                        val libraryAdded = listOf("contacts_added", "identities_added", "conversations_added", "items_added").sumOf(result::count)
                        val graphAdded = result.count("graph_rows_added")
                        val members = result.count("members_added")
                        val participants = result.count("participants_added")
                        if (libraryAdded + graphAdded + members + participants == 0L) Text("The selected data is already in this library.")
                        if (libraryAdded > 0) Text("${result.count("contacts_added")} contacts, ${result.count("conversations_added")} conversations, " +
                            "and ${result.count("items_added")} messages added.")
                        if (members + participants > 0) Text("$members memberships and $participants participant records added.")
                        if (graphAdded > 0) Text("$graphAdded Graph records added.")
                    }
                    review != null -> {
                        Text("Import into ${review.text("profile_name").ifBlank { "Global" }} in this library.")
                        BackupSelectionRow("Contacts · $contacts", "contacts" in categories && contacts > 0, !busy && contacts > 0) {
                            categories = if (it) categories + "contacts" else categories - "contacts"
                        }
                        BackupSelectionRow("Message history · $conversations conversations, ${review.count("items")} messages",
                            "history" in categories && conversations > 0, !busy && conversations > 0) {
                            categories = if (it) categories + "history" else categories - "history"
                        }
                        if (graphRows > 0) {
                            BackupSelectionRow("Graph · $graphRows records", "graph" in categories, !busy) {
                                categories = if (it) categories + "graph" else categories - "graph"
                            }
                        }
                        val attached = review.count("attachments")
                        val missing = review.count("unavailable_attachments")
                        if ("history" in categories && (attached > 0 || missing > 0)) {
                            Text(listOfNotNull("$attached saved attachments".takeIf { attached > 0 },
                                "$missing unavailable originally".takeIf { missing > 0 }).joinToString(" · "))
                        }
                        if ("history" in categories) {
                            listOf("conversation_memberships" to "Conversation memberships",
                                "message_participants" to "Message participants").forEach { (key, label) ->
                                val count = review.count(key)
                                if (count > 0) Text("$label · $count records")
                            }
                        }
                        val excluded = review["unsupported"]?.jsonObject.orEmpty().toSortedMap()
                        if (excluded.isNotEmpty()) {
                            Text("Stays in the archive", style = MaterialTheme.typography.labelLarge)
                            excluded.forEach { (category, count) ->
                                val label = when (category) {
                                    "account_records" -> "Account metadata"
                                    "carried_contacts" -> "Contacts retained by a prior restore"
                                    "carried_history" -> "History retained by a prior restore"
                                    "directory_links" -> "Contact directory memberships"
                                    "conversation_memberships" -> "Conversation memberships without usable references"
                                    "message_participants" -> "Message participants without supported roles or references"
                                    "people_without_identity" -> "People without a source identity"
                                    "identities_without_source_id" -> "Contact identities without a source ID"
                                    "conversations_without_source_id" -> "Conversations without a source ID"
                                    "messages_without_usable_source" -> "Messages without a supported source"
                                    "photos" -> "Photo library data"
                                    else -> archiveLabel(category)
                                }
                                Text("$label · ${count.jsonPrimitive.content} records")
                            }
                        }
                        if (available.isEmpty()) Text("This archive has no importable contacts, message history or Graph data.")
                    }
                    needsCode && manifest == null -> OutlinedTextField(
                        value = code, onValueChange = { code = it.take(256) }, enabled = !busy,
                        label = { Text("Recovery code") }, singleLine = true,
                        visualTransformation = PasswordVisualTransformation(),
                    )
                    manifest != null && busy -> {
                        Text(if (receipt == null) "Archive contents · verifying" else "Archive contents")
                        coverage.groupBy { it.text("category") }.forEach { (name, rows) ->
                            Text("${archiveLabel(name)} · ${rows.sumOf { it.count("rows") }} records")
                        }
                    }
                }
            }
        },
        dismissButton = { if (applied == null) TextButton(enabled = !busy, onClick = ::close) { Text("Cancel") } },
        confirmButton = {
            when {
                applied != null -> TextButton(onClick = { onClose(); onViewImported() }) { Text("View imported data") }
                preview != null -> TextButton(enabled = !busy && categories.any { it in available },
                    onClick = { scope.launch { apply() } }) { Text("Import into current library") }
                receipt != null && issue != null -> TextButton(enabled = !busy,
                    onClick = { scope.launch { receipt?.let { previewVerified(it) } } }) { Text("Review again") }
                needsCode -> TextButton(enabled = !busy && code.isNotBlank(),
                    onClick = { scope.launch { verify() } }) { Text("Unlock archive") }
                issue != null -> TextButton(enabled = !busy, onClick = { scope.launch { verify() } }) { Text("Try again") }
            }
        },
    )
}

private fun JsonObject.text(key: String): String = this[key]?.jsonPrimitive?.contentOrNull.orEmpty()
private fun JsonObject.count(key: String): Long = this[key]?.jsonPrimitive?.longOrNull ?: 0
