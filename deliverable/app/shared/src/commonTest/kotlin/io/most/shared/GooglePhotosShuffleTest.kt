package io.most.shared

import kotlin.test.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class GooglePhotosShuffleTest {
    private val face = IdentityInfo(1, network = "gphotos", nativeId = "alice ford", displayName = "Alice Ford", avatar = "mxc://most.local/face")
    private val card = IdentityInfo(2, network = "androidcontacts", nativeId = "acct/alice", displayName = "Alice", avatar = "")

    @Test
    fun shuffleIsOfferedOnlyWhileTheAutomaticPictureIsAGooglePhotosFace() {
        assertTrue(canShuffleGooglePhotosFace("mxc://most.local/face", listOf(card, face)))
        // A contact photo is the automatic picture: the face is not shown, so nothing to shuffle.
        assertFalse(canShuffleGooglePhotosFace("mxc://most.local/card", listOf(card.copy(avatar = "mxc://most.local/card"), face)))
        // No picture at all, or a logo.
        assertFalse(canShuffleGooglePhotosFace("", listOf(card, face)))
        assertFalse(canShuffleGooglePhotosFace("mxc://most.local/logo", listOf(card, face.copy(avatar = ""))))
    }
}
