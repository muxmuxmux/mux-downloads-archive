package io.most.shared

import android.content.Context
import android.content.Intent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.ContextCompat

// The app's LiveLocationService holds a running share (location-sharing.md "Sending"): a
// foreground service of type location with the "Sharing live location" notification. It lives
// in the app module, so it is started by name.

const val LiveServiceClass = "io.most.app.LiveLocationService"
const val LiveActionStart = "io.most.live.START"
const val LiveActionStop = "io.most.live.STOP"
const val LiveExtraShare = "share_id"
const val LiveExtraConversation = "conversation_id"
const val LiveExtraUntil = "until_ts"
const val LiveExtraNetwork = "network"
const val LiveExtraTitle = "title"
/** The notification's tap: open Sharing live location. */
const val LiveActionShowShares = "io.most.live.SHOW_SHARES"

private class AndroidLiveShareRunner(private val context: Context) : LiveShareRunner {
    private fun intent(action: String) = Intent(action).setClassName(context.packageName, LiveServiceClass)

    override fun start(info: LiveShareInfo) {
        val i = intent(LiveActionStart).putExtra(LiveExtraShare, info.shareId)
            .putExtra(LiveExtraConversation, info.conversationId).putExtra(LiveExtraUntil, info.untilTs)
            .putExtra(LiveExtraNetwork, info.network).putExtra(LiveExtraTitle, info.title)
        // Started from the user's Share tap while the app is on screen, as Android 14 requires for
        // a location foreground service with the while-in-use permission.
        ContextCompat.startForegroundService(context, i)
    }

    override fun stop(shareId: String) {
        context.startService(intent(LiveActionStop).putExtra(LiveExtraShare, shareId))
    }
}

@Composable
actual fun rememberLiveShareRunner(): LiveShareRunner {
    val context = LocalContext.current.applicationContext
    return remember(context) { AndroidLiveShareRunner(context) }
}
