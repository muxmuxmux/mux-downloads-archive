package io.most.app

// Adapted from Fossify Phone's CallManager and CallService (https://github.com/FossifyOrg/Phone,
// GPL-3.0-only; its CallManager credits Chooloo/call_manage). See deliverable/NOTICE.

import android.annotation.SuppressLint
import android.content.Context
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.ContactsContract
import android.telecom.Call
import android.telecom.CallAudioState
import android.telecom.CallEndpoint
import android.bluetooth.BluetoothDevice
import android.graphics.BitmapFactory
import android.os.Build
import android.os.OutcomeReceiver
import android.telecom.CallEndpointException
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import android.telecom.InCallService
import android.telecom.TelecomManager
import android.telecom.VideoProfile
import io.most.shared.AudioRouteKind
import io.most.shared.AudioRouteOption
import io.most.shared.CallAudio
import io.most.shared.lastNonSpeaker
import io.most.shared.speakerToggleTarget
import io.most.shared.CallPhase
import io.most.shared.CallUi
import io.most.shared.InCallUi
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import java.util.concurrent.ConcurrentHashMap

/**
 * The cellular calls Telecom hands mux while it is the phone app (phone.md "In-call screen"). It
 * only acts on a call when the user taps a button on the in-call screen or its notification.
 */
object CellularCalls {
    @SuppressLint("StaticFieldLeak")
    @Volatile var service: InCallService? = null

    private val calls = mutableListOf<Call>()
    private val names = ConcurrentHashMap<String, String>()
    private val photos = ConcurrentHashMap<String, ImageBitmap>()
    // Android 14+: the call endpoints Telecom reports; earlier, CallAudioState.
    @Volatile private var endpoints: List<Any> = emptyList()
    @Volatile private var endpoint: Any? = null
    /** The route Speaker returns to (phone.md "Audio routes"). */
    @Volatile private var speakerReturnTo: String? = null
    private val _ui = MutableStateFlow(InCallUi())
    val ui: StateFlow<InCallUi> = _ui
    private val main = Handler(Looper.getMainLooper())
    private const val DTMF_MS = 150L

    private val callback = object : Call.Callback() {
        override fun onStateChanged(call: Call, state: Int) = publish()
        override fun onDetailsChanged(call: Call, details: Call.Details) = publish()
        override fun onConferenceableCallsChanged(call: Call, conferenceableCalls: MutableList<Call>) = publish()
        override fun onChildrenChanged(call: Call, children: MutableList<Call>) = publish()
    }

    fun onCallAdded(context: Context, call: Call) {
        synchronized(calls) { calls += call }
        call.registerCallback(callback)
        lookUpName(context, number(call))
        publish()
    }

    fun onCallRemoved(call: Call) {
        call.unregisterCallback(callback)
        synchronized(calls) { calls -= call }
        if (current().isEmpty()) {
            speakerReturnTo = null
            endpoint = null
            endpoints = emptyList()
        }
        publish()
    }

    @androidx.annotation.RequiresApi(34)
    fun onEndpointChanged(e: CallEndpoint) { endpoint = e; publish() }

    @androidx.annotation.RequiresApi(34)
    fun onAvailableEndpointsChanged(list: List<CallEndpoint>) { endpoints = list; publish() }

    fun onAudioStateChanged() = publish()

    fun current(): List<Call> = synchronized(calls) { calls.filter { it.stateCompat() != Call.STATE_DISCONNECTED } }

    fun byId(id: String): Call? = current().firstOrNull { callId(it) == id }
        ?: current().flatMap { it.children }.firstOrNull { callId(it) == id }

    /** The top-level calls: a conference's children are shown under it, not beside it. */
    private fun topLevel(): List<Call> = current().filter { it.parent == null }

