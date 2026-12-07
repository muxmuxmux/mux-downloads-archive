package io.most.shared

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.runtime.key
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.unit.toSize
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.rememberModalBottomSheetState
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** The pref that remembers the last picked chip (views.md "Connect"). */
private const val ConnectChipPref = "connect.chip"

/** The code whose person opened last, which shows its sheet instead when scanned again. */
private object LastOpenedScan { var raw: String? = null }

/** Reports where Connect's parts are laid out, for the layout tests: "camera", "code", "chips", "sheet". */
val LocalConnectLayoutProbe = staticCompositionLocalOf<((String, Rect) -> Unit)?> { null }

/** The camera scanner Connect shows; tests swap in one that delivers codes. */
val LocalConnectScanner = staticCompositionLocalOf<@Composable (Modifier, (String) -> Unit, (String?, Boolean) -> Unit, Int) -> Unit> {
    { modifier, onCode, onUnavailable, askAgain ->
        QrScanner(modifier, paused = false, askAgain = askAgain, onCode = onCode, onUnavailable = onUnavailable)
    }
}

@Composable
private fun Modifier.connectProbe(tag: String): Modifier {
    val probe = LocalConnectLayoutProbe.current ?: return this
    return onGloballyPositioned { probe(tag, Rect(it.positionInRoot(), it.size.toSize())) }
}

private fun chipGlyph(network: String): ImageVector = when (network) {
    "contact", "phone" -> Glyphs.Contact
    "email" -> Glyphs.Mail
    else -> networkGlyph(network)
}

/** The network ID whose colours a Connect chip takes: a phone number is a call, a contact a contact. */
fun chipColourNetwork(network: String): String = when (network) {
    "phone" -> "androidcalllog"
    "contact" -> "androidcontacts"
    else -> network
}

/** A Connect chip's icon: the colour network icon while those are on, else the plain glyph. */
@Composable
private fun ChipIcon(network: String, size: Int) {
    if (NetworkLogos.colour) NetworkTile(chipColourNetwork(network), size.dp, contentDescription = null)
    else Icon(chipGlyph(network), contentDescription = null, modifier = Modifier.size(size.dp))
}

/** Draws a QR code with its quiet zone, dark on white whatever the theme. */
@Composable
fun QrImage(content: String, modifier: Modifier = Modifier) {
    val matrix = remember(content) { encodeQr(content) }
    Box(modifier.aspectRatio(1f).clip(RoundedCornerShape(12.dp)).background(Color.White), contentAlignment = Alignment.Center) {
        if (matrix == null) {
            Text("This code is too long to show", color = Color.Black, textAlign = TextAlign.Center, modifier = Modifier.padding(16.dp))
            return@Box
        }
        Canvas(Modifier.fillMaxSize()) {
            val quiet = 3
            val cells = matrix.size + 2 * quiet
            val cell = size.minDimension / cells
            for (y in 0 until matrix.size) for (x in 0 until matrix.size) {
                if (matrix[x, y]) drawRect(Color.Black, Offset((x + quiet) * cell, (y + quiet) * cell), Size(cell + 0.5f, cell + 0.5f))
            }
        }
    }
}

