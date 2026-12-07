package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// Translation of received and sent messages, on the device only (views.md "Translating what the
// user receives", "Translating what the user sends").

object TranslatePrefs {
    /** Global: the translation language for received messages. */
    const val TARGET = "translate.target"
    /** Per conversation: "1" while Always translate incoming is on. */
    const val INCOMING = "translate.incoming"
    /** Per conversation: the target language while Always for this conversation is on. */
    const val SEND = "translate.send"
    /** Per conversation: the last language translate-and-send used. */
    const val SEND_LAST = "translate.send_last"
    /** Per conversation: the source language the user last picked for translate-and-send. */
    const val SEND_FROM = "translate.send_from"
    /** Per conversation: the incoming source language; absent means Detect. */
    const val INCOMING_FROM = "translate.incoming_from"
    /** Per conversation: the incoming target language; absent means the translation language. */
    const val INCOMING_TO = "translate.incoming_to"
}

/** The text of a message that can be translated: its body for text messages, a voice note's transcript. */
fun translatableText(st: ItemTextState, item: Item): String? {
    if (item.kind != "message" || item.redacted) return null
    if (isVoiceNote(item)) return st.text(item.id, "transcript")?.text
    val msgtype = ((item.payload as? JsonObject)?.get("msgtype") as? JsonPrimitive)?.content
    if (msgtype != null && msgtype !in setOf("m.text", "m.notice", "m.emote")) return null
    return item.summary.takeIf { it.isNotBlank() }
}

/** The translation language: the setting, else the device's language when translatable, else English. */
fun ItemTextState.translationTarget(): String {
    val tr = LanguageTools.translation
    globalPrefs?.get(TranslatePrefs.TARGET)?.takeIf { it in tr.languages }?.let { return it }
    return deviceLanguage().takeIf { it in tr.languages } ?: "en"
}

/** The source text and language an engine gets, and the Cyrillic it was read as, if any. */
data class PreparedSource(val text: String, val lang: String, val cyrillic: String? = null)

/**
 * For a Mongolian source, every word in Latin letters is transliterated to Cyrillic and Cyrillic
 * words are kept (views.md "Mongolian in Latin letters"); everything else passes through.
 */
fun prepareSource(text: String, source: String): PreparedSource {
    val lang = MongolianLatin.normalize(source) ?: source
    if (lang == "mn" && MongolianLatin.hasLatin(text)) {
        val cyr = MongolianLatin.toCyrillic(text)
        return PreparedSource(cyr, "mn", cyr)
    }
    return PreparedSource(text, lang)
}

/** The source languages offered: the translatable ones. Mongolian covers both scripts. */
fun availableSources(): List<String> = availableTargets()

/** The models a translation between two languages needs that are not installed yet. */
suspend fun missingTranslationModels(from: String, to: String): List<String> =
    LanguageTools.translation.missingModels(from, to)

/**
 * Translates a received message (or a voice note's transcript) into the translation language and
 * stores it. When models are missing, it records them in [ItemTextState.needModels] instead; the
 * bubble asks before downloading.
 */
