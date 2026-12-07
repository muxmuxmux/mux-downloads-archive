package io.most.shared

import kotlinx.serialization.decodeFromString
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A hub row's call preview (views.md "Hub list"): the call mark and the text. */
class CallPreviewTest {
    @Test
    fun outgoingCallWithItsLength() {
        val line = callPreviewLine(CallPreview(state = "ended", direction = "outgoing", durationSec = 245))
        assertEquals(CallPreviewLine("↗︎", video = false, missed = false, text = "Outgoing call · 4 min"), line)
    }

    @Test
    fun incomingCallWithoutALengthHasNone() {
        assertEquals(CallPreviewLine("↙︎", false, false, "Incoming call"), callPreviewLine(CallPreview(direction = "incoming")))
        assertEquals("Incoming call", callPreviewLine(CallPreview(state = "ringing")).text)
    }

    @Test
    fun missedDeclinedAndBlockedAreMissed() {
        val missed = callPreviewLine(CallPreview(state = "missed", direction = "incoming"))
        assertEquals(CallPreviewLine("↙︎", false, true, "Missed call"), missed)
        assertTrue(callPreviewLine(CallPreview(state = "rejected")).missed)
        assertEquals("Declined call", callPreviewLine(CallPreview(state = "rejected")).text)
        assertEquals("Blocked call", callPreviewLine(CallPreview(state = "blocked")).text)
        // A missed call is ↙ even when the record says outgoing.
        assertEquals("↙︎", callPreviewLine(CallPreview(state = "missed", direction = "outgoing")).arrow)
        assertFalse(callPreviewLine(CallPreview(state = "voicemail")).missed)
        assertEquals("Voicemail", callPreviewLine(CallPreview(state = "voicemail")).text)
    }

    @Test
    fun videoCallsSayVideoAndUseTheVideoGlyph() {
        val line = callPreviewLine(CallPreview(state = "missed", video = true))
        assertTrue(line.video)
        assertEquals("Missed video call", line.text)
        assertEquals("Outgoing video call · 1 h 5 min",
            callPreviewLine(CallPreview(direction = "outgoing", video = true, durationSec = 3900)).text)
    }

    @Test
    fun durations() {
        assertEquals("45 s", callDuration(45))
        assertEquals("1 min", callDuration(60))
        assertEquals("4 min", callDuration(252))
        assertEquals("1 h", callDuration(3600))
        assertEquals("1 h 5 min", callDuration(3900))
    }

    @Test
    fun theTimelineAndTheHubShareTheArrow() {
        assertEquals("↗︎", callArrow("ended", "outgoing"))
        assertEquals("↙︎", callArrow("ended", "incoming"))
        assertEquals("↙︎", callArrow("rejected", "outgoing"))
    }

    @Test
    fun threadsReadTheCoresCallPreview() {
        val t = MostJson.decodeFromString<Thread>(
            """{"id":"p:1","preview":"Missed video call","preview_call":{"state":"missed","direction":"incoming","video":true}}""")
        assertEquals(CallPreview(state = "missed", direction = "incoming", video = true), t.previewCall)
        val outgoing = MostJson.decodeFromString<Thread>("""{"id":"p:2","preview_call":{"direction":"outgoing","duration_sec":245}}""")
        assertEquals(245, outgoing.previewCall?.durationSec)
        assertNull(MostJson.decodeFromString<Thread>("""{"id":"p:3","preview":"hi"}""").previewCall)
    }

    @Test
    fun timelineRowsNameTheNetworkTheKindAndTheAccount() {
        fun info(state: String = "ended", direction: String = "incoming", video: Boolean = false, sec: Int = 0) =
            CallRowInfo(state, direction, video, sec, "")
        assertEquals("Missed WhatsApp video call · 2 min ago",
            callRowText(info("missed", video = true), "whatsapp", null, "2 min ago"))
        assertEquals("Incoming Messenger voice call · 4 min · Work",
            callRowText(info(sec = 245), "messenger", "Work", "now"))
        assertEquals("Outgoing phone call · 45 s", callRowText(info(direction = "outgoing", sec = 45), PhoneNetwork, null, "now"))
        assertEquals("Missed phone call · 1 h ago", callRowText(info("missed"), PhoneNetwork, null, "1 h ago"))
        assertEquals("Incoming Telegram voice call", callRowText(info("ringing"), "telegram", null, "now"))
        assertEquals("Declined Signal voice call · now", callRowText(info("rejected"), "signal", null, "now"))
        assertEquals("Telegram group call · 1 h 5 min", callRowText(info("group", video = true, sec = 3900), "telegram", null, "now"))
        assertEquals("Group call · 4 min", callPreviewLine(CallPreview(state = "group", durationSec = 240)).text)
    }

    @Test
    fun hubPreviewsNameTheNetwork() {
        assertEquals("Missed WhatsApp video call", callPreviewLine(CallPreview(state = "missed", video = true), "whatsapp").text)
        assertEquals("Incoming Messenger voice call · 4 min", callPreviewLine(CallPreview(state = "ended", durationSec = 240), "messenger").text)
        assertEquals("Outgoing phone call · 45 s", callPreviewLine(CallPreview(direction = "outgoing", durationSec = 45), PhoneNetwork).text)
        assertEquals("Telegram group call", callPreviewLine(CallPreview(state = "group"), "telegram").text)
    }

    @Test
    fun aCallRowCallsBackWhereTheCallHappened() {
        val info = CallRowInfo("missed", "incoming", false, 0, "")
        val ctx = CallRowContext(
            options = listOf(
                CallOption("phone", "Phone", "+16135550101", dial = "+16135550101"),
                CallOption("whatsapp", "WhatsApp", "+16135550101", link = "https://wa.me/16135550101"),
            ),
            openInApp = listOf(OpenInAppEntry("Open in Discord", "discord", "https://discord.com/channels/@me/1")),
        )
        assertEquals(CallRowTarget("+16135550101", "https://wa.me/16135550101"), callRowTarget(info, "whatsapp", ctx))
        // Discord's chat comes from the conversation's Open in app link.
        assertEquals("https://discord.com/channels/@me/1", callRowTarget(info, "discord", ctx).link)
        // A phone call calls back the number it was with, in the dialer, never a chat link.
        val phoneCall = CallRowInfo("missed", "incoming", false, 0, "+16135550102")
        assertEquals(CallRowTarget("+16135550102", ""), callRowTarget(phoneCall, PhoneNetwork, ctx))
        // No link for the network: the row opens its menu instead.
        assertEquals("", callRowTarget(info, "telegram", ctx).link)
    }
}
