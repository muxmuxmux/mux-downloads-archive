package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class SuggestionActionsTest {
    private class TestCore(private val respond: suspend (String) -> String) : CoreClient {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        override val events = MutableSharedFlow<JsonObject>()

        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return MostJson.parseToJsonElement(respond(method))
        }
    }

    @Test
    fun forceStaysBusyUntilRecalculationAndBothListsComplete() = runTest {
        val recalculated = CompletableDeferred<Unit>()
        val groupsLoaded = CompletableDeferred<Unit>()
        val core = TestCore { method ->
            when (method) {
                "people.recalculate_suggestions" -> {
                    recalculated.await()
                    """{"ok":true}"""
                }
                "people.clusters" -> """[{"id":"people","persons":[{"id":1},{"id":2}]}]"""
                "groups.suggestions" -> {
                    groupsLoaded.await()
                    """[{"id":"rooms","exact_roster":true,"member_count":2,"conversations":[{"id":1},{"id":2}]}]"""
                }
                else -> error(method)
            }
        }
        val state = SuggestionsState(this, "example-profile")
        state.requestRecalculation()
        val request = launch(start = CoroutineStart.UNDISPATCHED) { state.reload(Api(core)) }

        state.requestRecalculation()
        assertTrue(state.recalculating)
        assertEquals(listOf("people.recalculate_suggestions"), core.calls.map { it.first })

        recalculated.complete(Unit)
        testScheduler.runCurrent()
        assertTrue(state.recalculating)
        assertEquals(listOf("people.recalculate_suggestions", "people.clusters", "groups.suggestions"), core.calls.map { it.first })

        groupsLoaded.complete(Unit)
        request.join()
        assertFalse(state.recalculating)
        assertNull(state.recalculationError)
        assertEquals(2, state.count)
        val scope = JsonPrimitive("example-profile")
        assertEquals(scope, core.calls.first().second["profile_id"])
        assertEquals(scope, core.calls.last().second["profile_id"])
    }

    @Test
    fun failedRecalculationKeepsTheCurrentCardsAndShowsTheError() = runTest {
        val core = TestCore { method ->
            if (method == "people.recalculate_suggestions") throw CoreError("Local recalculation failed")
            error(method)
        }
        val state = SuggestionsState(this, EverythingProfileId)
        state.loaded(listOf(ClusterView("people", persons = listOf(PersonSummary(1), PersonSummary(2)))), emptyList())
        state.requestRecalculation()
        state.reload(Api(core))
        assertEquals(1, state.count)
        assertFalse(state.recalculating)
        assertEquals("Local recalculation failed", state.recalculationError)
    }

    @Test
    fun anOlderRefreshCannotHideTheRestoredCard() = runTest {
        val oldGroupRead = CompletableDeferred<Unit>()
        var undone = false
        var groupReads = 0
        val core = TestCore { method ->
            when (method) {
                "people.clusters" -> if (undone) """[{"id":"people","persons":[{"id":1},{"id":3}]}]""" else "[]"
                "groups.suggestions" -> {
                    if (groupReads++ == 0) oldGroupRead.await()
                    "[]"
                }
                "people.undo_ops" -> {
                    undone = true
                    "null"
                }
                else -> error(method)
            }
        }
        val api = Api(core)
        val state = SuggestionsState(this, EverythingProfileId)
        state.lastUndo = SuggestionUndo("Merged 2 contacts", listOf("merge-op"))

        val oldRefresh = launch(start = CoroutineStart.UNDISPATCHED) { state.reload(api) }
        assertEquals(1, groupReads)
        state.undoLast(api)
        testScheduler.runCurrent()
        assertTrue(undone)
        oldGroupRead.complete(Unit)
        oldRefresh.join()
        testScheduler.runCurrent()

        assertEquals(listOf("p:people"), shownSuggestionKeys(state))
        assertEquals(listOf(1L, 3L), state.personCardList.single().members.map { it.id })
    }

    @Test
    fun settingsUseDeviceWideWireAndDecodeBothModes() = runTest {
        val core = TestCore { method ->
            when (method) {
                "people.suggestion_settings" -> """{"people_mode":"standard","include_possible_groups":true}"""
                "people.set_suggestion_settings" -> """{"people_mode":"strict","include_possible_groups":false}"""
                else -> error(method)
            }
        }
        val api = Api(core)
        val current = api.suggestionSettings()
        assertEquals(SuggestionSettings(PeopleSuggestionMode.Standard, true), current)
        val draft = current.copy(peopleMode = PeopleSuggestionMode.Strict, includePossibleGroups = false)
        assertEquals(draft, api.setSuggestionSettings(draft))
        assertEquals(emptyMap(), core.calls.first().second)
        assertEquals(buildJsonObject {
            put("people_mode", "strict")
            put("include_possible_groups", false)
        }, core.calls.last().second)
    }
}