fun ItemTextState.translateItem(item: Item, sourceOverride: String? = null) {
    val text = translatableText(this, item) ?: return
    if (translating.containsKey(item.id)) return
    val prefs = conversationPrefs[item.conversationId]
    val target = prefs?.get(TranslatePrefs.INCOMING_TO)?.takeIf { it in LanguageTools.translation.languages } ?: translationTarget()
    // A source set for this message or this conversation is used as it is; only a missing one is detected.
    val explicit = MongolianLatin.normalize(sourceOverride ?: prefs?.get(TranslatePrefs.INCOMING_FROM))
    translating[item.id] = true
    translateErrors.remove(item.id)
    needModels.remove(item.id)
    undetected.remove(item.id)
    launch {
        try {
            val tr = LanguageTools.translation
            val from = explicit ?: tr.identify(text)
            if (from == null) {
                undetected[item.id] = true
                return@launch
            }
            val src = prepareSource(text, from)
            when {
                src.lang == target -> translateErrors[item.id] = "Already in ${languageName(target)}"
                src.lang !in tr.languages || !tr.supports(src.lang, target) ->
                    translateErrors[item.id] = "${languageName(from)} can't be translated on this device"
                else -> {
                    val missing = missingTranslationModels(src.lang, target)
                    if (missing.isNotEmpty()) {
                        needModels[item.id] = missing
                        retryFrom[item.id] = from
                    } else {
                        val r = tr.translateDetailed(src.text, src.lang, target)
                        src.cyrillic?.let {
                            val cyr = ItemText(item.id, "transliteration", lang = "mn", sourceLang = "mn", text = it, engine = "rules")
                            api.putItemText(cyr)
                            remember(cyr)
                        }
                        val saved = ItemText(item.id, "translation", lang = target, sourceLang = src.lang, text = r.text, engine = r.engine)
                        api.putItemText(saved)
                        remember(saved)
                        showOriginal.remove(item.id)
                    }
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            translateErrors[item.id] = e.message ?: "Translation failed"
        } finally {
            translating.remove(item.id)
        }
    }
}

/** Always translate incoming: once per item per run, never downloading on its own. */
fun ItemTextState.autoTranslate(item: Item) {
    if (item.fromMe || !LanguageTools.translation.available) return
    if (conversationPrefs[item.conversationId]?.get(TranslatePrefs.INCOMING) != "1") return
    val loaded = texts[item.id] ?: return
    if (loaded.containsKey("translation") || translatableText(this, item) == null || !autoTranslated.add(item.id)) return
    translateItem(item)
}

/** Downloads translation models after the user's tap, then runs [then]. */
fun ItemTextState.downloadTranslationModels(langs: List<String>, then: () -> Unit) {
    if (translationDownload != null) return
    translationDownload = langs
    launch {
        try {
            LanguageTools.translation.download(langs)
            translationModels = LanguageTools.translation.installedModels()
            translationDownload = null
            then()
        } catch (e: CancellationException) {
            translationDownload = null
            throw e
        } catch (e: Exception) {
            translationDownload = null
            translationError = e.message ?: "Download failed"
        }
    }
}

fun ItemTextState.refreshTranslationModels() {
    launch { try { translationModels = LanguageTools.translation.installedModels() } catch (_: Exception) {} }
}

fun ItemTextState.deleteTranslationModel(lang: String) {
    launch {
        try { LanguageTools.translation.delete(lang) } catch (_: Exception) {}
        translationModels = LanguageTools.translation.installedModels()
    }
}

/**
 * "Slovak and English translation models, about 30 MB each" for ML Kit languages;
 * "Mongolian → English model (OPUS-MT, low quality), 114 MB" for the others.
 */
fun modelsPhrase(langs: List<String>): String {
    val infos = langs.map { LanguageTools.translation.modelInfo(it) }
    fun join(names: List<String>) = if (names.size <= 1) names.joinToString() else names.dropLast(1).joinToString(", ") + " and " + names.last()
    val plain = infos.filter { it.sizeBytes == TRANSLATION_MODEL_BYTES && it.label.endsWith(" translation model") }
    val parts = ArrayList<String>()
    if (plain.isNotEmpty()) {
        val list = join(plain.map { it.label.removeSuffix(" translation model") })
        parts += if (plain.size == 1) "$list translation model, about ${formatSize(TRANSLATION_MODEL_BYTES)}"
        else "$list translation models, about ${formatSize(TRANSLATION_MODEL_BYTES)} each"
    }
    infos.filter { it !in plain }.forEach { parts += "${it.label}, ${formatSize(it.sizeBytes)}" }
    return join(parts)
}

/** The label under OPUS-MT translations, so a weak translation is never mistaken for a reliable one. */
const val LOW_QUALITY_LABEL = "Low-quality translation (OPUS-MT)"

/** Asks before downloading translation models, naming them and their size (views.md "Translation models"). */
@Composable
fun TranslationModelDialog(st: ItemTextState, langs: List<String>, onDismiss: () -> Unit, onInstalled: () -> Unit) {
    val running = st.translationDownload != null
    AlertDialog(
        onDismissRequest = { if (!running) onDismiss() },
        title = { Text("Download translation models?") },
        text = {
            Column {
                Text("Download the ${modelsPhrase(langs)}? Translation runs on this phone; message text never leaves it.")
                if (running) Row(Modifier.padding(top = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                    Spacer(Modifier.width(8.dp))
                    Text("Downloading…")
                }
                st.translationError?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            }
        },
        confirmButton = {
            TextButton(enabled = !running, onClick = { st.translationError = null; st.downloadTranslationModels(langs, onInstalled) }) { Text("Download") }
        },
        dismissButton = { TextButton(enabled = !running, onClick = onDismiss) { Text("Cancel") } },
    )
}

// ---- the bubble side ----

/** The text a bubble shows: the translation unless the user switched back to the original. */
class ShownText(val text: String, val note: String?, val toggle: (() -> Unit)?)

/**
 * What a message bubble shows for [shown] (its body or transcript): a translation of a received
 * message, or for the user's own translate-and-send message, its original on demand.
 */
fun ItemTextState.shownText(item: Item, shown: String): ShownText {
    val original = text(item.id, "original")
    if (original != null) {
        val showing = showOriginal[item.id] == true
        val from = languageName(original.lang)
        return if (showing) ShownText(original.text, "Original · Show what was sent") { showOriginal.remove(item.id) }
        else ShownText(shown, translatedNote(from, original.engine)) { showOriginal[item.id] = true }
    }
    val tl = text(item.id, "translation") ?: return ShownText(shown, null, null)
    val from = languageName(tl.sourceLang)
    return if (showOriginal[item.id] == true) ShownText(shown, "Original · Show translation") { showOriginal.remove(item.id) }
    else ShownText(tl.text, translatedNote(from, tl.engine)) { showOriginal[item.id] = true }
}

private fun translatedNote(from: String, engine: String): String =
    if (isLowQualityEngine(engine)) "$LOW_QUALITY_LABEL from $from · Show original" else "Translated from $from · Show original"

/** The translation entries of a bubble's long-press menu. */
@Composable
fun TranslateMenuItems(st: ItemTextState, item: Item, close: () -> Unit) {
    if (!LanguageTools.translation.available || item.kind != "message") return
    if (translatableText(st, item) != null && st.text(item.id, "original") == null) {
        val has = st.text(item.id, "translation") != null
        DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Translate), text = { Text(if (has) "Translate again" else "Translate") }, onClick = { close(); st.translateItem(item) })
    }
    val on = st.conversationPrefs[item.conversationId]?.get(TranslatePrefs.INCOMING) == "1"
    DropdownMenuItem(
        leadingIcon = menuIcon(Glyphs.Translate),
        text = { Text("Always translate incoming") },
        trailingIcon = { if (on) Text("✓") },
        onClick = { close(); st.setConversation(item.conversationId, TranslatePrefs.INCOMING, if (on) "" else "1") },
    )
}

/** The note under a translated bubble, and what a translation of it needs or why it failed. */
@Composable
fun TranslationNote(st: ItemTextState, item: Item, bt: ShownText) {
    val muted = MaterialTheme.colorScheme.onSurfaceVariant
    var ask by remember { mutableStateOf<List<String>?>(null) }
    bt.note?.let { note ->
        Text(note, style = MaterialTheme.typography.labelSmall, color = muted,
            modifier = Modifier.clickable { bt.toggle?.invoke() }.padding(top = 2.dp))
    }
    if (st.translating.containsKey(item.id)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            CircularProgressIndicator(Modifier.size(12.dp), strokeWidth = 2.dp)
            Spacer(Modifier.width(6.dp))
            Text("Translating…", style = MaterialTheme.typography.labelSmall, color = muted)
        }
    }
    st.translateErrors[item.id]?.let { Text(it, style = MaterialTheme.typography.labelSmall, color = muted) }
    if (st.undetected[item.id] == true) UndetectedActions(st, item)
    st.needModels[item.id]?.let { langs ->
        Text("Translating needs the ${modelsPhrase(langs)} · Download", style = MaterialTheme.typography.labelSmall,
            color = MaterialTheme.colorScheme.primary, modifier = Modifier.clickable { ask = langs }.padding(top = 2.dp))
    }
    ask?.let { langs ->
        TranslationModelDialog(st, langs, onDismiss = { ask = null }, onInstalled = { ask = null; st.translateItem(item, st.retryFrom[item.id]) })
    }
}