    /** The primary call and the other one, following Fossify's ordering of two calls. */
    fun pair(): Pair<Call?, Call?> {
        val top = topLevel()
        if (top.size <= 1) return top.firstOrNull() to null
        val ringing = top.firstOrNull { it.stateCompat() == Call.STATE_RINGING }
        val active = top.firstOrNull { it.stateCompat() == Call.STATE_ACTIVE }
        val dialing = top.firstOrNull { it.stateCompat() in setOf(Call.STATE_DIALING, Call.STATE_CONNECTING, Call.STATE_PULLING_CALL) }
        val held = top.firstOrNull { it.stateCompat() == Call.STATE_HOLDING }
        return when {
            ringing != null -> (active ?: dialing ?: held ?: top.first { it != ringing }) to ringing
            dialing != null -> dialing to (active ?: held ?: top.first { it != dialing })
            active != null -> active to (held ?: top.first { it != active })
            else -> top[0] to top[1]
        }
    }

    private fun publish() {
        val (primary, other) = pair()
        val audio = audio()
        speakerReturnTo = lastNonSpeaker(speakerReturnTo, audio)
        val canMerge = primary != null && (primary.conferenceableCalls.isNotEmpty() ||
            primary.details.can(Call.Details.CAPABILITY_MERGE_CONFERENCE))
        val canSwap = (other != null && other.stateCompat() == Call.STATE_HOLDING) ||
            primary?.details?.can(Call.Details.CAPABILITY_SWAP_CONFERENCE) == true
        _ui.value = InCallUi(
            primary = primary?.let(::toUi),
            secondary = other?.let(::toUi),
            muted = muted(),
            audio = audio,
            speakerReturnTo = speakerReturnTo,
            canMerge = canMerge,
            canSwap = canSwap,
        )
    }

    @Suppress("DEPRECATION")
    private fun muted(): Boolean = service?.callAudioState?.isMuted == true

    /** The routes on offer and the active one, by endpoint on Android 14+, else by CallAudioState. */
    @Suppress("DEPRECATION")
    private fun audio(): CallAudio {
        if (Build.VERSION.SDK_INT >= 34 && endpoints.isNotEmpty()) {
            val list = endpoints.filterIsInstance<CallEndpoint>()
            return CallAudio(
                list.map { AudioRouteOption(it.identifier.toString(), endpointKind(it.endpointType), endpointName(it)) },
                (endpoint as? CallEndpoint)?.identifier?.toString(),
            )
        }
        val a = service?.callAudioState ?: return CallAudio()
        val routes = buildList {
            if (a.supportedRouteMask and CallAudioState.ROUTE_EARPIECE != 0) add(AudioRouteOption("route:earpiece", AudioRouteKind.Earpiece, "Phone"))
            if (a.supportedRouteMask and CallAudioState.ROUTE_SPEAKER != 0) add(AudioRouteOption("route:speaker", AudioRouteKind.Speaker, "Speaker"))
            if (a.supportedRouteMask and CallAudioState.ROUTE_WIRED_HEADSET != 0) add(AudioRouteOption("route:wired", AudioRouteKind.Wired, "Wired headset"))
            if (a.supportedRouteMask and CallAudioState.ROUTE_BLUETOOTH != 0) {
                val devices = a.supportedBluetoothDevices.orEmpty()
                if (devices.isEmpty()) add(AudioRouteOption("route:bluetooth", AudioRouteKind.Bluetooth, "Bluetooth"))
                for (d in devices) add(AudioRouteOption("bt:" + d.address, AudioRouteKind.Bluetooth, deviceName(d)))
            }
        }
        val active = when (a.route) {
            CallAudioState.ROUTE_EARPIECE -> "route:earpiece"
            CallAudioState.ROUTE_SPEAKER -> "route:speaker"
            CallAudioState.ROUTE_WIRED_HEADSET -> "route:wired"
            CallAudioState.ROUTE_BLUETOOTH -> a.activeBluetoothDevice?.let { "bt:" + it.address }
                ?.takeIf { id -> routes.any { it.id == id } } ?: routes.firstOrNull { it.kind == AudioRouteKind.Bluetooth }?.id
            else -> null
        }
        return CallAudio(routes, active)
    }

