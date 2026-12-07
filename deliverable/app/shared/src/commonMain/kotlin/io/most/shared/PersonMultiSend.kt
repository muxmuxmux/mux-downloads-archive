package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.uuid.ExperimentalUuidApi
import kotlin.uuid.Uuid

@Serializable
internal data class PersonMultiSendOption(
    val conversationId: Long = 0,
    val network: String,
    val accountId: String,
    val label: String = "",
    val accountLabel: String = "",
    val routeId: String = "",
    val email: Boolean = false,
    val address: String = "",
    val media: MediaFeatures? = null,
) {
    val group: String get() = if (email) "email" else network

    fun displayName(accounts: List<Account>): String {
        val login = accounts.firstOrNull { it.id == accountId }
        return listOfNotNull(
            label.takeIf { it.isNotBlank() && it != networkLabel(network) },
            address.ifBlank { null },
            accountLabel.ifBlank { login?.remoteName.orEmpty().ifBlank { login?.loginId.orEmpty() } }.ifBlank { null },
        ).distinct().joinToString(" · ").ifBlank { networkLabel(network) }
    }
}

@Serializable
private data class PersonMultiSendOptions(val routes: List<PersonMultiSendOption> = emptyList())

@Serializable
internal data class PersonMultiAttachment(
    val path: String,
    val kind: String,
    val mime: String,
    val name: String,
    val width: Int = 0,
    val height: Int = 0,
    val durationMs: Int = 0,
)

@Serializable
internal data class PersonMultiDraft(
    val routeIds: List<String>,
    val text: String,
    val subject: String,
    val attachment: PersonMultiAttachment?,
)

@Serializable
internal data class PersonMultiOperation(val requestId: String, val draft: PersonMultiDraft)

/** The person composer's body and email subject. */
internal data class PersonComposerFields(val body: String, val subject: String)

/** The composer after submitting [sent]: its text and subject are cleared unless they changed since. */
internal fun clearSubmittedPersonMulti(body: String, subject: String, sent: PersonMultiDraft) = PersonComposerFields(
    if (body.trim() == sent.text) "" else body,
    if (sent.subject.isNotBlank() && subject.trim() == sent.subject) "" else subject,
)

/** The submission back in an untouched composer after an unconfirmed request; null when the user typed since. */
internal fun restoreUnsentPersonMulti(body: String, subject: String, sent: PersonMultiDraft): PersonComposerFields? =
    when {
        body.isNotEmpty() -> null
        sent.subject.isBlank() -> PersonComposerFields(sent.text, subject)
        subject.isEmpty() -> PersonComposerFields(sent.text, sent.subject)
        else -> null
    }

@OptIn(ExperimentalUuidApi::class)
internal fun personMultiOperation(previous: PersonMultiOperation?, draft: PersonMultiDraft): PersonMultiOperation =
    previous?.takeIf { it.draft == draft } ?: PersonMultiOperation(Uuid.random().toString(), draft)

@Serializable
data class PersonMultiAttachmentSummary(val kind: String = "", val mime: String = "", val name: String = "", val size: Long = 0)

@Serializable
data class PersonMultiSend(
    val id: Long,
    val text: String,
    val ts: Long,
    val routes: List<PersonMultiSendRoute> = emptyList(),
    val subject: String = "",
    val attachment: PersonMultiAttachmentSummary? = null,
) {
    internal fun containsSource(itemId: Long): Boolean = routes.any { itemId in it.sourceItemIds }

    internal fun filtered(networks: List<String>, accountIds: List<String>): PersonMultiSend {
        val visible = routes.filter {
            (networks.isEmpty() || it.network in networks) && (accountIds.isEmpty() || it.accountId in accountIds)
        }
        return copy(routes = visible, subject = subject.takeIf { visible.any { it.isEmail } }.orEmpty())
    }
}

@Serializable
data class PersonMultiSendRoute(
    val id: Long,
    val conversationId: Long,
    val network: String,
    val accountId: String,
    val label: String = "",
    val accountLabel: String = "",
    val status: String = "",
    val itemStatus: String = "",
    val error: String = "",
    val attemptedTs: Long = 0,
    val canRetry: Boolean = false,
    val sourceItemIds: List<Long> = emptyList(),
    val email: Boolean = false,
    val address: String = "",
) {
    internal val isEmail: Boolean get() = email || network in EmailNetworks || network == "smtp"
}