/**
 * Connect (views.md "Connect"): the back camera fills the screen and scans continuously; the picked
 * network's code floats over it on a white card near the top, with the network chips wrapping under
 * it. With [sharePersonId] it shows that person's codes instead, on a dark background, without scanning.
 */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun ConnectScreen(
    api: Api,
    sharePersonId: Long? = null,
    onBack: () -> Unit,
    onOpenConversation: (Long, String) -> Unit,
    onOpenPerson: (Long) -> Unit,
) {
    val share = sharePersonId != null
    var codes by remember { mutableStateOf<List<QrCode>?>(null) }
    var title by remember { mutableStateOf(if (share) "Share" else "Connect") }
    // Whose codes these are: the person's name and picture, their chosen photo included.
    var ownerName by remember { mutableStateOf("") }
    var ownerAvatar by remember { mutableStateOf("") }
    var picked by remember { mutableStateOf<String?>(null) }
    var cameraNote by remember { mutableStateOf<String?>(null) }
    var cameraCanAsk by remember { mutableStateOf(false) }
    var askAgain by remember { mutableStateOf(0) }
    var scan by remember { mutableStateOf<Scanned?>(null) }
    var match by remember { mutableStateOf<ConnectMatch?>(null) }
    var targets by remember { mutableStateOf<List<MessageTarget>>(emptyList()) }
    var openTarget by remember { mutableStateOf<MessageTarget?>(null) }
    var dismissed by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    var adding by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val openUrl = rememberUrlOpener { notice = it }
    val shareCode = rememberQrSharer { notice = it }
    val clipboard = LocalClipboardManager.current

    LaunchedEffect(sharePersonId) {
        try {
            picked = api.prefs()[ConnectChipPref]?.ifBlank { null }
        } catch (e: Exception) { e.rethrowCancellation() }
        while (true) {
            try {
                if (sharePersonId != null) {
                    val p = api.person(sharePersonId)
                    title = "Share ${p.displayName.ifBlank { "contact" }}"
                    ownerName = p.displayName
                    ownerAvatar = p.avatar
                    codes = personQrCodes(p)
                    break
                }
                val self = api.connectSelf()
                ownerName = self.name
                ownerAvatar = self.avatar
                codes = selfQrCodes(self)
            } catch (e: Exception) {
                e.rethrowCancellation()
                notice = e.message
                if (codes == null) codes = emptyList()
            }
            // Bitchat's verification code carries a timestamp; a fresh one is signed every two minutes.
            delay(120_000)
        }
    }
    LaunchedEffect(dismissed) {
        if (dismissed != null) { delay(5_000); dismissed = null }
    }
    // A scan is looked up on the device only; nothing goes to a network until a tap.
    LaunchedEffect(scan) {
        val s = scan ?: return@LaunchedEffect
        match = null
        targets = emptyList()
        openTarget = null
        val m = try { api.connectMatch(s) } catch (e: Exception) { e.rethrowCancellation(); null }
        // One matching person opens their profile instead of the card.
        if (m != null && opensProfileDirectly(s, m, LastOpenedScan.raw)) {
            LastOpenedScan.raw = s.raw
            dismissed = s.raw
            scan = null
            onOpenPerson(m.persons.first().id)
            return@LaunchedEffect
        }
        match = m
        try {
            val caps = api.chatCapabilities()
            targets = messageTargets(s, caps)
            if (m?.persons.isNullOrEmpty()) openTarget = openProfileTarget(s, caps)
        } catch (e: Exception) { e.rethrowCancellation() }
    }
    fun close() {
        dismissed = scan?.raw
        scan = null
        match = null
    }
    fun pick(key: String) {
        picked = key
        scope.launch { try { if (!share) api.setPref(0, ConnectChipPref, key) } catch (e: Exception) { e.rethrowCancellation() } }
    }

    // The camera keeps scanning under an open sheet: another code replaces it, the same one is ignored.
    fun accept(raw: String) {
        if (raw != scan?.raw && raw != dismissed) scan = parseScan(raw)
    }
    // Tap to share offers the shown code over NFC; a tag read while the camera scans opens the same sheet.
    val shownContent = codes?.let { list -> (list.firstOrNull { it.key == picked } ?: list.firstOrNull())?.content }?.ifEmpty { null }
    val nfc = rememberNfcTapShare(shownContent, reading = !share) { raw -> accept(raw) }
    val scanner = LocalConnectScanner.current

    // Everything floats over the camera, so the bars and text are light on a dark, see-through backdrop.
    Scaffold(
        containerColor = Color.Black,
        contentColor = Color.White,
        topBar = {
            TopAppBar(
                title = { Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                navigationIcon = { IconButton(onClick = onBack) { Icon(Glyphs.Back, contentDescription = "Back", modifier = Modifier.size(22.dp)) } },
                colors = TopAppBarDefaults.topAppBarColors(
                    containerColor = Color.Black.copy(alpha = 0.35f),
                    titleContentColor = Color.White,
                    navigationIconContentColor = Color.White,
                ),
            )
        },
    ) { padding ->
        BoxWithConstraints(Modifier.fillMaxSize()) {
            // The camera fills the whole screen, edge to edge behind the top bar.
            if (!share) {
                scanner(Modifier.fillMaxSize().connectProbe("camera"), { raw -> accept(raw) },
                    { reason, canAsk -> cameraNote = reason; cameraCanAsk = canAsk }, askAgain)
            }
            val screenHeight = maxHeight
            Column(Modifier.fillMaxSize().padding(padding)) {
                Column(
                    Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp, vertical = 12.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    val list = codes
                    when {
                        list == null -> OverlayText("Loading…")
                        list.isEmpty() -> OverlayText(
                            if (share) "No codes for this contact: they have no phone number, email or network profile link."
                            else "No codes yet. Log in to an account to show your code.")
                        else -> {
                            val code = list.firstOrNull { it.key == picked } ?: list.first()
                            // The result sheet floats over the screen, so the code keeps its size and place.
                            val qrMax = screenHeight * 0.5f
                            CodeCard(code, ownerName, ownerAvatar, api, qrMax, own = !share, modifier = Modifier.connectProbe("code"),
                                onShare = {
                                    shareCode(QrSharePayload(slot = code.network, content = code.content,
                                        title = ownerName.ifBlank { if (share) "" else "My code" },
                                        caption = "${code.label} · ${code.handle}",
                                        text = shareText(code, ownerName, own = !share)))
                                },
                                onCopy = { clipboard.setText(AnnotatedString(copyValue(code))) })
                            Box(Modifier.connectProbe("chips")) { ConnectNetworkChips(list, code.key, onPick = { pick(it) }) }
                            if (nfc != null && code.content.isNotEmpty()) NfcIndicator(nfc)
                        }
                    }
                    notice?.let {
                        OverlayText(it, color = MaterialTheme.colorScheme.errorContainer)
                    }
                    if (!share) {
                        val note = cameraNote
                        if (note == null) OverlayText("Point the camera at any QR code")
                        else {
                            OverlayText(note)
                            if (cameraCanAsk) Button(onClick = { askAgain++ }) { Text("Allow camera to scan") }
                        }
                    }
                }
            }
            scan?.let { s ->
                ScanSheet(onDismiss = { close() }) {
                    ScanCard(s, match, targets, openTarget, busy, api, error = notice,
                        modifier = Modifier.padding(start = 12.dp, end = 12.dp, bottom = 12.dp).connectProbe("sheet"),
                        onOpenPerson = onOpenPerson,
                        onAdd = { adding = true },
                        onMessage = { t ->
                            busy = true
                            scope.launch {
                                try {
                                    val conv = api.connectMessage(t)
                                    close()
                                    onOpenConversation(conv.id, conv.title)
                                } catch (e: Exception) {
                                    e.rethrowCancellation(); notice = e.message
                                } finally { busy = false }
                            }
                        },
                        onOpenProfile = { t ->
                            busy = true
                            scope.launch {
                                try {
                                    val person = api.connectOpen(t)
                                    notice = null
                                    LastOpenedScan.raw = s.raw
                                    onOpenPerson(person)
                                } catch (e: Exception) {
                                    e.rethrowCancellation(); notice = e.message
                                } finally { busy = false }
                            }
                        },
                        // http(s) links go through the app's link handling, so a suspicious one warns first.
                        onOpen = { url -> if (url.startsWith("http://") || url.startsWith("https://")) Links.tap(url) else openUrl(url) },
                        onClose = { close() })
                }
            }
        }
    }
    val s = scan
    if (adding && s != null) {
        AddToContactDialog(api, s, match?.persons.orEmpty(), onDismiss = { adding = false }) { personId ->
            adding = false
            scope.launch {
                try {
                    val saved = api.connectSave(s, personId)
                    notice = null
                    close()
                    onOpenPerson(saved)
                } catch (e: Exception) { e.rethrowCancellation(); notice = e.message }
            }
        }
    }
}

/** Network chips wrap to the available width and are centered independently on each row. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ConnectNetworkChips(list: List<QrCode>, picked: String, onPick: (String) -> Unit) {
    val reduced = rememberReducedMotion()
    FlowRow(Modifier.fillMaxWidth().padding(vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
        verticalArrangement = Arrangement.spacedBy(6.dp)) {
        list.forEachIndexed { i, c ->
            key(c.key) {
                val shown = remember { Animatable(if (reduced) 1f else 0f) }
                LaunchedEffect(Unit) {
                    if (!reduced) {
                        delay(40L * i)
                        shown.animateTo(1f, tween(durationMillis = 320))
                    }
                }
                val selected = c.key == picked
                FilterChip(
                    selected = selected,
                    onClick = { onPick(c.key) },
                    leadingIcon = { ChipIcon(c.network, 18) },
                    label = { Text(if (c.network == "phone" || c.network == "email") c.handle else c.label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    modifier = Modifier.heightIn(min = 40.dp).connectProbe("chip:${c.key}").graphicsLayer {
                        val t = shown.value
                        alpha = t
                        translationY = (1f - t) * 14.dp.toPx()
                        val s = 0.9f + 0.1f * t
                        scaleX = s; scaleY = s
                    },
                    shape = RoundedCornerShape(20.dp),
                    border = FilterChipDefaults.filterChipBorder(enabled = true, selected = selected,
                        borderColor = Color.White.copy(alpha = 0.35f), selectedBorderColor = Color.White, selectedBorderWidth = 2.dp),
                    colors = FilterChipDefaults.filterChipColors(
                        containerColor = Color.Black.copy(alpha = 0.6f),
                        labelColor = Color.White,
                        iconColor = Color.White,
                        selectedContainerColor = Color.White,
                        selectedLabelColor = Color.Black,
                        selectedLeadingIconColor = Color.Black,
                    ),
                )
            }
        }
    }
}

/** Tap to share's line under the chips, or a way to turn NFC on (views.md "Connect"). */
@Composable
private fun NfcIndicator(state: NfcShareState) {
    Row(
        Modifier.background(Color.Black.copy(alpha = 0.55f), RoundedCornerShape(8.dp)).padding(horizontal = 10.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Glyphs.Nfc, contentDescription = null, tint = Color.White, modifier = Modifier.size(18.dp))
        Spacer(Modifier.width(8.dp))
        if (state.enabled) {
            Text("Tap phones to share", color = Color.White, style = MaterialTheme.typography.bodyMedium)
        } else {
            Text("NFC is off", color = Color.White, style = MaterialTheme.typography.bodyMedium)
            Spacer(Modifier.width(4.dp))
            TextButton(onClick = state.openSettings) { Text("Turn on NFC", color = Color.White, fontWeight = FontWeight.Medium) }
        }
    }
}

/** A short line over the camera, light on a translucent dark backdrop. */
@Composable
private fun OverlayText(text: String, color: Color = Color.White) {
    Text(text, color = color, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center,
        modifier = Modifier.background(Color.Black.copy(alpha = 0.55f), RoundedCornerShape(8.dp)).padding(horizontal = 10.dp, vertical = 6.dp))
}

/** The solid white card with whose code it is and the code itself, scannable over any background. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CodeCard(
    code: QrCode,
    ownerName: String,
    ownerAvatar: String,
    api: Api,
    qrMax: Dp,
    own: Boolean,
    modifier: Modifier = Modifier,
    onShare: () -> Unit,
    onCopy: () -> Unit,
) {
    Card(
        modifier.fillMaxWidth(),
        shape = RoundedCornerShape(20.dp),
        colors = CardDefaults.cardColors(containerColor = Color.White, contentColor = Color.Black),
        elevation = CardDefaults.cardElevation(defaultElevation = 6.dp),
    ) {
        Column(Modifier.fillMaxWidth().padding(16.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            if (ownerName.isNotBlank() || ownerAvatar.isNotBlank()) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.Center) {
                    Avatar(ownerName, "", ownerAvatar, api, size = 40)
                    Spacer(Modifier.width(10.dp))
                    Text(ownerName.ifBlank { "You" }, style = MaterialTheme.typography.titleMedium, color = Color.Black,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                Spacer(Modifier.height(8.dp))
            }
            if (code.content.isEmpty()) {
                // A network listed without a code yet (Google Chat before its address is known) says why.
                Text(code.label, style = MaterialTheme.typography.labelLarge, color = Color(0xFF1A56DB))
                Text(code.note, style = MaterialTheme.typography.bodyMedium, color = Color(0xFF333333), textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 4.dp))
                return@Column
            }
            BoxWithConstraints(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                QrImage(code.content, Modifier.size(minOf(maxWidth, qrMax)))
            }
            Spacer(Modifier.height(4.dp))
            Text(code.label, style = MaterialTheme.typography.labelLarge, color = Color(0xFF1A56DB))
            Text(code.handle, fontWeight = FontWeight.Medium, color = Color.Black, maxLines = 1, overflow = TextOverflow.Ellipsis)
            // Codes that only work in some conditions, or open a profile rather than a chat, say so.
            codeCaption(code, own)?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = Color(0xFF555555), textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 2.dp))
            }
            Spacer(Modifier.height(8.dp))
            val accent = Color(0xFF1A56DB)
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally)) {
                Button(onClick = onShare, colors = ButtonDefaults.buttonColors(containerColor = accent, contentColor = Color.White)) {
                    Text(shareLabel(code, ownerName, own), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                OutlinedButton(onClick = onCopy, colors = ButtonDefaults.outlinedButtonColors(contentColor = accent)) {
                    Text(copyLabel(code), maxLines = 1)
                }
            }
        }
    }
}

/**
 * The result sheet (views.md "Connect", "Scanning"): a modal bottom sheet over the screen, never in
 * its layout, so the camera and the code keep their size and place. A swipe down or a tap outside
 * closes it.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ScanSheet(onDismiss: () -> Unit, content: @Composable () -> Unit) {
    val state = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = state) { content() }
}

/** The card a recognised scan opens (views.md "Connect"). */
@Composable
private fun ScanCard(
    s: Scanned,
    match: ConnectMatch?,
    targets: List<MessageTarget>,
    openTarget: MessageTarget?,
    busy: Boolean,
    api: Api,
    error: String?,
    modifier: Modifier,
    onOpenPerson: (Long) -> Unit,
    onAdd: () -> Unit,
    onMessage: (MessageTarget) -> Unit,
    onOpenProfile: (MessageTarget) -> Unit,
    onOpen: (String) -> Unit,
    onClose: () -> Unit,
) {
    Card(modifier.fillMaxWidth(), elevation = CardDefaults.cardElevation(defaultElevation = 6.dp)) {
        Column(Modifier.heightIn(max = 420.dp).verticalScroll(rememberScrollState()).padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                ChipIcon(s.network.ifBlank { if (s.kind == ScanKind.Contact) "contact" else "" }, 22)
                Spacer(Modifier.width(10.dp))
                Column(Modifier.weight(1f)) {
                    Text(s.networkName, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Text(s.title, style = MaterialTheme.typography.titleMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
                IconButton(onClick = onClose) { Icon(Glyphs.Close, contentDescription = "Close", modifier = Modifier.size(20.dp)) }
            }
            // A failed tap (Not on Telegram) says so here, on top of the screen.
            error?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
            val details = (s.phones + s.emails).filter { it != s.title }
            if (details.isNotEmpty()) Text(details.joinToString(" · "), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis)
            match?.bitchat?.let { b ->
                Text(if (b.valid) "Verified Bitchat code · ${b.fingerprint.take(16)}…" else "This Bitchat code's signature doesn't check, or it has expired",
                    style = MaterialTheme.typography.bodySmall,
                    color = if (b.valid) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.error)
            }
            for (p in match?.persons.orEmpty()) {
                Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).clickable { onOpenPerson(p.id) }.padding(vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    Avatar(p.displayName, p.networks.firstOrNull().orEmpty(), p.avatar, api, size = 32)
                    Spacer(Modifier.width(8.dp))
                    Text("Matches ${p.displayName.ifBlank { "a contact" }}", maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Spacer(Modifier.height(8.dp))
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (openTarget != null) Button(onClick = { onOpenProfile(openTarget) }, enabled = !busy, modifier = Modifier.fillMaxWidth()) {
                    Text("Open profile")
                }
                if (s.savable) Button(onClick = onAdd, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text("Add to contact…") }
                for (t in targets) {
                    FilledTonalButton(onClick = { onMessage(t) }, enabled = !busy, modifier = Modifier.fillMaxWidth()) {
                        Text("Message on ${networkLabel(t.network)}")
                    }
                }
                val link = s.link?.takeIf { it.startsWith("http") || it.startsWith("tg:") || it.startsWith("mailto:") || it.startsWith("tel:") }
                if (link != null) OutlinedButton(onClick = { onOpen(link) }, modifier = Modifier.fillMaxWidth()) { Text("Open link") }
                if (s.kind == ScanKind.Text) Text(s.raw, style = MaterialTheme.typography.bodySmall, maxLines = 6, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

/** Picks the person a scanned code joins, or none for a new contact. Saving makes no network call. */
@Composable
private fun AddToContactDialog(api: Api, s: Scanned, matches: List<PersonSummary>, onDismiss: () -> Unit, onPick: (Long) -> Unit) {
    var query by remember { mutableStateOf("") }
    var results by remember { mutableStateOf(matches) }
    LaunchedEffect(query) {
        if (query.isBlank()) { results = matches; return@LaunchedEffect }
        delay(200)
        results = try { api.searchPeopleCandidates(query, null, PeopleCandidateMode.Contacts, limit = 20) } catch (e: Exception) { e.rethrowCancellation(); results }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Add to contact") },
        text = {
            Column {
                SharedSearchField(query, { query = it }, "Search people")
                LazyColumn(Modifier.heightIn(max = 300.dp)) {
                    items(results, key = { it.id }) { p -> CandidatePersonRow(p, api, onClick = { onPick(p.id) }, showIdentities = true) }
                }
            }
        },
        confirmButton = { TextButton(onClick = { onPick(0L) }) { Text(if (s.name.isNotBlank()) "New contact: ${s.name}" else "New contact") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}
