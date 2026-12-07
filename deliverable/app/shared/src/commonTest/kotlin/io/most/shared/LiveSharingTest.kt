package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Sending a live location (location-sharing.md "Sending", battery.md "Live location"). Fictional chats only. */
class LiveSharingTest {
    private val now = 1_790_000_000_000L

    @Test
    fun untilIStopOnlyWhereTheNetworkKeepsOne() {
        assertEquals(listOf("15 min", "1 h", "8 h"), liveDurations(untilStopped = false).map { it.first })
        assertEquals(listOf("15 min", "1 h", "8 h", "Until I stop"), liveDurations(untilStopped = true).map { it.first })
        assertEquals(LiveUntilStopped, liveDurations(true).last().second)
        assertEquals("Share until I stop", locationPrimaryLabel(LocationOption.Live, LiveUntilStopped, sending = false))
    }

    @Test
    fun notificationNamesTheChatNetworkAndEnd() {
        val one = LiveShareInfo("live-a", 1, 0, "Telegram", "Alice")
        assertEquals("Sharing live location with Alice on Telegram" to "Until you stop", liveNotificationText(listOf(one), now))
        val timed = one.copy(untilTs = now + 3_600_000)
        assertTrue(liveNotificationText(listOf(timed), now).second.startsWith("Ends "))
        assertEquals("Sharing live location" to "Until you stop", liveNotificationText(listOf(one.copy(title = "", network = "")), now))
        assertEquals("Sharing live location in 2 chats", liveNotificationText(listOf(one, timed.copy(shareId = "live-b")), now).first)
    }

    @Test
    fun aShareWithNoEndKeepsRunning() {
        assertTrue(LiveShareInfo("live-a", 1, 0).runningAt(now + 100L * 3_600_000))
        assertTrue(LiveShareInfo("live-b", 1, now + 1).runningAt(now))
        assertFalse(LiveShareInfo("live-c", 1, now).runningAt(now))
    }

    @Test
    fun cadenceSlowsOnBatterySaverAndLowBattery() {
        val normal = liveCadence(80, saver = false)
        assertEquals(LiveCadence(30_000L, 25f, lowPower = false), normal)
        assertEquals(normal, liveCadence(-1, saver = false)) // unknown level
        assertEquals(normal, liveCadence(16, saver = false))
        val low = LiveCadence(120_000L, 100f, lowPower = true)
        assertEquals(low, liveCadence(15, saver = false))
        assertEquals(low, liveCadence(90, saver = true))
        assertEquals(5 * 60_000L, LiveHeartbeatMs)
    }

    @Test
    fun moreListsSharingOnlyWhileAShareRuns() {
        assertFalse(HubMenuItem.LiveShares in hubMenuItems(0, 0, liveShareCount = 0))
        val items = hubMenuItems(scheduledCount = 1, suggestionCount = 0, liveShareCount = 2)
        assertEquals(items.indexOf(HubMenuItem.Scheduled) + 1, items.indexOf(HubMenuItem.LiveShares))
    }

    @Test
    fun theIncognitoWarningSaysWhatSharingDoes() {
        assertTrue("until it ends" in LiveIncognitoWarning)
    }
}
