package io.most.app

import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MultiSendFailureNotificationsTest {
    private val failed = MultiSendFailure(10, 20, "work", 30, "signal", 1_000)

    @Test
    fun postsAnAttemptOnceEvenAfterDismissalAndPostsANewerFailure() {
        assertEquals(listOf(failed), planFailureNotices(listOf(failed), emptyMap(), emptyMap()).post)
        val seen = mapOf(failed.recipientId to failed.attempt)
        assertTrue(planFailureNotices(listOf(failed), seen, emptyMap()).post.isEmpty())
        assertTrue(planFailureNotices(listOf(failed), emptyMap(), seen).post.isEmpty())
        assertTrue(planFailureNotices(listOf(failed.copy(attempt = 999)), seen, seen).post.isEmpty())
        val next = failed.copy(attempt = 1_001)
        assertEquals(listOf(next), planFailureNotices(listOf(next), seen, emptyMap()).post)
    }

    @Test
    fun cancelsOnlyNoticesWithoutAnExactRetryableFailure() {
        val seen = mapOf(failed.recipientId to failed.attempt)
        val posted = seen + (31L to 2_000L)
        assertEquals(setOf(31L), planFailureNotices(listOf(failed), seen, posted).cancel)
        assertEquals(setOf(30L, 31L), planFailureNotices(emptyList(), seen, posted).cancel)
        val duplicated = listOf(failed, failed.copy(profileId = "personal"))
        assertEquals(setOf(30L), planFailureNotices(duplicated, seen, seen).cancel)
        assertTrue(planFailureNotices(duplicated, emptyMap(), emptyMap()).post.isEmpty())
    }

    @Test
    fun rejectsMissingStaleOrChangedRetryTargets() {
        assertTrue(failed.retry.matches(listOf(failed)))
        assertFalse(failed.retry.matches(emptyList()))
        assertFalse(failed.retry.matches(listOf(failed.copy(attempt = 1_001))))
        assertFalse(failed.retry.matches(listOf(failed.copy(profileId = "personal"))))
        assertFalse(failed.retry.matches(listOf(failed.copy(id = 11))))
        assertFalse(failed.retry.matches(listOf(failed.copy(personId = 21))))
        assertFalse(failed.retry.matches(listOf(failed.copy(recipientId = 31))))
        assertFalse(failed.retry.matches(listOf(failed, failed)))
    }

    @Test
    fun retryRequestCarriesOnlyTheOriginalRouteAndAttempt() {
        val params = failed.retry.params()
        assertEquals(setOf("id", "person_id", "profile_id", "recipient_id", "attempt"), params.keys)
        assertEquals(JsonPrimitive(10L), params["id"])
        assertEquals(JsonPrimitive(20L), params["person_id"])
        assertEquals(JsonPrimitive("work"), params["profile_id"])
        assertEquals(JsonPrimitive(30L), params["recipient_id"])
        assertEquals(JsonPrimitive(1_000L), params["attempt"])
    }
}
