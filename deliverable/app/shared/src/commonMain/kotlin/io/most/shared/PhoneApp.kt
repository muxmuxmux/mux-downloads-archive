package io.most.shared

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow

// mux as the phone's default phone app (phone.md "Default phone app"): the platform reports the
// role and the SIMs; shared screens offer the role and pick the SIM for a call.

/** Whether mux holds Android's phone-app role. */
enum class PhoneRoleState { Unavailable, NotHeld, Held }

/** One call-capable SIM (an Android phone account): its ID, label and number when known. */
data class SimInfo(val id: String, val label: String, val number: String = "")

/** The platform's side of the phone app. Android sets it at start; elsewhere it stays unavailable. */
object PhoneAppHook {
    val role = MutableStateFlow(PhoneRoleState.Unavailable)
    val sims = MutableStateFlow<List<SimInfo>>(emptyList())

    /** Opens Android's own confirmation for the phone-app role. Only from the user's tap. */
    var requestRole: (() -> Unit)? = null

    /** Opens Android's Default apps settings, where another phone app can be chosen. */
    var openDefaultApps: (() -> Unit)? = null

    /** Asks for the phone permission, so the SIMs can be listed. */
    var requestPhonePermission: (() -> Unit)? = null

    /** Opens mux's dial pad with a number filled in; the user taps Call there. */
    var openDialPad: ((String) -> Unit)? = null

    /** Places a call the user tapped Call for, by number; [pickSim] when they held Call. */
    var placeCall: ((number: String, pickSim: Boolean) -> Unit)? = null

    /** The phone's contacts with their numbers, for the dial pad's T9 matches; empty without access. */
    var dialContacts: (suspend () -> List<Pair<String, List<String>>>)? = null
}

/** Which SIM a call uses (phone.md "Placing a call"). */
sealed interface SimChoice {
    /** Let Android choose: an emergency number, one SIM, or none listed. */
    data object Android : SimChoice

    /** Use this SIM. */
    data class Use(val id: String) : SimChoice

    /** Ask the user with the SIM sheet. */
    data class Ask(val sims: List<SimInfo>) : SimChoice
}

/**
 * The SIM for a call. An emergency number never waits for a sheet or a check of mux's own: Android
 * routes it (safety.md "Rules"). With several SIMs, Android's default is used unless the user held
 * Call; with no default the user picks.
 */
fun simChoice(emergency: Boolean, sims: List<SimInfo>, defaultSim: String?, pickSim: Boolean): SimChoice = when {
    emergency -> SimChoice.Android
    sims.size <= 1 -> sims.singleOrNull()?.let { SimChoice.Use(it.id) } ?: SimChoice.Android
    pickSim -> SimChoice.Ask(sims)
    defaultSim != null && sims.any { it.id == defaultSim } -> SimChoice.Use(defaultSim)
    else -> SimChoice.Ask(sims)
}

/** A SIM's line in the SIM sheet and on the Phone account: "Work · +1 613 555 0100". */
fun simLine(sim: SimInfo): String = listOf(sim.label, sim.number).filter { it.isNotBlank() }.joinToString(" · ")

/** The phone-app part of the Phone account's settings (phone.md "Becoming the phone app"). */
@Composable
fun PhoneAppSection(modifier: Modifier = Modifier) {
    val role by PhoneAppHook.role.collectAsState()
    val sims by PhoneAppHook.sims.collectAsState()
    if (role == PhoneRoleState.Unavailable) return
    Column(modifier.fillMaxWidth().padding(vertical = 8.dp)) {
        if (role == PhoneRoleState.Held) {
            Text("mux is your phone app")
            Text(
                "Cellular calls ring here, and the dial pad places the calls you dial. To use another phone app, choose it in Default apps.",
                style = MaterialTheme.typography.bodySmall,
            )
            OutlinedButton(onClick = { PhoneAppHook.openDefaultApps?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Open Default apps")
            }
        } else {
            Text("Make mux your phone app")
            Text(
                "Cellular calls ring in mux, with the in-call screen, and the dial pad places your calls. " +
                    "Emergency calls always go through the phone's built-in dialer. On a Samsung phone, Samsung Phone's call " +
                    "recording and Bixby Text Call are not available while another app is the phone app.",
                style = MaterialTheme.typography.bodySmall,
            )
            Button(onClick = { PhoneAppHook.requestRole?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Make mux your phone app")
            }
        }
        if (sims.isNotEmpty()) {
            Text("SIMs", style = MaterialTheme.typography.titleSmall, modifier = Modifier.padding(top = 12.dp))
            for (sim in sims) Text(simLine(sim), style = MaterialTheme.typography.bodyMedium)
        } else if (PhoneAppHook.requestPhonePermission != null) {
            OutlinedButton(onClick = { PhoneAppHook.requestPhonePermission?.invoke() }, modifier = Modifier.padding(top = 6.dp)) {
                Text("Show SIMs")
            }
        }
    }
}
