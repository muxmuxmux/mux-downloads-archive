package io.most.desktop

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class MessengerHistoryHostTest {
    @Test
    fun desktopWaitsPastBothCoreDeadlines() {
        assertTrue(requireNotNull(messengerHistoryTimeoutMillis("messenger_history.status")) > 60_000)
        assertTrue(requireNotNull(messengerHistoryTimeoutMillis("messenger_history.restore")) > 120_000)
        assertNull(messengerHistoryTimeoutMillis("messenger_history.progress"))
        assertNull(messengerHistoryTimeoutMillis("login.start"))
    }
}
