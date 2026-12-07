package io.most.shared

import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.add
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotEquals
import kotlin.test.assertTrue

class PersonAvatarUpdatesTest {
    @Test
    fun onlyChangedAudienceMembersRefreshBlastCollages() {
        val event = buildJsonObject {
            put("type", "person.avatars_changed")
            put("person_ids", buildJsonArray { add(12L); add(24L); add(12L) })
        }
        val changed = event.changedAvatarPeople()
        assertEquals(setOf(12L, 24L), changed)
        assertTrue(BlastGroup(1, "Book club", avatarMembers = listOf(AvatarMember(12))).hasChangedMemberAvatar(changed))
        assertFalse(BlastGroup(2, "Team", avatarMembers = listOf(AvatarMember(42))).hasChangedMemberAvatar(changed))
        assertTrue(buildJsonObject { put("type", "people.changed") }.changedAvatarPeople().isEmpty())
    }

    @Test
    fun swappingOrClearingAvatarDoesNotReplaceTheForceLayout() {
        val alice = ForceNode(12, "Alice", "mxc://most.local/alice-old", group = 2, weight = .5f)
        val bob = ForceNode(13, "Bob", group = 3)
        val initial = forceLayoutNodes(listOf(alice, bob))
        assertEquals(initial, forceLayoutNodes(listOf(alice.copy(avatar = "mxc://most.local/alice-new"), bob)))
        assertEquals(initial, forceLayoutNodes(listOf(alice.copy(avatar = ""), bob)))
        assertNotEquals(initial, forceLayoutNodes(listOf(alice.copy(group = 4), bob)))
    }
}
