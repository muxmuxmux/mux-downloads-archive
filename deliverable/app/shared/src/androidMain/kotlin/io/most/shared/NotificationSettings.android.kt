package io.most.shared

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.core.app.NotificationManagerCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver

/** A counter that moves each time the screen resumes, so a row reads Android's state again on return. */
@Composable
private fun resumeTick(): Int {
    var tick by remember { mutableIntStateOf(0) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle) {
        val obs = LifecycleEventObserver { _, e -> if (e == Lifecycle.Event.ON_RESUME) tick++ }
        lifecycle.addObserver(obs)
        onDispose { lifecycle.removeObserver(obs) }
    }
    return tick
}

@Composable
actual fun NotificationPermissionRows() {
    val context = LocalContext.current
    // Read again on return from Android's settings.
    val tick = resumeTick()
    val allowed = remember(tick) { NotificationManagerCompat.from(context).areNotificationsEnabled() }
    val fullScreen = remember(tick) {
        if (Build.VERSION.SDK_INT >= 34 && context.declaresPermission(android.Manifest.permission.USE_FULL_SCREEN_INTENT)) {
            context.getSystemService(android.app.NotificationManager::class.java)?.canUseFullScreenIntent()
        } else null
    }
    fun start(intent: Intent) {
        runCatching { context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
    }
    SettingsRow(settingsItem("notification-permission").label,
        if (allowed) "Sound, vibration and the lock screen are set per channel there"
        else "Android blocks mux's notifications: nothing new can alert you",
        value = if (allowed) "Allowed" else "Blocked",
        onClick = { start(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)) },
        trailingIcon = SettingsGlyphs.Shortcut)
    if (fullScreen != null) {
        SettingsRow("Full-screen calls",
            if (fullScreen) "An incoming call can ring over the lock screen" else "Calls show only as a notification on the lock screen",
            value = if (fullScreen) "Allowed" else "Off",
            onClick = { start(Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, Uri.parse("package:" + context.packageName))) },
            trailingIcon = SettingsGlyphs.Shortcut)
    }
    // Shown only while Android refuses exact alarms: the alarm falls back to an inexact one
    // (apps.md "Reminders and alarms").
    val exactAllowed = remember(tick) {
        Build.VERSION.SDK_INT < 31 || context.getSystemService(android.app.AlarmManager::class.java)?.canScheduleExactAlarms() != false
    }
    if (!exactAllowed) {
        SettingsRow("Exact alarms", EXACT_ALARMS_OFF_NOTE, value = "Off",
            onClick = { start(Intent(Settings.ACTION_REQUEST_SCHEDULE_EXACT_ALARM, Uri.parse("package:" + context.packageName))) },
            trailingIcon = SettingsGlyphs.Shortcut)
    }
}

@Composable
actual fun LivePromotionRow() {
    val context = LocalContext.current
    val tick = resumeTick()
    // Android 16 (API 36) added promoted notifications and the per-app switch.
    val state = remember(tick) {
        if (Build.VERSION.SDK_INT < 36) LivePromotion.NotAvailable
        else if (context.getSystemService(android.app.NotificationManager::class.java)?.canPostPromotedNotifications() == true) LivePromotion.Allowed
        else LivePromotion.Blocked
    }
    val (value, note) = livePromotionText(state)
    if (state == LivePromotion.Blocked) {
        SettingsRow("Android", "$note · Open Android settings", value = value, onClick = {
            runCatching {
                context.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_PROMOTION_SETTINGS)
                    .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
        }, trailingIcon = SettingsGlyphs.Shortcut)
    } else {
        SettingsRow("Android", note, value = value)
    }
}
