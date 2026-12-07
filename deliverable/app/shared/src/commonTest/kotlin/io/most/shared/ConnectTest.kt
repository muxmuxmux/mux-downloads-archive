package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ConnectTest {
    private val self = SelfCodes(
        name = "Matus Faro",
        phones = listOf("+15145550100"),
        emails = listOf("me@example.com"),
        accounts = listOf(
            SelfAccount("whatsapp", "whatsapp:15145550100", nativeId = "15145550100", phone = "+15145550100"),
            SelfAccount("telegram", "telegram:42", nativeId = "42", username = "matusf", phone = "+421900123456"),
            SelfAccount("signal", "signal:u", nativeId = "uuid", phone = "+15145550100"),
            SelfAccount("messenger", "messenger:1", nativeId = "100004"),
            SelfAccount("linkedin", "linkedin:a", nativeId = "ACoAAB1", username = "alice-example"),
            SelfAccount("linkedin", "linkedin:b", nativeId = "ACoAAB2"),
            SelfAccount("discord", "discord:9", nativeId = "80351110224678912"),
            SelfAccount("slack", "slack:T1-U1", nativeId = "T1-U1"),
            SelfAccount("gmail", "gmail:me", nativeId = "me@example.com", email = "me@example.com"),
            SelfAccount("github", "github:matus", nativeId = "matus", username = "matus"),
            SelfAccount("reddit", "reddit:t2", nativeId = "t2_x", username = "matusf"),
            SelfAccount("instagram", "instagram:1", nativeId = "1", username = "matus.ig"),
            SelfAccount("x", "x:1", nativeId = "12345"),
        ),
        bitchatVerify = "bitchat://verify?v=1&noise=aa&sig=bb",
    )

    @Test
    fun selfCodesPerNetwork() {
        val codes = selfQrCodes(self)
        val by = codes.associate { it.network to it.content }
        assertEquals("whatsapp", codes.first().network, "the first network code comes first; there is no all-in-one code")
        assertTrue(codes.none { it.content.startsWith("BEGIN:VCARD") })
        assertEquals("https://wa.me/15145550100", by["whatsapp"])
        assertEquals("https://t.me/matusf", by["telegram"])
        assertEquals("https://signal.me/#p/+15145550100", by["signal"])
        assertEquals("https://www.messenger.com/t/100004", by["messenger"])
        assertEquals("https://www.linkedin.com/in/alice-example?fromQR=1", by["linkedin"])
        assertEquals(1, codes.count { it.network == "linkedin" }, "a LinkedIn account without its public slug has no code")
        assertEquals("https://discord.com/users/80351110224678912", by["discord"])
        assertEquals("https://github.com/matus", by["github"])
        assertEquals("https://www.reddit.com/user/matusf", by["reddit"])
        assertEquals("https://www.instagram.com/matus.ig", by["instagram"])
        assertEquals("https://x.com/intent/user?user_id=12345", by["x"])
        assertEquals("bitchat://verify?v=1&noise=aa&sig=bb", by["bitchat"])
        assertNull(by["slack"], "Slack has no code")
        assertNull(by["gmail"], "email is its own chip")
        assertEquals(listOf("tel:+15145550100", "tel:+421900123456"), codes.filter { it.network == "phone" }.map { it.content })
        assertEquals(listOf("mailto:me@example.com"), codes.filter { it.network == "email" }.map { it.content })
        assertEquals("@matusf", codes.first { it.network == "telegram" }.handle)
        assertEquals("Telegram", codes.first { it.network == "telegram" }.label)
    }

    @Test
    fun telegramWithoutUsernameUsesThePhoneLink() {
        val codes = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount("telegram", "t:1", nativeId = "1", phone = "+421 900 123 456"))))
        assertEquals("https://t.me/+421900123456", codes.first { it.network == "telegram" }.content)
    }

    @Test
    fun onlyNetworksWithAnIdentifier() {
        val codes = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount("signal", "s:1", nativeId = "uuid"), SelfAccount("slack", "sl:1", nativeId = "U1"))))
        assertTrue(codes.isEmpty(), "no usable identifier, no chips: $codes")
    }

    @Test
    fun scannedVCardUnescapes() {
        val v = "BEGIN:VCARD\r\nVERSION:3.0\r\nN:;Ann\\; B\\, C;;;\r\nFN:Ann\\; B\\, C\r\nEND:VCARD"
        assertEquals("Ann; B, C", parseVCard(v).name)
    }

    @Test
    fun personCodes() {
        val p = PersonDetail(
            id = 7, displayName = "Nadja Bell",
            identities = listOf(
                IdentityInfo(1, "whatsapp", "15145550199", phones = listOf("+15145550199")),
                IdentityInfo(2, "whatsapp", "lid-123"),
                IdentityInfo(3, "telegram", "777", username = "nadjab"),
                IdentityInfo(4, "androidcontacts", "device/1", emails = listOf("Nadja@Example.com"), phones = listOf("+15145550199")),
                IdentityInfo(5, "bitchat", "abcd"),
            ),
        )
        val codes = personQrCodes(p)
        val by = codes.associate { it.network to it.content }
        assertEquals("https://wa.me/15145550199", by["whatsapp"])
        assertEquals("https://t.me/nadjab", by["telegram"])
        assertNull(by["bitchat"], "only the device signs its own Bitchat code")
        assertEquals("mailto:nadja@example.com", by["email"])
        assertEquals("tel:+15145550199", by["phone"])
        assertTrue(codes.none { it.content.startsWith("BEGIN:VCARD") })
        assertEquals(1, codes.count { it.network == "whatsapp" })
    }

    @Test
    fun signalUsesItsOwnUsernameLinkWhenThereIsOne() {
        val withLink = selfQrCodes(SelfCodes(accounts = listOf(
            SelfAccount("signal", "s:1", nativeId = "uuid", phone = "+15145550100", username = "alice.01", link = "https://signal.me/#eu/abc"))))
        assertEquals("https://signal.me/#eu/abc", withLink.first { it.network == "signal" }.content)
        assertNull(codeCaption(withLink.first { it.network == "signal" }, own = true))
        val byNumber = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount("signal", "s:1", nativeId = "uuid", phone = "+15145550100"))))
        assertEquals("Works if your number is findable on Signal", codeCaption(byNumber.first { it.network == "signal" }, own = true))
    }

    @Test
    fun captionsSayWhenACodeIsLimited() {
        val codes = selfQrCodes(self).associateBy { it.network }
        assertNull(codeCaption(codes.getValue("whatsapp"), own = true))
        assertNull(codeCaption(codes.getValue("telegram"), own = true), "a username link opens the chat")
        for (n in listOf("linkedin", "instagram", "x", "discord", "github", "reddit")) {
            assertNull(codeCaption(codes.getValue(n), own = true), "a profile link carries no caption: $n")
            assertNull(codeCaption(codes.getValue(n), own = false), "a profile link carries no caption: $n")
        }
        assertEquals("Scan with Bitchat to verify", codeCaption(codes.getValue("bitchat"), own = true))
        val tgPhone = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount("telegram", "t:1", nativeId = "1", phone = "+15145550100")))).first()
        assertEquals("Works if they can find you by phone number", codeCaption(tgPhone, own = true))
    }

    @Test
    fun shareTextCarriesTheLink() {
        val codes = selfQrCodes(self).associateBy { it.network }
        assertEquals("Add me on WhatsApp: https://wa.me/15145550100", shareText(codes.getValue("whatsapp"), "Alice Example", own = true))
        assertEquals("Alice Example on Telegram: https://t.me/matusf", shareText(codes.getValue("telegram"), "Alice Example", own = false))
        assertEquals("Verify me on Bitchat: bitchat://verify?v=1&noise=aa&sig=bb", shareText(codes.getValue("bitchat"), "", own = true))
        assertEquals("My email: me@example.com", shareText(codes.getValue("email"), "", own = true))
        assertEquals("me@example.com", copyValue(codes.getValue("email")))
        assertEquals("https://wa.me/15145550100", copyValue(codes.getValue("whatsapp")))
        assertEquals("Share", shareLabel(codes.getValue("whatsapp"), "Alice Example", own = true))
        assertEquals("Share Alice's WhatsApp", shareLabel(codes.getValue("whatsapp"), "Alice Example", own = false))
        assertEquals("Copy number", copyLabel(codes.getValue("phone")))
    }

    @Test
    fun chipsZigZagInRowsOfAtMostThree() {
        // 15 chips, 100 wide, on a wide window: five rows of three.
        assertEquals(List(5) { r -> listOf(3 * r, 3 * r + 1, 3 * r + 2) }, waveRows(List(15) { 100 }, 2000, 8, 3))
        // A narrow phone: only two fit a row.
        assertEquals(listOf(listOf(0, 1), listOf(2, 3), listOf(4)), waveRows(List(5) { 100 }, 210, 8, 3))
        // A chip wider than the row still gets a row of its own.
        assertEquals(listOf(listOf(0), listOf(1), listOf(2)), waveRows(listOf(50, 400, 50), 300, 8, 3))
        assertEquals(listOf(listOf(0)), waveRows(listOf(100), 300, 8, 3))
        assertEquals(emptyList(), waveRows(emptyList(), 300, 8, 3))
        // Left, centre, right, centre, left; a single row is centred.
        assertEquals(listOf(0f, 0.5f, 1f, 0.5f, 0f), List(5) { waveBias(it, 5) })
        assertEquals(0.5f, waveBias(0, 1))
    }

    private fun scan(s: String) = parseScan(s)

    @Test
    fun whatsappLinks() {
        scan("https://wa.me/15145550199").let { assertEquals("whatsapp", it.network); assertEquals(listOf("+15145550199"), it.phones) }
        scan("wa.me/15145550199").let { assertEquals(listOf("+15145550199"), it.phones) }
        scan("https://api.whatsapp.com/send?phone=15145550199&text=hi").let { assertEquals(listOf("+15145550199"), it.phones); assertEquals(ScanKind.Profile, it.kind) }
        scan("https://wa.me/message/ABCDEF").let { assertEquals(ScanKind.Link, it.kind); assertEquals("whatsapp", it.network) }
    }

    @Test
    fun telegramLinks() {
        scan("https://t.me/nadjab").let { assertEquals("telegram", it.network); assertEquals("nadjab", it.username); assertEquals("@nadjab", it.title) }
        scan("https://t.me/+421900123456").let { assertEquals(listOf("+421900123456"), it.phones) }
        scan("https://t.me/+AbCdEf123").let { assertEquals(ScanKind.Invite, it.kind) }
        scan("https://t.me/joinchat/AbC").let { assertEquals(ScanKind.Invite, it.kind) }
        scan("tg://resolve?domain=nadjab").let { assertEquals("nadjab", it.username) }
        scan("tg://resolve?phone=421900123456").let { assertEquals(listOf("+421900123456"), it.phones) }
    }

    @Test
    fun signalLinks() {
        scan("https://signal.me/#p/+15145550199").let { assertEquals("signal", it.network); assertEquals(listOf("+15145550199"), it.phones) }
        scan("https://signal.me/#eu/abcDEF").let { assertEquals("signal", it.network); assertTrue(it.phones.isEmpty()) }
    }

    @Test
    fun profileLinks() {
        scan("https://www.linkedin.com/in/nadja-bell/").let { assertEquals("linkedin", it.network); assertEquals("nadja-bell", it.username) }
        scan("https://www.linkedin.com/in/ACoAAB1").let { assertEquals("ACoAAB1", it.nativeId) }
        scan("https://www.linkedin.com/in/alice-example?fromQR=1").let { assertEquals("alice-example", it.username) }
        scan("https://www.instagram.com/nadja.b/").let { assertEquals("instagram", it.network); assertEquals("nadja.b", it.username) }
        scan("https://www.instagram.com/p/xyz/").let { assertEquals(ScanKind.Link, it.kind) }
        scan("https://x.com/nadjab").let { assertEquals("x", it.network); assertEquals("nadjab", it.username) }
        scan("https://twitter.com/nadjab?s=20").let { assertEquals("x", it.network); assertEquals("nadjab", it.username) }
        scan("https://x.com/i/user/12345").let { assertEquals("12345", it.nativeId) }
        scan("https://x.com/intent/user?user_id=12345").let { assertEquals("x", it.network); assertEquals("12345", it.nativeId) }
        scan("https://discord.com/users/80351110224678912").let { assertEquals("discord", it.network); assertEquals("80351110224678912", it.nativeId) }
        scan("https://discord.gg/abc").let { assertEquals(ScanKind.Invite, it.kind); assertEquals("Discord invite", it.networkName) }
        scan("https://discord.com/invite/abc").let { assertEquals(ScanKind.Invite, it.kind) }
        scan("https://www.facebook.com/profile.php?id=100004").let { assertEquals("messenger", it.network); assertEquals("100004", it.nativeId) }
        scan("https://m.me/100004").let { assertEquals("100004", it.nativeId) }
        scan("https://github.com/matus").let { assertEquals("github", it.network); assertEquals("matus", it.username) }
        scan("https://github.com/matus/most").let { assertEquals(ScanKind.Link, it.kind) }
        scan("https://www.reddit.com/user/matusf").let { assertEquals("reddit", it.network); assertEquals("matusf", it.username) }
        // A profile link is kept as the card's URL.
        assertEquals(listOf("https://x.com/nadjab"), scan("https://x.com/nadjab").urls)
    }

    @Test
    fun matrixCodesAndScans() {
        val own = selfQrCodes(SelfCodes(accounts = listOf(
            SelfAccount("matrix", "matrix:@alice:example.org", nativeId = "@alice:example.org", username = "alice:example.org"),
        )))
        assertEquals(listOf("https://matrix.to/#/@alice:example.org"), own.map { it.content })
        assertEquals("@alice:example.org", own.single().handle)
        assertEquals("Matrix", own.single().label)
        assertNull(profileLink("matrix", "", "", "not a matrix id"))
        scan("https://matrix.to/#/@bob:example.org").let {
            assertEquals(ScanKind.Profile, it.kind); assertEquals("matrix", it.network); assertEquals("@bob:example.org", it.nativeId)
            assertEquals("@bob:example.org", it.title); assertTrue(it.savable)
        }
        scan("matrix.to/#/%40bob%3Aexample.org").let { assertEquals("@bob:example.org", it.nativeId) }
        scan("matrix:u/bob:example.org?action=chat").let { assertEquals("matrix", it.network); assertEquals("@bob:example.org", it.nativeId) }
        scan("https://matrix.to/#/#lounge:example.org").let { assertEquals(ScanKind.Invite, it.kind); assertEquals("Matrix invite", it.networkName) }
        scan("matrix:r/lounge:example.org").let { assertEquals(ScanKind.Invite, it.kind) }
        // Matrix starts no chats from most (matrix.md "Conversations"), so a Matrix code offers no Message on.
        val caps = listOf(NetworkChatCaps("matrix", accountId = "matrix:1", startChat = false))
        assertTrue(messageTargets(scan("https://matrix.to/#/@bob:example.org"), caps).isEmpty())
    }

    @Test
    fun xmppCodesScanBack() {
        scan("xmpp:Alice@Example.org?message").let {
            assertEquals(ScanKind.Profile, it.kind); assertEquals("xmpp", it.network)
            assertEquals("alice@example.org", it.nativeId); assertEquals("alice@example.org", it.title); assertTrue(it.savable)
        }
        assertEquals(ScanKind.Text, scan("xmpp:not-an-address").kind)
    }

    @Test
    fun mailTelSms() {
        scan("mailto:Nadja@Example.com?subject=hi").let { assertEquals("email", it.network); assertEquals(listOf("nadja@example.com"), it.emails) }
        scan("tel:+1-514-555-0199").let { assertEquals("phone", it.network); assertEquals(listOf("+15145550199"), it.phones) }
        scan("sms:+15145550199?body=hi").let { assertEquals(listOf("+15145550199"), it.phones) }
        scan("SMSTO:+15145550199:hello").let { assertEquals(listOf("+15145550199"), it.phones) }
        scan("+1 514 555 0199").let { assertEquals("phone", it.network) }
        scan("nadja@example.com").let { assertEquals(listOf("nadja@example.com"), it.emails) }
    }

    @Test
    fun vCardVersions() {
        val v21 = "BEGIN:VCARD\nVERSION:2.1\nN:Bell;Nadja\nTEL;CELL:+15145550199\nEMAIL;INTERNET:nadja@example.com\nEND:VCARD"
        parseScan(v21).let { assertEquals("Nadja Bell", it.name); assertEquals(listOf("+15145550199"), it.phones); assertEquals(listOf("nadja@example.com"), it.emails) }
        val v4 = "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:Nadja\r\n  Bell\r\nTEL;VALUE=uri;TYPE=cell:tel:+15145550199\r\nitem1.URL:https://x.com/nadjab\r\nEND:VCARD"
        parseScan(v4).let {
            assertEquals("Nadja Bell", it.name)
            assertEquals(listOf("+15145550199"), it.phones)
            assertEquals(listOf("https://x.com/nadjab"), it.urls)
            assertTrue(it.savable)
        }
    }

    @Test
    fun meCard() {
        val m = parseScan("MECARD:N:Bell,Nadja;TEL:+15145550199;EMAIL:nadja@example.com;URL:https://t.me/nadjab;NOTE:a\\;b;;")
        assertEquals(ScanKind.Contact, m.kind)
        assertEquals("Nadja Bell", m.name)
        assertEquals(listOf("+15145550199"), m.phones)
        assertEquals(listOf("nadja@example.com"), m.emails)
        assertEquals(listOf("https://t.me/nadjab"), m.urls)
    }

    @Test
    fun bitchatGenericAndText() {
        scan("bitchat://verify?v=1&noise=aa&sign=bb&nick=Matus%20F&ts=1&nonce=n&sig=cc").let {
            assertEquals(ScanKind.Bitchat, it.kind); assertEquals("bitchat", it.network); assertEquals("Matus F", it.name)
        }
        scan("https://example.com/page?x=1").let { assertEquals(ScanKind.Link, it.kind); assertEquals("https://example.com/page?x=1", it.link) }
        scan("WIFI:S:home;T:WPA;P:secret;;").let { assertEquals(ScanKind.Text, it.kind); assertFalse(it.savable) }
    }

    @Test
    fun messageTargetsOnlyWhereChatsCanStart() {
        val caps = listOf(
            NetworkChatCaps("whatsapp", accountId = "whatsapp:1", startChat = true),
            NetworkChatCaps("telegram", accountId = "telegram:1", startChat = true),
            NetworkChatCaps("signal", accountId = "signal:1", startChat = false),
            NetworkChatCaps("discord", accountId = "discord:1", startChat = true),
        )
        assertEquals(listOf(MessageTarget("telegram", "telegram:1", identifier = "@nadjab")), messageTargets(scan("https://t.me/nadjab"), caps))
        assertEquals(listOf(MessageTarget("discord", "discord:1", nativeId = "42")), messageTargets(scan("https://discord.com/users/42"), caps))
        assertTrue(messageTargets(scan("https://signal.me/#p/+15145550199"), caps).isEmpty(), "Signal can't start chats here")
        assertEquals(listOf("whatsapp", "telegram"), messageTargets(scan("tel:+15145550199"), caps).map { it.network })
        assertTrue(messageTargets(scan("https://discord.gg/abc"), caps).isEmpty())
        assertTrue(messageTargets(scan("https://www.linkedin.com/in/nadja-bell"), caps).isEmpty())
    }

    @Test
    fun googleChatCodeIsTheAccountEmail() {
        val codes = selfQrCodes(SelfCodes(accounts = listOf(
            SelfAccount("googlechat", "googlechat:1001", nativeId = "1001", email = "Alice@Example.com"))))
        val gc = codes.first { it.network == "googlechat" }
        assertEquals("alice@example.com", gc.content, "the bare address: Google Chat has no link to a person")
        assertEquals("alice@example.com", gc.handle)
        assertEquals("Google Chat", gc.label)
        assertEquals("", gc.note)
        assertEquals("mailto:alice@example.com", codes.first { it.network == "email" }.content, "the email chip stays its own code")
        assertEquals("Start a chat with me in Google Chat", codeCaption(gc, own = true))
        assertEquals("Start a chat with them in Google Chat", codeCaption(gc, own = false))
        assertEquals("Start a chat with me in Google Chat: alice@example.com", shareText(gc, "Alice Example", own = true))
        assertEquals("Start a chat with Alice Example in Google Chat: alice@example.com", shareText(gc, "Alice Example", own = false))
        assertEquals("alice@example.com", copyValue(gc))
        assertEquals("Copy address", copyLabel(gc))
        // Scanned back, the code is an email that offers Message on Google Chat.
        assertEquals("email", scan(gc.content).network)
    }

    @Test
    fun googleChatIsListedWithoutAnAddress() {
        val codes = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount("googlechat", "googlechat:1001", nativeId = "1001"))))
        val gc = codes.single { it.network == "googlechat" }
        assertEquals("", gc.content, "no code without the address")
        assertEquals(GoogleChatNoAddress, gc.note)
        assertNull(codeCaption(gc, own = true))
    }

    @Test
    fun contactsGoogleChatCode() {
        val p = PersonDetail(id = 8, displayName = "Bob Example", identities = listOf(
            IdentityInfo(1, "googlechat", "2002", emails = listOf("bob@example.com"))))
        assertEquals("bob@example.com", personQrCodes(p).first { it.network == "googlechat" }.content)
        val noEmail = PersonDetail(id = 9, displayName = "Bob", identities = listOf(IdentityInfo(1, "googlechat", "2002")))
        assertTrue(personQrCodes(noEmail).none { it.network == "googlechat" }, "a contact's identity without an email has no code")
    }

    @Test
    fun emailsOfferMessageOnGoogleChat() {
        val caps = listOf(
            NetworkChatCaps("googlechat", accountId = "googlechat:1001", startChat = true),
            NetworkChatCaps("whatsapp", accountId = "whatsapp:1", startChat = true),
        )
        val target = MessageTarget("googlechat", "googlechat:1001", identifier = "bob@example.com")
        assertEquals(listOf(target), messageTargets(scan("mailto:Bob@Example.com"), caps))
        assertEquals(listOf(target), messageTargets(scan("bob@example.com"), caps), "a bare address, as a Google Chat code holds")
        val card = "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Bob\r\nTEL:+16135550123\r\nEMAIL:bob@example.com\r\nEND:VCARD"
        assertEquals(listOf("whatsapp", "googlechat"), messageTargets(scan(card), caps).map { it.network })
        val cannot = listOf(NetworkChatCaps("googlechat", accountId = "googlechat:1001", startChat = false))
        assertTrue(messageTargets(scan("mailto:bob@example.com"), cannot).isEmpty(), "only where the connector starts chats")
        assertTrue(messageTargets(scan("mailto:bob@example.com"), emptyList()).isEmpty(), "only with a logged-in account")
    }

    /**
     * Each network's code is an https link on a host whose app-link files claim it for the
     * network's app on iPhone and Android (views.md "Which apps open the codes"), never an app
     * scheme, and never m.me, which Apple's CDN has no association file for.
     */
    @Test
    fun networkCodesAreAppClaimedHttpsLinks() {
        val expected = mapOf(
            "whatsapp" to (listOf("+16135550101", "", "16135550101") to "https://wa.me/16135550101"),
            "telegram" to (listOf("", "alice_example", "42") to "https://t.me/alice_example"),
            "signal" to (listOf("+16135550101", "", "uuid") to "https://signal.me/#p/+16135550101"),
            "messenger" to (listOf("", "alice.example", "100004") to "https://www.messenger.com/t/100004"),
            "instagram" to (listOf("", "alice.example", "1") to "https://www.instagram.com/alice.example"),
            "x" to (listOf("", "alice_example", "12345") to "https://x.com/alice_example"),
            "linkedin" to (listOf("", "alice-example", "ACoAAB1") to "https://www.linkedin.com/in/alice-example?fromQR=1"),
            "discord" to (listOf("", "", "80351110224678912") to "https://discord.com/users/80351110224678912"),
            "reddit" to (listOf("", "alice_example", "t2_x") to "https://www.reddit.com/user/alice_example"),
            "github" to (listOf("", "alice-example", "1") to "https://github.com/alice-example"),
            "matrix" to (listOf("", "", "@alice:example.org") to "https://matrix.to/#/@alice:example.org"),
        )
        for ((network, sample) in expected) {
            val (fields, link) = sample
            val code = profileLink(network, fields[0], fields[1], fields[2])
            assertEquals(link, code, network)
            assertTrue(code!!.startsWith("https://"), network)
            assertFalse(code.startsWith("https://m.me/"), network)
            // The scanner reads the code back as the same network.
            assertEquals(network, parseScan(code).network, network)
        }
        // Without a numeric ID, Messenger's code uses the username on the same claimed path.
        assertEquals("https://www.messenger.com/t/alice.example", profileLink("messenger", "", "alice.example", ""))
        assertNull(profileLink("messenger", "", "", "not-numeric"))
        parseScan("https://www.messenger.com/t/100004").let { assertEquals("messenger", it.network); assertEquals("100004", it.nativeId) }
    }

    /** Every format Connect's scanner and NFC reads recognise (views.md "Connect", "Scanning"). */
    @Test
    fun scannerReadsEveryProfileFormat() {
        data class Want(val network: String, val username: String = "", val nativeId: String = "", val phone: String = "")
        val cases = mapOf(
            "https://www.linkedin.com/in/alice-example?fromQR=1" to Want("linkedin", username = "alice-example"),
            "https://wa.me/16135550101" to Want("whatsapp", phone = "+16135550101"),
            "https://t.me/alice_example" to Want("telegram", username = "alice_example"),
            "https://t.me/+16135550101" to Want("telegram", phone = "+16135550101"),
            "https://signal.me/#p/+16135550101" to Want("signal", phone = "+16135550101"),
            "https://m.me/alice.example" to Want("messenger", username = "alice.example"),
            "https://m.me/100004" to Want("messenger", nativeId = "100004"),
            "https://www.messenger.com/t/100004" to Want("messenger", nativeId = "100004"),
            "https://www.facebook.com/alice.example" to Want("messenger", username = "alice.example"),
            "https://www.facebook.com/profile.php?id=100004" to Want("messenger", nativeId = "100004"),
            "https://www.instagram.com/alice.example" to Want("instagram", username = "alice.example"),
            "https://x.com/alice_example" to Want("x", username = "alice_example"),
            "https://twitter.com/alice_example" to Want("x", username = "alice_example"),
            "https://discord.com/users/80351110224678912" to Want("discord", nativeId = "80351110224678912"),
            "https://github.com/alice-example" to Want("github", username = "alice-example"),
            "https://www.reddit.com/u/alice_example" to Want("reddit", username = "alice_example"),
            "https://www.reddit.com/user/alice_example" to Want("reddit", username = "alice_example"),
            "https://matrix.to/#/@alice:example.org" to Want("matrix", nativeId = "@alice:example.org"),
        )
        for ((raw, want) in cases) {
            val s = parseScan(raw)
            assertEquals(ScanKind.Profile, s.kind, raw)
            assertEquals(want.network, s.network, raw)
            if (want.username.isNotEmpty()) assertEquals(want.username, s.username, raw)
            if (want.nativeId.isNotEmpty()) assertEquals(want.nativeId, s.nativeId, raw)
            if (want.phone.isNotEmpty()) assertEquals(listOf(want.phone), s.phones, raw)
        }
        parseScan("xmpp:alice@example.org").let { assertEquals("xmpp", it.network) }
        parseScan("tel:+16135550101").let { assertEquals(listOf("+16135550101"), it.phones) }
        parseScan("mailto:alice@example.com").let { assertEquals(listOf("alice@example.com"), it.emails) }
        parseScan("BEGIN:VCARD\nVERSION:4.0\nFN:Alice Example\nTEL:+16135550101\nEMAIL:alice@example.com\nURL:https://www.linkedin.com/in/alice-example\nEND:VCARD").let {
            assertEquals(ScanKind.Contact, it.kind)
            assertEquals("Alice Example", it.name)
            assertEquals(listOf("+16135550101"), it.phones)
            assertEquals(listOf("alice@example.com"), it.emails)
            assertTrue(it.urls.contains("https://www.linkedin.com/in/alice-example"))
        }
        parseScan("MECARD:N:Example,Bob;TEL:+16135550102;EMAIL:bob@example.com;;").let {
            assertEquals(ScanKind.Contact, it.kind)
            assertEquals(listOf("+16135550102"), it.phones)
            assertEquals(listOf("bob@example.com"), it.emails)
        }
        parseScan("https://example.com/menu").let { assertEquals(ScanKind.Link, it.kind); assertEquals("https://example.com/menu", it.link) }
    }

    @Test
    fun openProfileOnlyWhereTheNetworkCanIdentifyThem() {
        val caps = listOf("discord", "messenger", "x", "linkedin", "telegram", "whatsapp", "signal", "instagram", "github")
            .map { NetworkChatCaps(it, accountId = "$it:1", startChat = true) }
        fun target(raw: String) = openProfileTarget(parseScan(raw), caps)
        assertEquals(MessageTarget("discord", "discord:1", nativeId = "80351110224678912"), target("https://discord.com/users/80351110224678912"))
        assertEquals(MessageTarget("messenger", "messenger:1", nativeId = "100004"), target("https://www.messenger.com/t/100004"))
        assertEquals(MessageTarget("x", "x:1", nativeId = "12345"), target("https://x.com/intent/user?user_id=12345"))
        assertEquals(MessageTarget("x", "x:1", identifier = "@alice_example"), target("https://x.com/alice_example"))
        assertEquals(MessageTarget("telegram", "telegram:1", identifier = "@alice_example"), target("https://t.me/alice_example"))
        assertEquals(MessageTarget("telegram", "telegram:1", identifier = "+16135550101"), target("https://t.me/+16135550101"))
        assertEquals(MessageTarget("whatsapp", "whatsapp:1", identifier = "+16135550101"), target("https://wa.me/16135550101"))
        assertEquals(MessageTarget("signal", "signal:1", identifier = "+16135550101"), target("https://signal.me/#p/+16135550101"))
        // A slug or username no lookup resolves has no Open profile.
        assertNull(target("https://www.linkedin.com/in/alice-example"))
        assertNull(target("https://www.instagram.com/alice.example"))
        assertNull(target("https://github.com/alice-example"))
        assertNull(target("https://m.me/alice.example"))
        // Nor does a network with no logged-in account, a contact card or a plain link.
        assertNull(openProfileTarget(parseScan("https://discord.com/users/80351110224678912"), emptyList()))
        assertNull(target("tel:+16135550101"))
        assertNull(target("https://example.com/menu"))
    }

    @Test
    fun oneMatchOpensTheProfileOnce() {
        val s = parseScan("https://www.linkedin.com/in/alice-example")
        val one = ConnectMatch(listOf(PersonSummary(7)))
        assertTrue(opensProfileDirectly(s, one, lastOpened = null))
        assertFalse(opensProfileDirectly(s, one, lastOpened = s.raw))
        assertFalse(opensProfileDirectly(s, ConnectMatch(listOf(PersonSummary(7), PersonSummary(8))), null))
        assertFalse(opensProfileDirectly(s, ConnectMatch(), null))
        val bitchat = parseScan("bitchat://verify?v=1&noise=aa&sig=bb")
        assertFalse(opensProfileDirectly(bitchat, one, null))
    }
}
