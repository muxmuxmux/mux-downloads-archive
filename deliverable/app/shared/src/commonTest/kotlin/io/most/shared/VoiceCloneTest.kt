package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class VoiceCloneTest {
    @Test
    fun theBestCleanSingleSpeakerClipsArePreselected() {
        val q = mapOf(
            "item:1" to ClipQuality(12_000, NoiseLevel.Clean, true),
            "item:2" to ClipQuality(30_000, NoiseLevel.Some, true),
            "item:3" to ClipQuality(4_000, NoiseLevel.Clean, true),
            "item:4" to ClipQuality(20_000, NoiseLevel.Noisy, true),
            "item:5" to ClipQuality(15_000, NoiseLevel.Clean, false),
            "item:6" to ClipQuality(6_000, NoiseLevel.Clean, null),
            "item:7" to ClipQuality(9_000, NoiseLevel.Clean, true),
            "item:8" to ClipQuality(8_000, NoiseLevel.Clean, true),
            "item:9" to ClipQuality(7_000, NoiseLevel.Clean, true),
        )
        // Too short, noisy and two-voice clips stay unchecked; at most five, clean ones first.
        assertEquals(setOf("item:1", "item:7", "item:8", "item:9", "item:6"), preselectClips(q))
        assertEquals(setOf("item:2"), preselectClips(q.filterKeys { it == "item:2" || it == "item:4" }))
        assertEquals(emptySet(), preselectClips(emptyMap()))
    }

    @Test
    fun theQualityHintNamesSpeechNoiseAndSpeakers() {
        assertEquals("7 s of speech · Clean · One speaker", ClipQuality(6_600, NoiseLevel.Clean, true).hint())
        assertEquals("3 s of speech · Noisy · More than one voice", ClipQuality(3_000, NoiseLevel.Noisy, false).hint())
        assertEquals("1 s of speech · Some noise", ClipQuality(1_200, NoiseLevel.Some, null).hint())
    }

    @Test
    fun onlyAnAcceptedEnabledVoiceReadsAndItFollowsTheSendersIdentity() {
        val alice = PersonVoice(personId = 1, identityIds = listOf(10, 11), name = "Alice", builtAt = 1, consentAt = 1,
            clips = 2, speechMs = 12_000, accepted = true)
        val draft = alice.copy(personId = 2, identityIds = listOf(20), accepted = false)
        val off = alice.copy(personId = 3, identityIds = listOf(30), enabled = false)
        val voices = listOf(alice, draft, off)
        assertEquals(alice, voiceFor(voices, senderIdentityId = 11))
        // After a merge the person id changes, but the identity still finds the voice.
        assertEquals(alice, voiceFor(voices, senderIdentityId = 11, personId = 99))
        assertEquals(alice, voiceFor(voices, senderIdentityId = null, personId = 1))
        assertNull(voiceFor(voices, senderIdentityId = 20))
        assertNull(voiceFor(voices, senderIdentityId = 30))
        assertNull(voiceFor(voices, senderIdentityId = 40))
    }

    @Test
    fun theUsualLanguageNeedsAFewTextsAndAMajority() {
        assertEquals("sk", dominantLanguage(listOf("sk", "sk", "en", "sk")))
        assertEquals("en", dominantLanguage(listOf("en-US", "en", null, "en")))
        assertNull(dominantLanguage(listOf("sk", "en")))
        assertNull(dominantLanguage(listOf("sk", "en", "mn", "de")))
    }

    @Test
    fun voiceCloneIsInTheMenuWhereAvailable() {
        assertTrue(profileMenu(ProfileMenuState(canVoiceClone = true)).any { ProfileAction.VoiceClone in it })
        // On the user's own profile it builds their own voice for mux.
        assertTrue(profileMenu(ProfileMenuState(canVoiceClone = true, isSelf = true, hasThread = false)).any { ProfileAction.VoiceClone in it })
        assertFalse(profileMenu(ProfileMenuState(canVoiceClone = false)).any { ProfileAction.VoiceClone in it })
        assertEquals("Voice clone", ProfileAction.VoiceClone.label)
    }

    @Test
    fun theUnavailableEngineBuildsNothing() {
        val e = NoVoiceCloneEngine
        assertFalse(e.available)
        assertTrue(e.voices().isEmpty())
        var result: Boolean? = null
        e.speak(PersonVoice(1, listOf(1), "Alice", 1, 1, 1, 6_000, accepted = true), "Hi", 1f) { result = it }
        assertEquals(false, result)
    }

    @Test
    fun theModelPinsEveryFile() {
        assertEquals(10, VoiceCloneModel.files.size)
        assertTrue(VoiceCloneModel.files.all { it.url.startsWith("https://") && it.sha256.length == 64 && it.sizeBytes > 0 })
        assertEquals(VoiceCloneModel.files.map { it.name }.toSet().size, VoiceCloneModel.files.size)
        assertEquals(setOf("en"), VoiceCloneModel.languages)
    }
}
