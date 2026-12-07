package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * Every network's row in NetworkSpecs against the app's per-network tables (networks.md). A network
 * added to NetworkSpecs and forgotten in a table fails here; so does a table that supports a feature
 * the row says No to. The core's own test (networks/specs_test.go) checks the IDs against the core's.
 */
class NetworkSpecsTest {
    private fun yes(f: (NetworkSpec) -> Feature): Set<String> = NetworkSpecs.filter { f(it).supported }.map { it.id }.toSet()

    @Test
    fun everyNetworkAndAccountSourceHasAMonochromeMark() {
        val sources = listOf(
            "androidcontacts", "maccontacts", "qrcontacts", "androidcalendar", "maccalendar",
            "gcal", "tracking", "email", "smtp", "emailsig", "marketplace", "fbexport", "igexport",
        )
        for (id in NetworkSpecs.map { it.id } + sources) {
            assertNotEquals(Glyphs.Generic, networkGlyph(id), "$id has no monochrome icon")
        }
    }

    @Test
    fun muxAiUsesTheMuxMarkAndBrandColour() {
        assertEquals(MuxNetworkMark, networkGlyph(MuxAINetwork))
        assertEquals(MuxTeal, networkSpec(MuxAINetwork)?.colour)
        assertEquals(MuxTeal, networkColours(MuxAINetwork)?.background)
    }

    @Test
    fun idsAreUniqueAndReasonsAreGiven() {
        assertEquals(NetworkSpecs.size, NetworkSpecsById.size, "a network is listed twice")
        for (s in NetworkSpecs) {
            for ((name, f) in listOf("connectCode" to s.connectCode, "connectScan" to s.connectScan, "callApp" to s.callApp, "liveLocation" to s.liveLocation)) {
                when (f) {
                    is Feature.Yes -> assertTrue(f.how.isNotBlank(), "${s.id}.$name says Yes without how")
                    is Feature.No -> assertTrue(f.reason.isNotBlank(), "${s.id}.$name says No without a reason")
                }
            }
        }
    }

    @Test
    fun everyNetworkDeclaresPresence() {
        for (s in NetworkSpecs) {
            val reason = when (val p = s.presence) {
                is Presence.Passive -> p.how
                is Presence.RequiresOwnBroadcast -> p.how
                is Presence.No -> p.reason
            }
            assertTrue(reason.isNotBlank(), "${s.id}.presence has no reason")
            // Only a network that needs your broadcast to receive presence sends yours (safety.md).
            assertEquals(s.presence is Presence.RequiresOwnBroadcast, s.presenceBroadcast.supported, s.id)
        }
        // WhatsApp in the foreground; XMPP as session availability (safety.md "Incognito and presence").
        assertEquals(setOf("whatsapp", "xmpp"), yes { it.presenceBroadcast })
    }

    @Test
    fun incomingCallsRingWhereAConnectorSurfacesARingingCall() {
        // chat-networks.md "Incoming calls"; TestAppIncomingCallsFollowTheCore checks the core agrees.
        for (s in NetworkSpecs) {
            val why = when (val f = s.incomingCalls) {
                is Feature.Yes -> f.how
                is Feature.No -> f.reason
            }
            assertTrue(why.isNotBlank(), "${s.id}.incomingCalls says neither how nor why not")
        }
        assertEquals(setOf("whatsapp", "telegram", "signal", "matrix", "discord"), yes { it.incomingCalls })
    }

    @Test
    fun everyNetworkHasItsNameColourMarkAndRailGroup() {
        for (s in NetworkSpecs) {
            assertEquals(s.label, networkLabel(s.id), s.id)
            assertEquals(s.colour, networkColor(s.id), s.id)
            assertNotEquals(Glyphs.Generic, networkGlyph(s.id), "${s.id} has no glyph (Glyphs.kt networkGlyph)")
            assertNotNull(networkColours(s.id), "${s.id} has no icon colours (NetworkColours.kt networkColours)")
            assertEquals(s.group, railGroupOf(RailChannel("net:${s.id}", s.label, s.id)), "${s.id}'s rail group (RailGroups.kt)")
            assertEquals(s.receiptNote, networkSpec(s.id)?.receiptNote, s.id)
        }
    }

