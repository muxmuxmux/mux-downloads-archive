package io.most.shared

import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class EmojiCatalogTest {
    private val catalog get() = bundledEmojiCatalog

    @Test
    fun bundledCatalogIncludesNamesKeywordsAndCompleteSequences() {
        assertEquals(9, catalog.categories.size)
        assertEquals(3944, catalog.choices.size)
        assertEquals(3944, catalog.choices.distinctBy { it.value }.size)
        assertEquals("👍", searchEmoji(catalog.choices, "  Thumbs-up  ").first().value)
        assertEquals("❤️", searchEmoji(catalog.choices, "❤").single().value)
        assertEquals("🎉", searchEmoji(catalog.choices, "tada").first().value)
        assertEquals("#️⃣", searchEmoji(catalog.choices, "#️⃣").single().value)
        assertEquals("🇦🇪", searchEmoji(catalog.choices, "United Arab Emirates").first().value)
        // The selection retains a joined sequence rather than individual code points.
        assertEquals("👩🏽‍🚀", searchEmoji(catalog.choices, "👩🏽‍🚀").single().value)
        assertTrue(searchEmoji(catalog.choices, "fictional unknown query").isEmpty())
    }

    @Test
    fun recentsAndSearchInReactionPickerReturnExactAllowedKeys() {
        val allowed = catalog.permitted(listOf("+1", "👀", "❤", "+1"))
        assertEquals(listOf("+1", "👀", "❤"), allowed.map { it.value })
        assertEquals("+1", searchEmoji(allowed, "thumbs up").single().value)
        assertEquals("+1", searchEmoji(allowed, "👍").single().value)
        assertEquals("❤", searchEmoji(allowed, "❤️").single().value)
        assertTrue(searchEmoji(allowed, "party").isEmpty())
        assertEquals(listOf("❤", "+1"), recentEmojiChoices(listOf("🎉", "❤️", "👍", "❤"), allowed).map { it.value })
        assertEquals(listOf("👍"), recentEmojiChoices(listOf("👍"), catalog.choices).map { it.value })
    }

    @Test
    fun rapidSelectionsDeduplicateAndSurviveReopeningWithAFreshApi() = runTest {
        val client = EmojiPreferenceFixture()
        val open = RecentEmoji(Api(client), this)
        listOf(open.record("👍"), open.record("🎉"), open.record("👍")).joinAll()
        assertEquals(listOf("👍", "🎉"), open.glyphs.value)
        val reopened = RecentEmoji(Api(client), this)
        reopened.load()
        assertEquals(listOf("👍", "🎉"), reopened.glyphs.value)

        val glyphs = catalog.choices.take(40).map { it.glyph }
        glyphs.map { reopened.record(it) }.joinAll()
        val afterRestart = RecentEmoji(Api(client), this)
        afterRestart.load()
        assertEquals(glyphs.asReversed().take(36), afterRestart.glyphs.value)
    }
}

internal class EmojiPreferenceFixture : CoreClient {
    override val events = MutableSharedFlow<JsonObject>()
    private var stored = ""
    override suspend fun call(method: String, params: JsonObject): JsonElement {
        delay(1)
        assertEquals(0L, params.long("conversation_id"))
        return when (method) {
            "prefs.get" -> JsonObject(mapOf(RecentEmojiPreference to JsonPrimitive(stored)))
            "prefs.set" -> {
                assertEquals(RecentEmojiPreference, (params["key"] as? JsonPrimitive)?.contentOrNull)
                stored = (params["value"] as? JsonPrimitive)?.contentOrNull.orEmpty()
                JsonNull
            }
            else -> error("Unexpected fictional call: $method")
        }
    }
}
