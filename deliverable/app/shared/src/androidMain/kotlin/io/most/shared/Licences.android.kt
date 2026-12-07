package io.most.shared

import android.content.pm.PackageManager
import android.os.Build
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import java.util.zip.GZIPInputStream

@Composable
actual fun rememberAppBuildInfo(): AppBuildInfo {
    val context = LocalContext.current
    return remember(context) {
        val info = runCatching {
            if (Build.VERSION.SDK_INT >= 33) {
                context.packageManager.getPackageInfo(context.packageName, PackageManager.PackageInfoFlags.of(0))
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageInfo(context.packageName, 0)
            }
        }.getOrNull()
        val code = info?.let { if (Build.VERSION.SDK_INT >= 28) it.longVersionCode else @Suppress("DEPRECATION") it.versionCode.toLong() } ?: 0L
        AppBuildInfo(info?.versionName ?: "", code, BuildConfig.GIT_COMMIT.takeIf { it.isNotBlank() })
    }
}

/** The :android generateLicenses task puts the list at the APK's Java resource root. */
actual fun readBundledLicences(): String? {
    val stream = AppBuildInfo::class.java.classLoader?.getResourceAsStream("most-licenses.json.gz") ?: return null
    return GZIPInputStream(stream).use { it.readBytes().decodeToString() }
}
