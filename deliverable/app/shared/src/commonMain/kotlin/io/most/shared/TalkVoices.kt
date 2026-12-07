package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/**
 * Talk mode's speech with friends' voices (talk-mode.md "Reading in a cloned voice"): one queue for
 * the system voice and the synthetic voices, so utterances keep their order. A synthetic voice
 * speaks only when the model is installed and the text is identified as a language it speaks;
 * otherwise, and when synthesis fails, the system voice reads the text without any notice.
 */
class TalkVoiceRouter(
    private val system: SpeechOutput,
    private val engine: VoiceCloneEngine,
    private val scope: CoroutineScope,
    /** The language of a text, or null when it can't be told. */
    private val identify: suspend (String) -> String?,
) : SpeechOutput {
    private class Utterance(
        val text: String, val resolve: () -> Pair<PersonVoice?, String>, val rate: Float, val pitch: Float,
        val onStart: (PersonVoice?) -> Unit, val onDone: () -> Unit,
    )

    private val queue = ArrayDeque<Utterance>()
    private var current: Utterance? = null
    private var generation = 0

    override val available: Boolean get() = system.available
    override fun voices(): List<TalkVoice> = system.voices()

    override fun speak(text: String, voice: String, rate: Float, pitch: Float, onDone: () -> Unit) =
        enqueue(Utterance(text, { null to voice }, rate, pitch, {}, onDone))

    override fun speakAs(clone: PersonVoice?, text: String, voice: String, rate: Float, pitch: Float,
        onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) =
        enqueue(Utterance(text, { clone to voice }, rate, pitch, onStart, onDone))

    override fun speakResolved(text: String, resolve: () -> Pair<PersonVoice?, String>, rate: Float, pitch: Float,
        onStart: (PersonVoice?) -> Unit, onDone: () -> Unit) =
        enqueue(Utterance(text, resolve, rate, pitch, onStart, onDone))

    private fun enqueue(u: Utterance) {
        queue.addLast(u)
        if (current == null) next()
    }

    private fun next() {
        val u = queue.removeFirstOrNull() ?: run { current = null; return }
        current = u
        val gen = generation
        scope.launch {
            val initial = u.resolve()
            val canClone = initial.first != null && engine.modelInstalled() && speaksLanguageOf(u.text)
            if (gen != generation) return@launch
            val (candidate, voice) = if (canClone) u.resolve() else initial
            val clone = candidate.takeIf { canClone }
            val finish = { scope.launch { if (gen == generation) { current = null; u.onDone(); next() } }; Unit }
            if (clone == null) {
                u.onStart(null)
                system.speak(u.text, voice, u.rate, u.pitch) { finish() }
            } else {
                u.onStart(clone)
                engine.speak(clone, u.text, u.rate) { ok ->
                    if (ok) finish() else scope.launch {
                        if (gen != generation) return@launch
                        u.onStart(null)
                        system.speak(u.text, voice, u.rate, u.pitch) { finish() }
                    }
                }
            }
        }
    }

    private suspend fun speaksLanguageOf(text: String): Boolean {
        val lang = try { identify(text) } catch (e: Exception) { e.rethrowCancellation(); null } ?: return false
        return lang.substringBefore('-').lowercase() in VoiceCloneModel.languages
    }

    override fun stop() {
        generation++
        val dropped = listOfNotNull(current) + queue
        queue.clear()
        current = null
        engine.stop()
        system.stop()
        dropped.forEach { it.onDone() }
    }
}
