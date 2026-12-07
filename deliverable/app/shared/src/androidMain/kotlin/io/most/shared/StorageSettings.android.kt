package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

import kotlin.math.roundToInt

private val storageColors = listOf(
    Color(0xFF438F81), Color(0xFF587BC2), Color(0xFF8D64B8), Color(0xFFC7853C),
)

@Composable
internal actual fun StorageSettings(onModels: () -> Unit) {
    val context = LocalContext.current
    val storage = remember(context) { AndroidStorage.get(context) }
    var inventory by remember(storage) { mutableStateOf<StorageInventory?>(null) }
    var revision by remember { mutableStateOf(0) }
    var pending by remember { mutableStateOf<Int?>(null) }
    var busy by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var limit by remember { mutableStateOf(DefaultCacheMiB) }
    var slider by remember { mutableStateOf((DefaultCacheMiB / CacheStepMiB).toFloat()) }
    var confirmClear by remember { mutableStateOf(false) }

    LaunchedEffect(storage, revision) {
        busy = true
        error = null
        try {
            val target = pending
            val (ok, current) = withContext(Dispatchers.IO) {
                val success = when (target) {
                    null -> true
                    0 -> storage.budget.clear()
                    else -> storage.budget.update(target)
                }
                success to storage.budget.limitMiB()
            }
            limit = current
            slider = (current / CacheStepMiB).toFloat()
            if (!ok) error = "The cache change could not be completed. Refresh to check its usage."
            inventory = storage.inventory()
        } catch (e: Exception) {
            e.rethrowCancellation()
            error = "Storage information is unavailable. Try refreshing."
        } finally {
            busy = false
        }
    }

    fun run(target: Int?) {
        busy = true
        pending = target
        revision++
    }

    Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        val result = inventory
        Row(verticalAlignment = Alignment.CenterVertically) {
            val label = if (result == null) "App storage" else {
                val prefix = if (result.complete) "" else "At least "
                "$prefix${formatBytes(result.usage.sumOf { it.bytes })} · ${result.usage.sumOf { it.count }} files"
            }
            Text(label, Modifier.weight(1f), style = MaterialTheme.typography.titleLarge)
            TextButton(enabled = !busy, onClick = { run(null) }) { Text("Refresh") }
        }
        if (busy) LinearProgressIndicator(Modifier.fillMaxWidth())
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        if (result != null) {
            val breakdown = StorageGroup.entries.map { group ->
                group to result.usage.filter { it.category.group == group }.sumOf { it.bytes }
            }
            UsageBar(breakdown)
            for ((group, bytes) in breakdown) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Swatch(group)
                    Spacer(Modifier.width(8.dp))
                    Text(group.label, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                    Text(formatBytes(bytes), style = MaterialTheme.typography.bodySmall)
                }
            }
            Text("File lengths for the installed app and private app files.", style = MaterialTheme.typography.bodySmall)
            if (!result.complete) {
                Text("Some files could not be measured. The values shown are partial.", color = MaterialTheme.colorScheme.error)
            }
            HorizontalDivider()
            Text("Cache limit · ${formatBytes(slider.roundToInt() * CacheStepMiB * MiB)}",
                style = MaterialTheme.typography.titleSmall)
            Slider(
                value = slider, onValueChange = { slider = it }, enabled = !busy,
                onValueChangeFinished = {
                    val target = slider.roundToInt() * CacheStepMiB
                    slider = (target / CacheStepMiB).toFloat()
                    if (target != limit && !busy) run(target)
                },
                valueRange = (MinCacheMiB / CacheStepMiB).toFloat()..(MaxCacheMiB / CacheStepMiB).toFloat(),
                modifier = Modifier.fillMaxWidth(),
            )
            TextButton(enabled = !busy, onClick = { confirmClear = true }) { Text("Clear cache") }
            for (usage in result.usage) {
                val category = usage.category
                HorizontalDivider()
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Swatch(category.group)
                    Spacer(Modifier.width(10.dp))
                    Text(category.label, Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
                    Text("${formatBytes(usage.bytes)} · ${usage.count} files", style = MaterialTheme.typography.bodyMedium)
                }
                if (category.detail.isNotEmpty()) Text(category.detail, style = MaterialTheme.typography.bodySmall)
                if (category == StorageCategory.Models) {
                    SettingsRow("Voice and translation", "Manage installed speech and translation models",
                        onClick = onModels, trailingIcon = SettingsGlyphs.Shortcut)
                }
            }
        }
    }
    if (confirmClear) AlertDialog(
        onDismissRequest = { confirmClear = false },
        title = { Text("Clear reclaimable cache?") },
        text = { Text("Clear map tiles, link previews, recoverable email attachments, and closed logs. Files in use clear after they close.") },
        confirmButton = { TextButton(onClick = { confirmClear = false; run(0) }) { Text("Clear") } },
        dismissButton = { TextButton(onClick = { confirmClear = false }) { Text("Cancel") } },
    )
}

@Composable
private fun Swatch(group: StorageGroup) {
    Canvas(Modifier.size(10.dp)) { drawCircle(storageColors[group.ordinal]) }
}

@Composable
private fun UsageBar(usage: List<Pair<StorageGroup, Long>>) {
    val total = usage.sumOf { it.second }
    val empty = MaterialTheme.colorScheme.surfaceVariant
    Canvas(Modifier.fillMaxWidth().height(12.dp)) {
        if (total == 0L) drawRect(empty)
        var left = 0f
        for ((group, bytes) in usage) {
            val width = (size.width * (bytes.toDouble() / total.coerceAtLeast(1))).toFloat()
            if (width > 0) drawRect(storageColors[group.ordinal], Offset(left, 0f), Size(width, size.height))
            left += width
        }
    }
}

private fun formatBytes(bytes: Long): String {
    val units = listOf("B", "KiB", "MiB", "GiB", "TiB")
    var value = bytes.toDouble()
    var unit = 0
    while (value >= 1024 && unit < units.lastIndex) {
        value /= 1024
        unit++
    }
    return if (unit == 0) "$bytes B" else String.format(java.util.Locale.getDefault(), "%.1f %s", value, units[unit])
}
