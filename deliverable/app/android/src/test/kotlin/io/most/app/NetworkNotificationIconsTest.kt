package io.most.app

import io.most.shared.MuxAINetwork
import io.most.shared.NetworkSpecs
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Test

class NetworkNotificationIconsTest {
    @Test
    fun everyNetworkAndAccountSourceHasASmallIcon() {
        val sources = listOf(
            "androidcontacts", "maccontacts", "qrcontacts", "androidcalendar", "maccalendar",
            "gcal", "tracking", "email", "smtp", "emailsig", "marketplace", "fbexport", "igexport",
        )
        for (network in NetworkSpecs.map { it.id } + sources) {
            assertNotEquals(network, R.drawable.ic_net_generic, NotificationIcons.smallIcon(network))
        }
        assertEquals(R.drawable.ic_net_muxai, NotificationIcons.smallIcon(MuxAINetwork))
    }
}
