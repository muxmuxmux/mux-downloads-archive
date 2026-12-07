package io.most.shared

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuAnchorType
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// Choosing a mux assistant model from the provider's own list (mux-ai.md "Choosing a model"). Typing a model
// id is only the "Custom model id…" fallback.

/** How long the add form waits after the base URL or key last changed before it lists models. */
const val MuxAIDiscoverDebounceMs = 600L

@Serializable
data class MuxAIModel(val id: String = "", val name: String = "")

@Serializable
data class MuxAIModelList(
    val models: List<MuxAIModel> = emptyList(),
    /** muxai.models: the account's saved model, else the first listed. */
    val current: String = "",
    /** muxai.discover_models: the base URL that answered, to save. */
    val baseUrl: String = "",
)

suspend fun Api.muxAIModels(id: String): MuxAIModelList =
    client.request("muxai.models", buildJsonObject { put("id", id) })

/** Lists an endpoint's models before it is saved. The key is used for this request only. */
suspend fun Api.muxAIDiscoverModels(baseUrl: String, key: String): MuxAIModelList =
    client.request("muxai.discover_models", buildJsonObject { put("base_url", baseUrl); put("key", key) })

suspend fun Api.muxAISetModel(id: String, model: String) {
    client.call("muxai.set_model", buildJsonObject { put("id", id); put("model", model) })
}

/** The model list as the dropdown shows it. */
sealed interface MuxAIModelsState {
    /** Nothing asked yet, e.g. no base URL entered. */
    data object Idle : MuxAIModelsState
    data object Loading : MuxAIModelsState
    data class Loaded(val models: List<MuxAIModel>) : MuxAIModelsState
    /** The provider's own message. */
    data class Failed(val message: String) : MuxAIModelsState

    /** The listed models, empty unless loaded. */
    val listed: List<MuxAIModel> get() = (this as? Loaded)?.models.orEmpty()
}

/** One step of a model list load. */
sealed interface MuxAIModelsEvent {
    data object Cleared : MuxAIModelsEvent
    data object Started : MuxAIModelsEvent
    data class Listed(val models: List<MuxAIModel>) : MuxAIModelsEvent
    data class Failed(val message: String?) : MuxAIModelsEvent
}

/** The next model list state. A failure with no message still says something. */
fun MuxAIModelsState.after(e: MuxAIModelsEvent): MuxAIModelsState = when (e) {
    MuxAIModelsEvent.Cleared -> MuxAIModelsState.Idle
    MuxAIModelsEvent.Started -> MuxAIModelsState.Loading
    is MuxAIModelsEvent.Listed -> MuxAIModelsState.Loaded(e.models.filter { it.id.isNotBlank() }.distinctBy { it.id })
    is MuxAIModelsEvent.Failed -> MuxAIModelsState.Failed(e.message?.trim().orEmpty().ifBlank { "The models could not be listed." })
}

/**
 * The dropdown's entries: the listed models, and a chosen model the list lacks (a custom id, or a
 * model the provider no longer lists) kept first so the current choice always shows.
 */
fun muxAIModelOptions(models: List<MuxAIModel>, chosen: String): List<MuxAIModel> {
    val c = chosen.trim()
    return if (c.isEmpty() || models.any { it.id == c }) models else listOf(MuxAIModel(c, c)) + models
}

/** The name shown for model [id]: the provider's display name when listed, else the id. */
fun muxAIModelName(models: List<MuxAIModel>, id: String): String =
    models.firstOrNull { it.id == id }?.name?.ifBlank { null } ?: id

/** Whether the add form can list models yet: an http or https URL with a host. */
fun muxAIDiscoverable(baseUrl: String): Boolean {
    val u = baseUrl.trim()
    val rest = when {
        u.startsWith("https://", ignoreCase = true) -> u.substring(8)
        u.startsWith("http://", ignoreCase = true) -> u.substring(7)
        else -> return false
    }
    val host = rest.substringBefore('/').substringBefore('?').substringBefore('#')
    return host.isNotBlank() && !host.contains(' ') && !host.endsWith(':') && !host.startsWith(':')
}

/**
 * The model the add form holds after a list arrives: the user's choice while still listed or typed
 * as a custom id, else the first listed model, else nothing.
 */
fun muxAIPickAfterList(models: List<MuxAIModel>, chosen: String, custom: Boolean): String = when {
    chosen.isNotBlank() && (custom || models.any { it.id == chosen }) -> chosen
    else -> models.firstOrNull()?.id.orEmpty()
}

/** The status line under the dropdown, or null when the list is there. */
fun muxAIModelsStatus(state: MuxAIModelsState, idleHint: String = ""): String? = when (state) {
    MuxAIModelsState.Idle -> idleHint.ifBlank { null }
    MuxAIModelsState.Loading -> "Loading models…"
    is MuxAIModelsState.Failed -> state.message
    is MuxAIModelsState.Loaded -> if (state.models.isEmpty()) "No models listed" else null
}

