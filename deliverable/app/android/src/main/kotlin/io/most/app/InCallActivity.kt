package io.most.app

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.os.PowerManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import io.most.shared.proximityApplies
import io.most.shared.InCallActions
import io.most.shared.InCallScreen
import io.most.shared.MostTheme

/**
 * The in-call screen of cellular calls (phone.md "In-call screen"). It shows over the lock screen
 * and turns the screen on; every action is the user's tap.
 */
class InCallActivity : ComponentActivity() {
    private var proximity: PowerManager.WakeLock? = null

    private val actions = object : InCallActions {
        override fun answer(id: String) = CellularCalls.answer(id)
        override fun decline(id: String) = CellularCalls.decline(id)
        override fun end(id: String) = CellularCalls.end(id)
        override fun hold(id: String, on: Boolean) = CellularCalls.hold(id, on)
        override fun mute(on: Boolean) = CellularCalls.mute(on)
        override fun route(id: String) = CellularCalls.route(id)
        override fun dtmf(key: Char) = CellularCalls.dtmf(key)
        override fun addCall() {
            startActivity(Intent(this@InCallActivity, DialActivity::class.java).putExtra(DialActivity.EXTRA_ADD_CALL, true))
        }
        override fun merge() = CellularCalls.merge()
        override fun swap() = CellularCalls.swap()
        override fun split(childId: String) = CellularCalls.split(childId)
        override fun holdAndAnswer(waitingId: String) = CellularCalls.holdAndAnswer(waitingId)
        override fun endAndAnswer(waitingId: String) = CellularCalls.endAndAnswer(waitingId)
        override fun message(number: String) {
            runCatching { startActivity(Intent(Intent.ACTION_SENDTO, android.net.Uri.parse("smsto:" + android.net.Uri.encode(number)))) }
        }
        override fun contactInfo(number: String) {
            runCatching { startActivity(contactIntent(number)) }
        }
        override fun saveContact(number: String, existing: Boolean) {
            // mux's own form, in the app (contacts.md "Saving and editing phone contacts").
            startActivity(Intent(this@InCallActivity, MainActivity::class.java).setAction(MainActivity.ACTION_SAVE_CONTACT)
                .putExtra(MainActivity.EXTRA_SAVE_NUMBER, number).putExtra(MainActivity.EXTRA_SAVE_EXISTING, existing)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP))
        }
    }

    /** The phone's contact card for [number], or Android's add-contact screen when there is none. */
    private fun contactIntent(number: String): Intent {
        val lookup = android.net.Uri.withAppendedPath(android.provider.ContactsContract.PhoneLookup.CONTENT_FILTER_URI, android.net.Uri.encode(number))
        val contact = runCatching {
            contentResolver.query(lookup, arrayOf(android.provider.ContactsContract.PhoneLookup._ID,
                android.provider.ContactsContract.PhoneLookup.LOOKUP_KEY), null, null, null)?.use {
                if (it.moveToFirst()) android.provider.ContactsContract.Contacts.getLookupUri(it.getLong(0), it.getString(1)) else null
            }
        }.getOrNull()
        return if (contact != null) Intent(Intent.ACTION_VIEW, contact)
        else Intent(android.provider.ContactsContract.Intents.SHOW_OR_CREATE_CONTACT, android.net.Uri.fromParts("tel", number, null))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setShowWhenLocked(true)
        setTurnScreenOn(true)
        answerFrom(intent)
        setContent {
            MostTheme {
                val ui by CellularCalls.ui.collectAsState()
                LaunchedEffect(ui.primary == null) { if (ui.primary == null) finish() }
                val atEar = proximityApplies(ui.primary?.phase, ui.audio)
                LaunchedEffect(atEar) { setProximity(atEar) }
                InCallScreen(ui, actions, nowMs = System::currentTimeMillis)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        answerFrom(intent)
    }

    /** The notification's Answer, tapped by the user, opens this screen to answer. */
    private fun answerFrom(intent: Intent?) {
        val id = intent?.getStringExtra(EXTRA_ANSWER) ?: return
        intent.removeExtra(EXTRA_ANSWER)
        CellularCalls.answer(id)
    }

    /** The proximity sensor turns the screen off while the phone is at the ear. */
    private fun setProximity(on: Boolean) {
        val pm = getSystemService(PowerManager::class.java)
        if (on && proximity == null && pm.isWakeLockLevelSupported(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK)) {
            proximity = pm.newWakeLock(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK, "mux:incall").also { it.acquire(4 * 60 * 60 * 1000L) }
        } else if (!on) {
            proximity?.let { if (it.isHeld) it.release() }
            proximity = null
        }
    }

    override fun onDestroy() {
        setProximity(false)
        super.onDestroy()
    }

    companion object {
        const val EXTRA_ANSWER = "io.most.app.ANSWER_CALL"

        fun intent(context: Context): Intent = Intent(context, InCallActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_NO_USER_ACTION)
    }
}
