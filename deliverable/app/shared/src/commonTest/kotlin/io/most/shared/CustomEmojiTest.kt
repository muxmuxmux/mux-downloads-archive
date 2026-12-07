package io.most.shared

import androidx.compose.ui.text.AnnotatedString
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Custom emoji and image reactions (chat-networks.md "Chat customizations"). */
class CustomEmojiTest {
    private val party = "mxc://most.local/" + "a".repeat(64)
    private val wave = "mxc://most.local/" + "b".repeat(64)

    @Test
    fun imageReactionsNeverShowTheirUri() {
        assertTrue(isImageReactionKey(party))
        assertFalse(isImageReactionKey("👍"))
        assertEquals(":party:", reactionLabel(Reaction(party, shortcode = ":party:")))
        assertEquals("◻", reactionLabel(Reaction(party)))
        assertEquals("👍", reactionLabel(Reaction("👍")))
        val decoded = MostJson.decodeFromString(Reaction.serializer(), """{"key":"$party","count":2,"shortcode":":party:"}""")
        assertEquals(":party:", decoded.shortcode)
    }

    @Test
    fun readsEmoticonsFromFormattedBody() {
        val html = """hi <img data-mx-emoticon src="$party" alt=":party:" height="32"> and <img src='$wave' alt=':wave:' data-mx-emoticon>""" +
            """ <img src="https://example.com/x.png" alt="photo"> <img data-mx-emoticon src="$wave" alt="&lt;3">"""
        assertEquals(listOf(Emoticon(":party:", party), Emoticon(":wave:", wave), Emoticon("<3", wave)), emoticonsOf(html))
        val item = Item(id = 1, summary = "hi :party:", payload = buildJsonObject {
            put("formatted_body", JsonPrimitive("""hi <img data-mx-emoticon src="$party" alt=":party:">"""))
        })
        assertEquals(listOf(Emoticon(":party:", party)), item.emoticons())
        assertEquals(emptyList<Emoticon>(), Item(id = 2, summary = "plain").emoticons())
    }

    @Test
    fun placesEmoticonsInOrderKeepingTextLength() {
        val text = AnnotatedString("a :x: b :y: c :x:")
        val (out, placed) = withEmoticons(text, listOf(Emoticon(":x:", party), Emoticon(":y:", wave), Emoticon(":z:", wave), Emoticon(":x:", party)))
        assertEquals(listOf(Emoticon(":x:", party), Emoticon(":y:", wave), Emoticon(":x:", party)), placed, "a missing alt is skipped")
        assertEquals(text.text, out.text, "the alternate text keeps link offsets")
        assertEquals(3, out.getStringAnnotations(0, out.length).count { it.item.startsWith("mux-emoticon-") })
        assertEquals(text, withEmoticons(text, emptyList()).first)
    }

    @Test
    fun perMessageProfileNamesTheSender() {
        val nick = Item(id = 3, payload = buildJsonObject {
            put("com.beeper.per_message_profile", buildJsonObject {
                put("id", JsonPrimitive("g_1"))
                put("displayname", JsonPrimitive(" Captain "))
                put("avatar_url", JsonPrimitive("mxc://discord.example/avatar"))
            })
        })
        assertEquals("Captain", nick.perMessageName())
        assertEquals("mxc://discord.example/avatar", nick.perMessageAvatar())
        assertEquals(null, Item(id = 4).perMessageAvatar())
        assertEquals(null, Item(id = 4).perMessageName())
        assertEquals(null, Item(id = 5, payload = buildJsonObject {
            put("com.beeper.per_message_profile", buildJsonObject { put("displayname", JsonPrimitive("")) })
        }).perMessageName())
    }
}
