package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.add

/** Text the device derived from an item (data-model.md "Item texts"). */
@Serializable
data class ItemText(
    val itemId: Long,
    val kind: String,
    val lang: String = "",
    val sourceLang: String = "",
    val text: String = "",
    val engine: String = "",
    val updatedTs: Long = 0,
)

suspend fun Api.itemTexts(itemIds: List<Long>): List<ItemText> =
    client.request("item.texts", buildJsonObject { putJsonArray("item_ids") { itemIds.forEach { add(it) } } })

suspend fun Api.putItemText(t: ItemText) {
    client.call("item.text.put", buildJsonObject {
        put("item_id", t.itemId); put("kind", t.kind); put("lang", t.lang); put("source_lang", t.sourceLang)
        put("text", t.text); put("engine", t.engine)
    })
}

suspend fun Api.deleteItemText(itemId: Long, kind: String) {
    client.call("item.text.delete", buildJsonObject { put("item_id", itemId); put("kind", kind) })
}

/** The global settings (conversationId 0) or one conversation's (data-model.md "Preferences"). */
suspend fun Api.prefs(conversationId: Long = 0): Map<String, String> {
    val res = client.call("prefs.get", buildJsonObject { put("conversation_id", conversationId) }) as? JsonObject ?: return emptyMap()
    return res.mapValues { (it.value as? JsonPrimitive)?.content ?: "" }
}

/** Stores a setting; an empty value removes it. */
suspend fun Api.setPref(conversationId: Long = 0, key: String, value: String) {
    client.call("prefs.set", buildJsonObject { put("conversation_id", conversationId); put("key", key); put("value", value) })
}

object PrefKeys {
    const val TRANSCRIBE_AUTO = "transcribe.auto"
    const val TRANSCRIBE_MODEL = "transcribe.model"
}

/** A speech-model download in progress, or its failure. */
data class ModelDownload(val model: SpeechModel, val received: Long = 0, val error: String? = null)

/**
 * The UI's cache of item texts and settings, and the transcription work behind the bubbles. One per
 * [Api]; the work runs in its own scope, so leaving a screen does not cancel a transcription.
 */
class ItemTextState(internal val api: Api, private val scope: CoroutineScope = MainScope()) {
    private val requested = mutableSetOf<Long>()
    private val autoTried = mutableSetOf<Long>()
    private val engineLock = Mutex()
    private var downloadJob: Job? = null

    /** item ID → kind → text. An entry exists once the item's texts were loaded. */
    val texts = mutableStateMapOf<Long, Map<String, ItemText>>()
    /** item ID → what is running for it ("Transcribing…"). */
    val busy = mutableStateMapOf<Long, String>()
    /** item ID → why the last attempt failed. */
    val errors = mutableStateMapOf<Long, String>()

    var globalPrefs by mutableStateOf<Map<String, String>?>(null)
        private set
    val conversationPrefs = mutableStateMapOf<Long, Map<String, String>>()
    private val conversationPrefLoads = mutableMapOf<Long, Job>()
    private var globalPrefsLoad: Job? = null
    private val voicePrefLock = Mutex()

    // ---- translation state (Translation.kt) ----
    /** item ID → translation languages whose models are missing; the bubble asks before downloading. */
    val needModels = mutableStateMapOf<Long, List<String>>()
    /** item ID → true while the bubble shows the original instead of the translation. */
    val showOriginal = mutableStateMapOf<Long, Boolean>()
    /** item ID → true when its language wasn't recognized; the bubble offers a choice. */
    val undetected = mutableStateMapOf<Long, Boolean>()
    /** item ID → the source the user picked, for retrying after a model download. */
    val retryFrom = mutableMapOf<Long, String>()
    /** item ID → true while it is being translated. */
    val translating = mutableStateMapOf<Long, Boolean>()
    /** item ID → why it was not translated ("Already in English"). */
    val translateErrors = mutableStateMapOf<Long, String>()
    internal val autoTranslated = mutableSetOf<Long>()
    /** The translation models being downloaded, or null. */
    var translationDownload by mutableStateOf<List<String>?>(null)
        internal set
    var translationError by mutableStateOf<String?>(null)
    var translationModels by mutableStateOf<Set<String>>(emptySet())
        internal set

    var installedModels by mutableStateOf(LanguageTools.speech.installedModels())
        private set
    var download by mutableStateOf<ModelDownload?>(null)
        private set

    fun text(itemId: Long, kind: String): ItemText? = texts[itemId]?.get(kind)

    /** Runs work in this state's scope, which outlives the screen that started it. */
    internal fun launch(block: suspend CoroutineScope.() -> Unit): Job = scope.launch(block = block)

    fun load(itemId: Long) {
        if (!requested.add(itemId)) return
        scope.launch {
            try {
                texts[itemId] = api.itemTexts(listOf(itemId)).associateBy { it.kind }
            } catch (e: Exception) {
                requested.remove(itemId)
            }
        }
    }

