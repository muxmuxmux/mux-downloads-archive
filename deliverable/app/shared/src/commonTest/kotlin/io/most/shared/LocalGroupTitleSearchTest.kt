package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class LocalGroupTitleSearchTest {
    @Test
    fun literalMatchesLeadCompactGroupTitlesAndTypos() {
        val titles = listOf("Ksebly", "K-Selby", "K Selby 2", "Kselby workspace", "Kselby", "Far Shore")
        val groups = titles.mapIndexed { i, title -> Thread("group-$i", title = title) }

        assertEquals(
            listOf("Kselby", "Kselby workspace", "K-Selby", "K Selby 2", "Ksebly"),
            matchingGroupTitles(groups, "kselby").map { it.title },
        )
        assertEquals(groups, matchingGroupTitles(groups, "   "))
    }

    @Test
    fun compactsFromATokenBoundaryAndToleratesABoundedTypo() {
        assertEquals(LocalNameMatch.WordPrefix, LocalGroupTitleQuery("pfield").title("K-Selby 2 P-Field"))
        assertEquals(LocalNameMatch.WordPrefix, LocalGroupTitleQuery("kselby2").title("K Selby 2"))
        assertEquals(LocalNameMatch.Typo, LocalGroupTitleQuery("ksebly").title("K-Selby 2"))
        assertEquals(LocalNameMatch.Typo, LocalGroupTitleQuery("kslby").title("K-Selby visitors"))
        assertEquals(LocalNameMatch.Typo, LocalGroupTitleQuery("bartholmew").title("Bartholo-mew"))
        assertEquals(LocalNameMatch.None, LocalGroupTitleQuery("tong").title("Sat on great lakes"))
    }

    @Test
    fun doesNotGuessShortAbbreviationsNumbersOrIdentifiers() {
        assertEquals(LocalNameMatch.None, LocalGroupTitleQuery("ks").title("K-Selby"))
        assertEquals(LocalNameMatch.None, LocalGroupTitleQuery("kselby3").title("K Selby 2"))
        assertEquals(LocalNameMatch.None, LocalGroupTitleQuery("@kselby").title("K-Selby"))
        assertEquals(LocalNameMatch.Prefix, LocalGroupTitleQuery("town/2").title("town/2 lounge"))
    }
}
