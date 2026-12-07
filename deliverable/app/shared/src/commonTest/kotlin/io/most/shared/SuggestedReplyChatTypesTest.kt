package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.*
import kotlin.test.*

/**
 * A tapped suggested reply sends through the same channel.send call as typed text in every chat type,
 * and a chat whose Send can't work shows a specific reason instead of the chips (views.md "Composer").
 */
class SuggestedReplyChatTypesTest {
    private class Fake(val route: PersonChannel, val features: ChatFeatures) : CoreClient {
        override val events: SharedFlow<JsonObject> = MutableSharedFlow()
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val turn = Item(11, conversationId = route.id, accountId = route.accountId, nativeId = "fictional-turn", summary = "Are you coming?")
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return when (method) {
                "accounts.list" -> MostJson.encodeToJsonElement(listOf(Account(route.accountId, network = route.network, state = "connected")))
                "conversation.get" -> MostJson.encodeToJsonElement(Conversation(route.id, accountId = route.accountId, network = route.network, kind = route.kind))
                "channel.items" -> MostJson.encodeToJsonElement(listOf(turn))
                "channel.features" -> MostJson.encodeToJsonElement(features)
                "channel.send" -> MostJson.encodeToJsonElement(Item(12, conversationId = route.id, fromMe = true, summary = "On my way"))
                else -> error("Unexpected fictional call: $method")
            }
        }
        fun sends() = calls.filter { it.first == "channel.send" }.map { it.second }
    }

    /** Every chat type the composer can send in, with the features the core reports for it. */
    private val sendable = listOf(
        // The mux assistant has no chat actions (chat = false) but takes typed text: the reported bug.
        PersonChannel(1, accountId = "muxai:assistant", network = "muxai", kind = "dm") to ChatFeatures(send = true),
        PersonChannel(2, accountId = "whatsapp:fictional", network = "whatsapp", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(3, accountId = "whatsapp:fictional", network = "whatsapp", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(4, accountId = "gmessages:fictional", network = "gmessages", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(5, accountId = "telegram:fictional", network = "telegram", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(6, accountId = "signal:fictional", network = "signal", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(7, accountId = "matrix:fictional", network = "matrix", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(8, accountId = "irc:fictional", network = "irc", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(9, accountId = "xmpp:fictional", network = "xmpp", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(10, accountId = "discord:fictional", network = "discord", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(11, accountId = "slack:fictional", network = "slack", kind = "group") to ChatFeatures(chat = true, send = true),
        PersonChannel(12, accountId = "linkedin:fictional", network = "linkedin", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(13, accountId = "steam:fictional", network = "steam", kind = "dm") to ChatFeatures(chat = true, send = true),
        PersonChannel(14, accountId = "localsend:fictional", network = "localsend", kind = "dm") to ChatFeatures(send = true),
        PersonChannel(15, accountId = "kdeconnect:fictional", network = "kdeconnect", kind = "dm") to ChatFeatures(send = true),
        PersonChannel(16, accountId = "bitchat:fictional", network = "bitchat", kind = "dm") to ChatFeatures(send = true),
        PersonChannel(17, accountId = "bonjour:fictional", network = "bonjour", kind = "dm") to ChatFeatures(chat = true, send = true),
    )

    @Test
    fun tapSendsTheSameRequestAsTypedTextInEveryChatType() = runTest {
        for ((route, features) in sendable) {
            assertNull(features.replySendBlock(), "${route.network} ${route.kind} offers chips")
            val chip = Fake(route, features)
            val chipApi = Api(chip)
            var failure: String? = null
            var accepted = 0
            val turn = chip.turn
            ReplyChipSubmission().submit(this, chipApi, ReplyChipActivation(route, "work", turn.id, turn.replyTurnHash()),
                "On my way", { true }, { conv, text -> chipApi.sendMessage(conv, text, profileId = "work") }, { accepted++ }, { failure = it })
            runCurrent()
            // The composer's Send of the same text in the same chat.
            val typed = Fake(route, features)
            Api(typed).sendMessage(route.id, "On my way", profileId = "work")
            assertNull(failure, "${route.network} ${route.kind}")
            assertEquals(1, accepted, "${route.network} ${route.kind}")
            assertEquals(typed.sends(), chip.sends(), "${route.network} ${route.kind} chip and composer send the same request")
            assertEquals(route.id, chip.sends().single().long("conversation_id"))
        }
    }

    @Test
    fun chatsThatCannotSendNameWhyAndNeverSend() = runTest {
        val blocked = listOf(
            PersonChannel(30, accountId = "muxai:assistant", network = "muxai", kind = "dm") to "Add a mux assistant account to chat.",
            PersonChannel(31, accountId = "linkedin:archive", network = "linkedin", kind = "dm") to "This chat is read-only on LinkedIn.",
            PersonChannel(32, accountId = "whatsapp:fictional", network = "whatsapp", kind = "group") to "Not connected to WhatsApp.",
            PersonChannel(33, accountId = "localsend:fictional", network = "localsend", kind = "dm") to "LocalSend is off.",
            PersonChannel(34, accountId = "kdeconnect:fictional", network = "kdeconnect", kind = "dm") to "Pair with this device before sending.",
        )
        for ((route, reason) in blocked) {
            val features = ChatFeatures(sendReason = reason)
            assertEquals(reason, features.replySendBlock())
            val core = Fake(route, features)
            val api = Api(core)
            var failure: String? = null
            val turn = core.turn
            ReplyChipSubmission().submit(this, api, ReplyChipActivation(route, "work", turn.id, turn.replyTurnHash()),
                "On my way", { true }, { conv, text -> api.sendMessage(conv, text, profileId = "work") }, {}, { failure = it })
            runCurrent()
            assertTrue(core.sends().isEmpty(), "${route.network} cannot send")
            assertEquals("Reply not sent. $reason", failure)
        }
    }

    @Test
    fun reasonsAreSpecificEvenWithoutOneFromTheCore() {
        assertEquals("This chat is still loading. Try again in a moment.", ChatFeatures.Unknown.replySendBlock())
        assertEquals("Not connected to Signal", ChatFeatures(unavailableReason = "Not connected to Signal").replySendBlock())
        assertEquals("Messages can’t be sent in this Signal chat from mux.", ChatFeatures(networkName = "Signal").replySendBlock())
        assertEquals("Messages can’t be sent in this chat from mux.", ChatFeatures().replySendBlock())
        assertNull(ChatFeatures(chat = false, send = true).replySendBlock(), "chat actions are not what decides sending")
    }
}
