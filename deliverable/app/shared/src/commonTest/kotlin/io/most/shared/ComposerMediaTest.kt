package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

// The composer toolbar follows the Send dropdown's channel (views.md "Composer", "Reply channel"):
// switching a merged person from Telegram to WhatsApp shows WhatsApp's actions, a "new chat" channel
// offers its network's 1:1 media, and an unknown or empty list never leaves emoji alone.
class ComposerMediaTest {
    private val telegramMedia = MediaFeatures(
        kinds = mapOf("image" to MediaKind(mapOf("image/jpeg" to 2)), "file" to MediaKind(mapOf("*/*" to 2))),
        location = true,
    )
    private val whatsappMedia = MediaFeatures(
        kinds = mapOf(
            "image" to MediaKind(mapOf("image/jpeg" to 2)), "video" to MediaKind(mapOf("video/mp4" to 2)),
            "file" to MediaKind(mapOf("*/*" to 2)), "voice" to MediaKind(mapOf("audio/ogg" to 2), maxDurationS = 600),
        ),
        location = true,
    )
    private val telegramChat = PersonChannel(id = 10, accountId = "telegram:1", network = "telegram", kind = "person")
    private val whatsappChat = PersonChannel(id = 20, accountId = "whatsapp:1", network = "whatsapp", kind = "person")
    private val whatsappNew = NewChatOption(network = "whatsapp", displayName = "WhatsApp", accountId = "whatsapp:1",
        identityId = 7, handle = "+16135550101", available = true, media = whatsappMedia)

    /** Alice, merged from a Telegram chat and a WhatsApp identity, with or without a WhatsApp chat. */
    private fun alice(whatsappChatExists: Boolean) = PersonDetail(
        id = 1, displayName = "Alice",
        channels = listOfNotNull(telegramChat, whatsappChat.takeIf { whatsappChatExists }),
        newChats = if (whatsappChatExists) emptyList() else listOf(whatsappNew),
    )

    private val loaded = mapOf(
        telegramChat.id to ChatFeatures(chat = true, media = telegramMedia),
        whatsappChat.id to ChatFeatures(chat = true, media = whatsappMedia),
    )

    @Test
    fun switchingToAWhatsAppNewChatOffersWhatsAppMedia() {
        val p = alice(whatsappChatExists = false)
        val start = resolveReply(p, ReplyTarget.Existing(telegramChat))
        assertEquals(telegramMedia, composerMedia(start!!) { loaded.getValue(it) })
        // The user picks "WhatsApp · new chat" in the Send dropdown.
        val switched = resolveReply(p, ReplyTarget.New(whatsappNew))
        assertTrue(switched is ReplyTarget.New)
        val media = composerMedia(switched) { loaded.getValue(it) }
        assertEquals(whatsappMedia, media)
        assertTrue(media!!.kinds.containsKey("voice"), "the microphone shows for WhatsApp")
    }

    @Test
    fun switchingToAnExistingWhatsAppChatOffersItsOwnMedia() {
        val p = alice(whatsappChatExists = true)
        val switched = resolveReply(p, ReplyTarget.Existing(whatsappChat))!!
        assertEquals(whatsappMedia, composerMedia(switched) { loaded.getValue(it) })
    }

    @Test
    fun aNewChatWithoutKnownMediaFallsBackToTheCommonKinds() {
        val target = ReplyTarget.New(whatsappNew.copy(media = null))
        assertEquals(CommonMedia, composerMedia(target) { error("no conversation yet") })
        val empty = ReplyTarget.New(whatsappNew.copy(media = MediaFeatures()))
        assertEquals(CommonMedia, composerMedia(empty) { error("no conversation yet") })
    }

    @Test
    fun unknownOrEmptyFeaturesNeverLeaveEmojiAlone() {
        // Still loading, or the core failed to answer.
        assertEquals(CommonMedia, composerMedia(ChatFeatures.Unknown))
        // A chat whose own list is empty or missing: the network's, else the common kinds.
        assertEquals(CommonMedia, composerMedia(ChatFeatures(chat = true, media = MediaFeatures())))
        assertEquals(CommonMedia, composerMedia(ChatFeatures(chat = true)))
        assertEquals(whatsappMedia, composerMedia(ChatFeatures(chat = true, media = MediaFeatures()), whatsappMedia))
        assertTrue(CommonMedia.offersAny)
    }

    @Test
    fun threadsThatTakeNoFilesOfferNoAttachments() {
        // An email or GitHub thread: the core answered, and it is not a chat.
        assertNull(composerMedia(ChatFeatures()))
        assertNull(composerMedia(ReplyTarget.Email(EmailAddressOption(address = "alice@example.com"))) { error("no chat") })
    }

    @Test
    fun aNewChatOptionCarriesTheCoresMediaList() {
        val p = MostJson.decodeFromString<PersonDetail>("""
            {"id":1,"new_chats":[{"network":"whatsapp","account_id":"whatsapp:1","identity_id":7,"available":true,
              "media":{"kinds":{"voice":{"mime_types":{"audio/ogg":2},"caption":false,"max_duration_s":600}},"location":true}}]}
        """)
        val media = assertNotNull(p.newChats.single().media)
        assertEquals(600, media.kinds.getValue("voice").maxDurationS)
        assertTrue(media.location)
        assertTrue(MostJson.decodeFromString<ChatFeatures>("""{"chat":true}""").known, "an answer from the core is known")
        assertFalse(ChatFeatures.Unknown.known)
    }
}
