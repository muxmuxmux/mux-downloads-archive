package io.most.shared

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.encodeToJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull

class GallerySubmissionTest {
    private fun photo(name: String, captions: Boolean = true) =
        GalleryAttachment(PickedFile("/tmp/$name.jpg", "image/jpeg", "$name.jpg", width = 1200, height = 1600), "image", captions)

    private class RecordingCore(private val send: (Int) -> Item = { Item(it.toLong()) }) : CoreClient {
        override val events = MutableSharedFlow<JsonObject>()
        val requests = mutableListOf<JsonObject>()

        override suspend fun call(method: String, params: JsonObject): JsonObject {
            assertEquals("channel.send_media", method)
            requests += params
            return MostJson.encodeToJsonElement(send(requests.size)) as JsonObject
        }
    }

    @Test
    fun sendsEverySelectedPhotoInPreviewOrderToTheExactChat() = runTest {
        val core = RecordingCore()
        val result = Api(core).sendGallerySelection(42, listOf(photo("a", false), photo("b"), photo("c")), "Trip", "quoted-item")

        assertEquals(3, result.submitted)
        assertNull(result.error)
        assertEquals(listOf("a.jpg", "b.jpg", "c.jpg").map(::JsonPrimitive), core.requests.map { it["name"] })
        assertEquals(List(3) { JsonPrimitive(42) }, core.requests.map { it["conversation_id"] })
        assertEquals(List(3) { JsonPrimitive("image") }, core.requests.map { it["kind"] })
        assertEquals(List(3) { JsonPrimitive(1200) }, core.requests.map { it["width"] })
        assertEquals(List(3) { JsonPrimitive(1600) }, core.requests.map { it["height"] })
        assertEquals(listOf("", "Trip", "").map(::JsonPrimitive), core.requests.map { it["caption"] })
        assertEquals(listOf(JsonPrimitive("quoted-item"), null, null), core.requests.map { it["reply_to"] })
    }

    @Test
    fun continuesOtherFilesAfterErrorsWithoutSubmittingAnyTwice() = runTest {
        val core = RecordingCore {
            when (it) {
                2 -> Item(2, sendStatus = "failed", sendError = "Upload failed")
                3 -> throw CoreError("The file cannot be read")
                4 -> Item(4, sendStatus = "uncertain")
                else -> Item(it.toLong())
            }
        }
        val result = Api(core).sendGallerySelection(42, ('a'..'e').map { photo(it.toString()) }, "", null)

        assertEquals(2, result.submitted)
        assertEquals("Submitted 2 of 5 files. Upload failed", result.error)
        assertEquals(('a'..'e').map { JsonPrimitive("/tmp/$it.jpg") }, core.requests.map { it["path"] })
    }

    @Test
    fun keepsDeliveryFailureInChatWhenTheOriginalAttachmentIsRecorded() = runTest {
        val core = RecordingCore { ordinal ->
            Item(ordinal.toLong(), fromMe = true, sendStatus = if (ordinal == 1) "failed" else "uncertain",
                chatSendProfileId = "work")
        }
        val result = Api(core).sendGallerySelection(42, listOf(photo("a"), photo("b")), "", null, "work")
        assertEquals(2, result.submitted)
        assertNull(result.error)
        assertEquals(listOf("work", "work").map(::JsonPrimitive), core.requests.map { it["profile_id"] })
    }

    @Test
    fun cancellationDoesNotSubmitAnyLaterFiles() = runTest {
        val core = RecordingCore {
            if (it == 2) throw CancellationException("Composer closed")
            Item(it.toLong())
        }
        assertFailsWith<CancellationException> {
            Api(core).sendGallerySelection(42, listOf(photo("a"), photo("b"), photo("c")), "", null)
        }
        assertEquals(listOf(JsonPrimitive("a.jpg"), JsonPrimitive("b.jpg")), core.requests.map { it["name"] })
    }
}