// ---- translate and send (views.md "Translating what the user sends") ----

/** The outcome of translating a draft for sending. Only [Ready] may be sent. */
sealed interface TranslatePreview {
    /** The translation of the draft; [from] is the draft's language. */
    data class Ready(
        val text: String, val from: String, val to: String, val engine: String = "", val lowQuality: Boolean = false,
        /** The Cyrillic a Latin-letter Mongolian draft was read as. */
        val cyrillic: String? = null,
    ) : TranslatePreview
    /** These languages' models must be downloaded first, after the user's tap. */
    data class NeedsModels(val langs: List<String>, val from: String, val to: String) : TranslatePreview
    /** Translation can't be done; [reason] is shown to the user and nothing is sent. [from] is the source, when known. */
    data class Failed(val reason: String, val from: String? = null) : TranslatePreview
}

/** The languages a draft can be translated into on this device. */
fun availableTargets(): List<String> = LanguageTools.translation.languages

/**
 * Translates a draft into [target] on the device. [source] is the language the user wrote in; when
 * null it is detected, and when detection fails the translation language (the user's own) is
 * assumed. It never returns the draft itself as a translation: the same source and target, an
 * unsupported language, a missing model or an engine error all come back as something other than
 * [TranslatePreview.Ready].
 */
suspend fun ItemTextState.translatePreview(text: String, target: String, source: String? = null): TranslatePreview {
    val tr = LanguageTools.translation
    val draft = text.trim()
    if (draft.isEmpty()) return TranslatePreview.Failed("Nothing to translate")
    if (!tr.available) return TranslatePreview.Failed("Translation is not available on this device")
    if (target !in tr.languages) return TranslatePreview.Failed("${languageName(target)} can't be translated on this device")
    val picked = MongolianLatin.normalize(source) ?: tr.identify(draft)?.takeIf { it in tr.languages } ?: translationTarget()
    val prepared = prepareSource(draft, picked)
    val from = prepared.lang
    if (from !in tr.languages) return TranslatePreview.Failed("${languageName(picked)} can't be translated on this device", picked)
    if (from == target) {
        return TranslatePreview.Failed("The message already looks like ${languageName(target)}. Pick the language you wrote in, or another target.", from)
    }
    if (!tr.supports(from, target)) {
        return TranslatePreview.Failed("${languageName(from)} → ${languageName(target)} can't be translated on this device", from)
    }
    val missing = try { missingTranslationModels(from, target) } catch (e: Exception) {
        e.rethrowCancellation(); return TranslatePreview.Failed(e.message ?: "Translation failed")
    }
    if (missing.isNotEmpty()) return TranslatePreview.NeedsModels(missing, from, target)
    val out = try { tr.translateDetailed(prepared.text, from, target) } catch (e: Exception) {
        e.rethrowCancellation(); return TranslatePreview.Failed(e.message ?: "Translation failed")
    }
    if (out.text.isBlank()) return TranslatePreview.Failed("The translation came back empty")
    return TranslatePreview.Ready(out.text.trim(), from, target, out.engine, out.lowQuality || isLowQualityEngine(out.engine), prepared.cyrillic)
}

