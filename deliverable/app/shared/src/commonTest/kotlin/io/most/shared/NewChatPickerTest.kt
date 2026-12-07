package io.most.shared

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class NewChatPickerTest {
    private val alice = ChatPick(1, "Alice Example")
    private val bob = ChatPick(2, "Bob Example")
    private val group = ChatPick(3, "Cycling", group = true)

    @Test
    fun modeKeepsValidManualChoicesAndFallsBackOnlyOnKnownIncompatibility() {
        assertEquals(listOf("Conversation", "Group", "Blast"), NewChatMode.entries.map { it.label })
        assertNull(chatSelectionProblem(automaticChatMode(emptyList()), emptyList()))
        assertEquals(NewChatMode.Conversation, automaticChatMode(listOf(alice)))
        assertEquals(NewChatMode.Group, automaticChatMode(listOf(alice, bob)))
        assertEquals(NewChatMode.Conversation, automaticChatMode(listOf(group)))
        assertFalse(canPickChatMode(NewChatMode.Conversation, listOf(alice, bob), groupAvailable = null))
        assertNull(chatSelectionProblem(NewChatMode.Conversation, listOf(group)))
        assertNotNull(chatSelectionProblem(NewChatMode.Group, listOf(alice)))
        assertNull(chatSelectionProblem(NewChatMode.Group, listOf(group)))
        assertFalse(canPickChatMode(NewChatMode.Blast, listOf(alice), groupAvailable = false))
        assertNull(chatSelectionProblem(NewChatMode.Blast, listOf(group)))
        assertEquals(NewChatMode.Conversation, selectedChatMode(NewChatMode.Blast, listOf(alice), groupAvailable = false))
        assertEquals(NewChatMode.Group, selectedChatMode(NewChatMode.Conversation, listOf(alice, bob), groupAvailable = null))
        assertEquals(NewChatMode.Group, selectedChatMode(NewChatMode.Group, listOf(group), groupAvailable = null))
        assertEquals(NewChatMode.Conversation, selectedChatMode(NewChatMode.Group, listOf(group), groupAvailable = false))
        assertEquals(NewChatMode.Blast, selectedChatMode(NewChatMode.Group, listOf(alice, bob), groupAvailable = false))
        assertEquals(NewChatMode.Blast, selectedChatMode(NewChatMode.Blast, listOf(alice, bob), groupAvailable = true))
        assertEquals(NewChatMode.Group, selectedChatMode(NewChatMode.Blast, listOf(alice, bob), groupAvailable = true, blastAvailable = false))
    }

    @Test
    fun typedEmailIsAConversationRecipientOnly() {
        val email = ChatPick(0, "Alice+News@Example.com", email = "Alice+News@Example.com")
        assertEquals(NewChatMode.Conversation, automaticChatMode(listOf(email)))
        assertNull(chatSelectionProblem(NewChatMode.Conversation, listOf(email)))
        assertNotNull(chatSelectionProblem(NewChatMode.Group, listOf(email)))
        assertNotNull(chatSelectionProblem(NewChatMode.Blast, listOf(email)))
        assertNotNull(chatSelectionProblem(NewChatMode.Conversation, listOf(alice, email)))
        assertNotNull(chatSelectionProblem(automaticChatMode(listOf(group, email)), listOf(group, email)))
        assertEquals("email:alice+news@example.com", email.threadId)
    }

    @Test
    fun onePickerListKeepsSelectedRowsThroughSearchAndDeduplicatesMatches() {
        val email = ChatPick(0, "Alice", email = "Alice+News@Example.com")
        val selections = listOf(alice, group, email)
        val matchedEmail = email.copy(email = email.email.lowercase())
        assertEquals(
            listOf(alice, group, matchedEmail, bob),
            visibleChatPicks(selections, listOf(bob, group, matchedEmail, bob)),
        )
        assertEquals(selections, visibleChatPicks(selections, emptyList()))
        assertEquals(listOf(group, matchedEmail, bob), visibleChatPicks(selections - alice, listOf(bob, group, matchedEmail)))
        assertEquals(listOf(email, alice), visibleChatPicks(listOf(email), listOf(alice)))
    }

    @Test
    fun searchAnchorsOnlyTheNewSettledQueryIncludingAnExplicitClear() {
        val previous = chatPickerQueryKey("Alice")
        val query = chatPickerQueryKey("  Bob  ")
        assertEquals("Bob", query)
        assertEquals(chatPickerQueryKey("Bob"), query)
        assertFalse(shouldAnchorChatPicker(query, null))
        assertFalse(shouldAnchorChatPicker(query, previous))
        assertTrue(shouldAnchorChatPicker(query, query))
        assertFalse(shouldAnchorChatPicker(null, query))
        assertTrue(shouldAnchorChatPicker(chatPickerQueryKey(" "), ""))
    }

    @Test
    fun phoneQueryRecognizesNumbersWithoutTreatingTextAsAnAddress() {
        assertEquals("+16135550101", typedChatPhone(" +1 (613) 555-0101 "))
        assertEquals("+16135550101", typedChatPhone("00 1 613 555 0101"))
        assertEquals("6135550101", typedChatPhone("613.555.0101"))
        assertNull(typedChatPhone("613-555-0101 ext 2"))
        assertNull(typedChatPhone("alice6135550101@example.com"))
        assertNull(typedChatPhone("+12"))
        val phone = ChatPick(0, "+1 613 555 0101", phone = "+16135550101")
        assertNull(chatSelectionProblem(NewChatMode.Conversation, listOf(phone)))
        assertFalse(canPickChatMode(NewChatMode.Blast, listOf(phone), groupAvailable = null))
        assertNotNull(chatSelectionProblem(NewChatMode.Blast, listOf(phone, alice)))
    }

    @Test
    fun openResolvesExactlyOneSelectedTargetWithinTheActiveProfile() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { """{"group_id":4,"title":"Cycling"}""" }
        val phone = ChatPick(0, "+1 613 555 0101", phone = "+16135550101")
        assertEquals(4L, api.openPickedChat(group.copy(mergedGroup = true), "work").groupId)
        api.openPickedChat(group, "work")
        api.openPickedChat(alice, "work")
        api.openPickedChat(phone, "work")
        assertEquals(List(4) { "chat.direct_open" }, calls.map { it.first })
        assertEquals(listOf(
            JsonObject(mapOf("profile_id" to JsonPrimitive("work"), "group_id" to JsonPrimitive(3))),
            JsonObject(mapOf("profile_id" to JsonPrimitive("work"), "conversation_id" to JsonPrimitive(3))),
            JsonObject(mapOf("profile_id" to JsonPrimitive("work"), "person_id" to JsonPrimitive(1))),
            JsonObject(mapOf("profile_id" to JsonPrimitive("work"), "phone" to JsonPrimitive("+16135550101"))),
        ), calls.map { it.second })
    }

    @Test
    fun addPhoneResolvesALocalRecipientInTheOriginalSelectionPosition() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { """{"id":2,"display_name":"Bob Example"}""" }
        val raw = ChatPick(0, "613 555 0102", phone = "6135550102")
        val resolved = api.addPhoneRecipient(raw.phone, "work").chatPick()
        assertEquals(bob, resolved)
        assertEquals(listOf(alice, bob, group), selectAddedPhone(listOf(alice, raw, group), raw, resolved))
        assertEquals(listOf(alice, bob), selectAddedPhone(listOf(alice, bob), raw, resolved))
        assertEquals("chat.add_phone_recipient", calls.single().first)
        assertEquals(JsonPrimitive("6135550102"), calls.single().second["phone"])
        assertEquals(JsonPrimitive("work"), calls.single().second["profile_id"])
    }

    @Test
    fun typedEmailPickerUsesTheSamePersonConversationAndInlineRouteForKnownAndUnknownAddresses() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val senders = """[{"id":"outlook:work","address":"work@example.com"}]"""
        for (known in listOf(true, false)) {
            val address = if (known) "Alice+News@Example.com" else "new@example.com"
            val contact = if (known) ""","contact":{"person_id":1,"name":"Alice","avatar":"mxc://local/fixture"}""" else ""
            val api = fakeApi(calls) { method ->
                when (method) {
                    "email.address_details" ->
                        """{"compose":{"address":"$address","default_account_id":"outlook:work","accounts":$senders}$contact}"""
                    "email.address_timeline" -> """[]"""
                    else -> error("Opening typed email attempted $method")
                }
            }
            val pick = ChatPick(0, if (known) "Alice" else address, email = address)
            val screen = assertNotNull(pick.typedEmailConversation(NewChatMode.Conversation))
            assertEquals(Screen.Person(personId = 0, typedEmail = address), screen)
            assertNull(pick.typedEmailConversation(NewChatMode.Group))
            val stack = BackStack(Screen.Hub, Screen.NewConversation)
            stack.push(screen)
            assertEquals(screen, stack.top.screen)
            val details = assertNotNull(api.emailAddressDetails(screen.typedEmail, "work"))
            assertEquals(if (known) 1L else 0L, details.person().id)
            assertEquals(if (known) "Alice" else address, details.person().displayName)
            assertEquals(if (known) "mxc://local/fixture" else "", details.person().avatar)
            val reply = resolveReply(details.person(), null, details.replyOptions) as ReplyTarget.Email
            assertEquals(address, reply.option.address)
            assertEquals("outlook:work", reply.option.defaultAccountId)
            assertTrue(api.emailAddressTimeline(screen.typedEmail, "work", TimelineQuery()).isEmpty())
            assertEquals(listOf("email.address_details", "email.address_timeline"), calls.map { it.first })
            calls.forEach { (_, params) ->
                assertEquals(JsonPrimitive(address), params["address"])
                assertEquals(JsonPrimitive("work"), params["profile_id"])
            }
            assertNull(resolveReply(details.person(), reply, details.copy(compose = details.compose.copy(accounts = emptyList())).replyOptions))
            stack.pop()
            assertEquals(Screen.NewConversation, stack.top.screen)
            calls.clear()
        }
    }

    @Test
    fun typedEmailDraftRequiresOneExactRecipientAndAnEligibleOwner() {
        val option = EmailAddressOption("Alice+News@Example.com", "outlook:work",
            accounts = listOf(EmailAccountOption("outlook:work"), EmailAccountOption("gmail:work")))
        val exact = EmailDraft(id = "local", accountId = "gmail:work",
            to = listOf("alice+news@example.com"), subject = "Subject", updatedTs = 1)
        assertEquals(exact, typedEmailDraft(listOf(
            exact,
            exact.copy(id = "other-profile", accountId = "gmail:home", updatedTs = 5),
            exact.copy(id = "multiple", to = exact.to + "bob@example.com", updatedTs = 6),
            exact.copy(id = "cc", cc = listOf("bob@example.com"), updatedTs = 7),
            exact.copy(id = "different-alias", to = listOf("alice@example.com"), updatedTs = 8),
        ), option))
        assertNull(typedEmailDraft(listOf(exact), option.copy(accounts = emptyList())))
    }

    @Test
    fun nameSuggestionUsesShortReadableNamesAndFallsBackForPoorMatches() {
        assertEquals("Alice · Bob", suggestedChatName(listOf(alice, bob), NewChatMode.Group))
        assertEquals("Copy of Cycling", suggestedChatName(listOf(group), NewChatMode.Group))
        val poorName = alice.copy(title = "alice@example.com")
        assertEquals("New Blast", suggestedChatName(listOf(poorName), NewChatMode.Blast))
        val many = (1L..5L).map { alice.copy(id = it) }
        assertEquals("New group", suggestedChatName(many, NewChatMode.Group))
        assertEquals("New group", suggestedChatName(listOf(group), NewChatMode.Group, maxLength = 10))
        val wide = alice.copy(title = "Áéíóúë")
        assertEquals("New group", suggestedChatName(listOf(wide), NewChatMode.Group, maxLength = 10))
    }

    @Test
    fun preferredNetworkKeepsUsableFallbacksAndExplicitPersonOrGroupRoutes() {
        val telegram = BroadcastChannel(9, "telegram")
        val signal = BroadcastChannel(10, "signal")
        val room = BroadcastChannel(11, "whatsapp", kind = "group")
        val anotherRoom = BroadcastChannel(12, "messenger", kind = "group")
        val a = recipient(alice, listOf(telegram, signal), default = 9)
        val b = recipient(bob, listOf(telegram), default = 9)
        val g = recipient(group, listOf(anotherRoom, room), default = 11)
        val other = alice.copy(id = 5, title = "Carol")
        val c = recipient(other, listOf(telegram), default = 9)
        val audience = listOf(a, b, c, g)
        val previous = mapOf(alice.threadId to telegram.pickerKey, bob.threadId to telegram.pickerKey, other.threadId to "c:999")
        val overrides = mapOf(alice.threadId to telegram.pickerKey, group.threadId to room.pickerKey)
        val result = preferredBlastRoutes(audience, previous, "signal")
        assertEquals(listOf("signal", "telegram"), preferredBlastNetworks(audience))
        assertEquals(signal.pickerKey, result[alice.threadId])
        assertEquals(telegram.pickerKey, result[bob.threadId])
        assertNull(result[other.threadId])
        assertNull(result[group.threadId])
        assertEquals(telegram, blastPickerRoute(a, overrides, result))
        assertEquals(signal, blastPickerRoute(a, overrides - alice.threadId, result))
        assertEquals(telegram, blastPickerRoute(c, overrides, result))
        assertNull(blastPickerRoute(g, emptyMap(), result))
        assertEquals(room, blastPickerRoute(g, overrides, result))

        val automatic = preferredBlastRoutes(audience, result, null)
        assertTrue(automatic.isEmpty())
        assertEquals(telegram, blastPickerRoute(a, emptyMap(), automatic))
        assertEquals(room, blastPickerRoute(g, overrides, automatic))
    }

    @Test
    fun quickBlastRequiresOneExactRouteForEveryRecipientOnTheSameNetwork() {
        val existing = BroadcastChannel(9, "signal")
        val newRoute = BroadcastChannel(network = "signal", routeId = "route:fictional:bob")
        val a = recipient(alice, listOf(existing), default = 9)
        val b = recipient(bob, listOf(newRoute), default = 0).copy(routeId = newRoute.routeId)
        val picks = listOf(alice, bob)
        val candidates = BlastCandidates(listOf(a, b))
        assertEquals(listOf(BlastMember(alice.threadId, 9), BlastMember(bob.threadId, routeId = newRoute.routeId)),
            candidates.directBlastMembers(picks))
        assertTrue(candidates.canRouteAudience(picks))
        assertEquals(newRoute, blastPickerRoute(b, emptyMap()))
        assertNull(candidates.copy(recipients = listOf(a)).directBlastMembers(picks))
        assertFalse(candidates.copy(recipients = listOf(a, b.copy(channels = emptyList()))).canRouteAudience(picks))
        assertNull(candidates.copy(recipients = listOf(a, b.copy(channels = listOf(newRoute.copy(network = "whatsapp"))))).directBlastMembers(picks))
        val secondAccount = newRoute.copy(accountId = "signal:alternate", routeId = "route:fictional:alternate")
        val ambiguous = b.copy(channels = listOf(newRoute, secondAccount))
        assertNull(candidates.copy(recipients = listOf(a, ambiguous)).directBlastMembers(picks))
        assertEquals(secondAccount, blastPickerRoute(ambiguous, mapOf(b.threadId to secondAccount.pickerKey)))
    }

    @Test
    fun groupCreationUsesTheExactReviewedIdentitiesAndOriginalAudience() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { method ->
            when (method) {
                "chat.group_options" -> """{"candidates":[{"network":"googlechat","account_id":"googlechat:1","identity_ids":[5,7],"available":true,"group_type":"space"}]}"""
                "chat.create_group" -> """{"id":10}"""
                else -> error(method)
            }
        }
        val picks = listOf(alice, group)
        val options = api.newGroupOptions(picks, "work")
        val route = assertNotNull(options.availableGroupRoutes().singleOrNull())
        assertEquals("space", route.groupType)
        assertTrue(options.copy(unresolvedMembers = 2).availableGroupRoutes().isEmpty())
        assertEquals(listOf("chat.group_options"), calls.map { it.first })
        api.createSelectedGroup(route, "Cycling", picks, "work")
        assertEquals(listOf("chat.group_options", "chat.create_group"), calls.map { it.first })
        val request = calls.last().second
        assertEquals(JsonArray(listOf(JsonPrimitive(1))), request["person_ids"])
        assertEquals(JsonArray(listOf(JsonPrimitive(3))), request["group_ids"])
        assertEquals(JsonArray(listOf(JsonPrimitive(5), JsonPrimitive(7))), request["identity_ids"])
        assertTrue(calls.all { it.second["profile_id"] == JsonPrimitive("work") })
    }

    @Test
    fun phoneGroupForwardsReviewedParticipantsAndKeepsAccountAmbiguity() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { """{"id":10}""" }
        val phones = listOf("+16135550101", "+16135550102")
        val route = NewGroupCandidate("gmessages", accountId = "gmessages:1", available = true, participants = phones)
        val anotherAccount = route.copy(accountId = "gmessages:2")
        assertEquals(route, NewGroupOptions(candidates = listOf(route, anotherAccount.copy(available = false))).availableGroupRoutes().singleOrNull())
        assertNull(NewGroupOptions(candidates = listOf(route, anotherAccount)).availableGroupRoutes().singleOrNull())
        api.createSelectedGroup(route, "Alice and Bob", listOf(alice, bob), "work")
        val request = calls.single().second
        assertEquals(JsonPrimitive("gmessages:1"), request["account_id"])
        assertEquals(JsonArray(phones.map { JsonPrimitive(it) }), request["participants"])
    }

    @Test
    fun anExactExistingGroupPreventsQuickCreateAndOpensItsReviewedRoom() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { method ->
            when (method) {
                "chat.group_options" -> """{"existing_groups":[{"conversation_id":10,"network":"signal","account_id":"signal:work","title":"Cycling","match_key":"reviewed-match","recipients":[{"person_id":1,"name":"Alice","address":"+16135550101","label":"Work"}]}],"candidates":[{"network":"signal","account_id":"signal:work","available":true}]}"""
                "chat.open_group_match" -> """{"conversation_id":10,"title":"Cycling"}"""
                else -> error(method)
            }
        }
        val picks = listOf(alice, group)
        val options = api.newGroupOptions(picks, "work")
        val match = options.availableGroupMatches().single()
        assertEquals("+16135550101", match.recipients.single().address)
        assertNull(options.quickGroupRoute())
        assertNotNull(options.copy(existingGroups = emptyList()).quickGroupRoute())
        assertEquals(10L, api.openSelectedGroupMatch(match, picks, "work").conversationId)
        assertEquals(listOf("chat.group_options", "chat.open_group_match"), calls.map { it.first })
        val request = calls.last().second
        assertEquals(JsonPrimitive(10), request["conversation_id"])
        assertEquals(JsonPrimitive("reviewed-match"), request["match_key"])
        assertEquals(JsonPrimitive("work"), request["profile_id"])
        assertEquals(JsonArray(listOf(JsonPrimitive(1))), request["person_ids"])
        assertEquals(JsonArray(listOf(JsonPrimitive(3))), request["group_ids"])
    }

    @Test
    fun suggestedGroupNameKeepsTheVerifiedOwnNameWithinProviderLimits() {
        val picks = listOf(alice, bob)
        val options = NewGroupOptions(suggestedGroupName = "Carol · Alice · Bob")
        val route = NewGroupCandidate(network = "signal", groupNameMaxLen = 10)
        assertEquals("Carol · Alice · Bob", suggestedGroupName(picks, options, null))
        assertEquals("Carol", suggestedGroupName(picks, options, route))
        assertEquals("Carol · E", suggestedGroupName(picks, options, route.copy(suggestedGroupName = "Carol · E")))
        val wide = options.copy(suggestedGroupName = "Álex · Alice")
        assertEquals("Ál", suggestedGroupName(picks, wide, route.copy(groupNameMaxLen = 3)))
        assertEquals("Alice · Bob", suggestedGroupName(picks, null, null))
    }

    @Test
    fun whatsappSendsTheSelectedRecipientTokenWithoutLegacyIdentityIds() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { """{"id":10}""" }
        val first = NewGroupRecipientIdentity(5, "alice-home", address = "+16135550101")
        val second = NewGroupRecipientIdentity(6, "alice-work", address = "+16135550102")
        val bobOnly = NewGroupRecipientIdentity(7, "bob-default", address = "+16135550103")
        val route = NewGroupCandidate("whatsapp", accountId = "whatsapp:fixture", available = true,
            requiresRecipientChoice = true, recipientOptions = listOf(
                NewGroupRecipientOptions(alice.id, "Alice", listOf(first, second)),
                NewGroupRecipientOptions(bob.id, "Bob", listOf(bobOnly)),
            ))
        assertNull(NewGroupOptions(candidates = listOf(route)).quickGroupRoute())
        assertNull(route.reviewedRecipientChoices(emptyMap()))
        assertNull(route.reviewedRecipientChoices(mapOf(alice.id to "stale")))
        val explicit = mapOf(alice.id to second.recipientKey)
        assertEquals(explicit, route.reviewedRecipientChoices(explicit))
        val alternateSender = route.copy(accountId = "whatsapp:alternate", recipientOptions = listOf(
            NewGroupRecipientOptions(alice.id, "Alice", listOf(first.copy(recipientKey = "other-home"), second.copy(recipientKey = "other-work"))),
            NewGroupRecipientOptions(bob.id, "Bob", listOf(bobOnly)),
        ))
        assertNull(alternateSender.reviewedRecipientChoices(explicit))
        val updated = route.copy(requiresRecipientChoice = false, recipientOptions = listOf(
            NewGroupRecipientOptions(alice.id, "Alice", listOf(first)), NewGroupRecipientOptions(bob.id, "Bob", listOf(bobOnly)),
        ))
        assertNull(updated.reviewedRecipientChoices(explicit))
        assertEquals(listOf(alice.id), updated.recipientsToReview(explicit).map { it.personId })
        assertEquals(mapOf(alice.id to first.recipientKey), updated.reviewedRecipientChoices(mapOf(alice.id to first.recipientKey)))
        api.createSelectedGroup(route, "Carol · Alice · Bob", listOf(alice, bob), "work", explicit)
        val request = calls.single().second
        assertEquals("chat.create_group", calls.single().first)
        assertEquals(JsonPrimitive("whatsapp:fixture"), request["account_id"])
        assertEquals(JsonObject(mapOf(alice.id.toString() to JsonPrimitive(second.recipientKey))), request["recipient_choices"])
        assertNull(request["identity_ids"])
    }

    @Test
    fun blastSaveCarriesTheScopedOpaqueRouteAndReviewRecognizesIt() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) { """{"id":3,"name":"Alice","members":[]}""" }
        val opaque = "route:fictional:alice"
        api.saveBlast(null, "Alice", listOf(BlastMember(alice.threadId, routeId = opaque)), "work")
        val request = calls.single().second
        val member = (request["members"] as JsonArray).single() as JsonObject
        assertEquals(JsonPrimitive("work"), request["profile_id"])
        assertEquals(JsonPrimitive(opaque), member["route_id"])
        assertNull(member["conversation_id"])
        val recipient = recipient(alice, emptyList(), default = 0).copy(text = "Hello", routeId = opaque)
        val review = BlastPreview(reviewId = "review", recipients = listOf(recipient), canSend = true)
        assertTrue(blastReviewCanSend(review))
        assertFalse(blastReviewCanSend(review.copy(recipients = listOf(recipient.copy(routeId = "")))))
        assertFalse(blastReviewCanSend(review.copy(canSend = false)))
    }

    @Test
    fun personalizationUsesReadOnlyExampleModeAndTheThreeInlineButtons() = runTest {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        val api = fakeApi(calls) {
            """{"available_tokens":["greeting_name","network_name"],"example":{"name":"Cycling","text":"Hello everyone"}}"""
        }
        val result = api.blastPersonalization(4, "Hello {greeting_name}")
        assertEquals(BlastExample("Cycling", "Hello everyone"), result.example)
        assertEquals(listOf("greeting_name", "recipient_name", "network_name"), inlineBlastTokens.map { it.first })
        assertEquals("blast.preview", calls.single().first)
        assertEquals(JsonPrimitive(true), calls.single().second["example_only"])
    }

    private fun fakeApi(calls: MutableList<Pair<String, JsonObject>>, reply: (String) -> String): Api =
        Api(object : CoreClient {
            override val events: SharedFlow<JsonObject> = MutableSharedFlow()
            override suspend fun call(method: String, params: JsonObject): JsonElement {
                calls += method to params
                return MostJson.parseToJsonElement(reply(method))
            }
        })

    private fun recipient(pick: ChatPick, channels: List<BroadcastChannel>, default: Long): BroadcastPreviewRecipient =
        BroadcastPreviewRecipient(pick.threadId, kind = if (pick.group) "group" else "person",
            name = pick.title, channels = channels, conversationId = default, eligible = true)
}
