package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class PersonMultiSendTest {
    private val signal = PersonMultiSendOption(4, "signal", "signal:fixture", "Alice", routeId = "fixture-signal")
    private val matrix = PersonMultiSendOption(5, "matrix", "matrix:fixture", "Alice", routeId = "fixture-matrix")
    private val mail = PersonMultiSendOption(0, "gmail", "gmail:fixture", "Alice", routeId = "fixture-email",
        email = true, address = "alice@example.com")

    @Test
    fun deliveryBadgeSelectsOnlyTheExactChatAndSendingAccount() {
        val first = PersonChannel(id = 10, accountId = "whatsapp:first", network = "whatsapp", kind = "dm")
        val second = first.copy(id = 11, accountId = "whatsapp:second")
        val person = PersonDetail(id = 1, channels = listOf(first, second))
        val route = PersonMultiSendRoute(id = 5, conversationId = second.id, network = second.network, accountId = second.accountId)

        assertEquals(ReplyTarget.Existing(second), person.multiSendReplyTarget(route, emptyList(), emptyList()))
        assertNull(person.multiSendReplyTarget(route.copy(accountId = first.accountId), emptyList(), emptyList()))
        assertNull(person.copy(channels = listOf(first)).multiSendReplyTarget(route, emptyList(), emptyList()))
    }

    @Test
    fun deliveryBadgeUsesTheReviewedAddressEvenWhenTheChatDoesNotExist() {
        val exact = NewChatOption(network = "googlechat", accountId = "googlechat:fixture",
            address = "alice@example.com", available = true)
        val person = PersonDetail(id = 1, newChats = listOf(exact.copy(address = "other@example.com"), exact))
        val route = PersonMultiSendRoute(id = 5, conversationId = 0, network = exact.network,
            accountId = exact.accountId, address = exact.address)
        assertEquals(ReplyTarget.New(exact), person.multiSendReplyTarget(route, emptyList(), emptyList()))
        assertNull(person.multiSendReplyTarget(route.copy(address = ""), emptyList(), emptyList()))
    }

    @Test
    fun emailDeliveryBadgeKeepsTheReviewedSenderAndRecipient() {
        val first = EmailAccountOption("gmail:first")
        val second = EmailAccountOption("gmail:second")
        val email = EmailAddressOption("alice@example.com", defaultAccountId = first.id, accounts = listOf(first, second))
        val person = PersonDetail(id = 1)
        val route = PersonMultiSendRoute(id = 5, conversationId = 0, network = "gmail", accountId = second.id,
            email = true, address = "Alice@example.com")

        assertEquals(ReplyTarget.Email(email.copy(defaultAccountId = second.id)),
            person.multiSendReplyTarget(route, listOf(email), emptyList()))
        assertNull(person.multiSendReplyTarget(route, listOf(email.copy(accounts = listOf(first))), emptyList()))
    }

    @Test
    fun sendSubmitsExactScopedRoutesSubjectAndFileInOneReplayableRequest() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return when (method) {
                    "person.multi_send_send", "person.multi_send_retry" -> MostJson.parseToJsonElement("""
                        {"id":8,"text":"Hello","ts":9,"routes":[
                            {"id":9,"conversation_id":4,"network":"signal","account_id":"signal:fixture","label":"Alice",
                             "status":"failed","can_retry":true,"source_item_ids":[21]}
                        ]}
                    """.trimIndent())
                    "person.multi_send_locate" -> JsonNull
                    else -> error(method)
                }
            }
        })
        val attachment = PersonMultiAttachment("/fixture/test.png", "image", "image/png", "Test.png", width = 20, height = 20)
        val draft = PersonMultiDraft(listOf(signal.routeId, mail.routeId), "Hello", "Meeting", attachment)
        val operation = personMultiOperation(null, draft)
        assertEquals(operation, personMultiOperation(operation, draft))
        assertNotEquals(operation.requestId, personMultiOperation(operation, draft.copy(subject = "Changed")).requestId)
        assertNotEquals(operation.requestId, personMultiOperation(null, draft).requestId)
        val dispatch = api.sendPersonMultiSend(3, "fixture-profile", operation)
        assertEquals(listOf("person.multi_send_send"), calls.map { it.first })
        assertEquals(JsonArray(draft.routeIds.map { JsonPrimitive(it) }), calls.single().second["route_ids"])
        assertEquals(JsonPrimitive("fixture-profile"), calls.single().second["profile_id"])
        assertEquals(JsonPrimitive(operation.requestId), calls.single().second["request_id"])
        assertEquals(JsonPrimitive("Meeting"), calls.single().second["subject"])
        assertEquals(JsonPrimitive("image/png"), (calls.single().second["attachment"] as JsonObject)["mime"])
        assertEquals(JsonPrimitive(20), (calls.single().second["attachment"] as JsonObject)["width"])
        assertTrue(dispatch.routes.single().canRetry)
        assertTrue(dispatch.containsSource(21))
        api.retryPersonMultiSend(3, "fixture-profile", dispatch.id, dispatch.routes.single().id)
        assertEquals(JsonPrimitive(9), calls.last().second["recipient_id"])
        assertNull(api.locatePersonMultiSend(3, "fixture-profile", 21, listOf("signal"), listOf(signal.accountId)))
        assertEquals(JsonArray(listOf(JsonPrimitive(signal.accountId))), calls.last().second["account_ids"])
    }

    @Test
    fun everyEligibleRouteIsOfferedWhateverTheTimelineFilter() {
        // Opening a person from a hub filtered to one network still offers all their routes.
        assertEquals(listOf(signal, matrix), visiblePersonMultiRoutes(listOf(signal, matrix, signal)))
        val badRoute = signal.copy(routeId = "bad", network = "androidcalendar")
        assertEquals(listOf(mail), visiblePersonMultiRoutes(listOf(mail, badRoute)))
    }

    @Test
    fun singleComposerOffersOnlyRealSendingRoutes() {
        val channels = listOf(
            PersonChannel(1, network = "androidcalendar"), PersonChannel(2, network = PhoneNetwork),
            PersonChannel(3, network = PhoneSmsNetwork), PersonChannel(4, network = "signal"),
            PersonChannel(5, network = "imap"), PersonChannel(6, network = "github"),
        )
        val options = listOf(
            NewChatOption("gmessages", accountId = "gmessages:fixture", available = true), NewChatOption("matrix", available = false),
            NewChatOption(PhoneSmsNetwork, openUrl = "smsto:+16135550101", available = true),
        )
        val detail = PersonDetail(1, channels = channels, newChats = options)
        val actual = detail.forPersonComposer(listOf(Account("gmessages:fixture", network = "gmessages")))
        assertEquals(listOf(4L, 6L), actual.channels.map { it.id })
        assertEquals(listOf("gmessages"), actual.newChats.map { it.network })
        assertTrue(detail.forPersonComposer(emptyList()).newChats.isEmpty())
    }

    @Test
    fun meUsesTheSameComposerAndKeepsTheSelectedDevice() {
        val laptop = PersonChannel(11, accountId = "kdeconnect:fixture", network = "kdeconnect", kind = "dm")
        val desktop = PersonChannel(12, accountId = "kdeconnect:fixture", network = "kdeconnect", kind = "dm")
        val phone = PersonChannel(13, accountId = "localsend:fixture", network = "localsend", kind = "dm")
        val detail = PersonDetail(1, channels = listOf(laptop, desktop, phone))
        val me = detail.copy(isSelf = true).forPersonComposer(emptyList())
        assertEquals(detail.forPersonComposer(emptyList()).channels, me.channels)
        assertEquals(ReplyTarget.Existing(desktop), resolveReply(me, ReplyTarget.Existing(desktop)))
    }

    @Test
    fun exactSelectionsPersistAfterDeferredRouteBindsAndEmailUsesOneCheckbox() {
        val outlook = mail.copy(network = "outlook", accountId = "outlook:fixture", routeId = "fixture-outlook")
        val issued = PersonMultiMenu(true, listOf(signal, mail, outlook),
            mapOf(signal.group to signal.routeId, mail.group to mail.routeId), {}, {})
        assertEquals(outlook.group, mail.group)
        assertTrue(issued.canSend)
        val boundMail = mail.copy(conversationId = 10)
        val after = issued.copy(offered = listOf(signal, boundMail, outlook))
        assertEquals(listOf(signal, boundMail), after.selected)
        assertTrue(after.canSend)
        assertFalse(after.copy(offered = listOf(signal, outlook)).canSend)
    }

    @Test
    fun attachmentCapabilitiesIntersectMimesLimitsAndBodySupport() {
        val permissive = MediaFeatures(kinds = mapOf(
            "image" to MediaKind(mapOf("image/*" to 1), caption = true, maxSize = 1000),
            "file" to MediaKind(mapOf("text/plain" to 1)), "voice" to MediaKind(),
        ), location = true)
        val restrictive = MediaFeatures(kinds = mapOf(
            "image" to MediaKind(mapOf("image/png" to 1), caption = false, maxSize = 500, maxDurationS = 10),
            "file" to MediaKind(mapOf("application/pdf" to 1)), "voice" to MediaKind(),
        ), location = true)
        val common = personMultiMedia(listOf(signal.copy(media = permissive), mail.copy(media = restrictive)))
        assertEquals(setOf("image"), common.keys)
        assertEquals(setOf("image/png"), common.getValue("image").mimeTypes.keys)
        assertFalse(common.getValue("image").caption)
        assertEquals(500L, common.getValue("image").maxSize)
        assertEquals(10L, common.getValue("image").maxDurationS)
        assertTrue(personMultiMedia(listOf(signal.copy(media = permissive), mail)).isEmpty())
        val unknown = MediaFeatures(kinds = mapOf("image" to MediaKind()))
        assertTrue(personMultiMedia(listOf(signal.copy(media = permissive), mail.copy(media = unknown))).isEmpty())
        val file = PersonMultiAttachment("/fixture/test.png", "image", "image/png", "Test.png", durationMs = 500)
        assertNull(personMultiAttachmentError(file, common, ""))
        assertTrue(personMultiAttachmentError(file, common, "Caption") != null)
        assertTrue(personMultiAttachmentError(file.copy(mime = "image/jpeg"), common, "") != null)
        assertTrue(personMultiAttachmentError(file.copy(durationMs = 0), common, "") != null)
        assertTrue(personMultiAttachmentError(file.copy(durationMs = 11_000), common, "") != null)
        val limitedCaption = mapOf("image" to common.getValue("image").copy(caption = true, maxCaptionLength = 1))
        assertNull(personMultiAttachmentError(file, limitedCaption, "🙂"))
        assertTrue(personMultiAttachmentError(file, limitedCaption, "🙂X") != null)
        val skipJpeg = MediaFeatures(kinds = mapOf("image" to MediaKind(mapOf("image/*" to 1), rejectedMimeTypes = listOf("image/jpeg"))))
        val wildcard = personMultiMedia(listOf(signal.copy(media = permissive), mail.copy(media = skipJpeg)))
        assertNull(personMultiAttachmentError(file.copy(durationMs = 0), wildcard, ""))
        assertTrue(personMultiAttachmentError(file.copy(mime = "image/jpeg"), wildcard, "") != null)
    }

    @Test
    fun outcomesRequireProviderReceiptsAndAggregateRetriesRemainDistinct() {
        val accepted = PersonMultiSendRoute(1, 4, "signal", signal.accountId, status = "accepted")
        val delivered = PersonMultiSendRoute(2, 5, "matrix", matrix.accountId, status = "sent", itemStatus = "delivered")
        val failed = accepted.copy(id = 3, status = "failed", error = "Not connected")
        assertEquals(DeliveryLabel.Sending, personMultiRouteLabel(accepted))
        assertEquals(DeliveryLabel.Sending, personMultiRouteLabel(accepted.copy(status = "sent")))
        assertEquals(DeliveryLabel.Delivered, personMultiRouteLabel(delivered))
        assertEquals(DeliveryLabel.Seen, personMultiRouteLabel(delivered.copy(itemStatus = "read")))
        assertFalse(failed.canRetry)
        assertEquals("1 of 3 delivered · 1 failed", personMultiSendSummary(listOf(accepted, delivered, failed)))
        assertEquals(listOf(delivered), PersonMultiSend(8, "Hello", 9, listOf(accepted, delivered)).filtered(listOf("matrix"), emptyList()).routes)
        val gmail = delivered.copy(id = 4, network = "gmail", accountId = "gmail:fixture", itemStatus = "read")
        assertEquals(DeliveryLabel.Sent, personMultiRouteLabel(gmail))
        val mixed = PersonMultiSend(8, "Hello", 9, listOf(delivered, gmail), subject = "Email only")
        assertEquals("", mixed.filtered(listOf("matrix"), emptyList()).subject)
        assertEquals("Email only", mixed.filtered(listOf("gmail"), emptyList()).subject)
    }

    @Test
    fun summaryCountsOnlyTheHighestAcknowledgedStage() {
        val sent = PersonMultiSendRoute(1, 4, "signal", signal.accountId, status = "sent", itemStatus = "sent")
        val delivered = sent.copy(id = 2, itemStatus = "delivered")
        val seen = sent.copy(id = 3, itemStatus = "read")
        val seven = listOf(sent, delivered, seen) + (4L..7L).map { sent.copy(id = it) }
        assertEquals("1 of 7 seen", personMultiSendSummary(seven))
        assertEquals("5 of 5 sent", personMultiSendSummary(seven.filter { it.itemStatus == "sent" }))
        assertEquals("2 of 7 seen · 1 failed · 1 unconfirmed", personMultiSendSummary(listOf(
            seen, delivered.copy(itemStatus = "read"), sent,
            sent.copy(id = 4, status = "failed"), sent.copy(id = 5, status = "uncertain"),
            sent.copy(id = 6, status = "accepted", itemStatus = ""), sent.copy(id = 7),
        )))
        assertEquals("Sending · 0 of 2 sent · 1 failed", personMultiSendSummary(listOf(
            sent.copy(status = "accepted", itemStatus = ""), sent.copy(id = 2, status = "failed"),
        )))
    }

    @Test
    fun deliveryGroupsShowEachStatusOnceAndKeepEveryExactRouteInOrder() {
        val sent = PersonMultiSendRoute(1, 4, "signal", signal.accountId, status = "sent", itemStatus = "sent")
        val seen = sent.copy(id = 5, network = "matrix", itemStatus = "read")
        val failed = sent.copy(id = 6, network = "telegram", status = "failed", canRetry = true)
        val delivered = seen.copy(id = 7, itemStatus = "delivered")
        val routes = listOf(sent, seen, sent.copy(id = 2, network = "whatsapp"), failed, delivered,
            sent.copy(id = 3, network = "sms"), sent.copy(id = 4, network = "email"))
        val groups = personMultiDeliveryGroups(routes)
        assertEquals(
            listOf(DeliveryLabel.Seen to listOf(5L), DeliveryLabel.Delivered to listOf(7L),
                DeliveryLabel.Sent to listOf(1L, 2L, 3L, 4L), DeliveryLabel.Failed to listOf(6L)),
            groups.map { (status, entries) -> status to entries.map { it.id } },
        )
        assertEquals(failed, groups.last().second.single())
    }

    @Test
    fun pairedCursorPreservesAnExplicitZeroAfterTheLastNegativeId() = runTest {
        val requests = mutableListOf<TimelineQuery>()
        val ts = 10L
        val native = TimelineEntry("item", ts = ts, cursorId = 12, item = Item(id = 12, ts = ts))
        val page = personPageAround(ts, -200, emptyList(), emptyList()) { q ->
            requests += q
            when {
                q.beforeTs > 0 -> emptyList()
                q.afterId == -200L -> (200L downTo 1L).map { id ->
                    TimelineEntry("multi_send", ts = ts, cursorId = -id,
                        multiSend = PersonMultiSend(id, "Hello", ts))
                }
                else -> listOf(native)
            }
        }
        assertEquals(201, page.size)
        assertEquals(-200L, requests.first().beforeId)
        assertEquals("multi-send:1", personTimelineKey(page[199]))
        assertEquals(native, page.last())
        assertEquals(JsonPrimitive(0), buildJsonObject { putQuery(requests.last()) }["after_id"])
        assertTrue(requests.last().includeAfterId)
    }

    @Test
    fun retainedDispatchIsDroppedWhenTheScopedTimelineOmitsIt() = runTest {
        val old = TimelineEntry("multi_send", ts = 9, cursorId = -8, multiSend = PersonMultiSend(8, "Hello", 9))
        val replacement = TimelineEntry("item", ts = 9, cursorId = 12, item = Item(id = 12, ts = 9))
        val scope = TimelineQuery(networks = listOf("signal"), accountIds = listOf(signal.accountId))
        assertNull(refreshPersonDispatchRow(old, scope) { q ->
            assertEquals(-8L, q.afterId)
            assertEquals(9L, q.afterTs)
            assertEquals(scope.accountIds, q.accountIds)
            listOf(replacement)
        })
        assertEquals(old, refreshPersonDispatchRow(old, scope) { listOf(replacement.copy(ts = 8)) })
    }
}
