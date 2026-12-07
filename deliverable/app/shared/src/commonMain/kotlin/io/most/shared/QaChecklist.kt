package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.decodeFromJsonElement

internal const val WhatsNewTitle = "What's new"

@Serializable
enum class QaDestination(val label: String) {
    @SerialName("inbox") Inbox("Inbox"),
    @SerialName("map") Map("Map"),
    @SerialName("calendar") Calendar("Calendar"),
    @SerialName("graph") Graph("Graph"),
    @SerialName("accounts") Accounts("Accounts"),
    @SerialName("settings") Settings("Settings"),
    @SerialName("new-conversation") NewConversation("New conversation"),
    @SerialName("qa") Checklist(WhatsNewTitle),
}

@Serializable
data class QaItem(
    val id: String,
    val description: String,
    val destination: QaDestination,
    val instructions: String? = null,
)

@Serializable
private data class QaManifest(
    val schemaVersion: Int = 1,
    val buildId: String,
    val items: List<JsonElement> = emptyList(),
)

@Serializable
internal data class QaProgress(
    val pending: List<QaItem> = emptyList(),
    val dismissed: Set<String> = emptySet(),
) {
    fun include(items: List<QaItem>) =
        copy(pending = (items + pending).filter { it.isFeatureUpdate() && it.id !in dismissed }.distinctBy { it.id })

    fun dismiss(id: String) = copy(
        pending = pending.filterNot { it.id == id },
        dismissed = dismissed + id,
    )
}

private val qaJson = Json { ignoreUnknownKeys = true }
private val qaId = Regex("[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}")

// Older APKs persisted QA assignments with a separate instructions field.
private fun QaItem.isFeatureUpdate(): Boolean = instructions == null && !id.startsWith("build:")

internal fun qaBuildItems(manifestText: String?): List<QaItem> {
    val manifest = manifestText?.let { runCatching { qaJson.decodeFromString<QaManifest>(it) }.getOrNull() }
        ?.takeIf { it.schemaVersion == 1 && qaId.matches(it.buildId) }
    return manifest?.items.orEmpty().mapNotNull { entry ->
        runCatching { qaJson.decodeFromJsonElement<QaItem>(entry) }.getOrNull()
            ?.takeIf { qaId.matches(it.id) && it.description.isNotBlank() && it.isFeatureUpdate() }
    }.distinctBy { it.id }
}

class QaChecklist(
    manifestText: String?,
    savedProgress: String?,
    private val saveProgress: (String) -> Unit,
) {
    private var progress by mutableStateOf(
        (savedProgress?.let { runCatching { qaJson.decodeFromString<QaProgress>(it) }.getOrNull() }
            ?: QaProgress()).include(qaBuildItems(manifestText))
    )

    val pending: List<QaItem> get() = progress.pending

    /** This build's What's new build ID, for feedback reports; null when the build has no manifest. */
    val buildId: String? = manifestText?.let { text ->
        runCatching { qaJson.decodeFromString<QaManifest>(text).buildId }.getOrNull()?.takeIf { it.isNotBlank() }
    }

    init {
        val updated = qaJson.encodeToString(progress)
        if (updated != savedProgress) saveProgress(updated)
    }

    fun dismiss(id: String) {
        if (pending.none { it.id == id }) return
        progress = progress.dismiss(id)
        saveProgress(qaJson.encodeToString(progress))
    }
}

internal fun QaDestination.screen(): Screen = when (this) {
    QaDestination.Inbox, QaDestination.Calendar -> Screen.Hub
    QaDestination.Map -> Screen.GraphMap()
    QaDestination.Graph -> Screen.GraphNetwork()
    QaDestination.Accounts -> Screen.Accounts
    QaDestination.Settings -> Screen.Settings
    QaDestination.NewConversation -> Screen.NewConversation
    QaDestination.Checklist -> Screen.Qa
}

internal fun qaPendingLabel(count: Int): String? = when {
    count <= 0 -> null
    count == 1 -> "1 new update"
    else -> "$count new updates"
}
