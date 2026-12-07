package io.most.app

import android.app.Notification
import android.os.Bundle
import androidx.core.app.NotificationCompat
import io.most.shared.MostJson
import io.most.shared.NetworkKind
import io.most.shared.NetworkSpecs
import io.most.shared.NoticeCategory
import io.most.shared.NotificationCategories
import io.most.shared.long
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

internal object NotificationCategoryPolicy {
    private const val EXTRA_CATEGORY = "io.most.app.NOTICE_CATEGORY"
    @Volatile private var settings: NotificationCategories? = null

    fun current(): NotificationCategories? {
        settings?.let { return it }
        return synchronized(this) {
            settings ?: runCatching {
                MostJson.decodeFromJsonElement(NotificationCategories.serializer(),
                    AndroidCore.callBlocking("notifications.categories", JsonObject(emptyMap())))
            }.getOrNull()?.also { settings = it }
        }
    }

    fun update(event: JsonObject): NotificationCategories? = synchronized(this) {
        runCatching { MostJson.decodeFromJsonElement(NotificationCategories.serializer(), event) }
            .getOrNull()?.also { settings = it }
    }

    fun allows(category: NoticeCategory?, ts: Long = 0): Boolean =
        category == null || current()?.allows(category, ts) == true

    fun of(event: JsonObject, fallback: NoticeCategory? = null): NoticeCategory? {
        val key = (event["category"] as? JsonPrimitive)?.content ?: return fallback
        return NoticeCategory.read(key)
    }

    fun timeOf(event: JsonObject): Long = event.long("notice_ts") ?: event.long("due_ts") ?: 0

    fun tag(category: NoticeCategory?): Bundle = Bundle().apply {
        category?.let { putString(EXTRA_CATEGORY, it.key) }
    }

    fun of(notification: Notification): NoticeCategory? {
        notification.extras?.getString(EXTRA_CATEGORY)?.let { return NoticeCategory.read(it) }
        if (notification.flags and Notification.FLAG_GROUP_SUMMARY != 0) return null
        val channel = notification.channelId.orEmpty()
        return when {
            channel in setOf(Calls.CHANNEL_RING, Calls.CHANNEL_SILENT, "requests") -> NoticeCategory.Chat
            channel == "graph_birthdays" || notification.category == Notification.CATEGORY_EVENT -> NoticeCategory.Calendar
            channel.startsWith(Notifications.MESSAGE_PREFIX) -> {
                val network = channel.removePrefix(Notifications.MESSAGE_PREFIX).substringBefore(':')
                when (NetworkSpecs.firstOrNull { it.id == network }?.kind) {
                    NetworkKind.Email -> NoticeCategory.Email
                    NetworkKind.Chat, NetworkKind.Code, NetworkKind.Phone -> NoticeCategory.Chat
                    else -> null
                }
            }
            else -> null
        }
    }
}

internal fun NotificationCompat.Builder.noticeCategory(category: NoticeCategory?): NotificationCompat.Builder =
    addExtras(NotificationCategoryPolicy.tag(category))
