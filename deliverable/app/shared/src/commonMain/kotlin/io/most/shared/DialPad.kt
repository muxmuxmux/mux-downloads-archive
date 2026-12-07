package io.most.shared

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.foundation.clickable
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.toSize
import androidx.compose.material3.IconButton
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import kotlinx.coroutines.delay
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue

// The dial pad (phone.md "Placing a call", views.md "Hub search"): its keys, T9 matching of names
// and numbers, and the composables the dial screen, the in-call keypad and the empty search share.
// In the Rotary style the dial screen and the empty search show RotaryPhone instead of the keys.

/** The twelve keys, in reading order, with the letters printed under each digit. */
val DialKeys: List<Pair<Char, String>> = listOf(
    '1' to "", '2' to "ABC", '3' to "DEF",
    '4' to "GHI", '5' to "JKL", '6' to "MNO",
    '7' to "PQRS", '8' to "TUV", '9' to "WXYZ",
    '*' to "", '0' to "+", '#' to "",
)

private val letterDigit: Map<Char, Char> = buildMap {
    for ((digit, letters) in DialKeys) if (letters != "+") for (l in letters) put(l.lowercaseChar(), digit)
}

/** The T9 digit of a letter or digit after accent folding, or null for anything else. */
fun t9Digit(c: Char): Char? = when {
    c in '0'..'9' -> c
    else -> foldName(c.toString()).singleOrNull()?.let { letterDigit[it] }
}

/** A name word as T9 digits; characters without a key are dropped. */
fun t9Word(word: String): String = buildString { for (c in word) t9Digit(c)?.let(::append) }

private val nameWords = Regex("[\\p{L}\\p{N}]+")

/** Whether a word of [name] starts with the letters on the keys [digits] (T9). */
fun t9NameMatches(name: String, digits: String): Boolean {
    if (digits.isEmpty() || digits.any { it !in '0'..'9' }) return false
    return nameWords.findAll(name).any { t9Word(it.value).startsWith(digits) }
}

/** Whether [number]'s digits contain the typed digits; a leading + is ignored on both sides. */
fun numberMatches(number: String, digits: String): Boolean {
    val typed = digits.filter { it in '0'..'9' }
    if (typed.isEmpty()) return false
    return number.filter { it in '0'..'9' }.contains(typed)
}

/** Only the characters a phone number can be dialled with: digits, *, #, a leading + and pauses. */
fun dialable(input: String): String = buildString {
    for (c in input.trim()) when {
        c in '0'..'9' || c == '*' || c == '#' || c == ',' || c == ';' -> append(c)
        c == '+' && isEmpty() -> append(c)
    }
}

/** Whether a search query is dial-pad input: only digits and dial symbols (views.md "Hub search"). */
fun isDialPadQuery(query: String): Boolean =
    query.isNotEmpty() && query.all { it in '0'..'9' || it == '*' || it == '#' || it == '+' }

/** One person matched by the typed digits, with the number to call. */
data class DialMatch(val name: String, val number: String, val byNumber: Boolean)

/**
 * The people matching [digits]: by number first, then by T9 name, each once, with the matching
 * number (or the first number for a name match). [people] pairs a name with its numbers.
 */
fun dialMatches(people: List<Pair<String, List<String>>>, digits: String, limit: Int = 30): List<DialMatch> {
    if (digits.isEmpty()) return emptyList()
    val byNumber = mutableListOf<DialMatch>()
    val byName = mutableListOf<DialMatch>()
    for ((name, numbers) in people) {
        if (numbers.isEmpty()) continue
        val hit = numbers.firstOrNull { numberMatches(it, digits) }
        when {
            hit != null -> byNumber += DialMatch(name, hit, byNumber = true)
            t9NameMatches(name, digits) -> byName += DialMatch(name, numbers.first(), byNumber = false)
        }
    }
    return (byNumber + byName).distinctBy { it.name to it.number }.take(limit)
}

/** Reports where the dial pad's parts are laid out, for the layout tests; null in the app. */
val LocalDialPadProbe = staticCompositionLocalOf<((String, Rect) -> Unit)?> { null }

