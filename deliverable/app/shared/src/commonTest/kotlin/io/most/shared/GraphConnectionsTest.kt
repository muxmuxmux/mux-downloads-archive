package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class GraphConnectionsTest {
    @Test
    fun manualRelationshipAndIndependentEvidenceDecodeTogether() {
        val connection = MostJson.decodeFromString<GraphConnection>(
            """{"person":{"id":2,"name":"Bob"},"weight":1,"line":"1 group",
                "why":[{"source":"groups","label":"Both in the group 'Climbing'"},
                       {"source":"added_by_you","label":"Former classmates"}],
                "manual":[{"id":5,"label":"Former classmates"}]}""",
        )

        assertEquals(listOf(GraphManualRelationship(5, "Former classmates")), connection.manual)
        assertEquals(listOf("groups", AddedByYouConnectionSource), connection.why.map { it.source })
        assertTrue(MostJson.decodeFromString<GraphConnection>("""{"person":{"id":2}}""").manual.isEmpty())
    }

    @Test
    fun graphLinkReportsManualSourceOnlyWhenPresent() {
        val link = MostJson.decodeFromString<GraphNetworkLink>("""{"a":1,"b":2,"weight":1,"manual":true}""")
        assertTrue(link.manual)
        assertFalse(MostJson.decodeFromString<GraphNetworkLink>("""{"a":1,"b":2,"weight":1}""").manual)
    }
}
