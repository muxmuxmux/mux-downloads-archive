package io.most.app

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.core.app.NotificationManagerCompat
import io.most.shared.MostTheme
import io.most.shared.RingingScreen

/**
 * The full-screen view of a ringing call (apps.md "Android incoming calls"). most never carries the
 * call: Answer opens the network's own app, which answers it, or the chat when that app is not on
 * this phone. Decline only stops most's ring; nothing is sent to the network.
 */
class IncomingCallActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setShowWhenLocked(true)
        setTurnScreenOn(true)
        val convId = intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0)
        val title = intent.getStringExtra(Notifications.EXTRA_TITLE).orEmpty()
        val caller = intent.getStringExtra(EXTRA_CALLER).orEmpty()
        val what = intent.getStringExtra(EXTRA_WHAT).orEmpty()
        val answerLabel = intent.getStringExtra(EXTRA_ANSWER_LABEL) ?: "Open chat"
        @Suppress("DEPRECATION")
        val handoff = intent.getParcelableExtra<Intent>(EXTRA_HANDOFF)
        fun stopRing() = NotificationManagerCompat.from(this).cancel(Calls.notificationId(convId))
        // The call was answered elsewhere or ended: nothing is ringing any more.
        stopped = object : android.content.BroadcastReceiver() {
            override fun onReceive(context: android.content.Context, intent: Intent) {
                if (intent.getLongExtra(Notifications.EXTRA_CONVERSATION, 0) == convId) finish()
            }
        }.also {
            androidx.core.content.ContextCompat.registerReceiver(this, it, android.content.IntentFilter(Calls.ACTION_STOPPED),
                androidx.core.content.ContextCompat.RECEIVER_NOT_EXPORTED)
        }
        val network = intent.getStringExtra(EXTRA_NETWORK).orEmpty()
        setContent {
            MostTheme {
                // The ringing screen shared with cellular calls (phone.md "In-call screen"); here
                // Answer hands off and Decline only stops mux's ring.
                RingingScreen(
                    title = caller,
                    subtitle = what,
                    network = network,
                    note = if (handoff != null) "Answer opens the app, where the call keeps ringing. Decline only stops mux ringing."
                    else "The network's app is not on this phone: answer it on another device, or open the chat.",
                    answerLabel = answerLabel,
                    declineLabel = if (handoff != null) "Decline" else "Dismiss",
                    onAnswer = {
                        stopRing()
                        val target = handoff ?: Notifications.conversationIntent(this@IncomingCallActivity, convId, title)
                        runCatching { startActivity(target) }.onFailure {
                            startActivity(Notifications.conversationIntent(this@IncomingCallActivity, convId, title))
                        }
                        finish()
                    },
                    onDecline = { stopRing(); finish() },
                )
            }
        }
    }

    private var stopped: android.content.BroadcastReceiver? = null

    override fun onDestroy() {
        stopped?.let { runCatching { unregisterReceiver(it) } }
        super.onDestroy()
    }

    companion object {
        const val EXTRA_CALLER = "io.most.app.CALLER"
        const val EXTRA_WHAT = "io.most.app.CALL_WHAT"
        const val EXTRA_ANSWER_LABEL = "io.most.app.CALL_ANSWER_LABEL"
        const val EXTRA_HANDOFF = "io.most.app.CALL_HANDOFF"
        const val EXTRA_NETWORK = "io.most.app.CALL_NETWORK"
    }
}
