package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The call's audio routes and the call screen's buttons (phone.md "In-call screen"). Fictional devices only. */
class CallAudioTest {
    private val ear = AudioRouteOption("ear", AudioRouteKind.Earpiece, "Phone")
    private val spk = AudioRouteOption("spk", AudioRouteKind.Speaker, "Speaker")
    private val wired = AudioRouteOption("wired", AudioRouteKind.Wired, "Wired headset")
    private val buds = AudioRouteOption("bt:1", AudioRouteKind.Bluetooth, "Example Buds")
    private val car = AudioRouteOption("bt:2", AudioRouteKind.Bluetooth, "Example Car")

    @Test
    fun speakerTogglesBackToThePreviousRoute() {
        val onEar = CallAudio(listOf(ear, spk), "ear")
        assertEquals(spk, speakerToggleTarget(onEar, lastNonSpeaker(null, onEar)))
        val onSpk = onEar.copy(activeId = "spk")
        assertTrue(onSpk.speakerOn)
        assertEquals(ear, speakerToggleTarget(onSpk, "ear"))
        // Bluetooth was active before the speaker: off returns to it, not the earpiece.
        val withBuds = CallAudio(listOf(ear, spk, buds), "bt:1")
        val remembered = lastNonSpeaker("ear", withBuds)
        assertEquals("bt:1", remembered)
        assertEquals(buds, speakerToggleTarget(withBuds.copy(activeId = "spk"), lastNonSpeaker(remembered, withBuds.copy(activeId = "spk"))))
    }

    @Test
    fun speakerOffFallsBackWhenThePreviousRouteIsGone() {
        // The buds disconnected while on speaker: prefer a wired headset, then the earpiece.
        assertEquals(wired, speakerToggleTarget(CallAudio(listOf(ear, spk, wired), "spk"), "bt:1"))
        assertEquals(ear, speakerToggleTarget(CallAudio(listOf(ear, spk), "spk"), "bt:1"))
        assertEquals(buds, speakerToggleTarget(CallAudio(listOf(spk, buds), "spk"), null))
        assertNull(speakerToggleTarget(CallAudio(listOf(ear), "ear"), null))
    }

    @Test
    fun bluetoothConnectingMidCallBecomesTheRouteToReturnTo() {
        var memory = lastNonSpeaker(null, CallAudio(listOf(ear, spk), "ear"))
        assertEquals("ear", memory)
        memory = lastNonSpeaker(memory, CallAudio(listOf(ear, spk, car), "bt:2"))
        assertEquals("bt:2", memory)
        memory = lastNonSpeaker(memory, CallAudio(listOf(ear, spk, car), "spk"))
        assertEquals("bt:2", memory)
        assertEquals("ear", lastNonSpeaker(memory, CallAudio(listOf(ear, spk), "ear")))
        assertEquals("ear", lastNonSpeaker("ear", CallAudio()))
    }

    @Test
    fun audioButtonAndRouteLine() {
        assertFalse(showsAudioButton(CallAudio(listOf(ear, spk), "ear")))
        assertTrue(showsAudioButton(CallAudio(listOf(ear, spk, buds), "ear")))
        assertTrue(showsAudioButton(CallAudio(listOf(spk, wired), "wired")))
        assertNull(audioRouteLine(CallAudio(listOf(ear, spk), "ear")))
        assertEquals("Example Buds", audioRouteLine(CallAudio(listOf(ear, spk, buds), "bt:1")))
        assertEquals("Speaker", audioRouteLine(CallAudio(listOf(ear, spk), "spk")))
    }

    @Test
    fun proximityOnlyAtTheEarDuringACall() {
        val onEar = CallAudio(listOf(ear, spk), "ear")
        assertTrue(proximityApplies(CallPhase.Active, onEar))
        assertTrue(proximityApplies(CallPhase.Dialing, onEar))
        assertFalse(proximityApplies(CallPhase.Ringing, onEar))
        assertFalse(proximityApplies(CallPhase.Holding, onEar))
        assertFalse(proximityApplies(CallPhase.Active, onEar.copy(activeId = "spk")))
        assertFalse(proximityApplies(CallPhase.Active, CallAudio(listOf(ear, buds), "bt:1")))
    }

    private val alice = CallUi("1", "Alice", "+16135550101", CallPhase.Active, connectedAt = 0)

    @Test
    fun gridHidesWhatDoesNotApply() {
        val plain = InCallUi(primary = alice.copy(canHold = false), audio = CallAudio(listOf(ear), "ear"))
        assertEquals(listOf(CallButton.Mute, CallButton.Keypad, CallButton.AddCall, CallButton.More), callButtons(plain).map { it.first })
        val full = InCallUi(primary = alice, muted = true, audio = CallAudio(listOf(ear, spk, buds), "spk"))
        assertEquals(
            listOf(CallButton.Mute to true, CallButton.Keypad to false, CallButton.Speaker to true, CallButton.Audio to false,
                CallButton.AddCall to false, CallButton.Hold to false, CallButton.More to false),
            callButtons(full),
        )
        val held = InCallUi(primary = alice.copy(phase = CallPhase.Holding), secondary = alice.copy(id = "2", name = "Bob"))
        assertTrue(CallButton.Hold to true in callButtons(held))
        assertFalse(callButtons(held).any { it.first == CallButton.AddCall })
    }

    @Test
    fun moreMenuOnlyWhatApplies() {
        assertEquals(listOf(MoreAction.Message, MoreAction.ContactInfo), moreActions(InCallUi(primary = alice)))
        assertEquals(emptyList(), moreActions(InCallUi(primary = alice.copy(number = ""))))
        val conf = alice.copy(conference = true, children = listOf(alice.copy(id = "a"), alice.copy(id = "b", name = "Bob")))
        assertEquals(listOf(MoreAction.Swap, MoreAction.ManageConference), moreActions(InCallUi(primary = conf, canSwap = true)))
        assertEquals("Conference call", callTitle(conf))
        assertEquals("2 people", callSubtitle(conf))
        assertEquals("+16135550101 · Work", callSubtitle(alice.copy(sim = "Work")))
        assertEquals("Work", callSubtitle(alice.copy(name = "", sim = "Work")))
    }
}