@Composable
internal fun Modifier.dialProbe(tag: String): Modifier {
    val probe = LocalDialPadProbe.current ?: return this
    return this.onGloballyPositioned { probe(tag, Rect(it.positionInRoot(), it.size.toSize())) }
}

/** The smallest height of a key, so each is an easy touch target. */
const val DialKeyMinHeight = 64

/**
 * The 3×4 grid of keys. The keys share the width they are given in three equal columns, and are at
 * least [DialKeyMinHeight] dp tall. Holding 0 types + (views.md "Hub search").
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DialPadKeys(onKey: (Char) -> Unit, modifier: Modifier = Modifier) {
    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (row in DialKeys.chunked(3)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                for ((digit, letters) in row) {
                    Surface(
                        shape = RoundedCornerShape(percent = 50),
                        color = MaterialTheme.colorScheme.surfaceVariant,
                        modifier = Modifier.weight(1f).heightIn(min = DialKeyMinHeight.dp).dialProbe("key:$digit")
                            .clip(RoundedCornerShape(percent = 50))
                            .combinedClickable(
                                onClick = { onKey(digit) },
                                onLongClick = if (digit == '0') ({ onKey('+') }) else null,
                            )
                            .semantics { contentDescription = if (letters.isBlank()) "$digit" else "$digit $letters" },
                    ) {
                        Column(Modifier.heightIn(min = DialKeyMinHeight.dp), horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.Center) {
                            Text(digit.toString(), fontSize = 28.sp, fontWeight = FontWeight.Medium)
                            if (letters.isNotEmpty()) {
                                Text(letters, fontSize = 11.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                        }
                    }
                }
            }
        }
    }
}

private val CallGreen = Color(0xFF34A853)

/** The big green Call button; holding it asks for the SIM (phone.md "Placing a call"). */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DialCallButton(enabled: Boolean, onCall: () -> Unit, onLongCall: (() -> Unit)? = null, modifier: Modifier = Modifier) {
    Surface(
        shape = RoundedCornerShape(percent = 50),
        color = if (enabled) CallGreen else MaterialTheme.colorScheme.surfaceVariant,
        modifier = modifier.height(DialKeyMinHeight.dp).clip(RoundedCornerShape(percent = 50))
            .combinedClickable(enabled = enabled, onClick = onCall, onLongClick = onLongCall)
            .semantics { contentDescription = "Call" },
    ) {
        Row(horizontalArrangement = Arrangement.Center, verticalAlignment = Alignment.CenterVertically) {
            val tint = if (enabled) Color.White else MaterialTheme.colorScheme.onSurfaceVariant
            Icon(Glyphs.Phone, contentDescription = null, tint = tint, modifier = Modifier.size(28.dp))
            Spacer(Modifier.width(8.dp))
            Text("Call", color = tint, fontSize = 18.sp, fontWeight = FontWeight.Medium)
        }
    }
}

/** The Message button beside Call: it searches for the typed number (views.md "Hub search"). */
@Composable
fun DialMessageButton(enabled: Boolean, onMessage: () -> Unit, modifier: Modifier = Modifier) {
    Surface(
        shape = RoundedCornerShape(percent = 50),
        color = MaterialTheme.colorScheme.secondaryContainer,
        modifier = modifier.height(DialKeyMinHeight.dp).clip(RoundedCornerShape(percent = 50))
            .clickable(enabled = enabled, onClick = onMessage),
    ) {
        Box(contentAlignment = Alignment.Center) {
            Text("Message", fontSize = 18.sp, fontWeight = FontWeight.Medium,
                color = MaterialTheme.colorScheme.onSecondaryContainer.copy(alpha = if (enabled) 1f else 0.5f))
        }
    }
}