    /** Stays null after a failed load, so the next call retries. */
    fun loadGlobal() {
        if (globalPrefs != null || globalPrefsLoad != null) return
        val load = scope.launch(start = CoroutineStart.LAZY) {
            try {
                globalPrefs = api.prefs()
            } catch (e: Exception) {
                e.rethrowCancellation()
            } finally {
                globalPrefsLoad = null
            }
        }
        globalPrefsLoad = load
        load.start()
    }

    fun loadConversation(conversationId: Long): Job? {
        conversationPrefLoads[conversationId]?.let { return it }
        if (conversationId == 0L || conversationPrefs.containsKey(conversationId)) return null
        val load = scope.launch(start = CoroutineStart.LAZY) {
            try {
                val prefs = api.prefs(conversationId)
                // The old separate "Mongolian (Latin)" source is plain Mongolian now; rewrite it once.
                val legacy = prefs.filterValues { it == MongolianLatin.LEGACY_CODE }.keys
                conversationPrefs[conversationId] = prefs.mapValues { MongolianLatin.normalize(it.value) ?: it.value }
                for (k in legacy) api.setPref(conversationId, k, "mn")
            } catch (e: Exception) {
                e.rethrowCancellation()
            } finally {
                conversationPrefLoads.remove(conversationId)
            }
        }
        conversationPrefLoads[conversationId] = load
        load.start()
        return load
    }

    fun setGlobal(key: String, value: String) {
        globalPrefs = (globalPrefs ?: emptyMap()).let { if (value.isEmpty()) it - key else it + (key to value) }
        scope.launch { try { api.setPref(0, key, value) } catch (_: Exception) {} }
    }

    /** Publish a voice setting to open panels only after storage confirms it. */
    internal suspend fun saveMuxVoice(value: String) = voicePrefLock.withLock {
        val prefs = loadedGlobalPrefs()
        writeVoicePref(TalkSettings.MUX_VOICE, value, prefs)
    }

    internal suspend fun currentMuxVoice(): String = voicePrefLock.withLock {
        loadedGlobalPrefs()[TalkSettings.MUX_VOICE].orEmpty()
    }

    internal suspend fun selectTrainedMuxVoice(previous: String, stillInScope: () -> Boolean) = voicePrefLock.withLock {
        val prefs = loadedGlobalPrefs()
        if (stillInScope() && prefs[TalkSettings.MUX_VOICE].orEmpty() == previous) {
            writeVoicePref(TalkSettings.MUX_VOICE, TalkSettings.MUX_VOICE_SELF, prefs)
        }
    }

    internal suspend fun saveFriendsVoices(enabled: Boolean) = voicePrefLock.withLock {
        writeVoicePref(TalkSettings.CLONED, if (enabled) "on" else "off", loadedGlobalPrefs())
    }

    private suspend fun loadedGlobalPrefs(): Map<String, String> {
        loadGlobal()
        globalPrefsLoad?.join()
        return globalPrefs ?: api.prefs()
    }

    private suspend fun writeVoicePref(key: String, value: String, loaded: Map<String, String>) {
        api.setPref(0, key, value)
        val prefs = globalPrefs ?: loaded
        globalPrefs = if (value.isEmpty()) prefs - key else prefs + (key to value)
    }

    fun setConversation(conversationId: Long, key: String, value: String) {
        cacheConversationPref(conversationId, key, value)
        scope.launch { try { api.setPref(conversationId, key, value) } catch (_: Exception) {} }
    }

    internal suspend fun saveConversationPrefs(conversationId: Long, values: Map<String, String>) {
        for ((key, value) in values) {
            if (conversationPrefs[conversationId]?.get(key).orEmpty() == value) continue
            api.setPref(conversationId, key, value)
            cacheConversationPref(conversationId, key, value)
        }
    }

    private fun cacheConversationPref(conversationId: Long, key: String, value: String) {
        val cur = conversationPrefs[conversationId].orEmpty()
        conversationPrefs[conversationId] = if (value.isEmpty()) cur - key else cur + (key to value)
    }

    internal fun remember(t: ItemText) {
        texts[t.itemId] = (texts[t.itemId] ?: emptyMap()) + (t.kind to t)
    }

    internal fun forget(itemId: Long, kind: String) {
        texts[itemId]?.let { texts[itemId] = it - kind }
    }

    // ---- transcription (views.md "Transcribing voice notes") ----

    /** The speech model transcriptions use: the chosen one if installed, otherwise the best installed. */
    val activeModel: String?
        get() {
            val chosen = globalPrefs?.get(PrefKeys.TRANSCRIBE_MODEL)
            if (chosen != null && chosen in installedModels) return chosen
            return installedModels.sortedByDescending { it == SpeechModels.Small.id }.firstOrNull()
        }

