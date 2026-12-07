package io.most.app

import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import io.most.shared.Account
import io.most.shared.App
import io.most.shared.CalendarChannel
import io.most.shared.CalendarHook
import io.most.shared.CalendarOccurrence
import io.most.shared.CalendarWorkspace
import io.most.shared.ChatFeatures
import io.most.shared.CoreClient
import io.most.shared.CoreError
import io.most.shared.EmailAddress
import io.most.shared.EmailPayload
import io.most.shared.IdentityInfo
import io.most.shared.Item
import io.most.shared.MediaFeatures
import io.most.shared.MediaKind
import io.most.shared.MostJson
import io.most.shared.PersonChannel
import io.most.shared.PersonDetail
import io.most.shared.PersonMultiSend
import io.most.shared.PersonMultiSendRoute
import io.most.shared.Screen
import io.most.shared.Thread
import io.most.shared.TimelineEntry
import io.most.shared.WorkspaceCalendar
import java.time.ZonedDateTime
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.encodeToJsonElement

/** Debug-only launcher for captures without signing in or connecting to an account. */
class WebsiteScreenshotActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val scene = intent.getStringExtra("scene")
        if (Build.HARDWARE !in setOf("ranchu", "goldfish") || scene !in setOf(
                "inbox", "timeline", "multi-send", "calendar", "profile",
            )
        ) {
            finish()
            return
        }
        enableEdgeToEdge()
        CalendarHook.workspaceAvailable = true
        val screen = when (scene) {
            "timeline", "multi-send" -> Screen.Person(1)
            "profile" -> Screen.Profile(1)
            else -> Screen.Hub
        }
        val fixture = ScreenshotCore(scene.orEmpty())
        setContent { App(fixture, startScreen = screen) }
    }
}

private class ScreenshotCore(private val scene: String) : CoreClient {
    override val events = MutableSharedFlow<JsonObject>()

    private val now = System.currentTimeMillis()
    private val personName = "Maya Brooks"
    private val sampleEmail = "maya@example.com"
    private val networks = listOf("whatsapp", "signal", "telegram", "gmail", "slack", "github", "devicecalendar")
    private val mail = EmailAddress(personName, sampleEmail)
    private val self = EmailAddress("Alex Park", "alex@example.com")
    private val channels = networks.take(3).mapIndexed { index, network ->
        PersonChannel(
            id = 10L + index, network = network, accountId = accountId(network), kind = "dm",
            title = personName, lastActivityTs = minutesAgo(index + 1),
        )
    }
    private val person = PersonDetail(
        id = 1, displayName = personName, networks = channels.map { it.network } + "gmail",
        identities = channels.map { channel ->
            IdentityInfo(channel.id, channel.network, displayName = personName, username = "mayab")
        } + IdentityInfo(14, "gmail", displayName = personName, emails = listOf(sampleEmail)),
        threadId = "p:1", channels = channels, replyConversationId = channels.first().id,
    )
    private val receipt = PersonMultiSend(
        id = 5, text = "Saturday at 10 works for me. Meet by the ferry?", ts = minutesAgo(6),
        routes = channels.mapIndexed { index, channel ->
            PersonMultiSendRoute(
                id = channel.id, conversationId = channel.id, network = channel.network,
                accountId = channel.accountId, label = personName, accountLabel = self.name, status = "sent",
                itemStatus = listOf("read", "delivered", "sent")[index],
            )
        },
    )
    private val calendar = listOf(
        WorkspaceCalendar("fixture:studio", name = "Studio", color = 0xFF528876, shown = true, source = "subscription"),
        WorkspaceCalendar("fixture:personal", name = "Personal", color = 0xFF879876, shown = true, source = "subscription"),
    )

