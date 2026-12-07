package io.most.shared

import android.Manifest
import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.EncodeHintType
import com.google.zxing.WriterException
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import com.google.zxing.qrcode.encoder.Encoder
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

actual fun encodeQr(text: String): QrMatrix? = try {
    // UTF-8 (with its ECI marker) only when the text needs it; plain ASCII stays readable everywhere.
    val hints = if (text.all { it.code < 128 }) emptyMap() else mapOf(EncodeHintType.CHARACTER_SET to "UTF-8")
    val m = Encoder.encode(text, ErrorCorrectionLevel.M, hints).matrix
    val n = m.width
    QrMatrix(n, BooleanArray(n * n) { m.get(it % n, it / n).toInt() == 1 })
} catch (e: WriterException) {
    null
}

@Composable
actual fun QrScanner(
    modifier: Modifier,
    paused: Boolean,
    askAgain: Int,
    onCode: (String) -> Unit,
    onUnavailable: (reason: String?, canAsk: Boolean) -> Unit,
) {
    val context = LocalContext.current
    val owner = LocalLifecycleOwner.current
    fun hasPermission() = ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
    var granted by remember { mutableStateOf(hasPermission()) }
    val unavailable by rememberUpdatedState(onUnavailable)
    val hasCamera = remember { context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY) }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        granted = ok
        if (ok) unavailable(null, false) else unavailable("Scanning needs the camera.", true)
    }
    LaunchedEffect(Unit) {
        if (!hasCamera) unavailable("This device has no camera to scan with.", false)
        else if (!granted) launcher.launch(Manifest.permission.CAMERA)
    }
    LaunchedEffect(askAgain) {
        if (askAgain == 0 || !hasCamera || granted) return@LaunchedEffect
        val activity = context.findActivity()
        // After a second denial the system stops asking; only the app's settings can grant it then.
        if (activity != null && !ActivityCompat.shouldShowRequestPermissionRationale(activity, Manifest.permission.CAMERA)) {
            try {
                context.startActivity(
                    Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null))
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                )
            } catch (e: Exception) {
                launcher.launch(Manifest.permission.CAMERA)
            }
        } else {
            launcher.launch(Manifest.permission.CAMERA)
        }
    }
    // Coming back from the app's settings with the permission granted starts the camera.
    DisposableEffect(owner) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME && !granted && hasPermission()) {
                granted = true
                unavailable(null, false)
            }
        }
        owner.lifecycle.addObserver(observer)
        onDispose { owner.lifecycle.removeObserver(observer) }
    }
    if (!granted) {
        Box(modifier.background(Color.Black))
        return
    }
    val code by rememberUpdatedState(onCode)
    val pausedFlag = remember { AtomicBoolean(paused) }
    SideEffect { pausedFlag.set(paused) }
    val view = remember { PreviewView(context).apply { scaleType = PreviewView.ScaleType.FILL_CENTER } }
    DisposableEffect(owner) {
        val executor = Executors.newSingleThreadExecutor()
        val scanner = AndroidQrDecoder()
        val mainExecutor = ContextCompat.getMainExecutor(context)
        val future = ProcessCameraProvider.getInstance(context)
        var provider: ProcessCameraProvider? = null
        var disposed = false
        future.addListener({
            if (disposed) return@addListener
            try {
                val p = future.get()
                provider = p
                val preview = Preview.Builder().build().also { it.setSurfaceProvider(view.surfaceProvider) }
                val analysis = ImageAnalysis.Builder().setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST).build()
                analysis.setAnalyzer(executor) { proxy ->
                    if (pausedFlag.get()) {
                        proxy.close()
                    } else {
                        scanner.decode(proxy) { value ->
                            mainExecutor.execute { if (!disposed && !pausedFlag.get()) code(value) }
                        }
                    }
                }
                p.unbindAll()
                p.bindToLifecycle(owner, CameraSelector.DEFAULT_BACK_CAMERA, preview, analysis)
            } catch (e: Exception) {
                unavailable("The camera isn't available right now.", false)
            }
        }, mainExecutor)
        onDispose {
            disposed = true
            provider?.unbindAll()
            scanner.close()
            executor.shutdown()
        }
    }
    AndroidView(factory = { view }, modifier = modifier)
}

private tailrec fun Context.findActivity(): Activity? = when (this) {
    is Activity -> this
    is ContextWrapper -> baseContext.findActivity()
    else -> null
}
