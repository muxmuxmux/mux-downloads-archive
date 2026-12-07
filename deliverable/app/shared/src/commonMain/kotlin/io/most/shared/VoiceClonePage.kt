package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.Checkbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.key
import androidx.compose.runtime.produceState
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** How many of the newest voice notes the page checks for quality. */
private const val ANALYZE_LIMIT = 40

/** "3 Dec" this year, "3 Dec 2025" before. */
private fun clipDate(ms: Long): String {
    val d = localParts(ms)
    return if (d.year == localParts(nowMillis()).year) shortDate(ms) else "${shortDate(ms)} ${d.year}"
}

private fun clipLength(ms: Long): String = "${ms / 60000}:${((ms / 1000) % 60).toString().padStart(2, '0')}"

/**
 * A person's Voice clone page (talk-mode.md "The Voice clone page"): their own voice notes and
 * samples recorded in mux, each with Play, a checkbox and a quality hint; Build voice with the
 * consent confirmation; and the voice's Preview, Use, Rebuild, Turn off and Delete.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun VoiceClonePage(api: Api, personId: Long, onBack: () -> Unit, forMux: Boolean = false) {
    val engine = VoiceCloning.engine
    val prefs = api.itemTextState
    val ownerId = rememberMuxVoiceOwner(api)
    val profileId = LocalProfiles.current?.scopeId
    val currentProfile by rememberUpdatedState(profileId)
    LaunchedEffect(prefs) { prefs.loadGlobal() }
    val scope = rememberCoroutineScope()
    val player = LocalAudioPlayer.current ?: rememberAudioPlayer()
    val recorder = rememberVoiceRecorder()
    var person by remember(personId) { mutableStateOf<PersonDetail?>(null) }
    var notes by remember(personId) { mutableStateOf<List<CloneClip>?>(null) }
    var paths by remember(personId) { mutableStateOf<Map<String, String>>(emptyMap()) }
    var samples by remember(personId) { mutableStateOf(engine.samples(personId)) }
    val quality = remember(personId) { mutableStateMapOf<String, ClipQuality>() }
    val failed = remember(personId) { mutableStateMapOf<String, String>() }
    var selection by remember(personId) { mutableStateOf(engine.selection(personId)) }
    var voice by remember(personId) { mutableStateOf(engine.voices().firstOrNull { it.personId == personId }) }
    var installed by remember { mutableStateOf(engine.modelInstalled()) }
    var downloaded by remember { mutableLongStateOf(-1L) }
    var language by remember(personId) { mutableStateOf<String?>(null) }
    var attempt by remember(personId) { mutableIntStateOf(0) }
    var loadFailed by remember(personId) { mutableStateOf(false) }
    var missing by remember(personId) { mutableIntStateOf(0) }
    var error by remember { mutableStateOf<String?>(null) }
    var building by remember { mutableStateOf(false) }
    var speaking by remember { mutableStateOf(false) }
    var asking by remember { mutableStateOf(false) }
    var confirmingDelete by remember { mutableStateOf(false) }
    var recording by remember { mutableStateOf(false) }
    var elapsed by remember { mutableLongStateOf(0L) }

    DisposableEffect(engine) { onDispose { engine.stop(); engine.release() } }

    LaunchedEffect(personId, attempt) {
        loadFailed = false
        val p = try { api.person(personId) } catch (e: Exception) {
            e.rethrowCancellation(); voiceCloneProblem(e, "Couldn't load the contact."); loadFailed = true; return@LaunchedEffect
        }
        person = p
        val list = try { api.personVoiceClips(personId, own = p.isSelf) } catch (e: Exception) {
            e.rethrowCancellation(); voiceCloneProblem(e, "Couldn't load voice clips."); loadFailed = true; return@LaunchedEffect
        }
        val resolved = mutableMapOf<String, String>()
        for (n in list) if (n.hasMedia) api.mediaPath("mxc://most.local/${n.item.blobRef}")?.let { resolved[clipKey(n.item)] = it }
        paths = resolved
        // Clips whose media is not on the device can't be played or used (talk-mode.md "The Voice clone page").
        val (shown, gone) = listChatClips(list, resolved.keys)
        missing = gone
        notes = shown
        // The person's usual language, from their recent texts (talk-mode.md "Languages"). mux speaks
        // English in the user's own voice, so their own page has no such notice.
        if (p.isSelf) return@LaunchedEffect
        val ids = p.identities.map { it.id }.toSet()
        val texts = try {
            api.activity(personId).mapNotNull { it.item }
                .filter { !it.fromMe && it.kind == "message" && it.senderIdentityId in ids && it.summary.length >= 12 && !isVoiceNote(it) }
                .takeLast(15).map { it.summary }
        } catch (e: Exception) { e.rethrowCancellation(); emptyList() }
        language = dominantLanguage(texts.map { LanguageTools.translation.identify(it) })
    }

    val clips: List<CloneClip> = remember(notes, samples) {
        samples.sortedByDescending { it.ts }.map { CloneClip(clipKey(it), ClipType.of(it), it.durationMs, it.ts, it.name, sample = it) } +
            notes.orEmpty()
    }
    // Clips whose voice differs from the person's other clips (talk-mode.md, "May be someone else").
    val others = otherSpeakerClips(quality.mapNotNull { (k, q) -> q.embedding?.let { k to it } }.toMap())
    fun pathOf(c: CloneClip): String? = c.sample?.path ?: paths[c.key]

    // Checks the newest clips once the model is there, then checks the best ones when nothing was chosen yet.
    LaunchedEffect(installed, clips) {
        if (!installed || notes == null) return@LaunchedEffect
        for (c in clips.take(ANALYZE_LIMIT + samples.size)) {
            if (c.key in quality || c.key in failed) continue
            val path = pathOf(c) ?: continue
            try { quality[c.key] = engine.analyze(path) } catch (e: Exception) {
                e.rethrowCancellation(); failed[c.key] = voiceCloneProblem(e, "Couldn't check this clip.")
            }
        }
        if (selection == null) {
            val chosen = preselectClips(quality.toMap(), otherSpeakerClips(quality.mapNotNull { (k, q) -> q.embedding?.let { k to it } }.toMap()))
            selection = chosen
            engine.setSelection(personId, chosen)
        }
    }

    // A file picked from the device becomes a sample, checked (talk-mode.md "Your samples").
    var importing by remember(personId) { mutableStateOf(false) }
    var importNotice by remember(personId) { mutableStateOf<String?>(null) }
    val pickClip = key(personId) {
        rememberClipPicker(
            onPicked = { file ->
                if (file == null) importNotice = "No file selected."
                else try {
                    val sample = engine.addSample(personId, file, VoiceSample.DEVICE)
                    samples = engine.samples(personId)
                    val keys = selection.orEmpty() + clipKey(sample)
                    selection = keys
                    engine.setSelection(personId, keys)
                } catch (e: Exception) {
                    importNotice = voiceCloneProblem(e, "Couldn't keep the file. Try selecting it again.")
                }
            },
            onError = { importNotice = it },
            onImporting = { importing = it },
        )
    }

    fun pickSample(kind: ClipPick) {
        importNotice = null
        pickClip(kind)
    }

    fun toggle(key: String) {
        val now = selection.orEmpty().let { if (key in it) it - key else it + key }
        selection = now
        engine.setSelection(personId, now)
    }

    fun build(consentAt: Long) {
        val p = person ?: return
        val chosen = clips.filter { it.key in selection.orEmpty() }.mapNotNull { pathOf(it) }
        building = true; error = null
        scope.launch {
            try {
                val muxChoice = if (forMux && p.isSelf) try {
                    prefs.currentMuxVoice().takeIf { api.primarySelfPersonId() == personId }
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    null
                } else null
                engine.stop()
                val built = engine.build(personId, p.identities.map { it.id }, p.displayName, consentAt, chosen)
                val trained = if (p.isSelf) built.copy(self = true).also(engine::save) else built
                voice = trained
                if (muxChoice != null) {
                    try {
                        activateTrainedMuxVoice(engine, trained, api.primarySelfPersonId(),
                            stillInScope = { currentProfile == profileId }) {
                            prefs.selectTrainedMuxVoice(muxChoice) { currentProfile == profileId }
                        }
                    } catch (e: Exception) {
                        e.rethrowCancellation()
                        error = voiceCloneProblem(e, "Voice built. Couldn't select it for mux. Try Use for mux.")
                    } finally {
                        voice = engine.voices().firstOrNull { it.personId == personId }
                    }
                } else if (forMux && p.isSelf) {
                    error = "Voice built. Use this voice to retry selecting it for mux."
                }
            } catch (e: Exception) {
                e.rethrowCancellation(); error = voiceCloneProblem(e, "Couldn't build the voice. Try again.")
            } finally { building = false }
        }
    }

    fun useVoice(v: PersonVoice) {
        building = true
        error = null
        scope.launch {
            try {
                val currentOwner = if (v.self) api.primarySelfPersonId() else null
                useBuiltVoice(engine, v, currentOwner, prefs::saveMuxVoice)
            } catch (e: Exception) {
                e.rethrowCancellation()
                error = voiceCloneProblem(e, "Couldn't save the voice selection. Try again.")
            } finally {
                voice = engine.voices().firstOrNull { it.personId == personId }
                building = false
            }
        }
    }

    fun toggleVoice(v: PersonVoice) {
        if (!v.enabled && v.consentAt <= 0) {
            error = "Build the voice again after confirming permission."
            return
        }
        try {
            val updated = v.copy(enabled = !v.enabled)
            engine.save(updated)
            val saved = engine.voices().firstOrNull { it.personId == personId }
            check(saved == updated)
            voice = saved
            error = null
        } catch (e: Exception) {
            error = voiceCloneProblem(e, "Couldn't change the voice setting. Try again.")
        }
    }

    fun preview(v: PersonVoice) {
        if (speaking) { engine.stop(); speaking = false; return }
        speaking = true
        engine.speak(v, CLONE_PREVIEW_TEXT, 1f) { ok -> speaking = false; if (!ok) error = "The voice couldn't speak" }
    }

    if (asking && person?.isSelf == true) {
        AlertDialog(onDismissRequest = { asking = false },
            title = { Text("Your own voice") },
            text = { Text("These clips are my own voice.\n\n" +
                if (forMux) "After training, mux will select this voice for its replies. It stays on this device."
                else "The voice stays on this device. mux can use it to read its replies to you in Talk mode.") },
            confirmButton = { TextButton(onClick = { asking = false; build(nowMillis()) }) { Text("They're my voice") } },
            dismissButton = { TextButton(onClick = { asking = false }) { Text("Cancel") } })
    } else if (asking) {
        val name = person?.displayName?.ifBlank { null } ?: "this person"
        AlertDialog(onDismissRequest = { asking = false },
            title = { Text("Their permission") },
            text = { Text("I have $name's permission to create a synthetic copy of their voice.\n\n" +
                "The voice stays on this device and only reads $name's own messages to you in Talk mode.") },
            confirmButton = { TextButton(onClick = { asking = false; build(nowMillis()) }) { Text("I have their permission") } },
            dismissButton = { TextButton(onClick = { asking = false }) { Text("Cancel") } })
    }
    if (confirmingDelete) {
        AlertDialog(onDismissRequest = { confirmingDelete = false },
            title = { Text("Delete voice?") },
            text = { Text("Deletes the voice, its processed audio and the samples recorded in mux. The chats' voice notes stay.") },
            confirmButton = { TextButton(onClick = {
                confirmingDelete = false
                engine.stop(); engine.deleteVoice(personId)
                voice = null; samples = emptyList()
                selection = null
            }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirmingDelete = false }) { Text("Cancel") } })
    }

    Scaffold(topBar = {
        TopAppBar(title = { Text(if (person?.isSelf == true) "My voice" else "Voice clone") }, navigationIcon = { BackIconButton(onBack) })
    }) { padding ->
        if (!engine.available) {
            Text("Voice cloning isn't available on this device.", Modifier.padding(padding).padding(16.dp))
            return@Scaffold
        }
        val self = person?.isSelf == true
        val name = if (self) "you" else person?.displayName?.ifBlank { null } ?: "this person"
        LazyColumn(Modifier.padding(padding).fillMaxSize().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            item {
                Text(if (self) "Build a synthetic copy of your own voice from voice notes you sent or a sample you record. " +
                    "Preview it, then choose Use this voice to select it for mux replies in Talk mode. It stays on this device."
                    else "Build a synthetic copy of $name's voice from voice notes they sent or a sample you record. " +
                    "Talk mode can then read their messages to you in it. It stays on this device.",
                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(top = 8.dp))
            }
            language?.takeIf { it !in VoiceCloneModel.languages }?.let { lang ->
                item {
                    Text("Not available for ${languageName(lang)} yet. The voice can read only English messages.",
                        color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium)
                }
            }
            error?.let { item { Text(it, color = MaterialTheme.colorScheme.error) } }

            if (!installed) item {
                Card(Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text("Voice clone model · ${formatSize(VoiceCloneModel.sizeBytes)}", style = MaterialTheme.typography.titleSmall)
                        Text("Needed to check clips and build voices. " + VoiceCloneModel.CREDIT, style = MaterialTheme.typography.bodySmall)
                        if (downloaded >= 0) {
                            LinearProgressIndicator(progress = { (downloaded.toFloat() / VoiceCloneModel.sizeBytes).coerceIn(0f, 1f) },
                                modifier = Modifier.fillMaxWidth())
                        } else Button(onClick = {
                            downloaded = 0; error = null
                            scope.launch {
                                try { engine.download { downloaded = it }; installed = engine.modelInstalled() } catch (e: Exception) {
                                    e.rethrowCancellation(); error = voiceCloneProblem(e, "The download failed. Try again.")
                                } finally { downloaded = -1 }
                            }
                        }) { Text("Get the model") }
                    }
                }
            }

            voice?.let { v -> item {
                val muxSelected = prefs.globalPrefs?.get(TalkSettings.MUX_VOICE) == TalkSettings.MUX_VOICE_SELF
                VoiceCard(v, speaking, building, muxSelected && v.self && personId == ownerId, onPreview = { preview(v) },
                onUse = { useVoice(v) },
                onUseForMux = if (v.active && v.self && personId == ownerId && !muxSelected) ({ useVoice(v) }) else null,
                onDiscard = { engine.stop(); engine.deleteVoice(personId, withSamples = false); voice = null },
                onToggle = { toggleVoice(v) },
                onDelete = { confirmingDelete = true })
                if (!v.self && v.active) {
                    val friendsEnabled = TalkSettings.from(prefs.globalPrefs).clonedVoices
                    Text(when {
                        !installed -> "Install the voice clone model to hear this voice."
                        !friendsEnabled -> "Friends’ voices are off. Talk and Speak aloud use the regular voice."
                        else -> "Enabled for their English messages in Talk and Speak aloud."
                    }, style = MaterialTheme.typography.bodySmall)
                    if (!friendsEnabled) TextButton(onClick = {
                        scope.launch {
                            try {
                                prefs.saveFriendsVoices(true)
                                error = null
                            } catch (e: Exception) {
                                e.rethrowCancellation()
                                error = voiceCloneProblem(e, "Couldn't enable friends’ voices. Try again.")
                            }
                        }
                    }) { Text("Enable friends’ voices") }
                }
            } }

            item {
                Row(Modifier.fillMaxWidth().padding(top = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("Build", style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
                    val n = selection.orEmpty().count { k -> clips.any { it.key == k } }
                    Button(enabled = installed && !building && !recording && n > 0, onClick = {
                        val consent = voice?.consentAt?.takeIf { it > 0 }
                        if (consent != null) build(consent) else asking = true
                    }) { Text(when {
                        forMux && self -> "Build and use for mux"
                        voice == null -> "Build voice"
                        else -> "Rebuild"
                    }) }
                }
                val n = selection.orEmpty().count { k -> clips.any { it.key == k } }
                Text(if (building) "Building the voice…" else "$n ${if (n == 1) "clip" else "clips"} selected. Clean clips of one person " +
                    "speaking for at least five seconds, with little background sound, work best.", style = MaterialTheme.typography.bodySmall)
                if (building) LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 4.dp))
            }

            item { Text("Your samples", style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(top = 8.dp)) }
            item {
                if (!recording) {
                    OutlinedButton(enabled = recorder.available && !building && !importing, onClick = {
                        engine.stop()
                        recorder.start(VoiceFormat.Mp4Aac, onStarted = { recording = true }, onError = { error = it })
                    }) { Text("Record a sample") }
                    Text(if (self) "Read the prompt aloud. Samples stay on this device." else "For example while $name reads the prompt aloud. Samples stay on this device.",
                        style = MaterialTheme.typography.bodySmall)
                    if (importing) {
                        Text("Importing sample…", style = MaterialTheme.typography.bodySmall)
                        LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 4.dp))
                    } else importNotice?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(top = 4.dp)) {
                        OutlinedButton(enabled = !building && !importing, onClick = { pickSample(ClipPick.Audio) }) { Text("Audio file") }
                        OutlinedButton(enabled = !building && !importing, onClick = { pickSample(ClipPick.Video) }) { Text("Video") }
                    }
                    Text(if (self) "Pick a recording of yourself from this device. A copy is kept in mux only." else "Pick a recording of $name from this device. A copy is kept in mux only.",
                        style = MaterialTheme.typography.bodySmall)
                } else {
                    LaunchedEffect(Unit) { while (true) { elapsed = recorder.elapsedMs; delay(200) } }
                    Card(Modifier.fillMaxWidth()) {
                        Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            Text("Recording ${clipLength(elapsed)}", style = MaterialTheme.typography.titleSmall)
                            Text(if (self) "Read aloud:" else "Ask $name to read:", style = MaterialTheme.typography.labelMedium)
                            Text(CLONE_SAMPLE_PROMPT, style = MaterialTheme.typography.bodyLarge)
                            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Button(onClick = {
                                    recording = false
                                    val file = recorder.stop()
                                    if (file != null) {
                                        try {
                                            val s = engine.addSample(personId, file)
                                            samples = engine.samples(personId)
                                            val keys = selection.orEmpty() + clipKey(s)
                                            selection = keys; engine.setSelection(personId, keys)
                                        } catch (e: Exception) { error = voiceCloneProblem(e, "Couldn't keep the sample.") }
                                    }
                                }) { Text("Stop and keep") }
                                TextButton(onClick = { recording = false; recorder.cancel() }) { Text("Cancel") }
                            }
                        }
                    }
                }
            }
            items(clips.filter { it.sample != null }, key = { it.key }) { c ->
                ClipRow(c, pathOf(c), c.key in selection.orEmpty(), quality[c.key], failed[c.key], installed, player, c.key in others,
                    onToggle = { toggle(c.key) }, onDelete = {
                        engine.deleteSample(personId, c.sample!!.id)
                        samples = engine.samples(personId)
                        selection = selection?.minus(c.key)?.also { engine.setSelection(personId, it) }
                    })
            }

            item { Text("Clips from their chats", style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(top = 8.dp)) }
            val chatClips = clips.filter { it.item != null }
            when {
                loadFailed -> item {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("Couldn't load voice clips. Try again.", color = MaterialTheme.colorScheme.error,
                            modifier = Modifier.weight(1f))
                        TextButton(onClick = { attempt++ }) { Text("Retry") }
                    }
                }
                notes == null -> item { Text("Loading…") }
                chatClips.isEmpty() -> item {
                    Text(if (self) "None of your voice notes, videos or stories are on this device." else "No voice notes, videos or stories from $name are on this device.", style = MaterialTheme.typography.bodySmall)
                }
                else -> items(chatClips, key = { it.key }) { c ->
                    ClipRow(c, pathOf(c), c.key in selection.orEmpty(), quality[c.key], failed[c.key], installed, player, c.key in others,
                        onToggle = { toggle(c.key) })
                }
            }
            if (missing > 0 && notes != null && !loadFailed) item {
                Text("$missing of ${if (self) "your" else "$name's"} ${if (missing == 1) "clip has" else "clips have"} no media on this device. " +
                    "mux can't fetch old media from the networks again.", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            item { Spacer(Modifier.height(24.dp)) }
        }
    }
}

@Composable
private fun VoiceCard(
    v: PersonVoice, speaking: Boolean, building: Boolean, muxSelected: Boolean,
    onPreview: () -> Unit, onUse: () -> Unit, onUseForMux: (() -> Unit)?, onDiscard: () -> Unit, onToggle: () -> Unit, onDelete: () -> Unit,
) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(when {
                !v.accepted -> "New voice: listen before using it"
                v.enabled && v.self -> if (muxSelected) "Selected for mux Talk" else "Voice ready"
                v.enabled -> "Voice enabled"
                else -> "Voice turned off"
            }, style = MaterialTheme.typography.titleSmall)
            Text("Built ${clipDate(v.builtAt)} from ${v.clips} ${if (v.clips == 1) "clip" else "clips"}, " +
                "${(v.speechMs + 500) / 1000} s of speech. Permission confirmed ${clipDate(v.consentAt)}.",
                style = MaterialTheme.typography.bodySmall)
            if (onUseForMux != null) TextButton(enabled = !building, onClick = onUseForMux) { Text("Use for mux") }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedButton(enabled = !building, onClick = onPreview) { Text(if (speaking) "Stop" else "Preview") }
                if (!v.accepted) {
                    Button(enabled = !building, onClick = onUse) { Text("Use this voice") }
                    TextButton(enabled = !building, onClick = onDiscard) { Text("Discard") }
                } else {
                    TextButton(enabled = !building, onClick = onToggle) { Text(if (v.enabled) "Turn off" else "Turn on") }
                    TextButton(enabled = !building, onClick = onDelete) { Text("Delete voice") }
                }
            }
        }
    }
}

@Composable
private fun ClipRow(
    c: CloneClip, path: String?, checked: Boolean, q: ClipQuality?, failure: String?, installed: Boolean,
    player: AudioPlayer, other: Boolean, onToggle: () -> Unit, onDelete: (() -> Unit)? = null,
) {
    var playing by remember(path) { mutableStateOf(false) }
    LaunchedEffect(playing, path) {
        while (playing && path != null) { delay(200); playing = player.isPlaying(path) }
    }
    val videoPath = c.videoThumbnailPath(path)
    val thumbnail = videoPath?.let { local ->
        val px = with(LocalDensity.current) { 52.dp.roundToPx() }.coerceIn(1, 256)
        key(c.key, local, px) {
            val bitmap by produceState<ImageBitmap?>(null) { value = localVideoThumbnail(local, px) }
            bitmap
        }
    }
    Row(Modifier.fillMaxWidth().clickable(onClick = onToggle), verticalAlignment = Alignment.CenterVertically) {
        Checkbox(checked = checked, onCheckedChange = { onToggle() })
        thumbnail?.let {
            Image(it, contentDescription = null, modifier = Modifier.padding(end = 8.dp).size(52.dp),
                contentScale = ContentScale.Crop)
        }
        Column(Modifier.weight(1f)) {
            Text(listOfNotNull(c.type.label, c.durationMs.takeIf { it > 0 }?.let(::clipLength), clipDate(c.ts)).joinToString(" · "),
                style = MaterialTheme.typography.bodyMedium)
            if (c.source.isNotBlank()) Text(c.source, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (other) Text("May be someone else", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            val hint = when {
                q != null -> q.hint()
                failure != null -> failure
                installed -> "Checking…"
                else -> null
            }
            hint?.let {
                Text(it, style = MaterialTheme.typography.bodySmall,
                    color = if (q?.usable() == true) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        TextButton(enabled = path != null, onClick = { path?.let { player.toggle(it); playing = player.isPlaying(it) } }) {
            Text(if (playing) "Pause" else "Play")
        }
        onDelete?.let { TextButton(onClick = it) { Text("Delete") } }
    }
}
