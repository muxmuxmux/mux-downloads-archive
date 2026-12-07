package io.most.shared

import android.annotation.SuppressLint
import android.app.ActivityManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.app.NotificationManagerCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver

// The background checks (login-and-health.md "Background checks"): the battery and background settings
// the core needs to stay connected. A failing check shows inline as a warning row with a link to the
// setting that fixes it; a passing one shows nothing.

private enum class CheckState { Pass, Fail, Manual, ManualDone }

private class BackgroundCheck(
    val id: String,
    val title: String,
    /** The problem in a few words, shown on the warning row while the check needs attention. */
    val issue: String,
    val detail: String,
    val state: CheckState,
    val fixLabel: String,
    val fix: (Context) -> Unit,
    /** A second way in, for when One UI opens a different page than [fix] aims for. */
    val altFixLabel: String? = null,
    val altFix: ((Context) -> Unit)? = null,
)

// The key keeps the "Mark done" choices made before the checks moved inline.
private const val CHECK_PREFS = "most_doctor"

private fun isSamsung() = Build.MANUFACTURER.equals("samsung", ignoreCase = true)

private fun pkgUri(context: Context) = Uri.parse("package:" + context.packageName)

/** Opens the first intent that resolves and starts; the app's info page is the last resort. */
private fun openFirst(context: Context, vararg intents: Intent) {
    for (intent in intents.toList() + appDetails(context)) {
        try {
            context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            return
        } catch (e: Exception) {
            // ActivityNotFoundException or SecurityException (not exported on this build): try the next.
        }
    }
}

private fun appDetails(context: Context) = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkgUri(context))

/** The app's own battery page (Unrestricted / Optimized / Restricted on Android 12+ and One UI). */
private fun appBatteryPage(context: Context) =
    Intent("android.settings.VIEW_ADVANCED_POWER_USAGE_DETAIL", pkgUri(context))

// One UI's Device care pages are not public API and their component names differ between One UI
// versions, so each target tries several before falling back. [unverified on every One UI version]
private const val SAMSUNG_DEVICE_CARE = "com.samsung.android.lool"

/**
 * Never sleeping apps. The checkable app list opens Sleeping apps by default; its activity_type
 * extra picks the list, and 2 is Never sleeping apps. [unverified]
 */
private fun samsungNeverSleeping(): Array<Intent> = arrayOf(
    Intent("com.samsung.android.sm.ACTION_OPEN_CHECKABLE_LISTACTIVITY").setPackage(SAMSUNG_DEVICE_CARE).putExtra("activity_type", 2),
    Intent().setComponent(ComponentName(SAMSUNG_DEVICE_CARE, "com.samsung.android.sm.battery.ui.usage.CheckableAppListActivity"))
        .putExtra("activity_type", 2),
    *samsungBackgroundLimits(),
)

/** Battery → Background usage limits, where "Put unused apps to sleep" is; else the Battery page. */
private fun samsungBackgroundLimits(): Array<Intent> = arrayOf(
    Intent().setComponent(ComponentName(SAMSUNG_DEVICE_CARE, "com.samsung.android.sm.battery.ui.setting.BackgroundUsageLimitActivity")),
    Intent().setComponent(ComponentName(SAMSUNG_DEVICE_CARE, "com.samsung.android.sm.battery.ui.usage.BackgroundUsageLimitActivity")),
    *samsungBatteryPage(),
)

/** Device care's Battery page, one tap away from Background usage limits. */
private fun samsungBatteryPage(): Array<Intent> = arrayOf(
    Intent().setComponent(ComponentName(SAMSUNG_DEVICE_CARE, "com.samsung.android.sm.battery.ui.BatteryActivity")),
    Intent().setComponent(ComponentName(SAMSUNG_DEVICE_CARE, "com.samsung.android.sm.ui.battery.BatteryActivity")),
    Intent(Intent.ACTION_POWER_USAGE_SUMMARY),
)

@SuppressLint("BatteryLife")
fun requestBatteryExemption(context: Context) {
    openFirst(
        context,
        Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, pkgUri(context)),
        appBatteryPage(context),
        Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS),
    )
}

private fun batteryExempt(context: Context) =
    (context.getSystemService(Context.POWER_SERVICE) as PowerManager).isIgnoringBatteryOptimizations(context.packageName)

private fun backgroundRestricted(context: Context) =
    (context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager).isBackgroundRestricted