    private fun endpointKind(type: Int): AudioRouteKind = when (type) {
        CallEndpoint.TYPE_EARPIECE -> AudioRouteKind.Earpiece
        CallEndpoint.TYPE_SPEAKER -> AudioRouteKind.Speaker
        CallEndpoint.TYPE_WIRED_HEADSET -> AudioRouteKind.Wired
        CallEndpoint.TYPE_BLUETOOTH -> AudioRouteKind.Bluetooth
        else -> AudioRouteKind.Other
    }

    @androidx.annotation.RequiresApi(34)
    private fun endpointName(e: CallEndpoint): String = when (e.endpointType) {
        CallEndpoint.TYPE_EARPIECE -> "Phone"
        CallEndpoint.TYPE_SPEAKER -> "Speaker"
        CallEndpoint.TYPE_WIRED_HEADSET -> "Wired headset"
        CallEndpoint.TYPE_BLUETOOTH -> e.endpointName?.toString()?.ifBlank { null } ?: "Bluetooth"
        else -> e.endpointName?.toString()?.ifBlank { null } ?: "Other device"
    }

    /** A Bluetooth device's name; Android needs the nearby-devices permission to read it. */
    private fun deviceName(d: BluetoothDevice): String =
        runCatching { @Suppress("MissingPermission") d.name }.getOrNull()?.ifBlank { null } ?: "Bluetooth"

    private fun toUi(call: Call): CallUi {
        val num = number(call)
        val d = call.details
        val connectTime = d.connectTimeMillis.takeIf { it > 0 }
        return CallUi(
            id = callId(call),
            name = d.contactDisplayName?.takeIf { it.isNotBlank() } ?: names[num].orEmpty().ifBlank { d.callerDisplayName.orEmpty() },
            number = num,
            phase = when (call.stateCompat()) {
                Call.STATE_RINGING, Call.STATE_NEW -> CallPhase.Ringing
                Call.STATE_DIALING, Call.STATE_SELECT_PHONE_ACCOUNT, Call.STATE_PULLING_CALL -> CallPhase.Dialing
                Call.STATE_CONNECTING -> CallPhase.Connecting
                Call.STATE_ACTIVE -> CallPhase.Active
                Call.STATE_HOLDING -> CallPhase.Holding
                Call.STATE_DISCONNECTING -> CallPhase.Disconnecting
                else -> CallPhase.Ended
            },
            connectedAt = connectTime,
            sim = simLabel(call),
            conference = d.hasProperty(Call.Details.PROPERTY_CONFERENCE),
            children = call.children.map(::toUi),
            canHold = d.can(Call.Details.CAPABILITY_HOLD) || d.can(Call.Details.CAPABILITY_SUPPORT_HOLD),
            canSplit = d.can(Call.Details.CAPABILITY_SEPARATE_FROM_CONFERENCE),
            canDisconnectChild = d.can(Call.Details.CAPABILITY_DISCONNECT_FROM_CONFERENCE),
            photo = photos[num],
        )
    }

    /** The SIM's label, only when the phone has several call-capable SIMs. */
    private fun simLabel(call: Call): String {
        val svc = service ?: return ""
        val handle = call.details.accountHandle ?: return ""
        return runCatching {
            val tm = svc.getSystemService(TelecomManager::class.java)
            if (tm.callCapablePhoneAccounts.size < 2) "" else tm.getPhoneAccount(handle)?.label?.toString().orEmpty()
        }.getOrDefault("")
    }

    fun callId(call: Call): String = System.identityHashCode(call).toString()

    fun number(call: Call): String = call.details.handle?.schemeSpecificPart.orEmpty()

    /** The name and photo on the phone's contact card for [number], if contacts may be read. */
    private fun lookUpName(context: Context, number: String) {
        if (number.isBlank() || names.containsKey(number)) return
        Thread {
            runCatching {
                val uri = Uri.withAppendedPath(ContactsContract.PhoneLookup.CONTENT_FILTER_URI, Uri.encode(number))
                context.contentResolver.query(uri, arrayOf(ContactsContract.PhoneLookup.DISPLAY_NAME, ContactsContract.PhoneLookup.PHOTO_URI),
                    null, null, null)?.use {
                    if (!it.moveToFirst()) return@use
                    it.getString(0)?.takeIf { n -> n.isNotBlank() }?.let { n -> names[number] = n }
                    it.getString(1)?.let { photo ->
                        context.contentResolver.openInputStream(Uri.parse(photo))?.use { input ->
                            BitmapFactory.decodeStream(input)?.asImageBitmap()?.let { b -> photos[number] = b }
                        }
                    }
                }
            }
            main.post { publish() }
        }.start()
    }