/**
 * After a translated send: keeps the user's [original] on the [sent] item, and remembers the
 * language (and Always) for the conversation.
 */
suspend fun ItemTextState.recordTranslatedSend(
    sent: Item?, original: String, from: String, to: String, conversationId: Long?, always: Boolean, engine: String = "",
) {
    conversationId?.let { conv ->
        val automaticTarget = conversationPrefs[conv]?.get(CONTACT_AUTO_TARGET)
        if (automaticTarget != to) {
            if (automaticTarget != null) setConversation(conv, CONTACT_AUTO_TARGET, "")
            setConversation(conv, TranslatePrefs.SEND_LAST, to)
        }
        setConversation(conv, TranslatePrefs.SEND_FROM, from)
        setConversation(conv, TranslatePrefs.SEND, if (always) to else "")
    }
    if (sent != null) {
        val saved = ItemText(sent.id, "original", lang = from, text = original.trim(), engine = engine)
        try { api.putItemText(saved); remember(saved) } catch (e: Exception) { e.rethrowCancellation() }
    }
}


/**
 * The composer side of translate-and-send for one conversation. A host screen adds [MenuItems] to
 * its Send dropdown, asks [interceptSend] before sending, and places [Sheet] in its composition.
 * [send] sends a text on the current channel and returns the sent item.
 */
