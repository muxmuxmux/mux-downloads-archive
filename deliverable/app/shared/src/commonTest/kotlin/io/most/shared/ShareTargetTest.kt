package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ShareTargetTest {
    private val day = 24 * 3600_000L
    private val now = 100 * day

    // ---- reading a share ----

    @Test
    fun plainTextShare() {
        val r = shareRequestOf(ShareActionSend, "text/plain", "  Hello Bob  ", null, emptyList(), null)!!
        assertEquals("Hello Bob", r.text)
        assertEquals(ShareKind.Text, r.kind)
        assertTrue(r.streams.isEmpty())
        assertNull(r.destination)
    }

    @Test
    fun linkShareKeepsTheLinkAndIgnoresTheTitle() {
        val r = shareRequestOf(ShareActionSend, "text/plain", "https://example.com/a?b=1", "Example page", emptyList(), null)!!
        assertEquals("https://example.com/a?b=1", r.text)
        assertEquals(ShareKind.Link, r.kind)
    }

    @Test
    fun subjectStandsInForMissingText() {
        val r = shareRequestOf(ShareActionSend, "text/plain", null, "Dinner on Friday", emptyList(), null)!!
        assertEquals("Dinner on Friday", r.text)
    }

    @Test
    fun imageVideoAudioAndFileShares() {
        fun kindOf(mime: String) = shareRequestOf(ShareActionSend, mime, null, null, listOf("content://p/1"), null)!!.kind
        assertEquals(ShareKind.Image, kindOf("image/jpeg"))
        assertEquals(ShareKind.Video, kindOf("video/mp4"))
        assertEquals(ShareKind.Audio, kindOf("audio/ogg"))
        assertEquals(ShareKind.File, kindOf("application/pdf"))
        assertEquals(ShareKind.File, kindOf("*/*"))
    }

    @Test
    fun singleShareTakesOneStreamAndMultipleTakesAll() {
        val one = shareRequestOf(ShareActionSend, "image/png", null, null, listOf("content://p/1", "content://p/2"), null)!!
        assertEquals(listOf("content://p/1"), one.streams)
        val many = shareRequestOf(ShareActionSendMultiple, "image/*", null, null, listOf("content://p/1", "content://p/2", "content://p/1"), null)!!
        assertEquals(listOf("content://p/1", "content://p/2"), many.streams)
        assertEquals(ShareKind.Image, many.kind)
        val mixed = shareRequestOf(ShareActionSendMultiple, "*/*", null, null, listOf("content://p/1", "content://p/2"), null)!!
        assertEquals(ShareKind.Mixed, mixed.kind)
    }

    @Test
    fun fileWithTextKeepsBoth() {
        val r = shareRequestOf(ShareActionSend, "image/jpeg", "Look at this", "ignored", listOf("content://p/1"), null)!!
        assertEquals("Look at this", r.text)
        assertEquals(listOf("content://p/1"), r.streams)
    }

    @Test
    fun otherActionsAndEmptySharesAreNotShares() {
        assertNull(shareRequestOf("android.intent.action.VIEW", "text/plain", "hi", null, emptyList(), null))
        assertNull(shareRequestOf(null, "text/plain", "hi", null, emptyList(), null))
        assertNull(shareRequestOf(ShareActionSend, "text/plain", "   ", null, emptyList(), null))
        assertNull(shareRequestOf(ShareActionSendMultiple, "image/*", null, null, emptyList(), null))
    }

    @Test
    fun missingTypeIsGuessedFromTheContent() {
        assertEquals("text/plain", shareRequestOf(ShareActionSend, null, "hi", null, emptyList(), null)!!.mimeType)
        assertEquals("*/*", shareRequestOf(ShareActionSend, "", null, null, listOf("content://p/1"), null)!!.mimeType)
    }

    @Test
    fun directShareTargetComesFromTheShortcutId() {
        val chat = shareRequestOf(ShareActionSend, "text/plain", "hi", null, emptyList(), "share:c:42")!!
        assertEquals(ShareDestination.Chat(42), chat.destination)
        val person = shareRequestOf(ShareActionSend, "text/plain", "hi", null, emptyList(), "share:p:7:work")!!
        assertEquals(ShareDestination.Person(7, "work"), person.destination)
        // A notification's conversation shortcut is not a share target: the chooser opens.
        assertNull(shareRequestOf(ShareActionSend, "text/plain", "hi", null, emptyList(), "conversation_42")!!.destination)
    }

    @Test
    fun shortcutIdsRoundTrip() {
        for (d in listOf(ShareDestination.Chat(5), ShareDestination.Person(9), ShareDestination.Person(9, "p-1"))) {
            assertEquals(d, shareDestinationOf(shareShortcutId(d)))
        }
        assertNull(shareDestinationOf("share:c:0"))
        assertNull(shareDestinationOf("share:x:5"))
        assertNull(shareDestinationOf("share:c:abc"))
        assertNull(shareDestinationOf(null))
    }

    @Test
    fun summaryNamesWhatIsShared() {
        assertEquals("Hello", shareSummary(SharedContent("Hello")))
        assertEquals("1 photo: a.jpg", shareSummary(SharedContent(files = listOf(PickedFile("/c/a", "image/jpeg", "a.jpg")))))
        assertEquals("2 files, with text", shareSummary(SharedContent("x", listOf(PickedFile("/c/a", "image/jpeg", "a.jpg"),
            PickedFile("/c/b", "application/pdf", "b.pdf")))))
    }

    // ---- Direct Share ranking ----

    private fun person(id: Long, ts: Long, network: String = "whatsapp") =
        Thread("p:$id", kind = "person", personId = id, title = "Person $id", networks = listOf(network), lastActivityTs = ts)

    private fun group(id: Long, ts: Long) =
        Thread("c:$id", kind = "group", conversationId = id, conversationKind = "group", title = "Group $id",
            networks = listOf("telegram"), lastActivityTs = ts,
            avatarMembers = listOf(AvatarMember(1, "Alice"), AvatarMember(2, "Bob")))

    @Test
    fun rankingPrefersRecentThreads() {
        val ranked = rankShareTargets(listOf(person(1, now - 5 * day), person(2, now - day), group(3, now - 2 * day)), emptyMap(), now, null)
        assertEquals(listOf("share:p:2", "share:c:3", "share:p:1"), ranked.map { it.id })
        assertEquals(listOf(0, 1, 2), ranked.map { it.rank })
    }

    @Test
    fun frequentUseLiftsAnOlderThread() {
        val usage = mapOf("p:1" to ShareUsage(12, now - day))
        val ranked = rankShareTargets(listOf(person(1, now - 6 * day), person(2, now - day)), usage, now, null)
        assertEquals("share:p:1", ranked.first().id)
    }

    @Test
    fun usageOlderThanThirtyDaysNoLongerCounts() {
        val usage = mapOf("p:1" to ShareUsage(50, now - 40 * day))
        val ranked = rankShareTargets(listOf(person(1, now - 6 * day), person(2, now - day)), usage, now, null)
        assertEquals("share:p:2", ranked.first().id)
    }

    @Test
    fun hiddenStateIsRespected() {
        val threads = listOf(
            person(1, now).copy(blocked = true),
            person(2, now).copy(archived = true),
            person(3, now).copy(incognitoConversationIds = listOf(33)),
            person(4, now, network = "gmail"),
            Thread("c:5", conversationId = 5, conversationKind = "event", networks = listOf("telegram"), lastActivityTs = now),
            person(6, now),
        )
        assertEquals(listOf("share:p:6"), rankShareTargets(threads, emptyMap(), now, null).map { it.id })
    }

    @Test
    fun rankingRespectsTheLimitAndCarriesProfileAndPicture() {
        val threads = (1L..12L).map { person(it, now - it * 3600_000L) } + group(50, now - 30 * day)
        val ranked = rankShareTargets(threads, emptyMap(), now, "work", limit = 3)
        assertEquals(3, ranked.size)
        assertEquals(ShareDestination.Person(1, "work"), ranked.first().destination)
        assertEquals("share:p:1:work", ranked.first().id)
        assertTrue(rankShareTargets(threads, emptyMap(), now, null, limit = 0).isEmpty())
        val g = rankShareTargets(listOf(group(50, now)), emptyMap(), now, null).single()
        assertEquals(2, g.avatarMembers.size)
        assertEquals("telegram", g.network)
        assertEquals(ShareDestination.Chat(50, "Group 50"), g.destination)
    }

    @Test
    fun usageCountsResetAfterTheWindow() {
        assertEquals(ShareUsage(1, now), null.recordedAt(now))
        assertEquals(ShareUsage(3, now), ShareUsage(2, now - day).recordedAt(now))
        assertEquals(ShareUsage(1, now), ShareUsage(9, now - 31 * day).recordedAt(now))
    }

    // ---- the chooser ----

    @Test
    fun chooserListsRecentThreadsThenPeopleFoundBySearch() {
        val threads = listOf(person(1, now), person(2, now).copy(blocked = true), group(3, now))
        assertEquals(listOf("p:1", "c:3"), shareRows(threads, emptyList(), "", null).map { it.key })
        val people = listOf(PersonSummary(1, "Person 1"), PersonSummary(8, "Person 8"), PersonSummary(9, "Me", isSelf = true))
        val found = shareRows(threads, people, "person", "work")
        assertEquals(listOf("p:1", "p:8"), found.map { it.key })
        assertEquals(ShareDestination.Person(8, "work"), found.last().destination)
    }

    @Test
    fun routesSayWhyFilesCannotGo() {
        val image = PickedFile("/c/a", "image/jpeg", "a.jpg")
        val pdf = PickedFile("/c/b", "application/pdf", "b.pdf")
        val noFiles = ShareRoute(conversationId = 1, media = null)
        assertNotNull(noFiles.fileReason(listOf(image)))
        assertFalse(noFiles.selectable(SharedContent(files = listOf(image))))
        // Text still goes where files cannot.
        assertTrue(noFiles.selectable(SharedContent("hi", listOf(image))))
        val imagesOnly = ShareRoute(conversationId = 1, media = MediaFeatures(kinds = mapOf("image" to MediaKind())))
        val partial = sharedAttachments(listOf(image, pdf), imagesOnly.media)
        assertEquals(listOf(image), partial.attachments.map { it.file })
        assertEquals("This chat doesn’t take 1 of the 2 shared files, so it was not attached", partial.error)
        assertTrue(imagesOnly.selectable(SharedContent(files = listOf(image, pdf))))
        assertNull(ShareRoute(conversationId = 1, media = CommonMedia).fileReason(listOf(image, pdf)))
        assertFalse(ShareRoute(sendBlock = "No way to message them in this profile").selectable(SharedContent("hi")))
    }

    @Test
    fun sharedTextJoinsTheDraft() {
        assertEquals("hi", draftWithShared("", "hi"))
        assertEquals("note\nhttps://example.com", draftWithShared("note", "https://example.com"))
        assertEquals("note https://example.com", draftWithShared("note https://example.com", "https://example.com"))
        assertEquals("note", draftWithShared("note", " "))
    }

    @Test
    fun sharedFilesGoOnlyToTheirDestinationOnce() {
        val files = listOf(PickedFile("/c/a", "image/jpeg", "a.jpg"))
        ShareLaunch.offer(ShareDestination.Chat(4), files)
        assertTrue(ShareLaunch.take("c:5").isEmpty())
        assertEquals(files, ShareLaunch.take("c:4"))
        assertTrue(ShareLaunch.take("c:4").isEmpty())
    }

    @Test
    fun openScreensCountTowardsRanking() {
        assertEquals("c:3", shareUsageKey(Screen.Channel(3, "Group")))
        assertEquals("p:7", shareUsageKey(Screen.Person(7)))
        assertNull(shareUsageKey(Screen.Licences))
    }
}