    /**
     * One identity per network with a Connect code: phone, username, network ID, the code, and the
     * email when the code is built from one (Google Chat's is the bare address).
     */
    private val codeSamples = mapOf(
        "whatsapp" to listOf("+16135550101", "", "16135550101", "https://wa.me/16135550101"),
        "messenger" to listOf("", "alice.example", "100004", "https://www.messenger.com/t/100004"),
        "instagram" to listOf("", "alice.example", "1", "https://www.instagram.com/alice.example"),
        "telegram" to listOf("", "alice_example", "42", "https://t.me/alice_example"),
        "signal" to listOf("+16135550101", "", "uuid", "https://signal.me/#p/+16135550101"),
        "linkedin" to listOf("", "alice-example", "ACoAAB1", "https://www.linkedin.com/in/alice-example?fromQR=1"),
        "reddit" to listOf("", "alice_example", "t2_x", "https://www.reddit.com/user/alice_example"),
        "matrix" to listOf("", "alice:example.org", "@alice:example.org", "https://matrix.to/#/@alice:example.org"),
        "discord" to listOf("", "alice", "80351110224678912", "https://discord.com/users/80351110224678912"),
        "x" to listOf("", "alice_example", "12345", "https://x.com/alice_example"),
        "xmpp" to listOf("", "", "alice@example.org", "xmpp:alice@example.org"),
        "github" to listOf("", "alice-example", "alice-example", "https://github.com/alice-example"),
        "googlechat" to listOf("", "", "1001", "alice@example.com", "alice@example.com"),
    )

    @Test
    fun connectCodesFollowTheSpecs() {
        // Bitchat's code is its signed verification code (SelfCodes.bitchatVerify), not a profile link.
        assertEquals(yes { it.connectCode } - "bitchat", codeSamples.keys, "NetworkSpecs.connectCode and the samples here disagree")
        for ((network, s) in codeSamples) {
            val email = s.getOrElse(4) { "" }
            assertEquals(s[3], profileLink(network, s[0], s[1], s[2], email), network)
            val own = selfQrCodes(SelfCodes(accounts = listOf(SelfAccount(network, "$network:1", nativeId = s[2], phone = s[0], username = s[1], email = email))))
            assertEquals(s[3], own.firstOrNull { it.network == network }?.content, "$network has no chip on the Connect page")
        }
        for (spec in NetworkSpecs.filter { !it.connectCode.supported }) {
            for (id in listOf("alice", "@alice:example.org", "alice@example.org", "16135550101")) {
                assertNull(profileLink(spec.id, "+16135550101", "alice", id, "alice@example.org"), "${spec.id} makes a code its spec says it has none")
            }
        }
        assertTrue(selfQrCodes(SelfCodes(bitchatVerify = "bitchat://verify?v=1")).any { it.network == "bitchat" })
    }

    /** A scanned profile link per network whose links the Connect page reads. */
    private val scanSamples = mapOf(
        "whatsapp" to "https://wa.me/16135550101",
        "messenger" to "https://m.me/alice.example",
        "instagram" to "https://www.instagram.com/alice.example",
        "telegram" to "https://t.me/alice_example",
        "signal" to "https://signal.me/#p/+16135550101",
        "linkedin" to "https://www.linkedin.com/in/alice-example",
        "reddit" to "https://www.reddit.com/user/alice_example",
        "matrix" to "https://matrix.to/#/@alice:example.org",
        "discord" to "https://discord.com/users/80351110224678912",
        "x" to "https://x.com/alice_example",
        "github" to "https://github.com/alice-example",
        "xmpp" to "xmpp:alice@example.org?message",
        "bitchat" to "bitchat://verify?v=1&nick=Alice",
    )

    @Test
    fun scannedLinksFollowTheSpecs() {
        assertEquals(yes { it.connectScan }, scanSamples.keys, "NetworkSpecs.connectScan and the samples here disagree")
        for ((network, link) in scanSamples) assertEquals(network, parseScan(link).network, link)
        // A code made for a network is read back as that network wherever both are supported.
        for ((network, s) in codeSamples) if (network in scanSamples) assertEquals(network, parseScan(s[3]).network, s[3])
    }

    @Test
    fun callOptionsFollowTheSpecs() {
        val ids = mapOf("matrix" to "@alice:example.org", "slack" to "t0001-u0001")
        val identities = NetworkSpecs.mapIndexed { i, s ->
            IdentityInfo(i + 1L, s.id, nativeId = ids[s.id] ?: "1234567", displayName = "Alice", phones = listOf("+16135550101"), username = "alice")
        }
        // Every network's 1:1 chat has an Open in app link; only those whose spec says so become Call options.
        val chats = NetworkSpecs.map { OpenInAppEntry("Open in ${it.label}", it.id, "https://example.com/${it.id}/chat") }
        val apps = callOptions(identities, chatLinks = chats).map { it.network }.filter { it != "phone" }.toSet()
        assertEquals(yes { it.callApp }, apps, "NetworkSpecs.callApp and CallOptions.kt's callApps disagree")
    }

    @Test
    fun profileListsEveryNetworkInSpecOrder() {
        val rows = identityRows(NetworkSpecs.reversed().mapIndexed { i, s -> IdentityInfo(i + 1L, s.id, nativeId = "n$i") })
        assertEquals(NetworkSpecs.map { it.id }, rows.map { it.network })
    }
}
