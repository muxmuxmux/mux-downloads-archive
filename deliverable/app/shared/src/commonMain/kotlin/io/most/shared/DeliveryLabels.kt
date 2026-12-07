package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

internal enum class DeliveryTone {
    Quiet, Active, Error;

    val weight: FontWeight get() = if (this == Quiet) FontWeight.Normal else FontWeight.Medium

    @Composable
    fun color(): Color = when (this) {
        Quiet -> MaterialTheme.colorScheme.onSurfaceVariant
        Active -> MaterialTheme.colorScheme.onSurface
        Error -> MaterialTheme.colorScheme.error
    }
}

internal enum class DeliveryLabel(val text: String, val tone: DeliveryTone) {
    Sending("Sending", DeliveryTone.Active),
    Retrying("Retrying", DeliveryTone.Active),
    Sent("Sent", DeliveryTone.Quiet),
    Delivered("Delivered", DeliveryTone.Quiet),
    Seen("Seen", DeliveryTone.Quiet),
    Failed("Failed", DeliveryTone.Error),
    Unconfirmed("Unconfirmed", DeliveryTone.Active),
    Waiting("Waiting", DeliveryTone.Active),
    CheckSource("Check the source chat", DeliveryTone.Active),
    Stopped("Stopped", DeliveryTone.Quiet),
    NeedsAttention("Needs attention", DeliveryTone.Error),
}

/** A delivery label with its short reason, e.g. "Waiting: checking the route". */
internal fun deliveryLabelWithReason(label: DeliveryLabel, reason: String): String = when {
    reason.isBlank() -> label.text
    label == DeliveryLabel.Waiting || label == DeliveryLabel.NeedsAttention -> "${label.text}: $reason"
    else -> "${label.text} · $reason"
}

internal fun Item.requiresOwnDeliveryStatus(): Boolean =
    fromMe && !redacted && (sendStatus == "failed" || sendStatus == "uncertain" || sendStatus == "retrying")

internal fun messageDeliveryLabel(item: Item): DeliveryLabel? {
    if (!item.fromMe) return null
    return when (item.sendStatus) {
        "pending", "sending" -> DeliveryLabel.Sending
        "retrying" -> DeliveryLabel.Retrying
        "", "sent" -> DeliveryLabel.Sent
        "delivered" -> if (item.kind == "email") DeliveryLabel.Sent else DeliveryLabel.Delivered
        "read" -> if (item.kind == "email") DeliveryLabel.Sent else DeliveryLabel.Seen
        "failed" -> DeliveryLabel.Failed
        "uncertain" -> DeliveryLabel.Unconfirmed
        else -> null
    }
}

internal data class MessageStatus(val source: String, val edited: Boolean, val delivery: DeliveryLabel?, val error: String)

internal const val LocalSendUnreachable = "Device not reachable — LocalSend isn’t running or is on another network"

/**
 * The failure cause a bubble shows. Transport diagnostics (URLs, socket errors) stay in the log, so a
 * raw error saved by an older build is replaced by a short cause.
 */
internal fun messageSendError(network: String, error: String): String {
    val raw = error.contains("://") || Regex("""\b(dial|read|write) (tcp|udp)\b""").containsMatchIn(error)
    if (!raw) return error
    val localsend = network == "localsend" || error.startsWith("the device is not reachable")
    return if (localsend) LocalSendUnreachable else "Couldn’t send this message"
}

internal fun messageStatus(item: Item, source: String): MessageStatus? {
    val edited = item.edited && !item.redacted
    val delivery = if (item.kind == "message" || item.kind == "email" || item.sendStatus.isNotBlank()) messageDeliveryLabel(item) else null
    if (!edited && delivery == null && source.isBlank()) return null
    return MessageStatus(source, edited, delivery, if (delivery == DeliveryLabel.Failed) messageSendError(item.accountId.substringBefore(':'), item.sendError) else "")
}

@Composable
internal fun MessageWithStatus(
    item: Item, source: String, account: String?, onSelectSource: (() -> Unit)? = null,
    reactions: @Composable () -> Unit = {}, reactionOverlap: Dp = 0.dp,
    showDelivery: Boolean = true,
    senderAvatar: @Composable () -> Unit = {},
    sourceAtTop: Boolean = false,
    deliveryItem: Item = item,
    readReceipts: @Composable () -> Unit = {},
    bubble: @Composable () -> Unit,
) {
    MessageWithStatus(
        fromMe = item.fromMe,
        sourceBadge = { MessageSourceIcon(source, account, onSelectSource, badge = true) },
        statusFooter = { MessageStatusBelow(item, showDelivery, deliveryItem) },
        senderAvatar = senderAvatar,
        sourceAtTop = sourceAtTop,
        readReceipts = readReceipts,
        reactions = reactions,
        reactionOverlap = reactionOverlap,
        bubble = bubble,
    )
}

