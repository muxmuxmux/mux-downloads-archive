package io.most.shared

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

/** Hands places to the phone's maps apps by intent (graph.md "Directions"). Nothing is sent by most. */
private class AndroidMapsOpener(private val context: Context) : MapsOpener {
    private fun start(i: MapsIntent): Boolean = try {
        val intent = Intent(Intent.ACTION_VIEW, Uri.parse(i.uri)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (i.packageName != null) intent.setPackage(i.packageName)
        context.startActivity(intent)
        true
    } catch (e: ActivityNotFoundException) {
        false
    } catch (e: SecurityException) {
        false
    }

    override fun show(t: MapsTarget): String? {
        if (!t.usable) return "No place to show"
        return if (start(MapsIntent(placeUri(t))) || start(directionsIntents(t).last())) null else "No maps app to open it"
    }

    override fun directions(t: MapsTarget): String? {
        if (!t.usable) return "No place to go to"
        return if (directionsIntents(t).any { start(it) }) null else "No maps app to open it"
    }
}

@Composable
actual fun rememberMapsOpener(): MapsOpener {
    val context = LocalContext.current
    return remember(context) { AndroidMapsOpener(context) }
}