/** The ⌫ key: a tap deletes one character, holding clears them all. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun DialBackspace(onDelete: () -> Unit, onClear: () -> Unit, enabled: Boolean, modifier: Modifier = Modifier) {
    Box(
        modifier.size(56.dp).clip(CircleShape)
            .combinedClickable(enabled = enabled, onClick = onDelete, onLongClick = onClear)
            .semantics { contentDescription = "Delete" },
        contentAlignment = Alignment.Center,
    ) {
        Text("⌫", fontSize = 22.sp, color = if (enabled) MaterialTheme.colorScheme.onSurface else Color.Transparent)
    }
}

/** Side padding of the dial pad: the keys and buttons span the width inside it. */
const val DialPadSidePadding = 16

/** The typed number's match on the dial pad (phone.md "Placing a call"). */
sealed interface DialContact {
    /** No saved contact or known person holds the number. */
    data object Unsaved : DialContact
    /** A saved contact or known person holds it; [personId] is 0 when only the platform knows it. */
    data class Known(val name: String, val personId: Long = 0) : DialContact
}

/** What the dial pad's contact button does for the typed number. */
class DialContactActions(
    val contact: DialContact?,
    val onCreate: () -> Unit,
    val onAddExisting: () -> Unit,
    val onOpenProfile: (DialContact.Known) -> Unit,
    val onOpenUnsavedProfile: (() -> Unit)? = null,
)

/**
 * The typed number's match, updated live as digits are typed: one normalized-number lookup, after
 * a short pause so typing never waits for it. Null while the field is empty or the lookup runs.
 */
@Composable
fun rememberDialContact(number: String, lookup: (suspend (String) -> DialContact?)?): DialContact? {
    val result by produceState<DialContact?>(null, number, lookup) {
        value = null
        if (lookup == null || number.none(Char::isDigit)) return@produceState
        delay(120)
        value = try { lookup(number) } catch (e: Exception) { e.rethrowCancellation(); null }
    }
    return result
}

/**
 * The full-width dial pad: the typed number at the top ([onMessage]'s Message beside it),
 * [matches] under it (given the remaining height when the panel has a bounded height), the keys or
 * the rotary phone, and the bottom row: the contact button, Call in the centre and ⌫ (hold to
 * clear). [onCall] gets the number and whether the user held Call to pick a SIM. The dial screen
 * and the empty search both use it.
 */
@Composable
fun DialPadPanel(
    number: String,
    onNumber: (String) -> Unit,
    onCall: (String, Boolean) -> Unit,
    modifier: Modifier = Modifier,
    onMessage: ((String) -> Unit)? = null,
    style: DialPadStyle = rememberDialPadStyle(),
    touchExploration: Boolean = rememberTouchExplorationOn(),
    /** The contact button left of Call: Add contact for an unsaved number, the profile for a known one. */
    contactActions: DialContactActions? = null,
    matches: (@Composable ColumnScope.() -> Unit)? = null,
) {
    val sides = Modifier.fillMaxWidth().padding(horizontal = DialPadSidePadding.dp)
    Column(modifier.fillMaxWidth().padding(vertical = 8.dp)) {
        Row(sides.dialProbe("number"), verticalAlignment = Alignment.CenterVertically) {
            Spacer(Modifier.width(DialSideButton.dp))
            Text(
                number.ifEmpty { " " }, fontSize = 32.sp, maxLines = 1, textAlign = TextAlign.Center,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f).padding(vertical = 8.dp),
            )
            Box(Modifier.width(DialSideButton.dp), contentAlignment = Alignment.Center) {
                if (onMessage != null) TextButton(onClick = { onMessage(number) }, enabled = number.isNotEmpty(),
                    modifier = Modifier.dialProbe("message")) { Text("Text") }
            }
        }
        matches?.invoke(this)
        Spacer(Modifier.height(8.dp))
        if (style == DialPadStyle.Rotary) {
            // The rotary phone (phone.md "Rotary dial"): the wheel enters digits, the handset calls.
            RotaryPhone(
                canCall = number.isNotEmpty(), onDigit = { onNumber(dialable(number + it)) },
                onCall = { pick -> onCall(number, pick) }, modifier = sides.dialProbe("rotary"),
            )
        } else {
            DialPadKeys(onKey = { onNumber(dialable(number + it)) }, modifier = sides.dialProbe("keypad"))
        }
        val showCall = dialCallButtonVisible(style, touchExploration)
        Spacer(Modifier.height(16.dp))
        Row(sides, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Box(Modifier.size(DialSideButton.dp), contentAlignment = Alignment.Center) {
                if (number.isNotEmpty() && contactActions != null) DialContactButton(contactActions, Modifier.dialProbe("contact"))
            }
            if (showCall) DialCallButton(
                enabled = number.isNotEmpty(), onCall = { onCall(number, false) }, onLongCall = { onCall(number, true) },
                modifier = Modifier.weight(1f).dialProbe("call"),
            ) else Spacer(Modifier.weight(1f))
            DialBackspace(onDelete = { onNumber(number.dropLast(1)) }, onClear = { onNumber("") }, enabled = number.isNotEmpty(),
                modifier = Modifier.dialProbe("backspace"))
        }
    }
}

