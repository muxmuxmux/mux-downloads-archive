package io.most.shared

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Link previews (chat-networks.md "Link previews"): the network's, OpenGraph parsing, YouTube. */
class LinkPreviewTest {
    @Test
    fun readsTheNetworksPreview() {
        val item = Item(id = 1, summary = "look https://example.com/a", payload = buildJsonObject {
            put("msgtype", "m.text")
            put("com.beeper.linkpreviews", JsonArray(listOf(buildJsonObject {
                put("matched_url", "https://example.com/a"); put("og:title", "A page"); put("og:description", "About it")
                put("og:image", "mxc://most.local/abc"); put("og:site_name", "Example")
            })))
        })
        val c = networkPreviews(item).single()
        assertEquals("A page", c.title)
        assertEquals("mxc://most.local/abc", c.imageMxc)
        assertTrue(networkPreviews(Item(id = 2)).isEmpty())
    }

    @Test
    fun parsesOpenGraph() {
        val html = """<html><head><title>Fallback</title>
            <meta content="Café &amp; bar" property="og:title">
            <meta property='og:description' content='Open late'>
            <meta property="og:image" content="/img/cover.jpg">
            <meta name="og:site_name" content="Bistro"></head></html>"""
        val c = parseOpenGraph(html, "https://bistro.example/menu")!!
        assertEquals("Café & bar", c.title)
        assertEquals("Open late", c.description)
        assertEquals("https://bistro.example/img/cover.jpg", c.imageUrl)
        assertEquals("Bistro", c.site)
        assertEquals("Only title", parseOpenGraph("<title>Only title</title>", "https://x.example")?.title)
        assertNull(parseOpenGraph("<p>nothing</p>", "https://x.example"))
    }

    @Test
    fun youtubeAndDomains() {
        assertEquals("dQw4w9WgXcQ", youtubeId("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1"))
        assertEquals("dQw4w9WgXcQ", youtubeId("https://youtu.be/dQw4w9WgXcQ"))
        assertEquals("dQw4w9WgXcQ", youtubeId("https://youtube.com/shorts/dQw4w9WgXcQ"))
        assertNull(youtubeId("https://example.com/watch?v=dQw4w9WgXcQ"))
        assertEquals("example.com", domainOf("https://www.Example.com/path?q=1"))
    }
}
