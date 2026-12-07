package io.most.shared

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.LinkAnnotation
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** The mux assistant's replies (mux-ai.md "Replies"): Markdown, one bubble from stream to stored item, and live status. */
class MuxAIReplyTest {
    private fun obj(s: String): JsonObject = Json.parseToJsonElement(s).jsonObject
    private fun md(s: String) = parseMarkdown(s, MdFlavor.Assistant)
    private fun spans(s: String) = parseInline(s, flavor = MdFlavor.Assistant)

    private fun reply(itemId: String, text: String, id: Long = 7): Item {
        val quoted = JsonPrimitive(text).toString()
        return Item(id, kind = "message", summary = text, payload = obj(
            """{"msgtype":"m.text","body":$quoted,"muxai":{"id":"$itemId","kind":"assistant","trust":"model_output","text":$quoted}}""",
        ))
    }

    @Test
    fun blockElements() {
        val blocks = md(
            """
            # Plan
            Some **bold**, *italic* and `code`.
            - one
              - nested
            1. first
            > quoted
            ---
            ```kotlin
            val x = 1
            ```
            | Name | Count |
            |:-----|------:|
            | Alice | 2 |
            | Bob | 10 |
            """.trimIndent(),
        )
        assertEquals(MdBlock.Heading(1, "Plan"), blocks[0])
        assertEquals(MdBlock.Paragraph("Some **bold**, *italic* and `code`."), blocks[1])
        assertEquals(0, (blocks[2] as MdBlock.ListItem).depth)
        assertEquals(1, (blocks[3] as MdBlock.ListItem).depth)
        assertTrue((blocks[4] as MdBlock.ListItem).ordered)
        assertEquals(MdBlock.Quote("quoted"), blocks[5])
        assertEquals(MdBlock.Rule, blocks[6])
        assertEquals(MdBlock.Code("kotlin", "val x = 1"), blocks[7])
        assertEquals(MdBlock.Table(listOf("Name", "Count"), listOf(MdAlign.Start, MdAlign.End),
            listOf(listOf("Alice", "2"), listOf("Bob", "10"))), blocks[8])
        assertEquals(9, blocks.size)

        val s = spans("Some **bold**, *italic*, ~~gone~~ and `code`.")
        assertTrue(s.first { it.text == "bold" }.bold)
        assertTrue(s.first { it.text == "italic" }.italic)
        assertTrue(s.first { it.text == "gone" }.strike)
        assertTrue(s.first { it.text == "code" }.code)
    }

    @Test
    fun listItemContinuesOnIndentedLine() {
        assertEquals(listOf<MdBlock>(MdBlock.ListItem(false, 0, "first line and more", null, 0)), md("- first line\n  and more"))
    }

    @Test
    fun linksAndUntrustedOutput() {
        val s = spans("See [docs](https://example.com/a), https://example.org and [bad](javascript:alert(1)) @alice #12")
        assertEquals("https://example.com/a", s.first { it.text == "docs" }.link)
        assertEquals("https://example.org", s.first { it.text == "https://example.org" }.link)
        assertNull(s.first { it.text == "bad" }.link)
        // GitHub's references are plain text in a reply.
        assertTrue(s.none { it.link?.contains("github.com") == true })
        assertTrue(s.joinToString("") { it.text }.endsWith("@alice #12"))

        // Raw HTML shows as its literal text, comments included, and an image is never loaded.
        val html = spans("<b>hi</b> <img src=x onerror=alert(1)> <!-- note --> ![logo](https://example.com/l.png)")
        val text = html.joinToString("") { it.text }
        assertTrue("<b>hi</b>" in text && "<img src=x onerror=alert(1)>" in text)
        assertEquals("https://example.com/l.png", html.first { it.text == "logo" }.link)
        assertEquals(listOf<MdBlock>(MdBlock.Paragraph("a <!-- note --> b")), md("a <!-- note --> b"))
        // GitHub keeps its own rules.
        assertTrue(parseInline("<b>hi</b>").none { "<b>" in it.text })
    }

