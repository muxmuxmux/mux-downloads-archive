package io.most.shared

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.browser.customtabs.CustomTabsIntent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

/**
 * Opens links (links.md "Tap and long-press"): a verified app first, then Chrome Custom Tabs or the
 * browser app; Share uses Android's share sheet.
 */
@Composable
actual fun rememberLinkPlatform(): LinkPlatform {
    val context = LocalContext.current
    return remember(context) { AndroidLinkPlatform(context) }
}

private class AndroidLinkPlatform(private val context: Context) : LinkPlatform {
    private val noApp = "No app on this phone opens this link"

    override fun open(url: String, how: LinkOpenHow, inAppBrowser: Boolean): String? {
        val uri = Uri.parse(url)
        val scheme = uri.scheme?.lowercase()
        if (scheme != "http" && scheme != "https") {
            // mailto:, tel:, geo: and apps' own schemes go to the app that handles them.
            return view(Intent(Intent.ACTION_VIEW, uri))
        }
        return when (how) {
            LinkOpenHow.Default -> when {
                openInApp(uri) -> null
                inAppBrowser -> customTab(uri)
                else -> browser(uri)
            }
            LinkOpenHow.InAppBrowser -> customTab(uri)
            LinkOpenHow.BrowserApp -> browser(uri)
            LinkOpenHow.AppOnly -> when {
                Build.VERSION.SDK_INT < Build.VERSION_CODES.R -> "Opening only in an app needs Android 11 or later"
                openInApp(uri) -> null
                else -> "No app other than the browser opens this link"
            }
        }
    }

    /** Opens the link only in a non-browser app that handles it, such as a verified App Link. */
    private fun openInApp(uri: Uri): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return false
        val intent = Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REQUIRE_NON_BROWSER)
        return try {
            context.startActivity(intent)
            true
        } catch (e: ActivityNotFoundException) {
            false
        }
    }

    private fun customTab(uri: Uri): String? {
        val tab = CustomTabsIntent.Builder().setShowTitle(true).setShareState(CustomTabsIntent.SHARE_STATE_ON).build()
        tab.intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return try {
            // Without a Custom Tabs browser this is a plain view intent for the default browser.
            tab.launchUrl(context, uri)
            null
        } catch (e: ActivityNotFoundException) {
            noApp
        }
    }

    /** The default browser app itself, so an app that handles the link does not take it. */
    private fun browser(uri: Uri): String? {
        val intent = Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        defaultBrowser()?.let { intent.setPackage(it) }
        return view(intent)
    }

    private fun defaultBrowser(): String? {
        val probe = Intent(Intent.ACTION_VIEW, Uri.parse("https://")).addCategory(Intent.CATEGORY_BROWSABLE)
        val info = context.packageManager.resolveActivity(probe, PackageManager.MATCH_DEFAULT_ONLY) ?: return null
        val pkg = info.activityInfo?.packageName ?: return null
        // "android" is the chooser: no default browser is set.
        return pkg.takeIf { it != "android" }
    }

    private fun view(intent: Intent): String? = try {
        context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        null
    } catch (e: ActivityNotFoundException) {
        noApp
    }

    override fun share(url: String) {
        val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, url)
        context.startActivity(Intent.createChooser(send, "Share link").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }
}
