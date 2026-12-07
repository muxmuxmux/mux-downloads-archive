package io.most.shared

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext

actual fun readFileHeader(path: String, count: Int): ByteArray? = readHeaderJvm(path, count)

actual fun readLottieJson(path: String, maxBytes: Int): String? = readLottieJsonJvm(path, maxBytes)

private fun motionAllowed(ctx: Context): Boolean {
    val scale = Settings.Global.getFloat(ctx.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f)
    val saver = (ctx.getSystemService(Context.POWER_SERVICE) as? PowerManager)?.isPowerSaveMode == true
    return scale != 0f && !saver
}

@Composable
actual fun rememberMotionAllowed(): Boolean {
    val ctx = LocalContext.current
    var allowed by remember(ctx) { mutableStateOf(motionAllowed(ctx)) }
    // Battery Saver can change while the chat is open; the animation scale is read again with it.
    DisposableEffect(ctx) {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) { allowed = motionAllowed(context) }
        }
        val filter = IntentFilter(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED)
        // A system broadcast still reaches a receiver that is not exported (Android 13+ requires the flag).
        if (Build.VERSION.SDK_INT >= 33) ctx.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        else ctx.registerReceiver(receiver, filter)
        onDispose { runCatching { ctx.unregisterReceiver(receiver) } }
    }
    return allowed
}
