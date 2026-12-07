package io.most.shared

import kotlinx.serialization.Serializable

/**
 * Which networks want the local network's multicast (xmpp.md "Bonjour chat"): the core's answer to
 * lan.status. The platform holds the multicast lock and hands the core the Wi-Fi link only while
 * [lanWanted] says so.
 */
@Serializable
data class LanStatus(
    val want: Boolean = false,
    /** A network runs Always, so the link stays in the background too. */
    val always: Boolean = false,
    val networks: List<String> = emptyList(),
)

/**
 * Whether the Wi-Fi link should be handed to the core now: a network wants it, the phone is on
 * Wi-Fi, and the app is on screen unless a network runs Always.
 */
fun lanWanted(status: LanStatus, appVisible: Boolean, onWifi: Boolean): Boolean =
    status.want && onWifi && (appVisible || status.always)
