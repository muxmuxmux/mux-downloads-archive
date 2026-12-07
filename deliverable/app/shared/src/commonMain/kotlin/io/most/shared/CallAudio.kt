package io.most.shared

// The call's audio routes (phone.md "Audio routes"): what Android offers, which is active, and the
// Speaker toggle's memory of the route to return to. Pure, so the state machine is tested.

/** The kind of an audio route; Other covers cars, hearing aids, watches and streaming. */
enum class AudioRouteKind { Earpiece, Speaker, Wired, Bluetooth, Other }

/** One route Android offers for the call, with the name the Audio sheet shows. */
data class AudioRouteOption(val id: String, val kind: AudioRouteKind, val name: String)

/** The routes on offer and the active one. */
data class CallAudio(val routes: List<AudioRouteOption> = emptyList(), val activeId: String? = null) {
    val active: AudioRouteOption? get() = routes.firstOrNull { it.id == activeId }
    val speakerOn: Boolean get() = active?.kind == AudioRouteKind.Speaker
    val speaker: AudioRouteOption? get() = routes.firstOrNull { it.kind == AudioRouteKind.Speaker }
}

/** Audio is shown only when a route besides the earpiece and the speaker exists. */
fun showsAudioButton(audio: CallAudio): Boolean =
    audio.routes.any { it.kind != AudioRouteKind.Earpiece && it.kind != AudioRouteKind.Speaker }

/** The route line under the call state: the active route's name, unless it is the earpiece. */
fun audioRouteLine(audio: CallAudio): String? = audio.active?.takeIf { it.kind != AudioRouteKind.Earpiece }?.name

/**
 * The route Speaker returns to: the last active route that was not the speaker. It is updated on
 * every audio change, so Bluetooth connecting mid-call becomes the route to return to.
 */
fun lastNonSpeaker(previous: String?, audio: CallAudio): String? {
    val active = audio.active ?: return previous
    return if (active.kind == AudioRouteKind.Speaker) previous else active.id
}

/**
 * Where a Speaker tap goes: to the speaker when it is off; when it is on, back to [returnTo] if
 * that route is still offered, else a wired headset, the earpiece, or a Bluetooth device.
 */
fun speakerToggleTarget(audio: CallAudio, returnTo: String?): AudioRouteOption? {
    if (!audio.speakerOn) return audio.speaker
    audio.routes.firstOrNull { it.id == returnTo && it.kind != AudioRouteKind.Speaker }?.let { return it }
    for (kind in listOf(AudioRouteKind.Wired, AudioRouteKind.Earpiece, AudioRouteKind.Bluetooth, AudioRouteKind.Other)) {
        audio.routes.firstOrNull { it.kind == kind }?.let { return it }
    }
    return null
}

/** The proximity sensor turns the screen off only at the ear: the earpiece, while dialing or talking. */
fun proximityApplies(phase: CallPhase?, audio: CallAudio): Boolean =
    audio.active?.kind == AudioRouteKind.Earpiece &&
        (phase == CallPhase.Active || phase == CallPhase.Dialing || phase == CallPhase.Connecting)