class TranslateSend internal constructor(
    private val st: ItemTextState,
    private val api: Api,
    val conversationId: Long?,
    private val draft: () -> String,
    private val onDraft: (String) -> Unit,
    private val send: suspend (String) -> Item?,
) {
    internal var open by mutableStateOf(false)
    internal var presetAlways by mutableStateOf(false)

    internal val alwaysLang: String?
        get() = conversationId?.let { st.conversationPrefs[it]?.get(TranslatePrefs.SEND) }

    /** Opens the preview sheet instead of sending when the conversation always translates. */
    fun interceptSend(): Boolean {
        if (!LanguageTools.translation.available || alwaysLang == null || draft().isBlank()) return false
        presetAlways = true
        open = true
        return true
    }

    /** The Send dropdown's entries (ReplyComposer's extraEntries). */
    fun entries(): List<ComposerEntry> {
        if (!LanguageTools.translation.available) return emptyList()
        val always = alwaysLang
        val out = mutableListOf(ComposerEntry(
            label = when {
                always != null -> "Translate and send → ${languageName(always)}…"
                else -> pairLabel()?.let { "Translate and send ($it)…" } ?: "Translate and send…"
            },
            icon = Glyphs.Translate,
            enabled = draft().isNotBlank(),
            onClick = { presetAlways = always != null; open = true },
        ))
        if (always != null && conversationId != null) {
            out += ComposerEntry(label = "Stop translating", icon = MenuGlyphs.Block, onClick = { st.setConversation(conversationId, TranslatePrefs.SEND, "") })
        }
        return out
    }

    /**
     * Sends the previewed [text] after the user's tap, remembers the language (and Always), and keeps
     * the user's [original] on the sent item.
     */
    internal suspend fun confirm(text: String, original: String, from: String, to: String, always: Boolean, engine: String = "") {
        val item = send(text)
        st.recordTranslatedSend(item, original, from, to, conversationId, always, engine)
    }

    @Composable
    fun Sheet() {
        if (open) TranslateSendSheet(this, st, api, draft(), onClose = { open = false }, onSent = { onDraft("") })
    }

    internal val lastLang: String?
        get() = conversationId?.let { st.conversationPrefs[it]?.get(TranslatePrefs.SEND_LAST) }

    /** The source language the user last picked here; detection only fills a source that is not set. */
    internal val lastFrom: String?
        get() = conversationId?.let { st.conversationPrefs[it]?.get(TranslatePrefs.SEND_FROM) }

    /** The user's last pair in this conversation, "English → Slovak", for the composer to show. */
    fun pairLabel(): String? {
        val to = alwaysLang ?: lastLang ?: return null
        return (lastFrom?.let { languageName(it) + " → " } ?: "→ ") + languageName(to)
    }

    /**
     * The source and target the sheet starts with. The user's explicit choices win: Always, then the
     * last pair picked here. A null source is detected from the draft; a null target falls back to
     * the language of the latest incoming message.
     */
    internal fun startPair(): Pair<String?, String?> = lastFrom to (alwaysLang ?: lastLang)

    /** Stores an explicit pick at once, so it is the default next time even if nothing was sent. */
    internal fun picked(from: String?, to: String?) {
        val conv = conversationId ?: return
        from?.let { st.setConversation(conv, TranslatePrefs.SEND_FROM, it) }
        to?.let {
            if (st.conversationPrefs[conv]?.get(CONTACT_AUTO_TARGET) == it) {
                st.setConversation(conv, CONTACT_AUTO_TARGET, "")
            }
            st.setConversation(conv, TranslatePrefs.SEND_LAST, it)
        }
    }
}

@Composable
fun rememberTranslateSend(api: Api, conversationId: Long?, draft: String, onDraft: (String) -> Unit, send: suspend (String) -> Item?): TranslateSend {
    val st = api.itemTextState
    LaunchedEffect(conversationId) { conversationId?.let { st.loadConversation(it) }; st.loadGlobal() }
    val current = remember { mutableStateOf(draft) }
    current.value = draft
    val onDraftState = remember { mutableStateOf(onDraft) }
    onDraftState.value = onDraft
    val sendState = remember { mutableStateOf(send) }
    sendState.value = send
    return remember(conversationId) {
        TranslateSend(st, api, conversationId, { current.value }, { onDraftState.value(it) }, { sendState.value(it) })
    }
}

