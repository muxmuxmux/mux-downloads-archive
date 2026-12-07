package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs

class EmailParticipantsTest {
    private val me = EmailAddress("Me", "me@example.com")
    private val bob = EmailAddress("Bob", "bob@example.com")
    private val carol = EmailAddress("Carol", "carol@example.org")

    @Test
    fun ownAddressIsHiddenInToAndShownInCcOrBcc() {
        val email = EmailPayload(from = EmailAddress("Alice", "alice@example.com"), to = listOf(me, bob), cc = listOf(carol))
        assertEquals(
            listOf("To" to listOf(bob), "Cc" to listOf(carol)),
            emailHeaderRoleGroups(Item(1), email, emptyList(), listOf("ME@example.com")),
        )
        val copied = email.copy(to = listOf(bob), cc = listOf(me, carol))
        assertEquals(
            listOf("To" to listOf(bob), "Cc" to listOf(me, carol)),
            emailHeaderRoleGroups(Item(1), copied, emptyList(), listOf("me@example.com")),
        )
        // The user's alias as a blind copy on their own sent mail shows under Bcc.
        val alias = EmailAddress("Me", "me.alias@example.com")
        val sent = EmailPayload(from = me, to = listOf(bob))
        assertEquals(
            listOf("To" to listOf(bob), "Bcc" to listOf(alias)),
            emailHeaderRoleGroups(Item(2, fromMe = true), sent, listOf(alias, me), listOf("me@example.com", "me.alias@example.com")),
        )
    }

    @Test
    fun anAddressIsListedOnceInItsFirstRole() {
        val email = EmailPayload(from = EmailAddress("Alice", "alice@example.com"), to = listOf(bob), cc = listOf(bob, carol, EmailAddress(addr = "alice@example.com")))
        assertEquals(
            listOf("To" to listOf(bob), "Cc" to listOf(carol)),
            emailHeaderRoleGroups(Item(1), email, emptyList(), emptyList()),
        )
    }

    @Test
    fun threadBubblesShowTheBaselineOnceThenOnlyChanges() {
        val point = EmailParticipantPoint(changes = listOf(EmailParticipantChange("added", "carol@example.org", "Carol", role = "cc")))
        val scope = EmailThreadScope(7, EmailThreadParticipants(firstItemId = 1, points = mapOf(3L to point)))
        assertEquals(EmailParticipantsShown.Full, emailParticipantsShown(Item(1, conversationId = 7), scope))
        assertEquals(EmailParticipantsShown.Unchanged, emailParticipantsShown(Item(2, conversationId = 7), scope))
        assertEquals(EmailParticipantsShown.Changes(point), emailParticipantsShown(Item(3, conversationId = 7), scope))
        // Outside the thread, such as the person view, every bubble lists its participants.
        assertEquals(EmailParticipantsShown.Full, emailParticipantsShown(Item(3, conversationId = 8), scope))
        assertEquals(EmailParticipantsShown.Full, emailParticipantsShown(Item(3, conversationId = 7), null))
    }

    @Test
    fun changeChipLabels() {
        val contacts = mapOf("bob@example.com" to EmailHeaderContact(5, "Bob Contact"))
        assertEquals(
            listOf("+ Carol (Cc)", "Bob Contact (To) removed", "You: To → Cc", "dave@example.net: To → Bcc"),
            emailChangeLabels(EmailParticipantPoint(changes = listOf(
                EmailParticipantChange("added", "carol@example.org", "Carol", role = "cc"),
                EmailParticipantChange("removed", "Bob@example.com", "Bob", role = "to"),
                EmailParticipantChange("moved", "me@example.com", "Me", self = true, role = "cc", from = "to"),
                EmailParticipantChange("moved", "dave@example.net", role = "bcc", from = "to"),
            )), contacts),
        )
        assertEquals(listOf("Original participants"), emailChangeLabels(EmailParticipantPoint(restored = true)))
    }

    @Test
    fun decodesTheCoreResponseAndRosterText() {
        val json = """{"first_item_id":1,"points":{"3":{"changes":[{"kind":"added","addr":"carol@example.org","name":"Carol","role":"cc"}]}},
            "roster":[{"addr":"alice@example.com","name":"Alice","roles":["from","to"],"baseline":true},
            {"addr":"me@example.com","roles":["cc"],"self":true,"baseline":true},
            {"addr":"carol@example.org","name":"Carol","roles":["cc"],"contact":{"person_id":9,"name":"Carol Contact"}}]}"""
        val decoded = MostJson.decodeFromString(EmailThreadParticipants.serializer(), json)
        assertIs<EmailParticipantsShown.Changes>(emailParticipantsShown(Item(3, conversationId = 2), EmailThreadScope(2, decoded)))
        assertEquals(listOf("Alice", "You", "Carol Contact"), decoded.roster.map(::emailRosterName))
        assertEquals("From · To", emailRosterRoles(decoded.roster[0]))
        assertEquals(9L, decoded.roster[2].contact?.personId)
    }
}

class EmailThreadFacesTest {
    @Test
    fun githubMailShowsTheGitHubMarkAndHeaderFacesReplaceTheEnvelope() {
        val github = AvatarMember(-1, "GitHub", GitHubMarkAvatar)
        val alice = AvatarMember(-2, "alice@example.com")
        assertEquals(EmailThreadFaces.GitHub, emailThreadFaces(listOf(github)))
        assertEquals(EmailThreadFaces.People(listOf(alice)), emailThreadFaces(listOf(github, alice)))
        assertEquals(EmailThreadFaces.Mail, emailThreadFaces(emptyList()))
    }
}
