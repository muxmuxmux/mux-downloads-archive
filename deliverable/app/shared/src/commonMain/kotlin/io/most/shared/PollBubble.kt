package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

/**
 * A poll's question, options and the results that arrived, updated in place (views.md "Bubbles").
 * Options are not tappable: mux never votes.
 */
@Composable
internal fun PollCard(poll: Poll) {
    val showCounts = !poll.undisclosed || poll.closed
    Column(Modifier.padding(horizontal = 10.dp, vertical = 8.dp)) {
        Text(poll.question, fontWeight = FontWeight.Bold, style = MaterialTheme.typography.bodyLarge)
        for (option in poll.options) {
            val share = if (showCounts && poll.voters > 0) option.votes.toFloat() / poll.voters else 0f
            Column(Modifier.fillMaxWidth().padding(top = 8.dp).semantics {
                contentDescription = pollOptionDescription(option, showCounts)
            }) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(if (option.mine) "✓ " else "", color = MaterialTheme.colorScheme.primary, fontWeight = FontWeight.Bold)
                    Text(option.text, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                    if (showCounts) Text("${option.votes}", style = MaterialTheme.typography.labelMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 8.dp))
                }
                Box(Modifier.fillMaxWidth().padding(top = 4.dp).height(4.dp).clip(RoundedCornerShape(2.dp))
                    .background(MaterialTheme.colorScheme.outlineVariant)) {
                    if (share > 0f) Box(Modifier.fillMaxWidth(share.coerceIn(0f, 1f)).height(4.dp)
                        .background(MaterialTheme.colorScheme.primary))
                }
            }
        }
        Text(pollFooter(poll), style = MaterialTheme.typography.labelSmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 8.dp))
    }
}

/** "3 votes", "1 vote · Closed" (views.md "Bubbles"). */
internal fun pollFooter(poll: Poll): String {
    val votes = if (poll.voters == 1) "1 vote" else "${poll.voters} votes"
    return if (poll.closed) "$votes · Closed" else votes
}

internal fun pollOptionDescription(option: PollOption, showCounts: Boolean): String = buildString {
    append(option.text)
    if (showCounts) append(", ").append(if (option.votes == 1) "1 vote" else "${option.votes} votes")
    if (option.mine) append(", your vote")
}
