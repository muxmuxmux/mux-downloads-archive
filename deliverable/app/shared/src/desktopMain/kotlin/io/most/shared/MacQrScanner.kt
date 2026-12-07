package io.most.shared

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.layout.ContentScale
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext

internal object MacQrNative {
    external fun open(ask: Boolean): Long
    external fun status(handle: Long): Int
    external fun take(handle: Long, code: Boolean): ByteArray?
    external fun close(handle: Long)
}

internal data class MacQrAvailability(val note: String?, val canAsk: Boolean)

internal fun macQrAvailability(status: Int): MacQrAvailability = when (status) {
    0 -> MacQrAvailability("Starting the camera…", false)
    1 -> MacQrAvailability(null, false)
    2 -> MacQrAvailability("Allow mux to use the camera to scan QR codes.", true)
    3 -> MacQrAvailability("Camera access is off. Allow mux in System Settings → Privacy & Security → Camera.", true)
    4 -> MacQrAvailability("This Mac has no camera available to scan with.", false)
    6 -> MacQrAvailability("Camera access is restricted by macOS.", false)
    else -> MacQrAvailability("Could not start the camera on this Mac.", false)
}

@Composable
actual fun QrScanner(
    modifier: Modifier,
    paused: Boolean,
    askAgain: Int,
    onCode: (String) -> Unit,
    onUnavailable: (String?, Boolean) -> Unit,
) {
    val codeCallback by rememberUpdatedState(onCode)
    val availabilityCallback by rememberUpdatedState(onUnavailable)
    val active = LocalScreenActive.current
    var preview by remember(askAgain, paused, active) { mutableStateOf<ImageBitmap?>(null) }

    LaunchedEffect(paused, askAgain, active) {
        if (paused || !active) return@LaunchedEffect
        val available = withContext(Dispatchers.IO) { MacEmailNative.available }
        if (!available) {
            availabilityCallback("Camera scanning is unavailable in this Mac build.", false)
            return@LaunchedEffect
        }
        var handle = 0L
        try {
            // Assign inside the IO block so cancellation cannot strand an opened native session.
            withContext(Dispatchers.IO) { handle = MacQrNative.open(askAgain > 0) }
            var lastStatus: Int? = null
            while (isActive && handle != 0L) {
                val status = withContext(Dispatchers.IO) { MacQrNative.status(handle) }
                if (lastStatus != status) {
                    lastStatus = status
                    val state = macQrAvailability(status)
                    availabilityCallback(state.note, state.canAsk)
                }
                if (status == 1) {
                    val (code, image) = withContext(Dispatchers.IO) {
                        val raw = MacQrNative.take(handle, code = true)?.decodeToString()
                        val frame = MacQrNative.take(handle, code = false)?.let(::decodeImage)
                        raw to frame
                    }
                    if (image != null) preview = image
                    if (!code.isNullOrBlank()) codeCallback(code)
                }
                delay(if (status == 1) 95 else 400)
            }
        } catch (e: Exception) {
            e.rethrowCancellation()
            availabilityCallback("Could not open the camera on this Mac.", false)
        } catch (_: UnsatisfiedLinkError) {
            availabilityCallback("Camera scanning is unavailable in this Mac build.", false)
        } finally {
            if (handle != 0L) MacQrNative.close(handle)
        }
    }
    Box(modifier.background(Color.Black)) {
        preview?.let { Image(it, contentDescription = null, modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Crop) }
    }
}
