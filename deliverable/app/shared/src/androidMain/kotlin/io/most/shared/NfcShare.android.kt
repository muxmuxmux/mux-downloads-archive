package io.most.shared

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.nfc.NdefMessage
import android.nfc.NfcAdapter
import android.nfc.Tag
import android.nfc.cardemulation.CardEmulation
import android.nfc.cardemulation.HostApduService
import android.nfc.tech.Ndef
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.ContextCompat
import androidx.core.content.IntentCompat
import androidx.core.util.Consumer
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner

/**
 * The card emulation service behind Tap to share (views.md "Connect"). It is disabled in the
 * manifest and enabled only while Connect is in the foreground, and answers only while it has a
 * message, so outside the screen no reader can select it. It is never a payment service.
 */
class NfcTagService : HostApduService() {
    private var tag: Type4Tag? = null

    override fun processCommandApdu(commandApdu: ByteArray, extras: Bundle?): ByteArray {
        if (Type4Tag.selectsApp(commandApdu)) {
            // Each tap reads the message current when it began.
            tag = message?.let { Type4Tag(it) }
        }
        return tag?.process(commandApdu) ?: Type4Tag.SW_NOT_FOUND
    }

    override fun onDeactivated(reason: Int) {
        tag = null
    }

    companion object {
        /** The NDEF message to offer, or null to answer nothing. */
        @Volatile var message: ByteArray? = null

        fun component(context: Context) = ComponentName(context, NfcTagService::class.java)

        fun setEnabled(context: Context, enabled: Boolean) {
            val state = if (enabled) PackageManager.COMPONENT_ENABLED_STATE_ENABLED else PackageManager.COMPONENT_ENABLED_STATE_DISABLED
            try {
                val pm = context.packageManager
                if (pm.getComponentEnabledSetting(component(context)) != state) {
                    pm.setComponentEnabledSetting(component(context), state, PackageManager.DONT_KILL_APP)
                }
            } catch (_: Exception) {
            }
        }
    }
}

private tailrec fun Context.componentActivity(): ComponentActivity? = when (this) {
    is ComponentActivity -> this
    is ContextWrapper -> baseContext.componentActivity()
    else -> null
}

private val tagActions = setOf(NfcAdapter.ACTION_NDEF_DISCOVERED, NfcAdapter.ACTION_TECH_DISCOVERED, NfcAdapter.ACTION_TAG_DISCOVERED)

/** What a tag dispatched to the activity holds, as the text a QR code would, or null. */
private fun tagContent(intent: Intent): String? {
    if (intent.action !in tagActions) return null
    val messages = IntentCompat.getParcelableArrayExtra(intent, NfcAdapter.EXTRA_NDEF_MESSAGES, NdefMessage::class.java)
        ?.filterIsInstance<NdefMessage>().orEmpty()
    for (m in messages) NdefCodes.read(m.toByteArray())?.let { return it }
    val tag = IntentCompat.getParcelableExtra(intent, NfcAdapter.EXTRA_TAG, Tag::class.java) ?: return null
    return try { Ndef.get(tag)?.cachedNdefMessage?.let { NdefCodes.read(it.toByteArray()) } } catch (_: Exception) { null }
}

@Composable
actual fun rememberNfcTapShare(content: String?, reading: Boolean, onRead: (String) -> Unit): NfcShareState? {
    val context = LocalContext.current
    val adapter = remember { NfcAdapter.getDefaultAdapter(context) }
    val hce = remember { context.packageManager.hasSystemFeature(PackageManager.FEATURE_NFC_HOST_CARD_EMULATION) }
    val activity = remember { context.componentActivity() }
    if (adapter == null || !hce || activity == null) return null

    val owner = LocalLifecycleOwner.current
    var enabled by remember { mutableStateOf(adapter.isEnabled) }
    val currentReading by rememberUpdatedState(reading)
    val currentOnRead by rememberUpdatedState(onRead)

    // The message follows the picked chip; a tap already under way keeps the one it began with.
    LaunchedEffect(content) { NfcTagService.message = content?.let { NdefCodes.message(it) } }

    DisposableEffect(Unit) {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(c: Context, intent: Intent) { enabled = adapter.isEnabled }
        }
        ContextCompat.registerReceiver(context, receiver, IntentFilter(NfcAdapter.ACTION_ADAPTER_STATE_CHANGED),
            ContextCompat.RECEIVER_NOT_EXPORTED)
        onDispose { try { context.unregisterReceiver(receiver) } catch (_: Exception) {} }
    }

    DisposableEffect(owner, activity) {
        val app = context.applicationContext
        val cardEmulation = try { CardEmulation.getInstance(adapter) } catch (_: Exception) { null }
        val main = Handler(Looper.getMainLooper())
        var active = false
        // Enabling the service is seen by the NFC stack a moment later, so preferring it is retried.
        fun prefer(attempt: Int) {
            if (!active || cardEmulation == null) return
            val ok = try { cardEmulation.setPreferredService(activity, NfcTagService.component(app)) } catch (_: Exception) { false }
            if (!ok && attempt < 5) main.postDelayed({ prefer(attempt + 1) }, 200L * (attempt + 1))
        }
        fun start() {
            if (active) return
            active = true
            NfcTagService.setEnabled(app, true)
            prefer(0)
            // Tags go to this screen while it is shown, read or ignored, never to another app over it.
            val intent = Intent(activity, activity.javaClass).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
            val pending = PendingIntent.getActivity(activity, 0x4e4643, intent, PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            try { adapter.enableForegroundDispatch(activity, pending, null, null) } catch (_: Exception) {}
        }
        fun stop() {
            if (!active) return
            active = false
            main.removeCallbacksAndMessages(null)
            try { cardEmulation?.unsetPreferredService(activity) } catch (_: Exception) {}
            try { adapter.disableForegroundDispatch(activity) } catch (_: Exception) {}
            NfcTagService.setEnabled(app, false)
        }
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_RESUME -> start()
                Lifecycle.Event.ON_PAUSE -> stop()
                else -> {}
            }
        }
        val listener = Consumer<Intent> { intent ->
            val raw = tagContent(intent) ?: return@Consumer
            if (currentReading) currentOnRead(raw)
        }
        activity.addOnNewIntentListener(listener)
        owner.lifecycle.addObserver(observer)
        onDispose {
            owner.lifecycle.removeObserver(observer)
            activity.removeOnNewIntentListener(listener)
            stop()
            NfcTagService.message = null
        }
    }

    return NfcShareState(enabled) {
        try {
            context.startActivity(Intent(Settings.ACTION_NFC_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (_: Exception) {
            try { context.startActivity(Intent(Settings.ACTION_WIRELESS_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) } catch (_: Exception) {}
        }
    }
}