@Composable
internal fun MessageWithStatus(
    fromMe: Boolean,
    sourceBadge: @Composable () -> Unit,
    statusFooter: @Composable () -> Unit,
    reactions: @Composable () -> Unit = {},
    reactionOverlap: Dp = 0.dp,
    senderAvatar: @Composable () -> Unit = {},
    sourceAtTop: Boolean = false,
    fitSourceBadge: Boolean = false,
    readReceipts: @Composable () -> Unit = {},
    bubble: @Composable () -> Unit,
) {
    Layout(
        contents = listOf(
            { Box(propagateMinConstraints = fitSourceBadge) { bubble() } },
            { Box { sourceBadge() } },
            { Box { reactions() } },
            { Box { statusFooter() } },
            { Box { senderAvatar() } },
            { Box { readReceipts() } },
        ),
    ) { slots, constraints ->
        val (body, badge, chips, status, sender) = slots
        val reads = slots[5]
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val avatar = sender.single().measure(loose)
        val lane = loose.copy(maxWidth = (loose.maxWidth - avatar.width).coerceAtLeast(0))
        val fittedBadge = if (fitSourceBadge) badge.single().measure(lane) else null
        val surface = body.single().measure(lane.copy(minWidth = fittedBadge?.width ?: 0))
        val icon = fittedBadge ?: badge.single().measure(if (fromMe) lane else lane.copy(maxWidth = surface.width))
        val footer = status.single().measure(lane)
        val readers = reads.single().measure(lane)
        val reactionLane = (surface.width - icon.width - 16.dp.roundToPx()).coerceAtLeast(0)
        val besideBadge = !sourceAtTop && icon.width > 0 && reactionLane >= 64.dp.roundToPx()
        val reactionRow = chips.single().measure(if (besideBadge) lane.copy(maxWidth = reactionLane) else lane)

        val badgeOverlap = minOf(surface.height, icon.height, 6.dp.roundToPx())
        val bubbleTop = maxOf(avatar.height - surface.height, if (sourceAtTop) icon.height - badgeOverlap else 0)
        val bubbleBottom = bubbleTop + surface.height
        val badgeY = if (sourceAtTop) 0 else bubbleBottom - badgeOverlap
        val badgeBottom = badgeY + icon.height
        val reactionsY = if (!sourceAtTop && icon.height > 0 && !besideBadge) badgeBottom else {
            bubbleBottom - minOf(surface.height, reactionRow.height, reactionOverlap.roundToPx())
        }
        val footerY = maxOf(bubbleBottom, badgeBottom, reactionsY + reactionRow.height)
        val width = (avatar.width + maxOf(surface.width, icon.width, reactionRow.width, footer.width, readers.width))
            .coerceIn(constraints.minWidth, constraints.maxWidth)
        val readersY = footerY + footer.height
        val height = (readersY + readers.height).coerceIn(constraints.minHeight, constraints.maxHeight)

        layout(width, height) {
            val bubbleStart = if (fromMe) width - surface.width else avatar.width
            val reactionsStart = when {
                !fromMe -> avatar.width
                besideBadge -> bubbleStart + reactionLane - reactionRow.width
                else -> width - reactionRow.width
            }
            surface.placeRelative(bubbleStart, bubbleTop)
            avatar.placeRelative(0, bubbleBottom - avatar.height)
            reactionRow.placeRelative(reactionsStart, reactionsY)
            icon.placeRelative(bubbleStart + surface.width - icon.width, badgeY)
            footer.placeRelative(if (fromMe) width - footer.width else avatar.width, footerY)
            readers.placeRelative(maxOf(avatar.width, bubbleStart + surface.width - readers.width), readersY)
        }
    }
}

@Composable
private fun MessageStatusBelow(item: Item, showDelivery: Boolean, deliveryItem: Item) {
    val edited = item.edited && !item.redacted
    val logged = messageStatus(deliveryItem, "")
    val delivery = logged?.delivery.takeIf { showDelivery }
    val sendError = logged?.error.orEmpty()
    if (!edited && delivery == null) return
    val style = MaterialTheme.typography.labelSmall
    MessageStatusFooter(item.fromMe) {
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
            if (edited) Text("Edited", style = style, color = MaterialTheme.colorScheme.onSurfaceVariant)
            delivery?.let { MessageDeliveryText(it.text, it.tone) }
        }
        if (delivery == DeliveryLabel.Failed && sendError.isNotBlank()) {
            Text(sendError, style = style, color = MaterialTheme.colorScheme.error,
                textAlign = if (item.fromMe) TextAlign.End else TextAlign.Start)
        }
    }
}

@Composable
internal fun MessageStatusFooter(fromMe: Boolean, content: @Composable () -> Unit) {
    Column(
        Modifier.sizeIn(maxWidth = 300.dp).padding(start = 8.dp, end = 8.dp, top = 2.dp),
        horizontalAlignment = if (fromMe) Alignment.End else Alignment.Start,
    ) { content() }
}

@Composable
internal fun MessageDeliveryText(text: String, tone: DeliveryTone, modifier: Modifier = Modifier) {
    Text(text, modifier = modifier, style = MaterialTheme.typography.labelSmall,
        color = tone.color(), fontWeight = tone.weight)
}