    override suspend fun call(method: String, params: JsonObject): JsonElement = when (method) {
        "hub.threads" -> json(inbox())
        "accounts.list" -> json(networks.map { network ->
            Account(accountId(network), kind = if (network == "gmail") "email" else "chat", network = network,
                remoteName = self.name, state = "CONNECTED")
        })
        "prefs.get" -> if (scene == "calendar") json(mapOf("hub.channel" to CalendarChannel.key, "calendar.view" to "schedule")) else EmptyObject
        "person.get" -> json(person)
        "person.timeline" -> {
            if (params.containsKey("before_ts") || params.containsKey("after_ts")) EmptyList else json(timeline())
        }
        "person.details" -> MostJson.parseToJsonElement(
            """
            {"rows":[
              {"kind":"email","value":"maya@example.com","sources":[{"network":"gmail","identity_id":14,"value":"maya@example.com"}]},
              {"kind":"website","value":"https://example.com","sources":[{"network":"most","identity_id":14,"value":"https://example.com"}]}
            ],"can_add_local":true}
            """.trimIndent(),
        )
        "person.multi_send_routes" -> json(mapOf("routes" to channels.map { channel ->
            JsonObject(mapOf(
                "conversation_id" to JsonPrimitive(channel.id), "account_id" to JsonPrimitive(channel.accountId),
                "network" to JsonPrimitive(channel.network), "label" to JsonPrimitive(personName),
                "route_id" to JsonPrimitive("fixture:" + channel.id),
            ))
        }))
        "calendar.workspace" -> json(CalendarWorkspace(calendar))
        "calendar.subscription_occurrences" -> json(calendarEvents())
        "channel.features" -> json(ChatFeatures(
            chat = true,
            media = MediaFeatures(kinds = mapOf(
                "image" to MediaKind(mimeTypes = mapOf("image/*" to 1)),
                "video" to MediaKind(mimeTypes = mapOf("video/*" to 1)),
                "file" to MediaKind(mimeTypes = mapOf("application/pdf" to 1)),
            )),
        ))
        "profiles.list", "labels.list", "thread.state", "graph.status", "gphotos.status",
        "replies.settings", "settings.get", "draft.get", "network.settings" -> EmptyObject
        "people.clusters", "groups.suggestions", "email.addresses", "email.drafts", "scheduled.list",
        "person.groups", "graph.facts", "graph.moments", "graph.connections", "graph.connections.all",
        "item.texts", "blast.list", "broadcasts.list" -> EmptyList
        "conversation.get", "person.logo.current", "media.path", "channel.mark_read" -> JsonNull
        else -> throw CoreError("Screenshot fixture does not implement $method")
    }

    private fun inbox(): List<Thread> = listOf(
        personThread(1, personName, "I’ll bring coffee for the ferry.", listOf("signal", "whatsapp", "telegram"), 2, 5),
        personThread(2, "Leila Amin", "I sent the updated floor plan.", listOf("gmail", "whatsapp"), 1, 12),
        personThread(3, "Theo Rivera", "The prints look great!", listOf("telegram"), 0, 26),
        personThread(4, "Noor Haddad", "See you at the studio.", listOf("slack", "signal"), 3, 42),
        personThread(5, "Sam Okafor", "Thanks for the book recommendation.", listOf("whatsapp"), 0, 71),
        personThread(6, "Avery Lin", "I found a route along the waterfront.", listOf("signal", "gmail"), 0, 89),
        personThread(7, "Ellis Cho", "Next week is good for me.", listOf("telegram"), 0, 124),
        personThread(8, "Jordan Silva", "Could you share the recipe?", listOf("whatsapp"), 0, 142),
        personThread(9, "Remy Khan", "I’ll drop off the prints tomorrow.", listOf("gmail", "telegram"), 0, 165),
        personThread(10, "Lena Russo", "That should fit in the frame.", listOf("signal", "slack"), 0, 186),
        personThread(11, "Owen Hale", "The library has a copy available.", listOf("whatsapp"), 0, 211),
    )

