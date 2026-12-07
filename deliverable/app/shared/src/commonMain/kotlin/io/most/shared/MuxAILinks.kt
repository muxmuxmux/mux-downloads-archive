package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val MuxAILinkUnavailable = "This Mux link is no longer available in the active profile."

internal fun isMuxLocalScheme(url: String): Boolean =
    url.trimStart().startsWith("mux-local:", ignoreCase = true)

private val muxLocalLink = Regex("mux-local://v1/[A-Za-z0-9_-]{1,2048}[.][A-Za-z0-9_-]{43}")

internal fun isMuxLocalLink(url: String): Boolean = muxLocalLink.matches(url)

@Serializable
data class MuxAILinkDestination(
    val conversationId: Long = 0,
    val title: String = "",
    val item: Item? = null,
    val personId: Long = 0,
) {
    internal fun toScreen(link: String, profileId: String?): Screen = when {
        personId > 0 -> Screen.Profile(personId)
        item?.kind == "event" -> Screen.CalendarEventDetails(profileId, item.eventReference())
        else -> Screen.Channel(conversationId, title, muxLink = link)
    }
}

internal suspend fun Api.resolveMuxAILink(link: String, profileId: String?): MuxAILinkDestination =
    client.request("muxai.resolve_link", buildJsonObject {
        put("link", link)
        put("profile_id", profileId ?: EverythingProfileId)
    })
