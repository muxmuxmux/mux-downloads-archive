package io.most.shared

import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class NotificationCategoriesTest {
    @Test
    fun sevenMastersDefaultOnAndFlipIndependently() {
        val existing = MostJson.decodeFromString(NotificationCategories.serializer(), "{}")
        assertEquals(7, NoticeCategory.entries.size)
        assertTrue(NoticeCategory.entries.all { existing.allows(it) })
        val changed = MostJson.decodeFromString(NotificationCategories.serializer(),
            """{"categories":{"chat":{"enabled":false},"calendar":{"enabled":true,"since_ts":200}}}""")
        assertFalse(changed.allows(NoticeCategory.Chat))
        assertTrue(changed.allows(NoticeCategory.Email))
        assertTrue(changed.allows(NoticeCategory.Stays))
        assertFalse(changed.allows(NoticeCategory.Calendar, 199))
        assertTrue(changed.allows(NoticeCategory.Calendar, 201))
    }

    @Test
    fun heldSummaryRetainsOnlyTheEligibleCategory() {
        val event = MostJson.parseToJsonElement(
            """{"to_ts":100,"conversations":[{"category":"email","count":4},{"category":"chat","count":2}]}"""
        ).jsonObject
        for (email in listOf(NoticeCategorySetting(enabled = false), NoticeCategorySetting(sinceTs = 200))) {
            val rows = visibleNotificationSummaryRows(event, NotificationCategories(mapOf("email" to email)))
            assertEquals(listOf(2L), rows.map { it.long("count") })
        }
    }
}
