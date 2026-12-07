package io.most.app

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TimerWakeRequestsTest {
    @Test
    fun onePendingJobCanObserveEveryNewWake() {
        val requests = TimerWakeRequests()
        requests.request()
        assertTrue(requests.needsRegistration(hasPendingJob = false))
        requests.registered()
        val observed = requests.generation
        requests.request()
        requests.request()
        assertFalse(requests.needsRegistration(hasPendingJob = true))
        assertTrue(requests.changedSince(observed))
        assertFalse(requests.changedSince(requests.generation))
    }

    @Test
    fun aWakeAfterLocalCompletionRegistersEvenIfAndroidStillShowsTheFinishedJob() {
        val requests = TimerWakeRequests()
        requests.registered()
        requests.finished()
        requests.request()
        assertTrue(requests.needsRegistration(hasPendingJob = true))
        requests.registered()
        assertFalse(requests.needsRegistration(hasPendingJob = true))
    }
}