    // The actions, each from a user's tap.

    fun answer(id: String) { byId(id)?.answer(VideoProfile.STATE_AUDIO_ONLY) }

    fun decline(id: String) {
        val call = byId(id) ?: return
        if (call.stateCompat() == Call.STATE_RINGING) call.reject(false, null) else call.disconnect()
    }

    fun end(id: String) {
        val call = byId(id) ?: return
        if (call.stateCompat() == Call.STATE_RINGING) call.reject(false, null) else call.disconnect()
    }

    fun hold(id: String, on: Boolean) { byId(id)?.let { if (on) it.hold() else it.unhold() } }

    fun mute(on: Boolean) { service?.setMuted(on) }

    /** Switches to a route the user picked, or Speaker toggled (phone.md "Audio routes"). */
    @Suppress("DEPRECATION")
    fun route(id: String) {
        val svc = service ?: return
        if (Build.VERSION.SDK_INT >= 34 && endpoints.isNotEmpty()) {
            val target = endpoints.filterIsInstance<CallEndpoint>().firstOrNull { it.identifier.toString() == id } ?: return
            svc.requestCallEndpointChange(target, svc.mainExecutor, object : OutcomeReceiver<Void, CallEndpointException> {
                override fun onResult(result: Void?) {}
                override fun onError(error: CallEndpointException) { android.util.Log.w("most", "Audio route change failed: ${error.code}") }
            })
            return
        }
        when {
            id.startsWith("bt:") -> svc.callAudioState?.supportedBluetoothDevices?.firstOrNull { "bt:" + it.address == id }
                ?.let { svc.requestBluetoothAudio(it) }
            id == "route:earpiece" -> svc.setAudioRoute(CallAudioState.ROUTE_EARPIECE)
            id == "route:speaker" -> svc.setAudioRoute(CallAudioState.ROUTE_SPEAKER)
            id == "route:wired" -> svc.setAudioRoute(CallAudioState.ROUTE_WIRED_HEADSET)
            id == "route:bluetooth" -> svc.setAudioRoute(CallAudioState.ROUTE_BLUETOOTH)
        }
    }

    /** The notification's Speaker: on, or back to the route used before it. */
    fun toggleSpeaker() {
        val ui = _ui.value
        speakerToggleTarget(ui.audio, ui.speakerReturnTo)?.let { route(it.id) }
    }

    fun dtmf(key: Char) {
        val call = pair().first ?: return
        call.playDtmfTone(key)
        main.postDelayed({ call.stopDtmfTone() }, DTMF_MS)
    }

    fun merge() {
        val call = pair().first ?: return
        val other = call.conferenceableCalls.firstOrNull()
        if (other != null) call.conference(other)
        else if (call.details.can(Call.Details.CAPABILITY_MERGE_CONFERENCE)) call.mergeConference()
    }

    fun swap() {
        val (primary, other) = pair()
        if (primary?.details?.can(Call.Details.CAPABILITY_SWAP_CONFERENCE) == true) primary.swapConference()
        else if (other?.stateCompat() == Call.STATE_HOLDING) other.unhold()
    }

    fun split(childId: String) { byId(childId)?.splitFromConference() }

    fun holdAndAnswer(waitingId: String) {
        // Answering a waiting call holds the active one where the network allows it.
        pair().first?.takeIf { it.details.can(Call.Details.CAPABILITY_HOLD) }?.hold()
        answer(waitingId)
    }

    fun endAndAnswer(waitingId: String) {
        pair().first?.disconnect()
        answer(waitingId)
    }

    private fun Call.stateCompat(): Int = if (android.os.Build.VERSION.SDK_INT >= 31) details.state else @Suppress("DEPRECATION") state
}