internal suspend fun Api.personMultiSendOptions(personId: Long, profileId: String): List<PersonMultiSendOption> =
    client.request<PersonMultiSendOptions>("person.multi_send_routes", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
    }).routes

internal suspend fun Api.sendPersonMultiSend(personId: Long, profileId: String, operation: PersonMultiOperation): PersonMultiSend =
    client.request("person.multi_send_send", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("request_id", operation.requestId)
        val draft = operation.draft
        put("route_ids", strings(draft.routeIds))
        put("text", draft.text)
        if (draft.subject.isNotBlank()) put("subject", draft.subject)
        draft.attachment?.let { file ->
            put("attachment", buildJsonObject {
                put("path", file.path)
                put("kind", file.kind)
                put("mime", file.mime)
                put("name", file.name)
                if (file.width > 0) put("width", file.width)
                if (file.height > 0) put("height", file.height)
                if (file.durationMs > 0) put("duration_ms", file.durationMs)
            })
        }
    })

internal suspend fun Api.retryPersonMultiSend(personId: Long, profileId: String, id: Long, recipientId: Long): PersonMultiSend =
    client.request("person.multi_send_retry", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("id", id)
        put("recipient_id", recipientId)
    })

/** Retry the readiness check of a route that needs attention, or cancel just that route. */
internal suspend fun Api.leavePersonMultiSendAttention(personId: Long, profileId: String, id: Long, recipientId: Long, recheck: Boolean): PersonMultiSend =
    client.request(if (recheck) "person.multi_send_recheck" else "person.multi_send_cancel", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("id", id)
        put("recipient_id", recipientId)
    })

internal suspend fun Api.discardPersonMultiSend(personId: Long, profileId: String, id: Long, recipientId: Long) {
    client.call("person.multi_send_discard", buildJsonObject {
        put("person_id", personId)
        put("profile_id", profileId)
        put("id", id)
        put("recipient_id", recipientId)
    })
}

@Serializable
internal data class PersonMultiSendLocation(val id: Long, val cursorId: Long, val ts: Long)

internal suspend fun Api.locatePersonMultiSend(
    personId: Long, profileId: String, itemId: Long, networks: List<String>, accountIds: List<String>,
): PersonMultiSendLocation? = client.request("person.multi_send_locate", buildJsonObject {
    put("person_id", personId)
    put("profile_id", profileId)
    put("source_item_id", itemId)
    if (networks.isNotEmpty()) put("networks", strings(networks))
    if (accountIds.isNotEmpty()) put("account_ids", strings(accountIds))
})

internal suspend fun personPageAround(
    ts: Long, cursor: Long, networks: List<String>, accountIds: List<String>,
    fetch: suspend (TimelineQuery) -> List<TimelineEntry>,
): List<TimelineEntry> {
    val scope = TimelineQuery(networks = networks, accountIds = accountIds)
    val page = fetch(scope.copy(beforeTs = ts, beforeId = cursor, limit = 20)).toMutableList()
    var nextTs = ts
    var next = cursor
    do {
        val newer = fetch(scope.copy(afterTs = nextTs, afterId = next, includeAfterId = true, limit = 200))
        page += newer
        val last = newer.lastOrNull() ?: break
        val following = last.personCursor() + 1
        if (last.ts < nextTs || last.ts == nextTs && following <= next) break
        nextTs = last.ts
        next = following
    } while (newer.size == 200)
    return page.distinctBy(::personTimelineKey)
}

/**
 * The routes multi-send offers: every eligible route of the person in the active profile (views.md
 * "Reply channel"). A network or account filter on the timeline narrows what the person view shows,
 * never which routes a message can go to.
 */
internal fun visiblePersonMultiRoutes(routes: List<PersonMultiSendOption>): List<PersonMultiSendOption> = routes.filter {
    it.routeId.isNotBlank() && (if (it.email) it.network.isNotBlank() && it.address.isNotBlank() else isPersonComposeNetwork(it.network))
}.distinctBy { it.routeId }