    fun transcribe(item: Item, language: String = "auto") {
        val model = activeModel ?: return
        if (busy.containsKey(item.id)) return
        busy[item.id] = "Transcribing…"
        errors.remove(item.id)
        scope.launch {
            try {
                if (item.blobRef.isBlank()) throw IllegalStateException("The voice note's audio is not on this device")
                val path = api.mediaPath("mxc://most.local/${item.blobRef}")
                    ?: throw IllegalStateException("The voice note's audio is not on this device")
                val t = engineLock.withLock { LanguageTools.speech.transcribe(path, model, language) }
                val text = t.text.trim()
                if (text.isEmpty()) throw IllegalStateException("No speech was recognized")
                val saved = ItemText(item.id, "transcript", lang = t.lang, text = text, engine = "whisper/$model")
                api.putItemText(saved)
                remember(saved)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                errors[item.id] = e.message ?: "Transcription failed"
            } finally {
                busy.remove(item.id)
            }
        }
    }

    /** The voice panel's live transcriber: the active model, under the same engine lock as voice notes. */
    val liveTranscriber: LiveTranscriber = object : LiveTranscriber {
        override val ready: Boolean get() = LanguageTools.speech.available && activeModel != null
        // Loading the model ahead of the first press (talk-mode.md "Loading speech").
        private var warmingModel by mutableStateOf<String?>(null)

        override val loading: Boolean
            get() = warmingModel?.let { !LanguageTools.speech.isLoaded(it) } == true

        override fun warmUp() {
            val model = activeModel ?: return
            if (!LanguageTools.speech.available || LanguageTools.speech.isLoaded(model)) return
            if (warmingModel == model) return
            warmingModel = model
            scope.launch {
                val started = nowMillis()
                try {
                    engineLock.withLock {
                        if (activeModel != model) return@launch
                        LanguageTools.speech.prepare(model)
                    }
                    voiceLog("voice engine load ms=${nowMillis() - started} model=$model")
                } catch (e: Exception) {
                    e.rethrowCancellation()
                    voiceLog("voice engine load error=${e::class.simpleName}")
                } finally {
                    if (warmingModel == model) warmingModel = null
                }
            }
        }

        override suspend fun transcribe(samples: FloatArray, onInferenceStarted: () -> Unit): String =
            recognize(samples, true, onInferenceStarted)

        override suspend fun transcribeChunk(samples: FloatArray, onInferenceStarted: () -> Unit): String =
            recognize(samples, false, onInferenceStarted)

        private suspend fun recognize(samples: FloatArray, livePreview: Boolean, onInferenceStarted: () -> Unit): String {
            val waitStart = nowMillis()
            // Native inference can't be interrupted. Let the caller stop waiting without releasing
            // the shared lock until the native call returns.
            val job = scope.async {
                engineLock.withLock {
                    val model = activeModel ?: throw IllegalStateException("No speech model is installed")
                    voiceLog("voice engine lock_wait_ms=${nowMillis() - waitStart} model=$model")
                    LanguageTools.speech.transcribeSamples(samples, model, "auto", livePreview, onInferenceStarted)
                }.text.trim()
            }
            try {
                return job.await()
            } finally {
                job.cancel()
            }
        }
    }

    /** An item waiting for the user to pick and download a speech model, with the language asked for. */
    var modelRequest by mutableStateOf<Pair<Long, String>?>(null)

    /** Transcribes now, or first asks for a speech model when none is installed. */
    fun requestTranscription(item: Item, language: String) {
        if (activeModel == null) modelRequest = item.id to language else transcribe(item, language)
    }

    /** Auto-transcribe: once per item per run, when it is on, a model is installed and no transcript exists. */
    fun autoTranscribe(item: Item) {
        if (globalPrefs?.get(PrefKeys.TRANSCRIBE_AUTO) != "1" || activeModel == null) return
        val loaded = texts[item.id] ?: return
        if (loaded.containsKey("transcript") || !autoTried.add(item.id)) return
        transcribe(item)
    }

    fun startDownload(model: SpeechModel, then: (() -> Unit)? = null) {
        val running = download
        if (running != null && running.error == null) return
        download = ModelDownload(model)
        downloadJob = scope.launch {
            try {
                LanguageTools.speech.download(model) { got -> download = ModelDownload(model, got) }
                installedModels = LanguageTools.speech.installedModels()
                setGlobal(PrefKeys.TRANSCRIBE_MODEL, model.id)
                download = null
                then?.invoke()
            } catch (e: CancellationException) {
                download = null
                throw e
            } catch (e: Exception) {
                download = ModelDownload(model, error = e.message ?: "Download failed")
            }
        }
    }

    fun cancelDownload() {
        downloadJob?.cancel()
        downloadJob = null
        download = null
    }

    fun deleteModel(id: String) {
        scope.launch {
            engineLock.withLock { LanguageTools.speech.delete(id) }
            installedModels = LanguageTools.speech.installedModels()
            if (globalPrefs?.get(PrefKeys.TRANSCRIBE_MODEL) == id) setGlobal(PrefKeys.TRANSCRIBE_MODEL, "")
        }
    }
}

private val textStates = HashMap<Api, ItemTextState>()

/** The item-text state of this API instance. */
val Api.itemTextState: ItemTextState
    get() = textStates.getOrPut(this) { ItemTextState(this) }
