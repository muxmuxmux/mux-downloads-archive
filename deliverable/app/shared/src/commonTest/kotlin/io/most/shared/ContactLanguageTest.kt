package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class ContactLanguageTest {
    private val now = 20_000_000_000L
    private val channels = setOf(7L, 8L)
    private val identities = setOf(11L, 12L)
    private val english = "I will bring the missing papers tomorrow."
    private val slovak = "Zajtra sa môžeme stretnúť pri stanici."

    private fun message(
        body: String = slovak,
        channel: Long = 7,
        sender: Long? = 11,
        ts: Long = now,
        type: String = "m.text",
        formatted: String? = null,
        fromMe: Boolean = false,
        kind: String = "message",
        redacted: Boolean = false,
    ) = TimelineEntry("item", ts = ts, item = Item(
        id = 1, ts = ts, conversationId = channel, senderIdentityId = sender, fromMe = fromMe,
        kind = kind, redacted = redacted, summary = english,
        payload = buildJsonObject {
            put("msgtype", type)
            put("body", body)
            formatted?.let { put("formatted_body", it) }
        },
    ))

    @Test
    fun onlyOriginalDirectTextFromLinkedIdentitiesCounts() {
        assertEquals(slovak, contactLanguageSample(message(), channels, identities))
        for (entry in listOf(
            message(channel = 9), message(sender = 99), message(sender = null),
            message().copy(group = Conversation(id = 7), type = "group_item"),
            message(fromMe = true), message(kind = "email"), message(redacted = true),
            message(type = "m.notice"), message(type = "m.audio"), message(body = "Ok"),
            message(body = "> $english\n$slovak"), message(body = "Sent from my fictional mail client"),
            message(formatted = "<p data-mx-forwarded-notice>Forwarded</p>"),
        )) {
            assertNull(contactLanguageSample(entry, channels, identities))
        }
    }

    @Test
    fun checksDistinctRecentMessagesAcrossChannelsAndLabelsAgreement() = runTest {
        val entries = listOf(
            message(), message(slovak.uppercase()), message(english, ts = 1),
            message("Prineste prosím dokumenty na zajtrajšie stretnutie.", channel = 8, sender = 12),
            message(english),
        )
        val checked = mutableListOf<String>()
        val result = inferContactLanguage(entries, channels, identities, now) {
            checked += it
            if (it == english) "en" else "sk"
        }
        assertEquals(3, checked.size)
        assertEquals(ContactLanguage("sk", 2, 3), result)
        assertEquals("Likely", result?.confidence)
        assertEquals("High confidence", ContactLanguage("sk", 4, 5).confidence)
    }

    @Test
    fun conflictingAndUnidentifiedSamplesCanLeaveTheLanguageUnknown() = runTest {
        val entries = listOf(message(), message(english), message("Questa volta possiamo incontrarci alla stazione."))
        assertNull(inferContactLanguage(entries, channels, identities, now) {
            when (it) { slovak -> "sk"; english -> "en"; else -> null }
        })
    }

    @Test
    fun inferenceIsADefaultAndDoesNotEnableEitherSwitch() {
        val unset = ContactTranslationSettings("en", null, alwaysIncoming = false, alwaysOutgoing = false)
        assertEquals("sk", unset.effectiveLanguage("sk"))
        val saved = unset.preferences("mn", "sk").filterValues(String::isNotEmpty)
        assertEquals(unset, ContactTranslationSettings.from(saved))
        val outgoing = unset.copy(alwaysOutgoing = true).preferences("mn", "sk").filterValues(String::isNotEmpty)
        assertEquals("sk", outgoing[TranslatePrefs.SEND])
        assertNull(outgoing[TranslatePrefs.INCOMING])
        assertNull(outgoing[TranslatePrefs.INCOMING_FROM])
        assertNull(ContactTranslationSettings.from(outgoing).theirLanguage)
        assertEquals("sk", ContactTranslationSettings.from(outgoing).effectiveLanguage(null))
        val explicit = unset.copy(theirLanguage = "de", alwaysIncoming = true)
        assertEquals("de", explicit.effectiveLanguage("sk"))
        assertEquals("1", explicit.preferences("mn", "sk")[TranslatePrefs.INCOMING])
        assertEquals("", explicit.preferences("mn", "sk")[TranslatePrefs.SEND])
    }
}