internal fun personTimelineKey(entry: TimelineEntry): String = when {
    entry.multiSend != null -> "multi-send:${entry.multiSend.id}"
    entry.item != null -> personRowKey(entry.item.id)
    entry.group != null -> "group:${entry.group.id}"
    entry.broadcast != null -> "broadcast:${entry.broadcast.id}"
    else -> "${entry.type}:${entry.ts}"
}

internal fun TimelineEntry.personCursor(): Long = cursorId.takeIf { it != 0L } ?: item?.id ?: 0L

internal fun TimelineEntry.matchesPersonItem(itemId: Long): Boolean =
    item?.let { it.id == itemId && !it.redacted } == true || multiSend?.containsSource(itemId) == true

internal suspend fun refreshPersonDispatchRow(
    row: TimelineEntry, scope: TimelineQuery, fetch: suspend (TimelineQuery) -> List<TimelineEntry>,
): TimelineEntry? {
    val cursor = row.personCursor()
    if (cursor >= 0 || row.ts <= 0) return row
    val first = fetch(scope.copy(afterTs = row.ts, afterId = cursor, includeAfterId = true, limit = 1)).firstOrNull()
        ?: return null
    if (personTimelineKey(first) == personTimelineKey(row)) return first
    if (first.ts > row.ts || first.ts == row.ts && first.personCursor() > cursor) return null
    return row
}

internal fun personMultiRouteLabel(route: PersonMultiSendRoute): DeliveryLabel = when {
    route.status == "failed" || route.itemStatus == "failed" -> DeliveryLabel.Failed
    route.status == "uncertain" -> DeliveryLabel.Unconfirmed
    route.status == "cancelled" -> DeliveryLabel.Stopped
    route.status == "attention" -> DeliveryLabel.NeedsAttention
    route.itemStatus == "retrying" -> DeliveryLabel.Retrying
    route.isEmail && route.itemStatus in setOf("read", "delivered") -> DeliveryLabel.Sent
    route.itemStatus == "read" -> DeliveryLabel.Seen
    route.itemStatus == "delivered" -> DeliveryLabel.Delivered
    route.itemStatus == "sent" -> DeliveryLabel.Sent
    route.status in setOf("sending", "sent", "accepted") -> DeliveryLabel.Sending
    else -> DeliveryLabel.Waiting
}

private val personMultiAcknowledged = listOf(DeliveryLabel.Seen, DeliveryLabel.Delivered, DeliveryLabel.Sent)

internal fun personMultiSendSummary(routes: List<PersonMultiSendRoute>, totalRoutes: Int = routes.size): String {
    val labels = routes.map(::personMultiRouteLabel)
    val highest = personMultiAcknowledged.firstOrNull { it in labels }
    val failed = labels.count { it == DeliveryLabel.Failed }
    val pending = labels.any { it == DeliveryLabel.Sending || it == DeliveryLabel.Waiting || it == DeliveryLabel.Retrying }
    val unconfirmed = labels.count { it == DeliveryLabel.Unconfirmed }
    val attention = labels.count { it == DeliveryLabel.NeedsAttention }
    return buildString {
        if (highest == null && pending) append("Sending")
        // The compact footer omits routes represented by a reader avatar.
        if (highest != null || totalRoutes == routes.size) {
            if (isNotEmpty()) append(" · ")
            val count = if (highest == null) 0 else labels.count { it == highest }
            val status = highest?.text?.lowercase() ?: "sent"
            append("$count of $totalRoutes $status")
        }
        if (failed > 0) {
            if (isNotEmpty()) append(" · ")
            append("$failed failed")
        }
        if (unconfirmed > 0) {
            if (isNotEmpty()) append(" · ")
            append("$unconfirmed unconfirmed")
        }
        if (attention > 0) {
            if (isNotEmpty()) append(" · ")
            append("$attention need attention")
        }
    }
}