/** The language of the conversation's latest incoming message with text, detected on the device. */
private suspend fun latestIncomingLanguage(api: Api, conversationId: Long): String? {
    val items = try { api.items(conversationId, limit = 30) } catch (_: Exception) { return null }
    val st = api.itemTextState
    val text = items.asReversed().firstOrNull { !it.fromMe && translatableText(st, it) != null }?.let { translatableText(st, it) } ?: return null
    return LanguageTools.translation.identify(text)
}

@Composable
private fun TranslateSendSheet(
    ctl: TranslateSend, st: ItemTextState, api: Api, original: String,
    onClose: () -> Unit, onSent: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val start = remember { ctl.startPair() }
    var target by remember { mutableStateOf(start.second) }
    // An explicit source (picked now or last time) is used exactly; only a missing one is detected.
    var from by remember { mutableStateOf(start.first) }
    var result by remember { mutableStateOf<TranslatePreview?>(null) }
    var preview by remember { mutableStateOf("") }
    var working by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var always by remember { mutableStateOf(ctl.presetAlways && ctl.conversationId != null) }
    var attempt by remember { mutableStateOf(0) }
    var ready by remember { mutableStateOf(false) }

    LaunchedEffect(Unit) {
        // views.md: the language of the latest incoming message, then the last one used here.
        if (target == null) target = ctl.conversationId?.let { latestIncomingLanguage(api, it) } ?: "en"
        ready = true
    }
    LaunchedEffect(ready, target, from, attempt) {
        val to = target ?: return@LaunchedEffect
        if (!ready) return@LaunchedEffect
        error = null
        working = true
        val r = st.translatePreview(original, to, from)
        working = false
        result = r
        when (r) {
            is TranslatePreview.Ready -> { preview = r.text; if (from == null) from = r.from }
            is TranslatePreview.NeedsModels -> if (from == null) from = r.from
            is TranslatePreview.Failed -> { preview = ""; if (from == null) from = r.from }
        }
    }

    val running = st.translationDownload != null
    val r = result
    AlertDialog(
        onDismissRequest = { if (!working && !running) onClose() },
        title = { Text("Translate and send") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("From ", style = MaterialTheme.typography.bodyMedium)
                    LanguagePicker(from, listOfNotNull(st.translationTarget(), "en", "sk")) { from = it; ctl.picked(it, null) }
                    Text(" to ", style = MaterialTheme.typography.bodyMedium)
                    LanguagePicker(target, listOfNotNull(ctl.alwaysLang, ctl.lastLang, "sk", "en")) { target = it; ctl.picked(null, it) }
                }
                Spacer(Modifier.size(8.dp))
                when {
                    working -> Row(verticalAlignment = Alignment.CenterVertically) {
                        CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                        Spacer(Modifier.width(8.dp))
                        Text("Translating…")
                    }
                    r is TranslatePreview.NeedsModels -> {
                        Text("Translating needs the ${modelsPhrase(r.langs)}.")
                        if (running) Row(verticalAlignment = Alignment.CenterVertically) {
                            CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                            Spacer(Modifier.width(8.dp))
                            Text("Downloading…")
                        } else TextButton(onClick = { st.translationError = null; st.downloadTranslationModels(r.langs) { attempt++ } }) { Text("Download") }
                        st.translationError?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                    }
                    r is TranslatePreview.Failed -> Text(r.reason, color = MaterialTheme.colorScheme.error)
                    r is TranslatePreview.Ready -> Column {
                        if (r.lowQuality) Text(LOW_QUALITY_LABEL, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.labelMedium)
                        OutlinedTextField(value = preview, onValueChange = { preview = it }, modifier = Modifier.fillMaxWidth(),
                            label = { Text("Will be sent") }, maxLines = 8)
                    }
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                Spacer(Modifier.size(8.dp))
                Text("Your original stays on this device. Nothing is sent until you tap Send.", style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                Row(Modifier.fillMaxWidth().clickable { always = false }, verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = !always, onClick = { always = false })
                    Text("Once")
                }
                Row(Modifier.fillMaxWidth().clickable(enabled = ctl.conversationId != null) { always = true }, verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = always, enabled = ctl.conversationId != null, onClick = { always = true })
                    Text("Always for this conversation",
                        color = if (ctl.conversationId != null) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        },
        confirmButton = {
            // Only a real translation can be sent; the original is never sent in its place.
            TextButton(enabled = !working && r is TranslatePreview.Ready && preview.isNotBlank(), onClick = {
                val ok = r as? TranslatePreview.Ready ?: return@TextButton
                val text = preview.trim()
                working = true
                scope.launch {
                    try {
                        ctl.confirm(text, original, ok.from, ok.to, always, ok.engine)
                        onSent()
                        onClose()
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        error = e.message ?: "Sending failed"
                    } finally {
                        working = false
                    }
                }
            }) { Text("Send") }
        },
        dismissButton = { TextButton(enabled = !working, onClick = onClose) { Text("Cancel") } },
    )
}

/** A language name that opens a list of the translatable languages, [first] ones on top. */
@Composable
private fun LanguagePicker(current: String?, first: List<String>, onPick: (String) -> Unit) {
    val langs = availableTargets()
    var open by remember { mutableStateOf(false) }
    androidx.compose.foundation.layout.Box {
        Text(current?.let { languageName(it) } ?: "…", color = MaterialTheme.colorScheme.primary,
            modifier = Modifier.clickable { open = true })
        DropdownMenu(expanded = open, onDismissRequest = { open = false }, modifier = Modifier.heightIn(max = 360.dp)) {
            val top = first.distinct().filter { it in langs }
            for (l in top + langs.filter { it !in top }.sortedBy { languageName(it) }) {
                DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Translate), text = { Text(languageName(l)) }, onClick = { open = false; onPick(l) })
            }
        }
    }
}