    @Test
    fun localMarkdownLinksStayInTheAssistant() {
        val local = "mux-local://v1/fixture__token." + "A".repeat(43)
        val markdown = "[Open Alice’s lunch message]($local) and [docs](https://example.com/help)"
        val paragraph = md(markdown).single() as MdBlock.Paragraph
        assertEquals(markdown, paragraph.text)
        val parsed = spans(paragraph.text)
        var opened: String? = null
        val annotated = spansToAnnotated(parsed, Color.Unspecified) { opened = it }
        val native = annotated.getLinkAnnotations(0, annotated.length).single().item as LinkAnnotation.Clickable
        native.linkInteractionListener?.onClick(native)
        assertEquals(local, opened)
        assertEquals(listOf("https://example.com/help"),
            annotated.getStringAnnotations(LINK_TAG, 0, annotated.length).map { it.item })

        val partial = md("[Open Alice](" + local.dropLast(1)).single() as MdBlock.Paragraph
        assertEquals(listOf(MdSpan("Open Alice")), spans(partial.text))
        assertNull(parseInline("[Open Alice]($local)").single().link)
        assertNull(spans("[Open Alice]($local/extra)").single().link)
        assertNull(spans("![Open Alice]($local)").single().link)
        assertTrue(isMuxLocalScheme(" MUX-LOCAL:invalid"))
    }

    @Test
    fun localDestinationsUseNativeRoutes() {
        val token = "signed fixture"
        assertEquals(Screen.Profile(7), MuxAILinkDestination(personId = 7).toScreen(token, "work"))
        assertEquals(Screen.Channel(42, "Alice", muxLink = token),
            MuxAILinkDestination(42, "Alice", Item(9, conversationId = 42, ts = 900)).toScreen(token, "work"))
        assertEquals(Screen.CalendarEventDetails("work", CalendarEventReference.Timeline(13, 3, 500)),
            MuxAILinkDestination(13, "Planning", Item(3, conversationId = 13, kind = "event", ts = 500)).toScreen(token, "work"))
    }

    @Test
    fun partialInput() {
        // An unclosed fence is code to the end; a closing fence's first backticks wait.
        assertEquals(listOf<MdBlock>(MdBlock.Paragraph("Run:"), MdBlock.Code("sh", "make all")), md("Run:\n```sh\nmake all"))
        assertEquals(listOf<MdBlock>(MdBlock.Code("sh", "make all")), md("```sh\nmake all\n``"))
        // Half a table is a table from its header row on.
        assertEquals(MdBlock.Table(listOf("a", "b"), listOf(MdAlign.Start, MdAlign.Start), emptyList()), md("| a | b |").single())
        assertEquals(MdBlock.Table(listOf("a", "b"), listOf(MdAlign.Start, MdAlign.Start), emptyList()), md("| a | b |\n|--").single())
        assertEquals(MdBlock.Table(listOf("a", "b"), listOf(MdAlign.Start, MdAlign.Start), listOf(listOf("1", ""))),
            md("| a | b |\n|---|---|\n| 1").single())
        // A dangling marker shows nothing; an open one styles to the end.
        assertEquals(listOf<MdBlock>(MdBlock.Paragraph("Hi")), md("Hi **"))
        val bold = spans((md("This is **bold").single() as MdBlock.Paragraph).text)
        assertEquals(listOf(MdSpan("This is "), MdSpan("bold", bold = true)), bold)
        assertTrue(spans((md("Use `code").single() as MdBlock.Paragraph).text).single { it.text == "code" }.code)
        // A link whose address is still streaming shows its label.
        assertEquals(listOf(MdSpan("See docs")), spans((md("See [docs](https://exa").single() as MdBlock.Paragraph).text))
        // A last line holding only a block marker waits for its text.
        assertEquals(listOf<MdBlock>(MdBlock.Paragraph("Intro")), md("Intro\n#"))
        assertEquals(listOf<MdBlock>(MdBlock.Paragraph("Intro")), md("Intro\n- "))
        // Only the last block is read as partial.
        assertEquals(MdBlock.Paragraph("a ** b"), md("a ** b\n\nnext").first())
    }

