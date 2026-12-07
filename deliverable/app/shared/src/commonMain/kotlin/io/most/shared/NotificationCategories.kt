package io.most.shared

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

enum class NoticeCategory(val key: String, val label: String) {
    Chat("chat", "Chat"),
    Email("email", "Email"),
    Calendar("calendar", "Calendar"),
    Shopping("shopping", "Shopping & deliveries"),
    Flights("flights", "Flights"),
    Rides("rides", "Rides"),
    Stays("stays", "Stays");

    companion object {
        fun read(key: String) = entries.firstOrNull { it.key == key }
        fun tracking(kind: String): NoticeCategory? = when (kind) {
            "delivery", "order", "pricewatch", "listing" -> Shopping
            "flight" -> Flights
            "ride", "car" -> Rides
            "lodging" -> Stays
            else -> null
        }
    }
}

@Serializable
data class NoticeCategorySetting(val enabled: Boolean = true, val sinceTs: Long = 0)

@Serializable
data class NotificationCategories(val categories: Map<String, NoticeCategorySetting> = emptyMap()) {
    fun allows(category: NoticeCategory?, ts: Long = 0): Boolean {
        val key = category?.key ?: return true
        val setting = categories[key] ?: return true
        return setting.enabled && (ts == 0L || ts >= setting.sinceTs)
    }
}

/** Lines of an existing summary that its independent category switches still allow. */
fun visibleNotificationSummaryRows(event: JsonObject, settings: NotificationCategories): List<JsonObject> {
    val to = event.long("to_ts") ?: 0
    return (event["conversations"] as? JsonArray).orEmpty().mapNotNull { it as? JsonObject }.filter {
        settings.allows(NoticeCategory.read((it["category"] as? JsonPrimitive)?.content.orEmpty()), to)
    }
}

suspend fun Api.notificationCategories(): NotificationCategories = client.request("notifications.categories")

suspend fun Api.setNotificationCategory(category: NoticeCategory, enabled: Boolean): NotificationCategories =
    client.request("notifications.category.set", buildJsonObject {
        put("category", category.key)
        put("enabled", enabled)
    })
