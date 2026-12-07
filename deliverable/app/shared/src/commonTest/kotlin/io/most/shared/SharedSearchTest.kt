package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class SharedSearchTest {
    data class Row(val id: Int, val name: String)

    @Test
    fun selectionSurvivesQueriesAndRefreshesById() {
        val saved = listOf(Row(1, "Alice"), Row(2, "Bob"), Row(3, "Charlie"))
        val matches = listOf(Row(4, "Bob"), Row(2, "Bob Smith"), Row(2, "Bob Smith"))
        assertEquals(
            listOf(Row(2, "Bob Smith"), Row(1, "Alice"), Row(4, "Bob")),
            retainedSearchRows(matches, listOf(2, 1), saved, Row::id),
        )
        assertEquals(
            listOf(Row(1, "Alice"), Row(4, "Bob"), Row(2, "Bob Smith")),
            retainedSearchRows(matches, listOf(1), saved, Row::id),
        )
    }
}
