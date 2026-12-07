package io.most.shared

import androidx.compose.ui.graphics.toArgb
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Android notification content: the avatar badge's look (apps.md) and the email layout (email.md "Notifications"). */
class NotificationContentTest {
    @Test
    fun emailMessagesPreservePlainSubjectAndOnlyShowTheNewestBody() {
        val older = EmailNotificationLine("Example Retail", "Your order is confirmed", "The full confirmation")
        val newest = EmailNotificationLine("Example Retail", "Your order has shipped", "The full shipment preview")
        assertEquals("Your order is confirmed", older.messageText(showBody = false))
        assertEquals("Your order has shipped\nThe full shipment preview", newest.messageText(showBody = true))
        assertEquals("Your order has shipped", newest.copy(body = " ").messageText(showBody = true))
    }

    @Test
    fun badgeModeFollowsTheNetworkIconSetting() {
        assertEquals("mono", notificationBadgeMode(colourIcons = false, darkTheme = false))
        assertEquals("mono", notificationBadgeMode(colourIcons = false, darkTheme = true))
        assertEquals("colour", notificationBadgeMode(colourIcons = true, darkTheme = false))
        assertEquals("colour-dark", notificationBadgeMode(colourIcons = true, darkTheme = true))
    }

    @Test
    fun badgeKeyChangesWithTheMode() {
        val colour = notificationBadgeKey("whatsapp", "mxc://example.com/a", "", "colour")
        val mono = notificationBadgeKey("whatsapp", "mxc://example.com/a", "", "mono")
        assertNotEquals(colour, mono)
        assertNotEquals(notificationBadgeKey("whatsapp", "", "Alice", "colour"), notificationBadgeKey("whatsapp", "", "Bob", "colour"))
        assertNotEquals(colour, notificationBadgeKey("telegram", "mxc://example.com/a", "", "colour"))
        assertEquals(colour, notificationBadgeKey("whatsapp", "mxc://example.com/a", "", "colour"))
    }

    @Test
    fun badgeColoursComeFromTheSharedTable() {
        assertNull(notificationBadgeColours("whatsapp", "mono"))
        assertEquals(networkColours("whatsapp"), notificationBadgeColours("whatsapp", "colour"))
        assertEquals(networkColours("telegram"), notificationBadgeColours("telegram", "colour-dark"))
        // The generic glyph keeps the neutral chip in either look.
        assertNull(notificationBadgeColours("somethingelse", "colour"))
    }

    @Test
    fun avatarIsTheSendersPictureElseTheirLetter() {
        // The core's sender picture (photo, else sender logo) comes first.
        assertEquals(NotificationAvatar("mxc://example.com/alice", "Alice"),
            notificationAvatar("mxc://example.com/alice", "Alice", "email_thread", "mxc://example.com/thread", "Lunch"))
        // A one-to-one chat's picture is the other person's.
        assertEquals("mxc://example.com/bob", notificationAvatar("", "Bob", "dm", "mxc://example.com/bob", "Bob").uri)
        // An email thread's or group's picture is never the sender's: the letter avatar instead.
        val noPicture = notificationAvatar("", "Alice", "email_thread", "mxc://example.com/thread", "Lunch")
        assertEquals("", noPicture.uri)
        assertEquals("A", noPicture.letter)
        assertEquals("", notificationAvatar("", "Carol", "group", "mxc://example.com/group", "Team").uri)
        // Without a sender name the title gives the letter.
        assertEquals("L", notificationAvatar("", "", "email_thread", "", "lunch").letter)
        assertEquals("?", avatarLetter("  "))
        assertEquals("B", avatarLetter("(bob)"))
    }

    @Test
    fun letterAvatarTakesTheAppThemeColours() {
        assertEquals(mostColorScheme(false).secondaryContainer.toArgb() to mostColorScheme(false).onBackground.toArgb(), letterAvatarColours(false))
        assertEquals(mostColorScheme(true).secondaryContainer.toArgb() to mostColorScheme(true).onBackground.toArgb(), letterAvatarColours(true))
        assertNotEquals(letterAvatarColours(false), letterAvatarColours(true))
    }

    private fun email(name: String, addr: String, subject: String, text: String, summary: String = "") = Item(
        id = 1, kind = "email", senderName = "fallback", summary = summary,
        payload = buildJsonObject {
            put("subject", subject)
            putJsonObject("from") { put("name", name); put("addr", addr) }
            put("text", text)
        },
    )

