package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LocalMinimumInteractiveComponentSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

internal sealed interface ProfileSourceIcon {
    data class Network(val name: String) : ProfileSourceIcon
    data object Local : ProfileSourceIcon
    data object Inferred : ProfileSourceIcon
    data object Evidence : ProfileSourceIcon
}

internal data class ProfileSourceExplanation(
    val icon: ProfileSourceIcon,
    val source: String,
    val explanation: String = "",
)

/** Inner side padding of a profile card's content (views.md "Layout"). */
internal val ProfileCardInset = 12.dp

/** The minimum height of a detail row, and the size of its compact action buttons (views.md "Layout"). */
internal val ProfileRowHeight = 40.dp

/** Source icons shown at the end of a value before they collapse into a "+n" count. */
private const val ProfileSourceIconsShown = 2

@Composable
internal fun ProfileFieldGroup(type: String, values: @Composable ColumnScope.() -> Unit) {
    Row(Modifier.fillMaxWidth()) {
        Text(type, Modifier.width(84.dp).heightIn(min = ProfileRowHeight).wrapContentHeight(Alignment.CenterVertically)
            .padding(end = 8.dp), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Column(Modifier.weight(1f), content = values)
    }
}

/**
 * One value of a detail row (views.md "Layout"). [text], its source icons and its [trailing] icon
 * actions share one line: an identifier ([singleLine]) is ellipsized if it cannot fit, and the
 * icons never wrap. [below] holds anything larger than an icon (buttons, thumbnails, notes).
 */
@Composable
internal fun ProfileFieldValue(
    text: String,
    sourceIcons: List<ProfileSourceIcon> = emptyList(),
    onSources: (() -> Unit)? = null,
    singleLine: Boolean = false,
    trailing: @Composable (RowScope.() -> Unit)? = null,
    below: @Composable (ColumnScope.() -> Unit)? = null,
) {
    Row(Modifier.fillMaxWidth().heightIn(min = ProfileRowHeight), verticalAlignment = Alignment.CenterVertically) {
        Text(text, Modifier.weight(1f).padding(vertical = 4.dp), style = MaterialTheme.typography.bodyMedium,
            maxLines = if (singleLine) 1 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis)
        if (onSources != null && sourceIcons.isNotEmpty()) {
            val icons = sourceIcons.distinct()
            Row(Modifier.padding(start = 2.dp).widthIn(min = ProfileRowHeight).heightIn(min = ProfileRowHeight)
                .semantics { contentDescription = "Sources for $text" }
                .clickable(role = Role.Button, onClickLabel = "Show sources", onClick = onSources)
                .padding(horizontal = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(2.dp, Alignment.CenterHorizontally),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                for (mark in icons.take(ProfileSourceIconsShown)) ProfileEvidenceIcon(mark)
                if (icons.size > ProfileSourceIconsShown) {
                    Text("+${icons.size - ProfileSourceIconsShown}", style = MaterialTheme.typography.labelSmall, maxLines = 1)
                }
            }
        }
        trailing?.invoke(this)
    }
    below?.let { Column(Modifier.fillMaxWidth(), content = it) }
}

@Composable
private fun ProfileEvidenceIcon(mark: ProfileSourceIcon) {
    when (mark) {
        is ProfileSourceIcon.Network -> NetworkIcon(mark.name, 18)
        else -> Icon(when (mark) {
            ProfileSourceIcon.Local -> MenuGlyphs.Edit
            ProfileSourceIcon.Inferred -> Glyphs.Search
            else -> Glyphs.Contact
        }, contentDescription = null, modifier = Modifier.size(18.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
internal fun ProfileEvidenceItem(source: ProfileSourceExplanation) {
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.Top) {
        ProfileEvidenceIcon(source.icon)
        Column(Modifier.weight(1f)) {
            Text(source.source, style = MaterialTheme.typography.bodyMedium)
            if (source.explanation.isNotBlank()) Text(source.explanation, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
internal fun ProfileEvidenceDialog(
    title: String, value: String, sources: List<ProfileSourceExplanation>, onDismiss: () -> Unit,
) {
    AlertDialog(onDismissRequest = onDismiss, title = { Text("$title sources") }, text = {
        Column(Modifier.heightIn(max = 380.dp).verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text(value, style = MaterialTheme.typography.titleSmall)
            for (source in sources) ProfileEvidenceItem(source)
        }
    }, confirmButton = { TextButton(onClick = onDismiss) { Text("Close") } })
}


@Composable
internal fun ProfileLanguage(chosen: String?, inferred: ContactLanguage?, identifying: Boolean) {
    val code = chosen ?: inferred?.code
    if (code == null && !identifying) return
    val name = code?.let(::languageName) ?: "Checking recent messages…"
    val source = when {
        chosen != null -> ProfileSourceExplanation(ProfileSourceIcon.Local, "From you", "Chosen in translation settings")
        inferred != null -> ProfileSourceExplanation(ProfileSourceIcon.Inferred, "Recent messages",
            "${inferred.confidence} · ${inferred.agreeing} of ${inferred.sampled} samples")
        else -> null
    }
    var showSource by remember(code) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(horizontal = ProfileCardInset)) {
        ProfileFieldGroup("Language") {
            ProfileFieldValue(name, listOfNotNull(source?.icon), onSources = if (source == null) null else ({ showSource = true }))
        }
    }
    if (showSource && source != null) ProfileEvidenceDialog("Language", name, listOf(source)) { showSource = false }
}

/** A compact icon action at the end of a detail value, with a 40 dp touch target (views.md "Layout"). */
@Composable
internal fun ProfileValueAction(icon: ImageVector, label: String, onClick: () -> Unit) {
    CompositionLocalProvider(LocalMinimumInteractiveComponentSize provides ProfileRowHeight) {
        IconButton(onClick = onClick, modifier = Modifier.size(ProfileRowHeight)) {
            Icon(icon, contentDescription = label, modifier = Modifier.size(18.dp))
        }
    }
}

private val profilePhone = Regex("""[+]?[0-9(). -]{2,50}""")

internal fun profileDialNumber(value: String): String? {
    val input = value.trim()
    if (!profilePhone.matches(input)) return null
    val number = input.filter { it == '+' || it in '0'..'9' }
    return number.takeIf { it.count { ch -> ch in '0'..'9' } in 2..15 }
}

private val profileDate = Regex("""(?:(\d{4})-|--)?(\d{2})-(\d{2})""")

internal fun profileCalendarDay(value: String, today: Long): Long? {
    val parts = profileDate.matchEntire(value.trim())?.groupValues ?: return null
    val year = parts[1].toIntOrNull()
    val month = parts[2].toInt()
    val date = parts[3].toInt()
    if (month !in 1..12 || date !in 1..31 || year == 0) return null
    fun dayIn(year: Int): Long? {
        val day = daysFromCivil(year, month, date)
        return day.takeIf { calendarDateParts(day).month == month }
    }
    if (year != null) return dayIn(year)
    val currentYear = calendarDateParts(today).year
    // An annual date can skip several years around a leap-century boundary.
    return (currentYear..currentYear + 8).firstNotNullOfOrNull { dayIn(it)?.takeIf { day -> day >= today } }
}
