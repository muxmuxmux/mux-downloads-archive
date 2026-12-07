package io.most.shared

import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.BlockedNumberContract
import android.telecom.TelecomManager
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

@Composable
actual fun rememberDialer(): ((String) -> Unit)? {
    val context = LocalContext.current
    return remember(context) {
        { number: String ->
            // ACTION_DIAL only fills in the number; the user places the call (phone.md).
            runCatching {
                context.startActivity(Intent(Intent.ACTION_DIAL, Uri.parse("tel:" + Uri.encode(number))).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
            Unit
        }
    }
}

@Composable
internal actual fun rememberBlockedNumbersSettings(): (() -> Boolean)? {
    val context = LocalContext.current
    val intent = remember(context) {
        runCatching {
            if (!BlockedNumberContract.canCurrentUserBlockNumbers(context)) return@runCatching null
            val settings = context.getSystemService(TelecomManager::class.java)
                ?.createManageBlockedNumbersIntent() ?: return@runCatching null
            val activity = context.packageManager.resolveActivity(
                settings, PackageManager.MATCH_DEFAULT_ONLY or PackageManager.MATCH_SYSTEM_ONLY,
            )?.activityInfo?.takeIf { it.exported } ?: return@runCatching null
            settings.setClassName(activity.packageName, activity.name)
        }.getOrNull()
    } ?: return null
    return remember(context, intent) {
        { runCatching { context.startActivity(intent) }.isSuccess }
    }
}
