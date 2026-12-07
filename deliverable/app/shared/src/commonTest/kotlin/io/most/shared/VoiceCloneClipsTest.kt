package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import kotlin.test.Test
import kotlin.test.assertNull
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class VoiceCloneClipsTest {
    private class Answer(val result: JsonElement) : CoreClient {
        override val events: SharedFlow<JsonObject> = MutableSharedFlow()
        override suspend fun call(method: String, params: JsonObject): JsonElement = result
    }

    @Test
    fun anEmptyAnswerIsNoClipsNotAnError() = runTest {
        assertEquals(emptyList(), Api(Answer(JsonNull)).personVoiceClips(1))
        assertEquals(emptyList(), Api(Answer(buildJsonArray {})).personVoiceClips(1))
    }

    @Test
    fun clipsFromTwoNetworksDecode() = runTest {
        fun note(id: Long, network: String, kind: String) = buildJsonObject {
            putJsonObject("item") {
                put("id", id); put("kind", "message"); put("blob_ref", "b$id"); put("sender_identity_id", 11)
                putJsonObject("payload") { put("msgtype", "m.audio"); putJsonObject("org.matrix.msc3245.voice") {} }
            }
            put("network", network); put("chat_title", "Fixture"); put("chat_kind", kind); put("source", "voice"); put("has_media", true)
        }
        val clips = Api(Answer(buildJsonArray { add(note(2, "telegram", "group")); add(note(1, "whatsapp", "dm")) })).personVoiceClips(1)
        assertEquals(listOf("telegram", "whatsapp"), clips.map { it.network })
        assertTrue(clips.all { isVoiceNote(it.item) })
    }

    private fun info(id: Long, source: String, network: String, chatKind: String, ts: Long, hasMedia: Boolean = true) =
        VoiceClipInfo(Item(id = id, ts = ts), source, network, "Fixture group", chatKind, hasMedia)

    @Test
    fun eachSourceIsLabelledAndMissingMediaIsCounted() {
        val infos = listOf(
            info(1, "voice", "whatsapp", "dm", 100),
            info(2, "video", "telegram", "group", 300),
            info(3, "story", "instagram", "story_feed", 200),
            info(4, "voice", "messenger", "dm", 400, hasMedia = false),
            info(5, "voice", "signal", "dm", 500),
        )
        // Clip 5 has a blob but its file is gone; clip 4 never had one.
        val (clips, missing) = listChatClips(infos, setOf("item:1", "item:2", "item:3"))
        assertEquals(listOf("item:2" to ClipType.Video, "item:3" to ClipType.Story, "item:1" to ClipType.VoiceNote),
            clips.map { it.key to it.type })
        assertEquals(listOf("Telegram · Fixture group", "Instagram", "WhatsApp"), clips.map { it.source })
        assertEquals(2, missing)
        assertEquals(ClipType.Device, ClipType.of(VoiceSample("a", "/x", 1, 1, VoiceSample.DEVICE, "talk.m4a")))
        assertEquals(ClipType.Recorded, ClipType.of(VoiceSample("b", "/y", 1, 1)))
        assertEquals(listOf("Voice note", "Video", "Story", "From device", "Recorded"), ClipType.entries.map { it.label })
    }

    @Test
    fun thumbnailsUseTheLocalVideoFileAndLeaveAudioAndMissingMediaAlone() {
        val video = VoiceClipInfo(Item(id = 7, ts = 2), source = "video", hasMedia = true)
        val audio = VoiceClipInfo(Item(id = 8, ts = 1), source = "voice", hasMedia = true)
        val story = VoiceClipInfo(Item(id = 9, ts = 3, payload = buildJsonObject { put("msgtype", "m.video") }),
            source = "story", hasMedia = true)
        val paths = mapOf("item:7" to "/local/video", "item:8" to "/local/audio", "item:9" to "/local/story")
        val (rows, _) = listChatClips(listOf(video, audio, story), paths.keys)
        assertEquals(listOf("item:9", "item:7", "item:8"), rows.map { it.key })
        assertEquals(listOf("/local/story", "/local/video", null), rows.map { it.videoThumbnailPath(paths[it.key]) })
        assertNull(rows[1].videoThumbnailPath(null))
        assertNull(rows[1].videoThumbnailPath(""))
    }

    @Test
    fun aClipInAnotherVoiceIsFlaggedAndNotPreselected() {
        fun v(vararg x: Float) = x.toList()
        val emb = mapOf("a" to v(1f, 0f, 0f), "b" to v(0.98f, 0.2f, 0f), "c" to v(0.97f, 0f, 0.24f), "d" to v(0f, 1f, 0f))
        assertEquals(setOf("d"), otherSpeakerClips(emb))
        assertEquals(emptySet(), otherSpeakerClips(emb.filterKeys { it in setOf("a", "d") }), "too few clips to tell")
        val q = emb.keys.associateWith { ClipQuality(8_000, NoiseLevel.Clean, true) }
        assertEquals(setOf("a", "b", "c"), preselectClips(q, otherSpeakerClips(emb)))
        assertEquals("No sound", ClipQuality(0, NoiseLevel.Clean, null, noSound = true).hint())
        assertEquals(emptySet(), preselectClips(mapOf("s" to ClipQuality(9_000, NoiseLevel.Clean, true, noSound = true))))
    }

    @Test
    fun rawErrorsNeverReachTheScreen() {
        val raw = SerializationException("Expected JsonArray, but had JsonNull. JSON input: null")
        assertEquals("Couldn't load voice clips.", voiceCloneProblem(raw, "Couldn't load voice clips."))
        assertEquals("Only 3 seconds of clear speech were found.",
            voiceCloneProblem(VoiceCloneError("Only 3 seconds of clear speech were found."), "Couldn't build the voice."))
    }
}
