package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The mux assistant chat's Info lines, attachments and account names (mux-ai.md). Synthetic data only. */
class MuxAIChatUxTest {
    private fun obj(s: String): JsonObject = Json.parseToJsonElement(s).jsonObject

    private fun reply(muxai: String) = Item(2, kind = "message", payload = obj("""{"msgtype":"m.text","body":"Hi","muxai":$muxai}"""))

    @Test
    fun infoShowsAccountModelAndUsage() {
        val mi = reply(
            """{"id":"a1","kind":"assistant","text":"Hi","account_id":"muxai:01","provider":"Example","model":"gpt-test",
               "usage":{"input_tokens":12345,"output_tokens":67,"total_tokens":12412,"cached_tokens":10240,"reasoning_tokens":32}}""",
        ).muxAI()!!
        assertEquals(MuxAIUsage(12345, 67, 12412, 10240, 32), mi.usage)
        assertEquals(listOf(
            "Account: Example",
            "Model: gpt-test",
            "Tokens: 12,345 in · 67 out · 12,412 total",
            "Cached input: 10,240 tokens",
            "Reasoning: 32 tokens",
        ), muxAIInfoLines(mi))
    }

    @Test
    fun infoSaysWhatWasNotReported() {
        val mi = reply("""{"id":"a1","kind":"assistant","account_id":"muxai:01","model_withheld":true}""").muxAI()!!
        assertEquals(listOf("Account: Bob's key", "Model: Model not reported", "Usage not reported"),
            muxAIInfoLines(mi, listOf(MuxAIProvider(id = "muxai:01", label = "Bob's key"))))
        // No total from the provider: input plus output.
        assertEquals("Tokens: 100 in · 10 out · 110 total",
            muxAIInfoLines(mi.copy(model = "m", modelWithheld = false, usage = MuxAIUsage(100, 10)))[2])
        // The user's own messages and cards have no Info lines.
        assertTrue(muxAIInfoLines(mi.copy(kind = "user")).isEmpty())
        assertTrue(muxAIInfoLines(mi.copy(kind = "tool_call")).isEmpty())
    }

    @Test
    fun tokenCounts() {
        assertEquals("0", muxAITokens(0))
        assertEquals("999", muxAITokens(999))
        assertEquals("1,000", muxAITokens(1000))
        assertEquals("1,234,567", muxAITokens(1234567))
    }

    @Test
    fun attachmentItemsAndNotes() {
        val photo = Item(3, kind = "message", fromMe = true, blobRef = "ab12", payload = obj(
            """{"msgtype":"m.image","body":"photo.png","filename":"photo.png","url":"mxc://most.local/ab12",
               "info":{"mimetype":"image/png","size":20,"w":4,"h":3},
               "muxai":{"id":"u_1","kind":"user","trust":"quoted_data","attachment":{"kind":"image","name":"photo.png","mime":"image/png","size":20,"blob":"ab12"}}}""",
        ))
        assertTrue(photo.isPicture())
        assertEquals("", photo.caption())
        assertEquals(MuxAIAttachment("image", "photo.png", "image/png", 20), photo.muxAI()!!.attachment)

        val place = Item(4, kind = "message", fromMe = true, payload = obj(
            """{"msgtype":"m.location","body":"Office","geo_uri":"geo:45.421500,-75.697200",
               "muxai":{"id":"u_2","kind":"user","trust":"quoted_data","attachment":{"kind":"location","name":"Office","location":{"lat":45.4215,"lon":-75.6972,"label":"Office"}}}}""",
        ))
        assertEquals(45.4215 to -75.6972, parseGeoUri(place.payload!!.jsonObject["geo_uri"].let { (it as JsonPrimitive).content }))

        val note = Item(5, kind = MuxAICardKind, payload = obj(
            """{"muxai":{"id":"note_1","kind":"card","trust":"host_card","text":"This model can't read video files",
               "result":{"card":"attachment_note","attachment":"u_9"}}}""",
        ))
        val v = muxAICardView(note.muxAI()!!)
        assertIs<MuxAICardView.AttachmentNote>(v)
        assertEquals("This model can't read video files", v.text)
    }

    @Test
    fun composerOffersPhotosFilesAndLocation() {
        // What Core's channel.features lists for the mux assistant conversation.
        val features = MostJson.decodeFromJsonElement<ChatFeatures>(obj(
            """{"unavailable_reason":"","media":{"kinds":{"image":{"mime_types":{},"caption":true},"file":{"mime_types":{},"caption":true}},"location":true}}""",
        ))
        val media = assertNotNull(composerMedia(features))
        assertEquals(setOf("image", "file"), media.kinds.keys)
        assertEquals(listOf(LocationOption.Current, LocationOption.Pick), locationOptions(media))
        // Photos go as images; a video or a document goes as a file the model may not read.
        assertEquals("image", sendKind(PickSource.Gallery, PickedFile("/tmp/a.png", "image/png", "a.png"), media))
        assertEquals("file", sendKind(PickSource.Gallery, PickedFile("/tmp/a.mp4", "video/mp4", "a.mp4"), media))
        assertEquals("file", sendKind(PickSource.File, PickedFile("/tmp/a.pdf", "application/pdf", "a.pdf"), media))
        assertEquals("image", sendKind(PickSource.Camera, PickedFile("/tmp/c.jpg", "image/jpeg", "c.jpg"), media))
    }

    private class RecordingCore : CoreClient {
        override val events = MutableSharedFlow<JsonObject>()
        val requests = mutableListOf<JsonObject>()
        override suspend fun call(method: String, params: JsonObject): JsonObject {
            requests += params
            return MostJson.encodeToJsonElement(Item(requests.size.toLong())) as JsonObject
        }
    }

    @Test
    fun galleryCaptionFollowsEveryFileForMux() = runTest {
        val core = RecordingCore()
        val files = listOf("a", "b", "c").map { GalleryAttachment(PickedFile("/tmp/$it.jpg", "image/jpeg", "$it.jpg"), "image", true) }
        Api(core).sendGallerySelection(7, files, "What are these?", null, captionLast = true)
        assertEquals(listOf("", "", "What are these?").map(::JsonPrimitive), core.requests.map { it["caption"] })
    }

    @Test
    fun accountNamesFallBackToTheirKind() {
        val endpoint = MuxAIProvider(id = "muxai:01", kind = "endpoint", label = "Example", model = "gpt-test", ready = true)
        val unnamed = MuxAIProvider(id = "muxai:02", kind = "chatgpt", ready = true)
        assertEquals("Example", muxAIAccountName(endpoint))
        assertEquals("ChatGPT", muxAIAccountName(unnamed))
        assertEquals("Choose model", muxAIModelButtonLabel(""))
    }
}