    @Test
    fun everyPrefixRendersWithoutMarkers() {
        val text = "Hello **world** and *you*, with `code` and ~~old~~ done."
        for (n in 1..text.length) {
            val shown = md(text.take(n)).joinToString("") { b ->
                if (b is MdBlock.Paragraph) spans(b.text).joinToString("") { it.text } else ""
            }
            assertFalse(shown.any { it == '*' || it == '`' || it == '~' }, "prefix ${text.take(n)} shows $shown")
        }
    }

    @Test
    fun copyRawAndText() {
        val view = MuxAIReplyView("msg_1", "## Title\n\n**Bold** and `code`\n\n- one\n- two\n\n| a | b |\n|---|---|\n| 1 | 2 |")
        assertEquals(view.markdown, muxAICopyRaw(view))
        assertEquals("Title\n\nBold and code\n\n• one\n• two\n\na\tb\n1\t2", muxAICopyText(view))
        // Closers added for streaming never reach the copied text.
        assertEquals("open bold", muxAICopyText(MuxAIReplyView("msg_2", "open **bold")))
    }

    @Test
    fun statusLabels() {
        assertEquals("Thinking…", muxAIStatusLabel("thinking"))
        assertEquals("Typing…", muxAIStatusLabel("typing"))
        assertEquals("Waiting for your approval", muxAIStatusLabel("approval"))
        assertEquals("Working…", muxAIStatusLabel("working"))
        assertEquals("Working…", muxAIStatusLabel("tool"))
        assertEquals("", muxAIStatusLabel("idle"))
        // Core's label wins: it names the tool from trusted metadata.
        assertEquals("Searching email…", muxAIStatusLabel("tool", "Searching email…"))
        val s = parseMuxAIStatus(obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"t1","item_id":"msg_1","state":"tool","label":"Reading chat with Alice…","background":false}"""))!!
        assertEquals(MuxAIStatus("t1", "msg_1", "tool", "Reading chat with Alice…", false), s)
        assertNull(parseMuxAIStatus(obj("""{"type":"muxai.delta"}""")))
    }

    @Test
    fun streamStatusFlow() {
        fun ev(s: String) = obj(s)
        var st = MuxAIStream()
        st = st.after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","item_id":"msg_1","state":"thinking","label":"Thinking…"}"""), 5)
        // Before the first token the bubble is the status, keyed as the reply will be stored.
        val thinking = st.liveRows(emptySet()).single()
        assertEquals(muxAIReplyKey("msg_1"), thinking.key)
        assertEquals("Thinking…", muxAIReplyLayout(thinking).placeholder)
        st = st.after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","item_id":"msg_1","state":"typing","label":"Typing…"}"""), 5)
        st = st.after(ev("""{"type":"muxai.delta","conversation_id":5,"turn_id":"t","item_id":"msg_1","text":"Hi"}"""), 5)
        val typing = st.liveRows(emptySet()).single()
        assertEquals(thinking.key, typing.key)
        assertNull(muxAIReplyLayout(typing).placeholder)
        assertEquals("Typing…", muxAIReplyChip(typing))
        // Idle clears the status, the turn ends, and the text waits for its stored item.
        st = st.after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","item_id":"","state":"idle","label":""}"""), 5)
        st = st.after(ev("""{"type":"muxai.turn","conversation_id":5,"turn_id":"t","status":"completed"}"""), 5)
        assertNull(st.status)
        assertFalse(st.running)
        assertNull(muxAIReplyChip(st.liveRows(emptySet()).single()))

        // Waiting for an approval stays after the run stops.
        var ap = MuxAIStream().after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"t2","item_id":"msg_2","state":"approval","label":"Waiting for your approval"}"""), 5)
        ap = ap.after(ev("""{"type":"muxai.turn","conversation_id":5,"turn_id":"t2","status":"awaiting_approval"}"""), 5)
        assertEquals("Waiting for your approval", ap.status?.text)
        assertEquals("msg_2", ap.liveRows(emptySet()).single().itemId)

        // A failed turn drops the text it never stored; a background turn never touches the chat.
        var failed = MuxAIStream().after(ev("""{"type":"muxai.delta","conversation_id":5,"turn_id":"t3","item_id":"msg_3","text":"Part"}"""), 5)
        assertEquals(failed, failed.after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"bg","state":"working","background":true}"""), 5))
        failed = failed.after(ev("""{"type":"muxai.status","conversation_id":5,"turn_id":"t3","item_id":"","state":"idle"}"""), 5)
        failed = failed.after(ev("""{"type":"muxai.turn","conversation_id":5,"turn_id":"t3","status":"failed"}"""), 5)
        assertTrue(failed.liveRows(emptySet()).isEmpty())
    }

    @Test
    fun hubStatuses() {
        var m = emptyMap<Long, List<MuxAIStatus>>()
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"bg","state":"working","label":"Working…","background":true}"""))
        assertEquals("Working…", muxAIHubLabel(m[5]!!))
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","item_id":"msg_1","state":"tool","label":"Searching email…"}"""))
        // The interactive turn's status shows over a background one.
        assertEquals("Searching email…", muxAIHubLabel(m[5]!!))
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","state":"idle","label":""}"""))
        assertEquals("Working…", muxAIHubLabel(m[5]!!))
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"bg","state":"idle","label":"","background":true}"""))
        assertNull(m[5])
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.turn","conversation_id":5,"turn_id":"t4","status":"awaiting_approval"}"""))
        assertEquals("Waiting for your approval", muxAIHubLabel(m[5]!!))
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.turn","conversation_id":5,"turn_id":"t4","status":"cancelled"}"""))
        assertNull(m[5])
        m = muxAIHubStatuses(m, obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"t5","state":"thinking","label":"Thinking…"}"""))
        assertTrue(muxAIHubStatuses(m, obj("""{"type":"core.ready"}""")).isEmpty())
    }

    @Test
    fun stableKeyAndBubble() {
        var st = MuxAIStream()
        st = st.after(obj("""{"type":"muxai.status","conversation_id":5,"turn_id":"t","item_id":"msg_1","state":"typing","label":"Typing…"}"""), 5)
        st = st.after(obj("""{"type":"muxai.delta","conversation_id":5,"turn_id":"t","item_id":"msg_1","text":"Here is **the plan**:\n\n- one"}"""), 5)
        val live = st.liveRows(emptySet()).single()
        val item = reply("msg_1", "Here is **the plan**:\n\n- one")
        val stored = item.muxAIReplyView()!!
        // The stored item takes the row the streaming reply used.
        assertEquals(live.key, item.channelRowKey())
        assertEquals(live.key, stored.key)
        assertEquals(muxAIReplyKey("msg_1"), live.key)
        assertTrue(st.liveRows(setOf("msg_1")).isEmpty())
        // The same width, padding and renderer model for the same text in both states.
        val a = muxAIReplyLayout(live)
        val b = muxAIReplyLayout(stored.withStatus(null))
        assertSame(a.style, b.style)
        assertEquals(a, b)
        // Other items keep their own keys; the user's own message is not a reply.
        assertEquals(3L, Item(3, kind = "message", payload = obj("""{"body":"plain"}""")).channelRowKey())
        assertNull(Item(4, kind = "message", payload = obj("""{"muxai":{"id":"u_1","kind":"user","text":"hi"}}""")).muxAIReplyView())
        assertEquals("Typing…", muxAIReplyChip(stored.withStatus(st.status)))
    }

    @Test
    fun repliesStartAtTheNormalLeftMargin() {
        // The mux chat is a 1:1 with no avatar beside replies, so no sender gutter is reserved.
        assertEquals(0f, MuxAIBubbleStyle.Reply.gutter.value)
    }

    @Test
    fun onlyAStoredReplyOfOnlyEmojiIsJumbo() {
        val smile = MuxAIReplyView("msg_1", "\uD83D\uDE42")
        // While streaming the reply keeps its bubble, so nothing jumps.
        assertNull(muxAIReplyLayout(smile, stored = false).jumbo)
        assertNull(muxAIReplyLayout(smile.copy(status = MuxAIStatus(itemId = "msg_1", state = "typing", label = "Typing…")), stored = true).jumbo)
        assertEquals(1, muxAIReplyLayout(smile, stored = true).jumbo?.size)
        assertNull(muxAIReplyLayout(MuxAIReplyView("msg_2", "Sure \uD83D\uDE42"), stored = true).jumbo)
        assertNull(muxAIReplyLayout(MuxAIReplyView("msg_3", "**bold**"), stored = true).jumbo)
    }
}
