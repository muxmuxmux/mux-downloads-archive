package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ComparePeopleTest {
    private val json = MostJson

    @Test
    fun comparisonUsesExactIdsAndKeepsTheWholeVisibleCircle() {
        val selected = (120L downTo 1L).toList()
        val visible = (1L..120L).map { ForceNode(it, "Person $it") } + ForceNode(121, "Your profile", me = true)
        assertEquals(selected, shownComparisonPeople(selected + listOf(1L, 121L, 122L, 0L), visible))
        assertEquals(listOf(2L, 1L), comparisonPeople(listOf(0, 2L, 2L, -1L, 1L)))
        assertTrue(ProfileAction.Compare in profileMenu(ProfileMenuState(canCompare = true)).flatten())
        assertFalse(ProfileAction.Compare in profileMenu(ProfileMenuState(canCompare = true, isSelf = true)).flatten())
    }

    @Test
    fun wireDecodesVisiblePeopleMembershipSourcesAndScopedVisuals() {
        val received = json.decodeFromString<ComparedPeople>("""
            {
              "graph_projection_limited":true,
              "people":[
                {"id":2,"name":"Alice","photo":"mxc://most.local/alice","networks":["gphotos"],"details":[{"kind":"company","value":"BuildCo","sources":[{"source":"provider","network":"linkedin","label":"LinkedIn connections"}]}]},
                {"id":1,"name":"Alice"}
              ],
              "direct_links":[{"a":2,"b":1,"weight":0.25,"kinds":[{"kind":"manual","count":1,"evidence":["Saved relationship"]}]}],
              "mutual_people":[{"person":{"id":3,"name":"Jamie","photo":"mxc://most.local/jamie"},"selected_ids":[2,1],"links":[{"a":3,"b":2,"weight":1.2},{"a":2,"b":3,"weight":1.1},{"a":1,"b":3},{"a":3,"b":8}]}],
              "shared_groups":[{"conversation_id":50,"title":"Workshop","network":"signal","selected_ids":[1,2],"current_ids":[2],"observed_ids":[1,2]}],
              "shared_details":[{"kind":"company","value":"BuildCo","selected_ids":[1,2],"matches":[{"person_id":2,"sources":[{"source":"provider","network":"linkedin","label":"Work profile"}]},{"person_id":1,"sources":[{"source":"manual","network":""}]}]}],
              "places":[
                {"person_id":2,"places":[{"id":"city","label":"Ottawa","lat":45.4,"lon":-75.69,"precision":"city","primary":true}]},
                {"person_id":1,"places":[{"id":"home","label":"Toronto","lat":43.7,"lon":-79.4,"precision":"exact","approximate":false,"coarse_lat":43.6,"coarse_lon":-79.3,"primary":true}]},
                {"person_id":8,"places":[{"id":"hidden","label":"Other profile","lat":10.0,"lon":25.0}]}
              ]
            }
        """)
        assertTrue(received.graphProjectionLimited)
        assertFalse(ComparedPeople().graphProjectionLimited)
        assertEquals(listOf(2L, 1L), received.people.map { it.id })
        assertEquals("BuildCo", received.people.first().details.single().value)
        assertEquals(listOf("gphotos"), received.people.first().networks)
        assertEquals(listOf(2L, 1L), received.mutualPeople.single().selectedIds)
        assertEquals(listOf(2L), received.sharedGroups.single().currentIds)
        assertEquals(listOf(1L, 2L), received.sharedGroups.single().observedIds)
        assertEquals("LinkedIn · Work profile", comparisonSourceLabels(received.sharedDetails.single().matches.first().sources))
        assertEquals("Added by you", comparisonSourceLabels(received.sharedDetails.single().matches.last().sources))
        val (nodes, links) = comparisonGraph(received)
        assertEquals(listOf(2L, 1L, 3L), nodes.map { it.id })
        assertEquals(listOf("mxc://most.local/alice", "", "mxc://most.local/jamie"), nodes.map { it.avatar })
        assertEquals(setOf(ForceLink(1, 2, 0.25f), ForceLink(2, 3, 1.2f), ForceLink(1, 3, 1f)), links.toSet())
        val markers = comparisonMap(received).people
        assertEquals(setOf("2", "1"), markers.keys)
        assertEquals("Ottawa", markers.getValue("2").city)
        assertEquals("mxc://most.local/alice", markers.getValue("2").avatar)
        assertTrue(markers.getValue("1").exact)
        assertEquals(43.6, markers.getValue("1").lat)
        assertEquals(43.7, markers.getValue("1").exactLat)
    }

    @Test
    fun comparisonCirclesUseExistingGroupsOrPlacesWithoutAddingLinks() {
        val place = PersonMapPlace(id = "Ottawa", label = "Ottawa", lat = 45.4, lon = -75.7, city = "Ottawa", country = "Canada")
        val four = (1L..4L).map { ComparedPerson(it) }
        val data = ComparedPeople(people = four, sharedGroups = listOf(ComparedGroup(55, title = "Workshop", selectedIds = listOf(1, 2, 999))),
            places = listOf(ComparedPlaces(2, listOf(place)), ComparedPlaces(3, listOf(place)), ComparedPlaces(4, listOf(place))))
        val (members, circles) = comparisonGraphCircles(data)
        assertEquals(mapOf(1L to "Workshop", 2L to "Ottawa"), circles)
        assertEquals(mapOf(1L to 1L, 2L to 1L, 3L to 2L, 4L to 2L), members)
        assertTrue(comparisonGraph(data).second.isEmpty())
    }

    @Test
    fun comparisonRouteSurvivesNavigationSaveWithoutChangingSeedOrder() {
        val route: Screen = Screen.ComparePeople(listOf(90, 2, 21), openPicker = true)
        assertEquals(route, json.decodeFromString<Screen>(json.encodeToString(route)))
    }
}
