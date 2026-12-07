package io.most.shared

import kotlin.math.hypot
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The avatar's network badge and network cluster (views.md "Network branding", "Avatar badges"). */
class AvatarBadgesTest {
    private val nine = listOf("whatsapp", "telegram", "signal", "gmail", "discord", "slack", "x", "reddit", "messenger")

    private fun layout(count: Int, size: Int) = avatarBadgeLayout(nine.take(count), size)!!

    /** The networks shown, with "+N" for the rest. */
    private fun shown(l: BadgeLayout) = l.slots.map { it.network ?: "+${it.more}" }

    @Test
    fun oneNetworkKeepsTheSingleBadge() {
        for (size in listOf(44, 28)) {
            val l = layout(1, size)
            assertEquals(listOf("whatsapp"), shown(l))
            // The single badge's place: the bottom-right corner, nudged past the circle.
            assertEquals(size - l.diameter / 2 + l.diameter * 0.18f, l.slots[0].centerX)
            assertTrue(l.diameter >= 14f)
        }
    }

    @Test
    fun twoNetworksShowBoth() {
        assertEquals(listOf("whatsapp", "telegram"), shown(layout(2, 44)))
        assertEquals(listOf("whatsapp", "telegram"), shown(layout(2, 28)))
    }

    @Test
    fun fourNetworksFitALargeAvatarButFoldOnSmallOnes() {
        assertEquals(listOf("whatsapp", "telegram", "signal", "gmail"), shown(layout(4, 44)))
        assertEquals(listOf("whatsapp", "telegram", "+2"), shown(layout(4, 36)))
        assertEquals(listOf("whatsapp", "+3"), shown(layout(4, 28)))
    }

    @Test
    fun nineNetworksShowThreeAndTheRestCounted() {
        assertEquals(listOf("whatsapp", "telegram", "signal", "+6"), shown(layout(9, 44)))
        assertEquals(listOf("whatsapp", "telegram", "signal", "+6"), shown(layout(9, 40)))
        assertEquals(listOf("whatsapp", "telegram", "+7"), shown(layout(9, 36)))
        assertEquals(listOf("whatsapp", "+8"), shown(layout(9, 28)))
    }

    @Test
    fun theClusterHugsTheBottomRightEdgeAndOverlaps() {
        for (size in listOf(44, 40, 36, 28)) {
            for (count in listOf(2, 4, 9)) {
                val l = layout(count, size)
                val c = size / 2f
                for (slot in l.slots) {
                    // On the edge, in the bottom-right quarter.
                    assertTrue(slot.centerX >= c - 0.01f && slot.centerY >= c - 0.01f, "$size/$count $slot")
                    val fromCentre = hypot(slot.centerX - c, slot.centerY - c)
                    assertTrue(fromCentre > c - 1f && fromCentre < c + l.diameter / 2, "$size/$count $slot")
                }
                for ((a, b) in l.slots.zipWithNext()) {
                    val gap = hypot(a.centerX - b.centerX, a.centerY - b.centerY)
                    assertTrue(gap < l.diameter && gap > l.diameter * 0.6f, "$size/$count overlap $gap")
                }
                // Smaller than the single badge, never below 12 dp.
                assertTrue(l.diameter >= 12f && l.diameter < layout(1, size).diameter)
            }
        }
    }

    @Test
    fun noNetworkNoBadge() {
        assertNull(avatarBadgeLayout(emptyList(), 44))
        assertNull(avatarBadgeLayout(listOf("", ""), 44))
        // Repeats are one network: the single badge.
        assertEquals(listOf("gmail"), shown(avatarBadgeLayout(listOf("gmail", "gmail"), 44)!!))
    }

    @Test
    fun theClusterIsDescribedByItsNetworks() {
        assertEquals("WhatsApp", clusterLabel(listOf("whatsapp")))
        assertEquals("WhatsApp and Telegram", clusterLabel(nine.take(2)))
        assertEquals("WhatsApp, Telegram and Signal", clusterLabel(nine.take(3)))
        assertEquals("WhatsApp, Telegram and 2 more", clusterLabel(nine.take(4)))
        assertEquals("WhatsApp, Telegram and 7 more", clusterLabel(nine))
    }

    @Test
    fun mostRecentNetworkFirst() {
        val t = Thread(id = "p:1", networks = listOf("gmail", "telegram", "whatsapp"),
            recentNetworks = listOf("telegram", "whatsapp", "gmail"), previewNetwork = "telegram")
        assertEquals(listOf("telegram", "whatsapp", "gmail"), badgeNetworks(t))
        // An older core without the recency order: the latest item's network leads.
        val old = Thread(id = "p:2", networks = listOf("gmail", "telegram"), previewNetwork = "telegram")
        assertEquals(listOf("telegram", "gmail"), badgeNetworks(old))
        assertEquals(emptyList<String>(), badgeNetworks(Thread(id = "s:3")))
    }

    @Test
    fun personRowsSkipContactSourcesUnlessAlone() {
        assertEquals(listOf("whatsapp", "signal"), personBadgeNetworks(listOf("androidcontacts", "whatsapp", "signal")))
        assertEquals(listOf("androidcontacts"), personBadgeNetworks(listOf("androidcontacts")))
    }
}
