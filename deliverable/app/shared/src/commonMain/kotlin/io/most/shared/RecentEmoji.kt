package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.encodeToString

internal const val RecentEmojiPreference = "emoji.recent"
private const val RecentLimit = 36

/** The Api owns this state so a pick is saved even when it closes the picker immediately. */
internal class RecentEmoji(
    private val api: Api,
    private val writes: CoroutineScope = CoroutineScope(Dispatchers.Default),
) {
    private val lock = Mutex()
    private val state = MutableStateFlow(emptyList<String>())
    val glyphs = state.asStateFlow()
    private var loaded = false

    suspend fun load() = lock.withLock { restore() }

    fun record(glyph: String) = writes.launch(start = CoroutineStart.UNDISPATCHED) {
        if (!eligibleGlyph(glyph)) return@launch
        lock.withLock {
            restore()
            val next = nonrepeating(listOf(glyph) + state.value)
            state.value = next
            if (loaded) {
                try {
                    api.setPref(key = RecentEmojiPreference, value = MostJson.encodeToString(next))
                } catch (e: Exception) {
                    e.rethrowCancellation()
                }
            }
        }
    }

    private suspend fun restore() {
        if (loaded) return
        val value = try {
            api.prefs()[RecentEmojiPreference].orEmpty()
        } catch (e: Exception) {
            e.rethrowCancellation()
            return
        }
        val stored = runCatching { MostJson.decodeFromString<List<String>>(value) }.getOrDefault(emptyList())
        state.value = nonrepeating(state.value + stored)
        loaded = true
    }
}

private fun eligibleGlyph(glyph: String) = glyph.isNotBlank() && glyph.length <= 64 && glyph.none { it.isISOControl() }

private fun nonrepeating(glyphs: List<String>) =
    glyphs.asSequence().filter(::eligibleGlyph).distinct().take(RecentLimit).toList()