private fun backgroundChecks(context: Context): List<BackgroundCheck> {
    val samsung = isSamsung()
    val prefs = context.getSharedPreferences(CHECK_PREFS, Context.MODE_PRIVATE)
    fun manual(id: String) = if (prefs.getBoolean(id, false)) CheckState.ManualDone else CheckState.Manual
    val checks = mutableListOf<BackgroundCheck>()

    val exempt = batteryExempt(context)
    val restricted = backgroundRestricted(context)
    val batteryOk = exempt && !restricted
    checks += BackgroundCheck(
        id = "battery",
        title = if (samsung) "Battery is Unrestricted" else "Battery optimization is off",
        issue = when {
            restricted -> "Background activity is restricted for mux"
            samsung -> "Battery for mux is not Unrestricted"
            else -> "Battery optimization may pause mux"
        },
        detail = when {
            batteryOk -> "mux may keep its connections open in the background."
            samsung -> (if (restricted) "Battery for mux is Restricted, so One UI stops its connections." else "Battery for mux is Optimized, so One UI pauses its connections.") +
                "\n1. Tap Set Unrestricted." +
                (if (!exempt) "\n2. If Android asks to let mux always run in the background, tap Allow." else "") +
                "\n${if (exempt) 2 else 3}. If mux's Battery page opens instead, choose Unrestricted." +
                "\nBy hand: Settings → Apps → mux → Battery → Unrestricted."
            restricted -> "Background activity is restricted, so Android stops mux's connections. " +
                "Open mux's battery page and allow background activity."
            else -> "Android may pause mux's connections to save battery. Allow mux to ignore battery optimization."
        },
        state = if (batteryOk) CheckState.Pass else CheckState.Fail,
        fixLabel = if (samsung) "Set Unrestricted" else "Allow",
        fix = { ctx -> if (restricted && exempt) openFirst(ctx, appBatteryPage(ctx)) else requestBatteryExemption(ctx) },
    )

    if (samsung) {
        checks += BackgroundCheck(
            id = "samsung_never_sleeping",
            title = "mux is in Never sleeping apps",
            issue = "Check that mux is in Never sleeping apps",
            detail = "One UI does not let apps read this list, so add mux by hand and mark it done:" +
                "\n1. Tap Open Never sleeping apps. If another page opens, go to Settings → Battery → " +
                "Background usage limits → Never sleeping apps." +
                "\n2. The list starts empty. Tap + (Add apps) at the top." +
                "\n3. Find mux, tick it and tap Add. mux now shows in the list." +
                "\n4. If mux is in Sleeping apps or Deep sleeping apps, remove it there." +
                "\n5. Come back here and tap Mark done.",
            state = manual("samsung_never_sleeping"),
            fixLabel = "Open Never sleeping apps",
            fix = { ctx -> openFirst(ctx, *samsungNeverSleeping()) },
            altFixLabel = "Open Battery",
            altFix = { ctx -> openFirst(ctx, *samsungBatteryPage()) },
        )
        checks += BackgroundCheck(
            id = "samsung_unused_sleep",
            title = "\"Put unused apps to sleep\" is off",
            issue = "Check that \"Put unused apps to sleep\" is off",
            detail = "One UI does not let apps read this switch, so check it by hand and mark it done:" +
                "\n1. Tap Open Background usage limits. If another page opens, go to Settings → Battery → " +
                "Background usage limits." +
                "\n2. Turn off \"Put unused apps to sleep\". If you keep it on, mux must be in Never sleeping apps." +
                "\n3. Come back here and tap Mark done.",
            state = manual("samsung_unused_sleep"),
            fixLabel = "Open Background usage limits",
            fix = { ctx -> openFirst(ctx, *samsungBackgroundLimits()) },
            altFixLabel = "Open Battery",
            altFix = { ctx -> openFirst(ctx, *samsungBatteryPage()) },
        )
    }

    if (Build.VERSION.SDK_INT >= 30) {
        // True when the user turned "Remove permissions if app is unused" (app hibernation) off for most.
        val exemptFromHibernation = context.packageManager.isAutoRevokeWhitelisted
        checks += BackgroundCheck(
            id = "unused_permissions",
            title = "\"Remove permissions if app is unused\" is off",
            issue = "Android may remove mux's permissions if it is unused",
            detail = if (exemptFromHibernation) "Android keeps mux's permissions even if you don't open it for a while."
            else "If you don't open mux for a few months, Android removes its permissions and may stop it. Turn this off in mux's app info.",
            state = if (exemptFromHibernation) CheckState.Pass else CheckState.Fail,
            fixLabel = "Open app info",
            fix = { ctx -> openFirst(ctx, Intent(Intent.ACTION_AUTO_REVOKE_PERMISSIONS, pkgUri(ctx))) },
        )
    }

    val notifications = NotificationManagerCompat.from(context).areNotificationsEnabled()
    checks += BackgroundCheck(
        id = "notifications",
        title = "Notifications are allowed",
        issue = "Notifications are off for mux",
        detail = if (notifications) "New messages can alert you." else "mux cannot show new messages or its connection notice.",
        state = if (notifications) CheckState.Pass else CheckState.Fail,
        fixLabel = "Allow notifications",
        fix = { ctx ->
            openFirst(ctx, Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, ctx.packageName))
        },
    )

    if (Build.VERSION.SDK_INT >= 34 && context.declaresPermission(android.Manifest.permission.USE_FULL_SCREEN_INTENT)) {
        val nm = context.getSystemService(android.app.NotificationManager::class.java)
        val fsi = nm.canUseFullScreenIntent()
        checks += BackgroundCheck(
            id = "full_screen",
            title = "Full-screen notifications are allowed",
            issue = "Full-screen notifications are off, so calls do not ring over the lock screen",
            detail = if (fsi) "An incoming call can show over the lock screen."
            else "Incoming calls show only as a notification. Turn on \"Full-screen notifications\" for mux.",
            state = if (fsi) CheckState.Pass else CheckState.Fail,
            fixLabel = "Allow full screen",
            fix = { ctx -> openFirst(ctx, Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, pkgUri(ctx))) },
        )
    }

    val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    val dataRestricted = cm.restrictBackgroundStatus == ConnectivityManager.RESTRICT_BACKGROUND_STATUS_ENABLED
    checks += BackgroundCheck(
        id = "data_saver",
        title = "Data Saver does not limit mux",
        issue = "Data Saver limits mux's background data",
        detail = if (dataRestricted) "Data Saver blocks mux's background data on mobile networks. Allow unrestricted data for mux."
        else "mux may use data in the background.",
        state = if (dataRestricted) CheckState.Fail else CheckState.Pass,
        fixLabel = "Allow background data",
        fix = { ctx -> openFirst(ctx, Intent(Settings.ACTION_IGNORE_BACKGROUND_DATA_RESTRICTIONS_SETTINGS, pkgUri(ctx))) },
    )

    // Phone contacts are opt-in (contacts.md), so this check never asks for attention on its own.
    val contacts = context.checkSelfPermission(android.Manifest.permission.READ_CONTACTS) == android.content.pm.PackageManager.PERMISSION_GRANTED
    checks += BackgroundCheck(
        id = CONTACTS_CHECK,
        title = "Contacts access",
        issue = "Contacts access is off",
        detail = if (contacts) "On. Your phone's contacts link SMS, WhatsApp and Telegram chats to the right person."
        else "Off. Turn it on to link chats to people by the numbers in your phone's contacts. Optional.",
        state = if (contacts) CheckState.Pass else CheckState.Fail,
        fixLabel = "Use phone contacts",
        fix = { _ -> PhoneContactsHook.request?.invoke() },
    )
    return checks
}

