package io.most.shared

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.MutableStateFlow

// The dial pad's style (phone.md "The Phone account", "Rotary dial"): the keys or a rotary phone.
// It is stored on the device, beside whether the user has lifted the handset to call yet.

/** How mux's dial pad takes digits. The in-call keypad is always [Keypad]. */
enum class DialPadStyle(val key: String, val label: String) {
    Keypad("keypad", "Keypad"),
    Rotary("rotary", "Rotary");

    companion object {
        /** The stored style; anything unknown or missing is the default, [Keypad]. */
        fun fromKey(key: String?): DialPadStyle = entries.firstOrNull { it.key == key } ?: Keypad
    }
}

/** Where the platform keeps the dial pad style; Android writes its SharedPreferences. */
interface DialPadStyleStore {
    fun saveStyle(style: DialPadStyle)
    fun saveLiftHintSeen()
}

/** The dial pad style and the lift hint, as the platform loaded them; Keypad until then. */
object DialPadStyleHook {
    val style = MutableStateFlow(DialPadStyle.Keypad)

    /** Whether the user has placed a call by lifting the handset, which retires the hint. */
    val liftHintSeen = MutableStateFlow(false)

    /** Set by the platform when it loads the stored values; null keeps choices for this run only. */
    var store: DialPadStyleStore? = null

    fun choose(style: DialPadStyle) {
        this.style.value = style
        store?.saveStyle(style)
    }

    fun markLiftHintSeen() {
        if (liftHintSeen.value) return
        liftHintSeen.value = true
        store?.saveLiftHintSeen()
    }
}

/** Loads the stored style into [DialPadStyleHook] once per process; a no-op where none is stored. */
@Composable
internal expect fun LoadDialPadStyle()

/** Whether a touch-exploration screen reader (TalkBack) is on; it shows Call in Rotary style. */
@Composable
expect fun rememberTouchExplorationOn(): Boolean

/** The current dial pad style, loading the stored one first. */
@Composable
fun rememberDialPadStyle(): DialPadStyle {
    LoadDialPadStyle()
    return DialPadStyleHook.style.collectAsState().value
}

/**
 * Whether the green Call button shows: always with the keys; with the rotary phone, where lifting
 * the handset calls, only while a touch-exploration screen reader is on.
 */
fun dialCallButtonVisible(style: DialPadStyle, touchExploration: Boolean): Boolean =
    style == DialPadStyle.Keypad || touchExploration

/** The "Dial pad style" row of the Phone account's settings (phone.md "The Phone account"). */
@Composable
fun DialPadStyleSetting(modifier: Modifier = Modifier) {
    val style = rememberDialPadStyle()
    Column(modifier.fillMaxWidth().padding(vertical = 8.dp)) {
        Text("Dial pad style")
        Text(
            if (style == DialPadStyle.Rotary) "A rotary phone: turn the wheel to the finger stop, then lift the handset to call."
            else "Keys in a 3 × 4 grid.",
            style = MaterialTheme.typography.bodySmall,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 4.dp)) {
            for (s in DialPadStyle.entries) {
                FilterChip(selected = style == s, onClick = { DialPadStyleHook.choose(s) }, label = { Text(s.label) })
            }
        }
    }
}