/**
 * The model dropdown: the listed models, a status with Retry while loading, failed or empty, and
 * "Custom model id…" last. [compact] draws a text anchor instead of a field; [icon] draws the
 * composer's model icon button, described by [iconLabel].
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MuxAIModelDropdown(
    state: MuxAIModelsState,
    selected: String,
    onSelect: (String) -> Unit,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    compact: Boolean = false,
    enabled: Boolean = true,
    idleHint: String = "",
    onOpen: () -> Unit = {},
    icon: Boolean = false,
    iconLabel: String = "Choose model",
) {
    var expanded by remember { mutableStateOf(false) }
    var custom by remember { mutableStateOf(false) }
    val options = muxAIModelOptions(state.listed, selected)
    val shown = if (selected.isBlank()) "Choose a model" else muxAIModelName(options, selected)
    val status = muxAIModelsStatus(state, idleHint)
    val canRetry = state is MuxAIModelsState.Failed || (state is MuxAIModelsState.Loaded && state.models.isEmpty())
    Column(modifier) {
        ExposedDropdownMenuBox(expanded, onExpandedChange = { open ->
            if (enabled) {
                expanded = open
                if (open) onOpen()
            }
        }) {
            if (icon) {
                Box(Modifier.menuAnchor(ExposedDropdownMenuAnchorType.PrimaryNotEditable, enabled).size(40.dp),
                    contentAlignment = Alignment.Center) {
                    Icon(Glyphs.Model, contentDescription = iconLabel, modifier = Modifier.size(20.dp),
                        tint = if (enabled) MaterialTheme.colorScheme.onSurfaceVariant
                        else MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.38f))
                }
            } else if (compact) {
                Text("$shown ▾", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.menuAnchor(ExposedDropdownMenuAnchorType.PrimaryNotEditable, enabled).padding(vertical = 6.dp))
            } else {
                OutlinedTextField(shown, {}, readOnly = true, singleLine = true, enabled = enabled,
                    label = { Text("Model") },
                    trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded) },
                    modifier = Modifier.menuAnchor(ExposedDropdownMenuAnchorType.PrimaryNotEditable, enabled).fillMaxWidth())
            }
            ExposedDropdownMenu(expanded, onDismissRequest = { expanded = false }, matchAnchorWidth = !compact && !icon) {
                if (status != null) {
                    DropdownMenuItem(text = {
                        Text(status, style = MaterialTheme.typography.bodySmall,
                            color = if (state is MuxAIModelsState.Failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                    }, onClick = {}, enabled = false)
                }
                if (canRetry) DropdownMenuItem(text = { Text("Retry") }, onClick = { expanded = false; onRetry() })
                for (m in options) {
                    DropdownMenuItem(text = {
                        Column {
                            Text(m.name.ifBlank { m.id }, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (m.name.isNotBlank() && m.name != m.id) Text(m.id, style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }, leadingIcon = { RadioButton(selected = m.id == selected, onClick = null) },
                        onClick = { expanded = false; if (m.id != selected) onSelect(m.id) })
                }
                HorizontalDivider()
                DropdownMenuItem(text = { Text("Custom model id…", style = MaterialTheme.typography.bodySmall) },
                    onClick = { expanded = false; custom = true })
            }
        }
        if (!compact && !icon && status != null) {
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
                Text(status, style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f),
                    color = if (state is MuxAIModelsState.Failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                if (canRetry) TextButton(onClick = onRetry) { Text("Retry") }
            }
        }
    }
    if (custom) {
        var text by remember { mutableStateOf(selected) }
        AlertDialog(onDismissRequest = { custom = false },
            title = { Text("Custom model id") },
            text = {
                OutlinedTextField(text, { text = it }, singleLine = true, label = { Text("Model id") },
                    supportingText = { Text("Exactly as the provider names it.") })
            },
            confirmButton = {
                TextButton(enabled = text.isNotBlank(), onClick = { custom = false; onSelect(text.trim()) }) { Text("Use") }
            },
            dismissButton = { TextButton(onClick = { custom = false }) { Text("Cancel") } })
    }
}

/** A saved provider's model list, loaded on demand and reloaded on Retry. */
@Stable
class MuxAIProviderModels {
    var state by mutableStateOf<MuxAIModelsState>(MuxAIModelsState.Idle)
    var current by mutableStateOf("")

    suspend fun load(api: Api, providerId: String) {
        state = state.after(MuxAIModelsEvent.Started)
        state = try {
            val list = api.muxAIModels(providerId)
            if (list.current.isNotBlank()) current = list.current
            state.after(MuxAIModelsEvent.Listed(list.models))
        } catch (e: Exception) {
            e.rethrowCancellation()
            state.after(MuxAIModelsEvent.Failed(e.message))
        }
    }
}

/**
 * A saved provider's model dropdown. Choosing saves the provider's model for the next turn and
 * calls [onChanged]. [eager] lists the models at once; otherwise on first open.
 */
@Composable
fun MuxAIProviderModelPicker(
    api: Api,
    provider: MuxAIProvider,
    onChanged: () -> Unit,
    onError: (String?) -> Unit = {},
    modifier: Modifier = Modifier,
    compact: Boolean = false,
    eager: Boolean = !compact,
    icon: Boolean = false,
    models: MuxAIProviderModels = remember(provider.id) { MuxAIProviderModels() },
) {
    val scope = rememberCoroutineScope()
    var tries by remember(provider.id) { mutableIntStateOf(if (eager) 1 else 0) }
    LaunchedEffect(provider.id, tries) { if (tries > 0) models.load(api, provider.id) }
    val selected = provider.model.ifBlank { models.current }
    MuxAIModelDropdown(models.state, selected, modifier = modifier, compact = compact, enabled = provider.ready,
        icon = icon, iconLabel = muxAIModelButtonLabel(muxAIModelName(models.state.listed, selected)),
        onOpen = { if (models.state == MuxAIModelsState.Idle) tries++ },
        onRetry = { tries++ },
        onSelect = { model ->
            scope.launch {
                try {
                    api.muxAISetModel(provider.id, model); onError(null); onChanged()
                } catch (e: Exception) {
                    e.rethrowCancellation(); onError(e.message)
                }
            }
        })
}

/** The icon-style model picker's spoken label: "Choose model, now gpt-test", or "Choose model". */
fun muxAIModelButtonLabel(model: String): String =
    if (model.isBlank()) "Choose model" else "Choose model, now $model"