private const val CONTACTS_CHECK = "contacts"

private fun needsAttention(c: BackgroundCheck) = c.id != CONTACTS_CHECK && (c.state == CheckState.Fail || c.state == CheckState.Manual)

/** Every check with its state (Settings → Battery, battery.md); a failing one has its fix button. */
@Composable
actual fun BackgroundCheckList() {
    val context = LocalContext.current
    val tick = rememberResumeTick()
    val checks = remember(tick) { backgroundChecks(context) }.filter { it.id != CONTACTS_CHECK }
    Column(Modifier.fillMaxWidth()) {
        for (c in checks) key(c.id) {
            val ok = c.state == CheckState.Pass || c.state == CheckState.ManualDone
            val color = when (c.state) {
                CheckState.Pass, CheckState.ManualDone -> Color(0xFF2E9D57)
                CheckState.Fail -> Color(0xFFD03A2F)
                CheckState.Manual -> Color(0xFFE0A100)
            }
            Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Spacer(Modifier.size(10.dp).clip(CircleShape).background(color))
                Spacer(Modifier.width(10.dp))
                Column(Modifier.weight(1f)) {
                    Text(if (ok) c.title else c.issue, style = MaterialTheme.typography.bodyMedium)
                    Text(when (c.state) {
                        CheckState.Pass -> "OK"
                        CheckState.ManualDone -> "Marked done"
                        CheckState.Manual -> "Check by hand"
                        CheckState.Fail -> "Needs fixing"
                    }, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                if (!ok) TextButton(onClick = { c.fix(context) }) { Text(c.fixLabel) }
            }
        }
    }
}

/** Re-reads the settings each time the screen resumes, i.e. on return from a settings page. */
@Composable
private fun rememberResumeTick(): Int {
    var tick by remember { mutableIntStateOf(0) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle) {
        val obs = LifecycleEventObserver { _, e -> if (e == Lifecycle.Event.ON_RESUME) tick++ }
        lifecycle.addObserver(obs)
        onDispose { lifecycle.removeObserver(obs) }
    }
    return tick
}

/** The hub's card: only the battery exemption, when it is missing. */
@Composable
actual fun BackgroundHealthCard() {
    val context = LocalContext.current
    val tick = rememberResumeTick()
    val checks = remember(tick) { backgroundChecks(context) }
    val battery = checks.first { it.id == "battery" }
    if (battery.state == CheckState.Pass) return
    Card(Modifier.fillMaxWidth().padding(12.dp)) {
        Column(Modifier.padding(12.dp)) {
            Text("Let mux run in the background", style = MaterialTheme.typography.titleSmall)
            Text(
                "Chats arrive only while mux's service keeps its connections open. ${battery.detail} " +
                    "Accounts shows any other setting that needs fixing.",
                style = MaterialTheme.typography.bodySmall,
            )
            OutlinedButton(onClick = { battery.fix(context) }, modifier = Modifier.padding(top = 6.dp)) { Text(battery.fixLabel) }
        }
    }
}

/**
 * The failing background checks as warning rows (Accounts and network settings): the problem, the
 * fix, and its steps on request. Nothing while every check passes.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
actual fun BackgroundIssues(title: String?) {
    val context = LocalContext.current
    val resumeTick = rememberResumeTick()
    var marks by remember { mutableIntStateOf(0) }
    val checks = remember(resumeTick, marks) { backgroundChecks(context) }.filter(::needsAttention)
    if (checks.isEmpty()) return
    val prefs = remember { context.getSharedPreferences(CHECK_PREFS, Context.MODE_PRIVATE) }
    Column(Modifier.fillMaxWidth()) {
        if (title != null) Text(title, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary,
            modifier = Modifier.padding(top = 16.dp, bottom = 4.dp))
        for (c in checks) key(c.id) {
            var open by remember { mutableStateOf(false) }
            val color = if (c.state == CheckState.Fail) Color(0xFFD03A2F) else Color(0xFFE0A100)
            Card(Modifier.fillMaxWidth().padding(vertical = 3.dp),
                colors = CardDefaults.cardColors(containerColor = color.copy(alpha = 0.12f))) {
                Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Spacer(Modifier.size(10.dp).clip(CircleShape).background(color))
                        Spacer(Modifier.width(10.dp))
                        Text(c.issue, fontWeight = FontWeight.Medium, style = MaterialTheme.typography.bodyMedium,
                            modifier = Modifier.weight(1f))
                    }
                    if (open) Text(c.detail, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 4.dp))
                    FlowRow {
                        OutlinedButton(onClick = { c.fix(context) }, modifier = Modifier.padding(top = 4.dp, end = 8.dp)) { Text(c.fixLabel) }
                        val alt = c.altFix
                        if (open && alt != null && c.altFixLabel != null) {
                            TextButton(onClick = { alt(context) }, modifier = Modifier.padding(top = 4.dp, end = 8.dp)) { Text(c.altFixLabel) }
                        }
                        if (c.state == CheckState.Manual) TextButton(onClick = {
                            prefs.edit().putBoolean(c.id, true).apply()
                            marks++
                        }, modifier = Modifier.padding(top = 4.dp, end = 8.dp)) { Text("Mark done") }
                        TextButton(onClick = { open = !open }, modifier = Modifier.padding(top = 4.dp)) {
                            Text(if (open) "Hide steps" else "Steps")
                        }
                    }
                }
            }
        }
    }
}
