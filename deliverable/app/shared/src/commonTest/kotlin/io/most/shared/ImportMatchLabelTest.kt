package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** An import's result shows how its records matched (data-exports.md "Matching after an import"). */
class ImportMatchLabelTest {
    @Test
    fun theResultCountsJoinedSuggestedAndUnmatched() {
        assertEquals("2 joined contacts · 1 suggestion · 4 unmatched", ImportMatch(joined = 2, suggested = 1, unmatched = 4).label())
        assertEquals("1 joined a contact · 0 suggestions · 0 unmatched", ImportMatch(joined = 1).label())
    }

    @Test
    fun noMatchingStepShowsNothing() {
        assertNull((null as ImportMatch?).label())
        assertNull(ImportMatch().label())
    }

    @Test
    fun theStatusReadsTheMatchCounts() {
        val status = MostJson.decodeFromString(FileImportStatus.serializer(),
            """{"people":7,"at":1,"match":{"joined":2,"suggested":1,"unmatched":4}}""")
        assertEquals(ImportMatch(2, 1, 4), status.match)
    }
}
