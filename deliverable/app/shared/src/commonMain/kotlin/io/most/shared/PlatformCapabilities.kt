package io.most.shared

internal data class PlatformCapabilities(
    val macSystemSources: Boolean = false,
    val deviceSources: Boolean = true,
    val htmlMail: Boolean = true,
    val resizableRail: Boolean = false,
    val linkableNetworks: Set<String>? = null,
    /** The hub's Dial pad button (views.md "Hub buttons"): absent where nothing can dial. */
    val dialPad: Boolean = true,
    /** A Refresh button in the hub's top bar, where pull-to-refresh is not a gesture. */
    val refreshButton: Boolean = false,
)

internal expect val platformCapabilities: PlatformCapabilities