/** What the message's Info says about its transcript and translation (views.md). */
@Composable
fun LanguageInfoLines(api: Api, item: Item) {
    val st = api.itemTextState
    st.text(item.id, "transcript")?.let { Text("Transcribed on this device by ${it.engine.replace("whisper/", "whisper.cpp, ")} (${languageName(it.lang)})") }
    st.text(item.id, "transliteration")?.let { Text("Read as Cyrillic: ${it.text}") }
    st.text(item.id, "translation")?.let {
        Text("Translated on this device by ${engineLabel(it.engine)}, ${languageName(it.sourceLang)} → ${languageName(it.lang)}")
        if (isLowQualityEngine(it.engine)) Text(LOW_QUALITY_LABEL, color = MaterialTheme.colorScheme.error)
    }
    st.text(item.id, "original")?.let {
        Text("Sent as a translation from ${languageName(it.lang)}" + (if (it.engine.isNotBlank()) " by ${engineLabel(it.engine)}" else ""))
    }
}

/** When a message's language isn't recognized: read it as Mongolian, or pick the language. */
@Composable
private fun UndetectedActions(st: ItemTextState, item: Item) {
    var pick by remember { mutableStateOf(false) }
    val link = MaterialTheme.colorScheme.primary
    Row(verticalAlignment = Alignment.CenterVertically) {
        if ("mn" in availableSources()) {
            Text("Translate as Mongolian", style = MaterialTheme.typography.labelSmall, color = link,
                modifier = Modifier.clickable { st.translateItem(item, "mn") }.padding(top = 2.dp, end = 12.dp))
        }
        androidx.compose.foundation.layout.Box {
            Text("Choose language…", style = MaterialTheme.typography.labelSmall, color = link,
                modifier = Modifier.clickable { pick = true }.padding(top = 2.dp))
            DropdownMenu(expanded = pick, onDismissRequest = { pick = false }, modifier = Modifier.heightIn(max = 360.dp)) {
                for (l in availableSources().sortedBy { languageName(it) }) {
                    DropdownMenuItem(leadingIcon = menuIcon(Glyphs.Translate), text = { Text(languageName(l)) }, onClick = { pick = false; st.translateItem(item, l) })
                }
            }
        }
    }
}