internal fun personMultiDeliveryGroups(routes: List<PersonMultiSendRoute>): List<Pair<DeliveryLabel, List<PersonMultiSendRoute>>> {
    val groups = routes.groupBy(::personMultiRouteLabel)
    val statuses = personMultiAcknowledged + listOf(
        DeliveryLabel.Failed, DeliveryLabel.NeedsAttention, DeliveryLabel.Unconfirmed, DeliveryLabel.Retrying,
        DeliveryLabel.Sending, DeliveryLabel.Waiting, DeliveryLabel.Stopped,
    )
    return statuses.mapNotNull { status -> groups[status]?.let { status to it } }
}

internal data class PersonMultiMenu(
    val active: Boolean,
    val offered: List<PersonMultiSendOption>,
    val checked: Map<String, String>,
    val onToggle: (Boolean) -> Unit,
    val onChecked: (Map<String, String>) -> Unit,
) {
    val selected: List<PersonMultiSendOption> get() = offered.filter { checked[it.group] == it.routeId }
    val canSend: Boolean get() = checked.size >= 2 && selected.size == checked.size
}

@Composable
internal fun PersonMultiRouteChoices(menu: PersonMultiMenu, enabled: Boolean) {
    var openAccounts by remember { mutableStateOf<String?>(null) }
    val accounts = LocalAccounts.current
    for ((group, choices) in menu.offered.groupBy { it.group }) {
        val selected = choices.firstOrNull { it.routeId == menu.checked[group] }
        val label = if (group == "email") "Email" else networkLabel(group)
        Row(
            Modifier.fillMaxWidth().toggleable(selected != null, enabled = enabled, role = Role.Checkbox,
                onValueChange = { checked ->
                    when {
                        !checked -> { menu.onChecked(menu.checked - group); openAccounts = null }
                        choices.size == 1 -> menu.onChecked(menu.checked + (group to choices.single().routeId))
                        else -> openAccounts = group
                    }
                }).padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Checkbox(selected != null, onCheckedChange = null, enabled = enabled)
            NetworkIcon(selected?.network ?: choices.first().network, 18)
            Column(Modifier.weight(1f)) {
                Text(label)
                selected?.let { Text(it.displayName(accounts), style = MaterialTheme.typography.bodySmall) }
            }
            if (selected != null && choices.size > 1) {
                IconButton(onClick = { openAccounts = group }, enabled = enabled, modifier = Modifier.size(36.dp)) {
                    Icon(SettingsGlyphs.Chevron, contentDescription = "Change $label route", modifier = Modifier.size(17.dp))
                }
            }
        }
        if (openAccounts == group) {
            for (choice in choices) {
                Row(
                    Modifier.fillMaxWidth().selectable(choice == selected, enabled = enabled, role = Role.RadioButton,
                        onClick = { menu.onChecked(menu.checked + (group to choice.routeId)); openAccounts = null })
                        .padding(start = 30.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    RadioButton(choice == selected, onClick = null, enabled = enabled)
                    NetworkIcon(choice.network, 15)
                    Text(choice.displayName(accounts), modifier = Modifier.weight(1f))
                }
            }
        }
    }
    val missing = menu.checked.filter { (group, id) -> menu.offered.none { it.group == group && it.routeId == id } }
    for ((group, _) in missing) {
        val label = if (group == "email") "Email" else networkLabel(group)
        DropdownMenuItem(
            text = { Text("Remove unavailable $label route") },
            enabled = enabled,
            onClick = { menu.onChecked(menu.checked - group) },
        )
    }
}

private val multiAttachmentKinds = setOf("image", "video", "gif", "audio", "file")

internal fun personMultiMedia(routes: List<PersonMultiSendOption>): Map<String, MediaKind> {
    if (routes.size < 2) return emptyMap()
    return multiAttachmentKinds.mapNotNull { kind ->
        val specs = routes.map { it.media?.kinds?.get(kind) ?: return@mapNotNull null }
        val shared = specs.flatMap { it.mimeTypes.keys }.filter { mime -> specs.all { it.acceptsMultiMime(mime) } }.toSet()
        if (shared.isEmpty()) return@mapNotNull null
        kind to MediaKind(
            mimeTypes = shared.associateWith { mime -> specs.mapNotNull { it.mimeTypes[mime] }.minOrNull() ?: 1 },
            caption = specs.all { it.caption },
            maxSize = specs.map { it.maxSize }.filter { it > 0 }.minOrNull() ?: 0,
            maxDurationS = specs.map { it.maxDurationS }.filter { it > 0 }.minOrNull() ?: 0,
            maxCaptionLength = specs.map { it.maxCaptionLength }.filter { it > 0 }.minOrNull() ?: 0,
            rejectedMimeTypes = specs.flatMap { it.rejectedMimeTypes }.distinct(),
        )
    }.toMap()
}

private fun MediaKind.acceptsMultiMime(mime: String): Boolean {
    val plain = mime.substringBefore(';').trim()
    val rejected = listOf(mime, plain, plain.substringBefore('/') + "/*").firstNotNullOfOrNull { match ->
        when {
            match in mimeTypes -> false
            match in rejectedMimeTypes -> true
            else -> null
        }
    }
    return rejected != true && ("*/*" in mimeTypes || takes(mime))
}

internal fun personMultiAttachmentError(attachment: PersonMultiAttachment, media: Map<String, MediaKind>, body: String): String? {
    val kind = media[attachment.kind]
    val caption = body.trim()
    return when {
        kind == null || !kind.acceptsMultiMime(attachment.mime) -> "This attachment isn’t supported by all selected routes."
        caption.isNotEmpty() && !kind.caption -> "Some selected routes can’t send text with this attachment."
        kind.maxCaptionLength > 0 && caption.indices.count { i ->
            i == 0 || !caption[i].isLowSurrogate() || !caption[i - 1].isHighSurrogate()
        } > kind.maxCaptionLength -> "This caption is too long for the selected routes."
        kind.maxDurationS > 0 && attachment.durationMs <= 0 -> "This attachment needs a known duration."
        kind.maxDurationS > 0 && attachment.durationMs > kind.maxDurationS * 1000 -> "This attachment exceeds the selected routes’ duration limit."
        else -> null
    }
}

@Composable
internal fun PersonMultiMediaButtons(
    api: Api, media: Map<String, MediaKind>, busy: Boolean, onAttach: (PersonMultiAttachment) -> Unit,
    onEmoji: (String) -> Unit, onError: (String) -> Unit,
) {
    var emoji by remember { mutableStateOf(false) }
    var event by remember { mutableStateOf(false) }
    fun attach(source: PickSource, file: PickedFile) {
        val candidates = when (source) {
            PickSource.Camera -> listOf("image")
            PickSource.Contact, PickSource.Event -> listOf("file")
            PickSource.File -> listOf("file", "audio", "image", "gif", "video")
            PickSource.Gallery -> listOf("gif", "image", "video", "file")
        }
        val kind = candidates.firstOrNull { kind ->
            (kind != "gif" || file.mime == "image/gif") &&
                (kind !in setOf("audio", "image", "video") || file.mime.startsWith("$kind/")) &&
                media[kind]?.acceptsMultiMime(file.mime) == true
        }
        if (kind == null) onError("This attachment isn’t supported by all selected routes.")
        else onAttach(PersonMultiAttachment(file.path, kind, file.mime, file.name, file.width, file.height, file.durationMs))
    }
    val picker = rememberPicker(onPicked = { source, file -> if (!busy && file != null) attach(source, file) }, onError = onError)
    Row(Modifier.horizontalScroll(rememberScrollState()), verticalAlignment = Alignment.CenterVertically) {
        @Composable
        fun Tool(icon: androidx.compose.ui.graphics.vector.ImageVector, label: String, onClick: () -> Unit) {
            IconButton(onClick = onClick, enabled = !busy, modifier = Modifier.size(40.dp)) {
                Icon(icon, contentDescription = label, modifier = Modifier.size(20.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        if (media["image"]?.acceptsMultiMime("image/jpeg") == true) Tool(Glyphs.Camera, "Camera") { picker(PickSource.Camera) }
        if (media.keys.any { it in setOf("image", "video", "gif") }) Tool(Glyphs.Gallery, "Gallery") { picker(PickSource.Gallery) }
        if (media.isNotEmpty()) Tool(Glyphs.Attach, "File") { picker(PickSource.File) }
        if (media["file"]?.let { it.acceptsMultiMime("text/vcard") || it.acceptsMultiMime("text/x-vcard") } == true) {
            Tool(Glyphs.Contact, "Contact") { picker(PickSource.Contact) }
        }
        if (media["file"]?.acceptsMultiMime("text/calendar") == true) Tool(Glyphs.Event, "Event") { event = true }
        Tool(Glyphs.Smiley, "Emoji") { emoji = true }
    }
    if (emoji) EmojiPickerDialog(api, emptyList(), onPick = onEmoji, onDismiss = { emoji = false })
    if (event) {
        val services = rememberDeviceServices()
        EventPicker(services, onPicked = { picked ->
            event = false
            val name = picked.title.replace(Regex("[^A-Za-z0-9 _-]"), "").trim().ifBlank { "event" } + ".ics"
            val path = services.writeTempFile(name, buildIcs(picked, "${nowMillis()}-${picked.startMs}@most"))
            attach(PickSource.Event, PickedFile(path, "text/calendar", name))
        }, onError = onError, onDismiss = { event = false })
    }
}

@OptIn(ExperimentalFoundationApi::class, ExperimentalLayoutApi::class)
@Composable
internal fun PersonMultiSendBubble(
    api: Api, dispatch: PersonMultiSend, reveal: TimeReveal, selectRoute: (PersonMultiSendRoute) -> (() -> Unit)?,
    onRetry: (PersonMultiSendRoute) -> Unit,
    onDiscard: (PersonMultiSendRoute) -> Unit,
    showDelivery: Boolean,
    readers: List<GroupReadPosition>,
    onAttention: (PersonMultiSendRoute, Boolean) -> Unit = { _, _ -> },
) {
    var expanded by rememberSaveable(dispatch.id) { mutableStateOf(false) }
    var menu by remember(dispatch.id) { mutableStateOf(false) }
    val clipboard = LocalClipboardManager.current
    val statusRoutes = dispatch.routes.filterNot { personMultiRouteLabel(it) == DeliveryLabel.Seen }
    val showDetails = expanded && statusRoutes.isNotEmpty()
    val failedRoutes = dispatch.routes.filter { it.canRetry }
    RevealRow(reveal, dispatch.ts) {
        BoxWithConstraints(Modifier.fillMaxWidth(), contentAlignment = Alignment.TopEnd) {
            val bubbleMax = (maxWidth * 0.92f).coerceAtMost(460.dp)
            Box(Modifier.widthIn(max = bubbleMax)) {
                MessageWithStatus(
                    fromMe = true,
                    sourceBadge = {
                        if (!showDetails) {
                            FlowRow(horizontalArrangement = Arrangement.spacedBy(2.dp, Alignment.End)) {
                                for (route in dispatch.routes) {
                                    MessageSourceIcon(route.network, route.accountLabel, selectRoute(route), badge = true)
                                }
                            }
                        }
                    },
                    statusFooter = {
                        if (statusRoutes.isNotEmpty() && (showDelivery || showDetails)) PersonMultiDeliveryFooter(
                            statusRoutes, dispatch.routes.size, showDetails, { expanded = it }, selectRoute, onRetry,
                            onAttention,
                        )
                    },
                    sourceAtTop = true,
                    fitSourceBadge = true,
                    readReceipts = { SeenAvatarRow(api, readers) },
                ) {
                    Box(propagateMinConstraints = true) {
                        Column(
                            Modifier.widthIn(min = 76.dp.coerceAtMost(bubbleMax)).clip(RoundedCornerShape(16.dp))
                                .background(MaterialTheme.colorScheme.primaryContainer)
                                .combinedClickable(onClick = {}, onLongClickLabel = "Message actions",
                                    onLongClick = { if (dispatch.text.isNotBlank() || failedRoutes.isNotEmpty() || statusRoutes.isNotEmpty()) menu = true })
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            verticalArrangement = Arrangement.spacedBy(3.dp),
                        ) {
                            dispatch.subject.takeIf { it.isNotBlank() && dispatch.routes.any { route -> route.isEmail } }?.let {
                                Text(it, fontWeight = FontWeight.Medium)
                            }
                            if (dispatch.text.isNotBlank()) Text(dispatch.text)
                            dispatch.attachment?.let { file ->
                                Row(horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
                                    Icon(Glyphs.Attach, contentDescription = null, modifier = Modifier.size(14.dp))
                                    Text(file.name.ifBlank { "Attachment" }, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        }
                        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                            if (dispatch.text.isNotBlank()) {
                                DropdownMenuItem(text = { Text("Copy") }, onClick = {
                                    clipboard.setText(AnnotatedString(dispatch.text))
                                    menu = false
                                })
                            }
                            if (statusRoutes.isNotEmpty()) {
                                DropdownMenuItem(text = { Text("Delivery details") }, onClick = {
                                    menu = false
                                    expanded = true
                                })
                            }
                            for (route in failedRoutes) {
                                val network = networkLabel(route.network)
                                DropdownMenuItem(text = { Text("Retry on $network") }, onClick = {
                                    menu = false
                                    onRetry(route)
                                })
                                DropdownMenuItem(text = { Text("Discard on $network") }, onClick = {
                                    menu = false
                                    onDiscard(route)
                                })
                            }
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PersonMultiDeliveryFooter(
    routes: List<PersonMultiSendRoute>,
    totalRoutes: Int,
    expanded: Boolean,
    onExpand: (Boolean) -> Unit,
    selectRoute: (PersonMultiSendRoute) -> (() -> Unit)?,
    onRetry: (PersonMultiSendRoute) -> Unit,
    onAttention: (PersonMultiSendRoute, Boolean) -> Unit = { _, _ -> },
) {
    val toggle = Modifier.clickable(
        role = Role.Button,
        onClickLabel = if (expanded) "Collapse delivery details" else "Expand delivery details",
    ) { onExpand(!expanded) }.semantics { stateDescription = if (expanded) "Expanded" else "Collapsed" }

    MessageStatusFooter(fromMe = true) {
        if (expanded) {
            Column(verticalArrangement = Arrangement.spacedBy(1.dp)) {
                for ((index, group) in personMultiDeliveryGroups(routes).withIndex()) {
                    val (status, statusRoutes) = group
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                        val label = Modifier.align(Alignment.CenterVertically).padding(end = 2.dp)
                        MessageDeliveryText(status.text, status.tone, if (index == 0) label.then(toggle) else label)
                        for (route in statusRoutes) {
                            Box(Modifier.align(Alignment.CenterVertically).size(18.dp), contentAlignment = Alignment.Center) {
                                MessageSourceIcon(route.network, route.accountLabel, selectRoute(route))
                            }
                        }
                    }
                    for (route in statusRoutes.filter { it.error.isNotBlank() }) {
                        val reason = if (status == DeliveryLabel.Waiting || status == DeliveryLabel.NeedsAttention) {
                            deliveryLabelWithReason(status, route.error)
                        } else messageSendError(route.network, route.error)
                        Text("${networkLabel(route.network)}: $reason",
                            style = MaterialTheme.typography.labelSmall, color = status.tone.color())
                    }
                }
            }
        } else {
            val tone = if (routes.any { personMultiRouteLabel(it) == DeliveryLabel.Failed }) {
                DeliveryTone.Error
            } else DeliveryTone.Quiet
            MessageDeliveryText(personMultiSendSummary(routes, totalRoutes), tone, if (routes.isEmpty()) Modifier else toggle)
        }
        if (routes.any { it.canRetry }) {
            FlowRow(horizontalArrangement = Arrangement.End) {
                for (route in routes.filter { it.canRetry }) {
                    TextButton(onClick = { onRetry(route) }) { Text("Retry on ${networkLabel(route.network)}") }
                }
            }
        }
        if (routes.any { it.status == "attention" }) {
            FlowRow(horizontalArrangement = Arrangement.End) {
                for (route in routes.filter { it.status == "attention" }) {
                    val network = networkLabel(route.network)
                    TextButton(onClick = { onAttention(route, true) }) { Text("Retry on $network") }
                    TextButton(onClick = { onAttention(route, false) }) { Text("Cancel on $network") }
                }
            }
        }
    }
}
