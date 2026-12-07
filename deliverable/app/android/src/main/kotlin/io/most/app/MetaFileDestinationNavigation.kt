package io.most.app

/** One foreground navigation from an already-verified file selection. */
internal class MetaFileDestinationNavigation {
    private data class Armed(
        val selection: Any, val navigation: Int, val started: Long, val appDriven: Boolean, val redirectOnly: Boolean = false,
    )
    private var armed: Armed? = null

    fun arm(selection: Any, navigation: Int, now: Long, appDriven: Boolean = false) {
        armed = Armed(selection, navigation, now, appDriven)
    }

    /**
     * Keeps a consumed selection for the server redirects of the same admitted navigation, such as
     * Facebook's front-host download link redirecting to its file host. Only a redirect within
     * [REDIRECT_WINDOW_MS] can take it, once; any input or lifecycle change still clears it.
     */
    fun carry(selection: Any, now: Long) {
        armed = Armed(selection, -1, now, appDriven = true, redirectOnly = true)
    }

    fun clear() { armed = null }

    /** Even an admitted navigation consumes the arm; later redirects are not a new file tap. */
    fun consume(navigation: Int, now: Long, hasGesture: Boolean, redirect: Boolean): Any? {
        val selected = armed ?: return null
        armed = null
        if (selected.redirectOnly) return selected.selection.takeIf { redirect && now - selected.started in 0L..REDIRECT_WINDOW_MS }
        return selected.selection.takeIf {
            selected.navigation == navigation && now - selected.started in 0L..2_000L &&
                (selected.appDriven || hasGesture) && !redirect
        }
    }

    companion object {
        const val REDIRECT_WINDOW_MS = 10_000L
    }
}
