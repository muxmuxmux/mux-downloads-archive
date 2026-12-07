package io.most.shared

import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertSame

class MessageSpeechTest {
    @Test
    fun speaksOriginalWordsAndCaptionWithoutAttachmentNames() {
        val message = Item(1, summary = "Hi **Alice**", senderIdentityId = 8)
        assertEquals(MessageSpeech("Hi Alice", false, 8), messageSpeech(message))
        assertEquals(MessageSpeech("Hi Alice", false), messageSpeech(message.copy(fromMe = true)))
        assertNull(messageSpeech(message.copy(redacted = true)))
        assertNull(messageSpeech(message.copy(summary = "  ")))
        assertNull(messageSpeech(message.copy(kind = "event")))
        val image = message.copy(summary = "photo.jpg", payload = Json.parseToJsonElement(
            """{"msgtype":"m.image","body":"photo.jpg","filename":"photo.jpg"}"""
        ))
        assertNull(messageSpeech(image))
        assertEquals(MessageSpeech("At the park", false, 8), messageSpeech(image.copy(payload = Json.parseToJsonElement(
            """{"msgtype":"m.image","body":"At the park","filename":"photo.jpg"}"""
        ))))
    }

    @Test
    fun assistantUsesOnlyDisplayedText() {
        val markup = "See [Alice’s message](mux-local://v1/example)\n\n**Tomorrow**"
        assertEquals(MessageSpeech("See Alice’s message\n\nTomorrow", true), muxMessageSpeech(markup))
        assertNull(muxMessageSpeech(" "))
    }

    @Test
    fun repeatedRequestAndStopIgnoreOldCompletions() {
        val state = MessageSpeechState()
        val message = MessageSpeech("Hi Alice", false)
        var stops = 0
        state.stopTalk = { stops++ }
        state.play(message, "work")
        val first = requireNotNull(state.request)
        state.play(message, "work")
        val second = requireNotNull(state.request)
        state.completed(first)
        assertSame(second, state.request)
        assertEquals(2, stops)
        state.stop()
        state.completed(second)
        assertNull(state.request)
    }

    @Test
    fun usesExactAcceptedSpeakerAndCanonicalMuxOwner() {
        val contact = PersonVoice(1, listOf(8), "Alice", 1, 1, 1, 1000, accepted = true)
        val draft = contact.copy(personId = 2, identityIds = listOf(9), accepted = false)
        val owner = contact.copy(personId = 3, identityIds = listOf(10), self = true)
        val voices = { listOf(contact, draft, owner) }
        val results = mutableListOf<Pair<PersonVoice?, String>>()
        val output = object : SpeechOutput {
            override val available = true
            override fun voices() = emptyList<TalkVoice>()
            override fun stop() {}
            override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) {
                results += null to voice
                onDone()
            }
            override fun speakAs(clone: PersonVoice?, text: String, voice: String, rate: Float, pitch: Float,
                onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) {
                results += clone to voice
                onStart(clone)
                onDone()
            }
        }
        var settings = TalkSettings(voice = "Local", muxVoice = TalkSettings.MUX_VOICE_SELF)
        var completed = 0
        val labels = mutableListOf<String?>()
        fun speak(sender: Long?, mux: Boolean = false, ownerId: Long? = 3) {
            queueMessageSpeech(MessageSpeech("Hello", mux, sender), output, { settings }, voices, ownerId,
                onStart = { labels += it?.name }) { completed++ }
        }
        speak(8)
        speak(9)
        speak(10)
        speak(null, mux = true)
        speak(null, mux = true, ownerId = 1)
        settings = settings.copy(clonedVoices = false, muxVoice = "Alternate")
        speak(8)
        speak(null, mux = true)
        assertEquals(listOf(contact to "Local", null to "Local", null to "Local", owner to "Local",
            null to "Local", null to "Local", null to "Alternate"), results)
        assertEquals(7, completed)
        assertEquals(listOf("Alice", null, null, "Alice", null, null, null), labels)
    }

    @Test
    fun contactPlaybackNeverUsesAnUnconsentedOrAmbiguousVoice() {
        val contact = PersonVoice(1, listOf(8), "Alice", 1, 1, 1, 1000, accepted = true)
        assertNull(voiceFor(listOf(contact.copy(consentAt = 0)), 8))
        assertNull(voiceFor(listOf(contact, contact.copy(personId = 2)), 8))
        assertNull(voiceFor(listOf(contact), 9, personId = 1))
        assertEquals(contact, contactTalkVoice(TalkSettings(), { listOf(contact) }, 8).first)
        assertNull(contactTalkVoice(TalkSettings(clonedVoices = false), { listOf(contact) }, 8).first)
        assertNull(contactTalkVoice(TalkSettings(), { listOf(contact.copy(enabled = false)) }, 8).first)
    }

    @Test
    fun chunksPreserveLongTextAndSurrogates() {
        val text = "word ".repeat(700) + "🌴".repeat(2000)
        val chunks = messageSpeechChunks(text, 2999)
        assertEquals(text, chunks.joinToString(""))
        assertEquals(true, chunks.all { it.length <= 2999 && !it.last().isHighSurrogate() })
    }
}
