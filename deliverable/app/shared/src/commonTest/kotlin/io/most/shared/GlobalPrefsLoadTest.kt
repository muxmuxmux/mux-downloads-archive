package io.most.shared

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

@OptIn(ExperimentalCoroutinesApi::class)
class GlobalPrefsLoadTest {
    /** Answers like [FakeCore], but the first [failures] preference reads fail. */
    private class FlakyPrefsCore(var failures: Int) : CoreClient {
        val fake = FakeCore()
        var prefReads = 0
        override val events = MutableSharedFlow<JsonObject>()
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            if (method == "prefs.get") {
                prefReads++
                if (failures > 0) { failures--; throw CoreError("core is not reachable") }
            }
            return fake.call(method, params)
        }
    }

    @Test
    fun aFailedGlobalLoadIsRetriedOnTheNextCall() = runTest {
        val core = FlakyPrefsCore(failures = 1)
        core.fake.prefs[0] = mutableMapOf(PrefKeys.TRANSCRIBE_AUTO to "1")
        val st = ItemTextState(Api(core), CoroutineScope(StandardTestDispatcher(testScheduler)))

        st.loadGlobal(); advanceUntilIdle()
        assertNull(st.globalPrefs, "a failed load caches nothing")

        st.loadGlobal(); advanceUntilIdle()
        assertEquals(mapOf(PrefKeys.TRANSCRIBE_AUTO to "1"), st.globalPrefs)
        assertEquals(2, core.prefReads)
    }

    @Test
    fun overlappingGlobalLoadsReadOnce() = runTest {
        val core = FlakyPrefsCore(failures = 0)
        val st = ItemTextState(Api(core), CoroutineScope(StandardTestDispatcher(testScheduler)))

        st.loadGlobal(); st.loadGlobal(); advanceUntilIdle()
        st.loadGlobal(); advanceUntilIdle()
        assertEquals(1, core.prefReads)
        assertEquals(emptyMap(), st.globalPrefs)
    }
}
