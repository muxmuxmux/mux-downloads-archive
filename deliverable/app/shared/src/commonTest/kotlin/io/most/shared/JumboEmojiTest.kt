package io.most.shared

import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

/** Which messages show jumbo emoji (views.md "Jumbo emoji"). */
class JumboEmojiTest {
    private fun unicode(text: String) = jumboEmoji(text)?.map { (it as JumboPart.Unicode).text }

    @Test
    fun countsWholeEmojiSequences() {
        assertEquals(listOf("😀"), unicode("😀"))
        assertEquals(listOf("😀", "😀", "😀"), unicode("😀😀😀"))
        assertEquals(listOf("😀", "🎉"), unicode("  😀 \n 🎉 "), "whitespace is ignored")
        assertEquals(listOf("👍🏽"), unicode("👍🏽"), "a skin tone belongs to its emoji")
        assertEquals(listOf("👩‍👩‍👧‍👦"), unicode("👩‍👩‍👧‍👦"), "a ZWJ family is one emoji")
        assertEquals(listOf("🧑🏻‍💻"), unicode("🧑🏻‍💻"), "a ZWJ sequence with a skin tone")
        assertEquals(listOf("🇨🇦", "🇸🇰"), unicode("🇨🇦🇸🇰"), "each flag is a pair of regional indicators")
        assertEquals(listOf("🏴󠁧󠁢󠁳󠁣󠁴󠁿"), unicode("🏴󠁧󠁢󠁳󠁣󠁴󠁿"), "a tag sequence flag")
        assertEquals(listOf("❤️"), unicode("❤️"))
        assertEquals(listOf("❤"), unicode("❤"), "a heart without VS16 is still sent as an emoji")
        assertEquals(listOf("1️⃣", "#️⃣"), unicode("1️⃣#️⃣"), "keycaps")
        assertEquals(listOf("⭐"), unicode("⭐"))
    }

    @Test
    fun textOrTooManyIsNotJumbo() {
        assertNull(jumboEmoji("hi 😀"), "mixed text")
        assertNull(jumboEmoji("😀!"))
        assertNull(jumboEmoji("1"), "a digit is not a keycap")
        assertNull(jumboEmoji("©"), "text-default symbols need VS16")
        assertNotNull(jumboEmoji("©️"))
        assertNull(jumboEmoji("☺︎"), "VS15 asks for text presentation")
        assertNull(jumboEmoji(""))
        assertNull(jumboEmoji("   "))
        assertEquals(6, jumboEmoji("😀😀😀😀😀😀")?.size)
        assertNull(jumboEmoji("😀😀😀😀😀😀😀"), "seven or more show a normal bubble")
    }

    @Test
    fun customEmojiCountWhenTheMessageIsOnlyEmoji() {
        val party = Emoticon(":party:", "mxc://most.local/" + "a".repeat(64))
        assertEquals(listOf<JumboPart>(JumboPart.Custom(party), JumboPart.Unicode("🎉")), jumboEmoji(":party: 🎉", listOf(party)))
        assertNull(jumboEmoji(":party: yes", listOf(party)))
        assertNull(jumboEmoji(":party:"), "without the emoticon it is text")
    }

    @Test
    fun onlyPlainTextMessagesShowJumbo() {
        assertEquals(1, Item(id = 1, summary = "😀").jumboParts()?.size)
        assertNull(Item(id = 2, summary = "😀", reply = ReplyPreview(nativeId = "\$q", found = true)).jumboParts(), "a reply keeps its quote")
        assertNull(Item(id = 3, summary = "😀", redacted = true).jumboParts())
        assertNull(Item(id = 4, summary = "😀", blobRef = "a".repeat(64)).jumboParts(), "media")
        assertNull(Item(id = 5, summary = "😀", payload = buildJsonObject { put("msgtype", JsonPrimitive("m.notice")) }).jumboParts())
        assertEquals(1, Item(id = 6, summary = ":party:", payload = buildJsonObject {
            put("msgtype", JsonPrimitive("m.text"))
            put("formatted_body", JsonPrimitive("""<img data-mx-emoticon src="mxc://most.local/${"b".repeat(64)}" alt=":party:">"""))
        }).jumboParts()?.size)
    }

    @Test
    fun sizesFollowMessengersSteps() {
        assertEquals(listOf(56f, 48f, 40f, 32f, 32f, 32f), (1..6).map { jumboEmojiSize(it).value })
    }
}