    @Test
    fun emailLinePicksSenderSubjectAndBody() {
        val l = emailNotificationLine(email("Alice", "alice@example.com", " Lunch ", "Hi Bob,\n\n\n\nSee you   at noon."))!!
        assertEquals("Alice", l.sender)
        assertEquals("Lunch", l.subject)
        assertEquals("Hi Bob,\n\nSee you at noon.", l.body)
        assertEquals("bob@example.com", emailNotificationLine(email("", "bob@example.com", "", ""))!!.sender)
        assertEquals("(no subject)", emailNotificationLine(email("", "bob@example.com", "", ""))!!.subject)
        assertEquals("Lunch — see you", emailNotificationLine(email("", "bob@example.com", "", "", summary = "Lunch — see you"))!!.body)
        assertNull(emailNotificationLine(Item(id = 2, kind = "message", summary = "hi")))
    }

    @Test
    fun emailBodyIsCutAtAWord() {
        val body = emailNotificationBody("word ".repeat(300), max = 50)
        assertTrue(body.length <= 51, body)
        assertTrue(body.endsWith("word…"), body)
        assertEquals("short", emailNotificationBody("short"))
    }

    @Test
    fun oneEmailShowsSenderSubjectAndBody() {
        val t = emailNotificationText(listOf(EmailNotificationLine("Alice", "Lunch", "See you at noon.")))!!
        assertEquals("Alice", t.title)
        assertEquals("Lunch", t.text)
        assertEquals("Lunch", t.subject)
        assertEquals("See you at noon.", t.body)
        assertTrue(t.lines.isEmpty())
        val replied = emailNotificationText(listOf(EmailNotificationLine("Alice", "Lunch", "See you.")), status = "You: Great")!!
        assertEquals("You: Great", replied.text)
        assertEquals("See you.\n\nYou: Great", replied.body)
        assertNull(emailNotificationText(emptyList()))
    }

    @Test
    fun severalEmailsShowALineEach() {
        val t = emailNotificationText(listOf(
            EmailNotificationLine("Alice", "Plans", "a"),
            EmailNotificationLine("Bob", "Re: Plans", "b"),
            EmailNotificationLine("Alice", "Re: Plans", "c"),
        ))
        assertNotNull(t)
        assertEquals("Alice, Bob", t.title)
        assertEquals("Re: Plans", t.text)
        assertEquals(listOf("Alice — Plans", "Bob — Re: Plans", "Alice — Re: Plans"), t.lines)
    }

    @Test
    fun requestNotificationCarriesTheRequestersPictureAndBadge() {
        val discord = requestNotificationSpec(buildJsonObject {
            put("id", "req:7"); put("kind", "friend"); put("network", "discord"); put("name", "Alice")
            put("avatar", "mxc://most.local/alice"); put("context", "Friend request")
        })
        assertEquals("Alice · ${networkLabel("discord")}", discord.title)
        assertEquals("Friend request", discord.text)
        assertEquals("mxc://most.local/alice", discord.avatar.uri)
        assertEquals("discord", discord.badgeNetwork)
        assertEquals(notificationBadgeKey("discord", "mxc://most.local/alice", "", "colour"), discord.badgeKey("colour", dark = false))

        val instagram = requestNotificationSpec(buildJsonObject {
            put("id", "conv:3"); put("kind", "message"); put("network", "instagram"); put("name", "Bob")
            put("avatar", "mxc://most.local/bob"); put("preview", "hey there"); put("context", "Message request")
        })
        assertEquals("hey there", instagram.text)
        assertEquals("mxc://most.local/bob", instagram.avatar.uri)
        assertEquals("instagram", instagram.badgeNetwork)
        assertNotEquals(discord.badgeKey("colour", false), instagram.badgeKey("colour", false))
    }

    @Test
    fun requestNotificationWithoutAPictureFallsBackToInitials() {
        val linkedin = requestNotificationSpec(buildJsonObject {
            put("id", "conv:9"); put("network", "linkedin"); put("name", "bob example")
        })
        assertEquals("", linkedin.avatar.uri)
        assertEquals("B", linkedin.avatar.letter)
        assertEquals("linkedin", linkedin.badgeNetwork)
        assertEquals("New request", linkedin.text)
        assertNotEquals(linkedin.badgeKey("colour", dark = false), linkedin.badgeKey("colour", dark = true))

        // A picture that is only a web address is not local, so the letter avatar shows.
        val steam = requestNotificationSpec(buildJsonObject {
            put("network", "steam"); put("handle", "alice_example"); put("avatar", "https://avatars.example.com/a.jpg")
        })
        assertEquals("", steam.avatar.uri)
        assertEquals("A", steam.avatar.letter)
        assertEquals("steam", steam.badgeNetwork)

        val nobody = requestNotificationSpec(buildJsonObject { put("network", "telegram") })
        assertEquals("S", nobody.avatar.letter)
        assertTrue(nobody.title.startsWith("Someone · "))
    }
}
