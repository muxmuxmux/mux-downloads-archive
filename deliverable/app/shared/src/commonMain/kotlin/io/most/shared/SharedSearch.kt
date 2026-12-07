package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

@Composable
internal fun SharedSearchField(
    query: String,
    onQueryChange: (String) -> Unit,
    hint: String,
    modifier: Modifier = Modifier,
    focus: FocusRequester? = null,
    onFocus: (() -> Unit)? = null,
    onExit: (() -> Unit)? = null,
    onClear: (() -> Unit)? = null,
    onSubmit: (() -> Unit)? = null,
    enabled: Boolean = true,
) {
    TextField(
        value = query,
        onValueChange = onQueryChange,
        enabled = enabled,
        singleLine = true,
        placeholder = { Text(hint, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        leadingIcon = {
            if (onExit != null) {
                IconButton(onClick = onExit) {
                    Icon(Glyphs.Back, contentDescription = "Exit search", modifier = Modifier.size(22.dp))
                }
            } else {
                Icon(Glyphs.Search, contentDescription = null, modifier = Modifier.size(20.dp))
            }
        },
        trailingIcon = if (query.isEmpty()) null else { {
            IconButton(onClick = { if (onClear != null) onClear() else onQueryChange("") }, enabled = enabled) {
                Icon(Glyphs.Close, contentDescription = "Clear search", modifier = Modifier.size(20.dp))
            }
        } },
        shape = RoundedCornerShape(28.dp),
        colors = TextFieldDefaults.colors(
            focusedContainerColor = MaterialTheme.colorScheme.surfaceContainerHigh,
            unfocusedContainerColor = MaterialTheme.colorScheme.surfaceContainerHigh,
            focusedIndicatorColor = Color.Transparent,
            unfocusedIndicatorColor = Color.Transparent,
            disabledIndicatorColor = Color.Transparent,
        ),
        textStyle = MaterialTheme.typography.bodyLarge,
        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
        keyboardActions = if (onSubmit == null) KeyboardActions.Default else KeyboardActions(onSearch = { onSubmit() }),
        modifier = modifier.fillMaxWidth().then(if (focus == null) Modifier else Modifier.focusRequester(focus))
            .then(if (onFocus == null) Modifier else Modifier.onFocusChanged { if (it.isFocused) onFocus() }),
    )
}

/** The Hub's selection mark replaces the picture in any selected row. */
@Composable
internal fun SelectedMark(size: Int = 44) {
    Box(Modifier.size(size.dp).clip(CircleShape).background(MaterialTheme.colorScheme.primary), contentAlignment = Alignment.Center) {
        Icon(Glyphs.Check, contentDescription = "Selected", tint = MaterialTheme.colorScheme.onPrimary, modifier = Modifier.size((size / 2).dp))
    }
}

@Composable
internal fun PersonSearchAvatar(
    api: Api, name: String, avatar: String, networks: List<String>, selected: Boolean, size: Int = 40,
) {
    if (selected) SelectedMark(size)
    else Avatar(name, networks.firstOrNull().orEmpty(), avatar, api, size = size)
}

/** A person search row can open a result or toggle a selection. */
@Composable
internal fun PersonSearchRow(
    api: Api,
    name: String,
    avatar: String,
    networks: List<String>,
    onClick: () -> Unit,
    selected: Boolean? = null,
    description: String? = null,
    enabled: Boolean = true,
    modifier: Modifier = Modifier,
    trailing: (@Composable () -> Unit)? = null,
) {
    val action = if (selected == null) Modifier.clickable(enabled = enabled, role = Role.Button, onClick = onClick)
    else Modifier.toggleable(selected, enabled = enabled, role = Role.Checkbox, onValueChange = { onClick() })
    Row(
        modifier.fillMaxWidth().then(action).padding(start = 12.dp, end = 16.dp, top = 9.dp, bottom = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        PersonSearchAvatar(api, name, avatar, networks, selected == true)
        Column(Modifier.weight(1f)) {
            Text(name, fontWeight = FontWeight.Medium, maxLines = if (description == null) 1 else 2, overflow = TextOverflow.Ellipsis)
            description?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
            NetworkBadges(networks)
        }
        trailing?.invoke()
    }
}

/** The caller owns scope and selection order. Refreshed rows replace retained copies by ID. */
internal fun <T, K> retainedSearchRows(
    matches: List<T>, selected: Collection<K>, retained: List<T>, key: (T) -> K,
): List<T> {
    val available = retained.associateBy(key) + matches.associateBy(key)
    return (selected.mapNotNull(available::get) + matches).distinctBy(key)
}

internal enum class PeopleCandidateMode { People, Contacts, Merge, NewConversation, Audience }

/** Local people lookup. Hub live search, Compare, and delivery routes have their own scope. */
internal suspend fun Api.searchPeopleCandidates(
    query: String,
    profileId: String?,
    mode: PeopleCandidateMode = PeopleCandidateMode.People,
    limit: Int = 60,
): List<PersonSummary> = searchPeople(
    query = query,
    limit = limit,
    profileId = profileId,
    contacts = mode == PeopleCandidateMode.Contacts || mode == PeopleCandidateMode.Audience ||
        mode == PeopleCandidateMode.NewConversation && query.isBlank(),
    forMerge = mode == PeopleCandidateMode.Merge || mode == PeopleCandidateMode.Audience,
    newChat = mode == PeopleCandidateMode.NewConversation || mode == PeopleCandidateMode.Audience,
)