    private fun personThread(id: Long, name: String, preview: String, networks: List<String>, unread: Int, minutes: Int) = Thread(
        id = "p:$id", kind = "person", personId = id, title = name, networks = networks, recentNetworks = networks,
        accountIds = networks.map(::accountId), lastActivityTs = minutesAgo(minutes), unreadCount = unread,
        preview = preview, previewNetwork = networks.first(),
    )

    private fun timeline(): List<TimelineEntry> {
        val email = EmailPayload(
            subject = "Weekend plans", from = mail, to = listOf(self),
            text = "I booked the earlier ferry. We can head straight to the waterfront.",
        )
        val plain = listOf(
            message(1, "whatsapp", "Are you up for a trip to the island this weekend?", 86),
            message(2, "signal", "Yes! Do you want to take the ferry?", 63, fromMe = true),
            TimelineEntry(
                "item", minutesAgo(41), "gmail",
                Item(3, accountId("gmail"), 14, "email", ts = minutesAgo(41), summary = email.text, payload = json(email)),
            ),
            message(4, "telegram", "The 10 o’clock ferry leaves from Pier 3.", 22),
        )
        if (scene == "multi-send") return listOf(
            message(7, "whatsapp", "The weather looks clear for Saturday.", 94),
            message(8, "signal", "I can bring the picnic blanket.", 54),
            plain.last(),
            TimelineEntry("multi_send", receipt.ts, multiSend = receipt, cursorId = -5),
            message(6, "signal", "Perfect. I’ll bring coffee!", 2),
            message(9, "telegram", "I’ll pack lunch for both of us.", 1, fromMe = true),
        )
        return plain + listOf(
            message(5, "whatsapp", "I’ll meet you at the pier. 🚲", 8, fromMe = true),
            message(6, "signal", "Deleted message", 5, deleted = true),
            message(7, "telegram", "I’ve got the picnic blanket.", 2, fromMe = true),
        )
    }

    private fun message(
        id: Long, network: String, body: String, minutes: Int, fromMe: Boolean = false, deleted: Boolean = false,
    ): TimelineEntry {
        val channel = channels.first { it.network == network }
        val ts = minutesAgo(minutes)
        return TimelineEntry(
            "item", ts, network, Item(
                id = id, accountId = channel.accountId, conversationId = channel.id, nativeId = "fixture:$id",
                eventType = "m.room.message", senderName = if (fromMe) self.name else personName, fromMe = fromMe,
                ts = ts, summary = body, sendStatus = if (fromMe) "delivered" else "",
                redacted = deleted, hasDeletedContent = deleted,
            ),
        )
    }

    private fun calendarEvents(): List<CalendarOccurrence> {
        val local = ZonedDateTime.now()
        val today = local.toLocalDate()
        val zone = local.zone
        fun event(id: Int, calendarIndex: Int, title: String, day: Int, hour: Int, location: String): CalendarOccurrence {
            val start = today.plusDays(day.toLong()).atTime(hour, 0).atZone(zone)
            return CalendarOccurrence(
                "event:$id", calendar[calendarIndex].id, start.toInstant().toEpochMilli(),
                start.plusHours(1).toInstant().toEpochMilli(), title = title, location = location, zone = zone.id,
            )
        }
        return listOf(
            event(1, 0, "Studio planning", 0, 9, "Design room"),
            event(2, 1, "Lunch with Maya", 0, 12, "Harbor Café"),
            event(3, 0, "Print proof review", 0, 15, "Studio"),
            event(4, 1, "Ferry to the island", 1, 10, "Pier 3"),
            event(5, 0, "Portfolio edits", 1, 14, "Design room"),
            event(6, 1, "Book club", 2, 17, "Library"),
        )
    }

    private fun minutesAgo(minutes: Int): Long = now - minutes * 60_000L

    private companion object {
        val EmptyList = JsonArray(emptyList())
        val EmptyObject = JsonObject(emptyMap())
        fun accountId(network: String) = "$network:website-fixture"
        inline fun <reified T> json(value: T) = MostJson.encodeToJsonElement(value)
    }
}