/** The side buttons' size on the dial pad's bottom row. */
const val DialSideButton = 56

/** Add contact (Create contact or Add to existing contact) for an unsaved number; the profile for a known one. */
@Composable
fun DialContactButton(actions: DialContactActions, modifier: Modifier = Modifier) {
    var menu by remember { mutableStateOf(false) }
    when (val contact = actions.contact) {
        null -> {}
        is DialContact.Known -> IconButton(onClick = { actions.onOpenProfile(contact) }, modifier = modifier.size(DialSideButton.dp)) {
            Icon(Glyphs.Contact, contentDescription = "View ${contact.name.ifBlank { "contact" }}", modifier = Modifier.size(26.dp))
        }
        DialContact.Unsaved -> Box(modifier) {
            IconButton(onClick = { actions.onOpenUnsavedProfile?.invoke() ?: run { menu = true } }, modifier = Modifier.size(DialSideButton.dp)) {
                Icon(Glyphs.PersonAdd, contentDescription = "Add contact", modifier = Modifier.size(26.dp))
            }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(text = { Text("Create contact") }, onClick = { menu = false; actions.onCreate() })
                DropdownMenuItem(text = { Text("Add to existing contact") }, onClick = { menu = false; actions.onAddExisting() })
            }
        }
    }
}

/**
 * The dial pad as the empty All search while mux is the phone app (views.md "Hub search"): digits
 * go into the search field, the phone's contacts that match sit above the keys.
 */
@Composable
fun DialSearch(
    query: String,
    onQuery: (String) -> Unit,
    onMessage: (String) -> Unit,
    onHide: () -> Unit,
    modifier: Modifier = Modifier,
    /** The contact button for the typed number (phone.md "Placing a call"). */
    contactActions: DialContactActions? = null,
) {
    val contacts by produceState<List<Pair<String, List<String>>>>(emptyList()) {
        value = runCatching { PhoneAppHook.dialContacts?.invoke() }.getOrNull().orEmpty()
    }
    val digits = query.filter { it in '0'..'9' }
    val matches = remember(contacts, digits) { dialMatches(contacts, digits) }
    fun call(number: String, pick: Boolean) {
        PhoneAppHook.placeCall?.invoke(number, pick) ?: PhoneAppHook.openDialPad?.invoke(number)
    }
    Column(modifier.fillMaxWidth()) {
        DialPadPanel(query, onNumber = onQuery, onCall = ::call, modifier = Modifier.weight(1f), onMessage = onMessage,
            contactActions = contactActions) {
            LazyColumn(Modifier.weight(1f).fillMaxWidth().dialProbe("matches")) {
                items(matches, key = { it.name + "|" + it.number }) { m ->
                    Row(Modifier.fillMaxWidth().clickable { onQuery(dialable(m.number)) }.padding(horizontal = 16.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(m.name, style = MaterialTheme.typography.bodyLarge, maxLines = 1)
                            Text(m.number, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        TextButton(onClick = { onMessage(m.number) }) { Text("Message") }
                        TextButton(onClick = { call(m.number, false) }) { Text("Call") }
                    }
                }
            }
        }
        TextButton(onClick = onHide, modifier = Modifier.align(Alignment.CenterHorizontally)) { Text("Hide dial pad") }
    }
}
