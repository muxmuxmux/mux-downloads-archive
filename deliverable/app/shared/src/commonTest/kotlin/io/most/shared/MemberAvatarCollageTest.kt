package io.most.shared

import androidx.compose.ui.geometry.Offset
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class MemberAvatarCollageTest {
    @Test
    fun smallGroupsUseTheExpectedPositions() {
        assertTrue(memberAvatarCircles(0).isEmpty())
        assertEquals(listOf(MemberCircle(Offset(.5f, .5f), .5f)), memberAvatarCircles(1))
        val two = memberAvatarCircles(2).map { it.center }
        assertTrue(two[0].x < .5f && two[1].x > .5f)
        assertTrue(two.all { it.y == .5f })
        val three = memberAvatarCircles(3).map { it.center }
        assertEquals(.5f, three[0].x)
        assertTrue(three[0].y < .5f && three.drop(1).all { it.y > .5f })
        assertTrue(three[1].x > .5f && three[2].x < .5f)
        val four = memberAvatarCircles(4).map { (it.center.x > .5f) to (it.center.y > .5f) }
        assertEquals(listOf(false to false, true to false, true to true, false to true), four)
    }

    @Test
    fun everyMemberFitsOnTheCircumferenceAndTheSeamOverlapsLikeItsNeighbors() {
        for (count in listOf(2, 3, 4, 12, 240)) {
            val faces = memberAvatarCircles(count)
            assertEquals(count, faces.size)
            for ((i, face) in faces.withIndex()) {
                assertEquals(.5f, (face.center - Offset(.5f, .5f)).getDistance() + face.radius, .00001f)
                val next = faces[(i + 1) % count]
                assertEquals(.85f * 2 * face.radius, (face.center - next.center).getDistance(), .00001f)
            }
        }
    }

    @Test
    fun groupPickerKeepsMembersSeparateFromAutomaticAndSourcePhotos() {
        val photos = listOf(PhotoCandidate("!book:most.local", "mxc://most.local/group", "signal", "Book club"))
        val options = choosePhotoOptions(photos, emptyList(), ownPhoto = true, googlePhotos = emptyList(), includeMembers = true)
        assertEquals(listOf("!book:most.local", "own", "auto", "members"), options.map { it.key })
        assertEquals("members", photoKey(PhotoChoice(members = true), group = true))
        assertEquals("", photoKey(null, group = true))
        assertEquals("!book:most.local", photoKey(PhotoChoice(conversation = "!book:most.local"), group = true))
        val personOptions = choosePhotoOptions(emptyList(), emptyList(), ownPhoto = false, googlePhotos = emptyList())
        assertEquals(listOf("auto"), personOptions.map { it.key })
    }
}
