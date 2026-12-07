package io.most.app

import android.Manifest
import android.app.Activity
import android.app.KeyguardManager
import android.content.ActivityNotFoundException
import android.content.BroadcastReceiver
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.hardware.Sensor
import android.hardware.SensorEvent
import android.hardware.SensorEventListener
import android.hardware.SensorManager
import android.hardware.camera2.CameraAccessException
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraManager
import android.location.Location
import android.location.LocationManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.BatteryManager
import android.os.Build
import android.os.CancellationSignal
import android.os.Looper
import android.os.PersistableBundle
import android.os.PowerManager
import android.provider.AlarmClock
import android.provider.ContactsContract
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import androidx.activity.ComponentActivity
import androidx.activity.result.ActivityResultLauncher
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import io.most.shared.PhoneCompletion
import io.most.shared.PhoneEgress
import io.most.shared.PhoneEffect
import io.most.shared.PhoneOutcome
import io.most.shared.PhonePlatform
import io.most.shared.PhoneToolRequest
import io.most.shared.PhoneToolsHost
import io.most.shared.PhoneTorchAutoOff
import io.most.shared.PhoneUi
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import java.io.File
import java.util.Locale
import kotlin.coroutines.resume
import kotlin.math.round

/**
 * Android's phone tool adapters (phone-tools.md). Uses only grants mux already declares and system
 * pickers; never asks for a permission. Construct it as a field of the activity so its result
 * launchers register before the activity starts.
 */
class AndroidPhoneTools(private val activity: ComponentActivity) : PhonePlatform {
    // Read on use: this object is built with the activity, before it has a context.
    private val app: Context get() = activity.applicationContext
    private var handoff: CompletableDeferred<Any?>? = null
    private val torch = PhoneTorchAutoOff(activity.lifecycleScope, AUTO_OFF_MS) { id -> setTorch(id, false) }
    private var host: PhoneToolsHost? = null

    private val pickOne = register(ActivityResultContracts.PickVisualMedia()) { listOfNotNull(it) }
    private val pickTwo = register(ActivityResultContracts.PickMultipleVisualMedia(2)) { it }
    private val pickThree = register(ActivityResultContracts.PickMultipleVisualMedia(3)) { it }
    private val takePicture = register(ActivityResultContracts.TakePicture()) { it }
    private val pickContact = register(ActivityResultContracts.StartActivityForResult()) {
        if (it.resultCode == Activity.RESULT_OK) it.data?.data else null
    }

    private fun <I, O> register(
        contract: androidx.activity.result.contract.ActivityResultContract<I, O>,
        map: (O) -> Any?,
    ): ActivityResultLauncher<I> = activity.registerForActivityResult(contract) { out ->
        handoff?.complete(map(out))
        handoff = null
    }

    /** Opens a system activity and waits for its result; one at a time. */
    private suspend fun <I> handOff(launcher: ActivityResultLauncher<I>, input: I): Any? {
        val wait = CompletableDeferred<Any?>()
        handoff?.cancel()
        handoff = wait
        withContext(Dispatchers.Main) { launcher.launch(input) }
        return try {
            wait.await()
        } finally {
            if (handoff === wait) handoff = null
        }
    }

    // --- Lifecycle -----------------------------------------------------------------------------

    private val screenReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            when (intent.action) {
                Intent.ACTION_SCREEN_OFF -> host?.setUnlocked(false)
                Intent.ACTION_USER_PRESENT, Intent.ACTION_SCREEN_ON -> host?.setUnlocked(!locked())
            }
        }
    }

    /** Starts the host once the Core runs. Returns it for the overlay. */
    fun start(): PhoneToolsHost {
        host?.let { return it }
        val h = PhoneToolsHost(AndroidCore, this, activity.lifecycleScope)
        host = h
        ContextCompat.registerReceiver(activity, screenReceiver, IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_USER_PRESENT)
        }, ContextCompat.RECEIVER_NOT_EXPORTED)
        h.setUnlocked(!locked())
        h.setResumed(activity.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED))
        h.start()
        return h
    }

    fun onResumed(resumed: Boolean) {
        val h = host ?: return
        h.setUnlocked(!locked())
        h.setResumed(resumed)
    }

    fun onDestroy() {
        val h = host ?: return
        runCatching { activity.unregisterReceiver(screenReceiver) }
        releaseAll()
        h.setResumed(false)
        // The activity's scope is ending, so tell the Core directly.
        Thread { runCatching { AndroidCore.callBlocking("phonetools.host.state", buildJsonObject { put("visible", false); put("unlocked", !locked()) }) } }.start()
        host = null
    }

    private fun locked(): Boolean {
        val km = app.getSystemService(KeyguardManager::class.java)
        val pm = app.getSystemService(PowerManager::class.java)
        return km?.isKeyguardLocked != false || pm?.isInteractive != true
    }

    private fun foreground() = activity.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED) && !locked()

    private fun granted(permission: String) =
        ContextCompat.checkSelfPermission(app, permission) == PackageManager.PERMISSION_GRANTED

    // --- Catalog -------------------------------------------------------------------------------

    override val tools: Set<String>
        get() = buildSet {
            addAll(listOf("phone.battery.get", "phone.network.get", "phone.device.get", "phone.notifications.status",
                "phone.clipboard.paste_text", "phone.clipboard.copy_text", "phone.photo.pick", "phone.contacts.pick",
                "phone.alarm.open_clock"))
            val sm = app.getSystemService(SensorManager::class.java)
            if (sm != null && SENSORS.values.any { sm.getDefaultSensor(it) != null }) add("phone.sensors.sample")
            if (app.getSystemService(LocationManager::class.java) != null) add("phone.location.current")
            val pm = app.packageManager
            if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) add("phone.camera.capture_photo")
            if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA_FLASH)) addAll(listOf("phone.flashlight.on", "phone.flashlight.off"))
            if (ttsEngineVisible()) add("phone.tts.speak")
        }

    override fun handsOff(tool: String) = tool in HANDOFF_TOOLS

    override fun releaseAll() {
        torch.stop()
    }

    override suspend fun run(request: PhoneToolRequest, ui: PhoneUi): PhoneCompletion {
        if (request.tool in FOREGROUND_TOOLS && !foreground()) return PhoneCompletion.of(PhoneOutcome.FOREGROUND_REQUIRED)
        val a = request.args
        val egress = request.egress
        if (request.tool in VALUE_TOOLS && egress == null) return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        return when (request.tool) {
            "phone.battery.get" -> battery()
            "phone.network.get" -> network()
            "phone.device.get" -> device()
            "phone.notifications.status" -> PhoneCompletion.ok(buildJsonObject {
                put("enabled", NotificationManagerCompat.from(app).areNotificationsEnabled())
            })
            "phone.sensors.sample" -> sensors(a.str("kind") ?: "", a.long("durationMs") ?: 500, a.long("rateHz") ?: 10)
            "phone.location.current" -> location(a.str("precision") == "precise", a.long("timeoutMs") ?: 10_000, ui, egress!!)
            "phone.clipboard.paste_text" -> paste((a.long("maxChars") ?: 1024).toInt(), ui, egress!!)
            "phone.clipboard.copy_text" -> copy(a.str("text").orEmpty())
            "phone.photo.pick" -> pickPhotos((a.long("maxItems") ?: 1).toInt(), ui, egress!!)
            "phone.camera.capture_photo" -> capture(request.id, ui, egress!!)
            "phone.contacts.pick" -> pickContact(a.str("field") ?: "name", ui, egress!!)
            "phone.alarm.open_clock" -> openClock()
            "phone.flashlight.on" -> flashlight(true)
            "phone.flashlight.off" -> flashlight(false)
            "phone.tts.speak" -> speak(a.str("text").orEmpty(), a.str("locale"), ui)
            else -> PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        }
    }

    // --- Coarse state --------------------------------------------------------------------------

    private fun battery(): PhoneCompletion {
        val bm = app.getSystemService(BatteryManager::class.java) ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val pm = app.getSystemService(PowerManager::class.java)
        val percent = bm.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY)
        return PhoneCompletion.ok(buildJsonObject {
            put("present", percent in 0..100)
            if (percent in 0..100) put("percent", percent)
            put("charging", bm.isCharging)
            put("saver", pm?.isPowerSaveMode == true)
        })
    }

    private fun network(): PhoneCompletion {
        val cm = app.getSystemService(ConnectivityManager::class.java) ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val caps = cm.activeNetwork?.let { cm.getNetworkCapabilities(it) }
        return PhoneCompletion.ok(buildJsonObject {
            put("connected", caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) == true)
            put("validated", caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true)
            put("metered", caps != null && cm.isActiveNetworkMetered)
            put("transport", transport(caps))
        })
    }

    private fun device(): PhoneCompletion {
        val version = runCatching { app.packageManager.getPackageInfo(app.packageName, 0).versionName }.getOrNull()
        return PhoneCompletion.ok(buildJsonObject {
            put("platform", "android")
            put("os_major", Build.VERSION.RELEASE.takeWhile { it.isDigit() }.toIntOrNull() ?: Build.VERSION.SDK_INT)
            put("form_factor", if (app.resources.configuration.smallestScreenWidthDp >= 600) "tablet" else "phone")
            version?.let { put("app_version", it) }
        })
    }

    // --- Sensors -------------------------------------------------------------------------------

    private suspend fun sensors(kind: String, durationMs: Long, rateHz: Long): PhoneCompletion {
        val sm = app.getSystemService(SensorManager::class.java) ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val sensor = SENSORS[kind]?.let { sm.getDefaultSensor(it) } ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val limit = (durationMs * rateHz / 1000).coerceIn(1, 40).toInt()
        val samples = ArrayList<FloatArray>(limit)
        val axes = if (kind == "light") 1 else 3
        val listener = object : SensorEventListener {
            override fun onSensorChanged(event: SensorEvent) {
                synchronized(samples) { if (samples.size < limit) samples += event.values.copyOf(axes) }
            }

            override fun onAccuracyChanged(sensor: Sensor?, accuracy: Int) {}
        }
        if (!sm.registerListener(listener, sensor, (1_000_000 / rateHz).toInt())) return PhoneCompletion.of(PhoneOutcome.BUSY)
        try {
            delay(durationMs)
        } finally {
            sm.unregisterListener(listener)
        }
        return PhoneCompletion.ok(sensorSummary(kind, synchronized(samples) { samples.toList() }))
    }

    // --- Location ------------------------------------------------------------------------------

    private suspend fun location(precise: Boolean, timeoutMs: Long, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        val lm = app.getSystemService(LocationManager::class.java) ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val fine = granted(Manifest.permission.ACCESS_FINE_LOCATION)
        val coarse = fine || granted(Manifest.permission.ACCESS_COARSE_LOCATION)
        if (!coarse || precise && !fine) return PhoneCompletion.of(PhoneOutcome.PERMISSION_MISSING)
        if (!lm.isLocationEnabled) return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val provider = when {
            Build.VERSION.SDK_INT >= 31 && lm.hasProvider(LocationManager.FUSED_PROVIDER) &&
                lm.isProviderEnabled(LocationManager.FUSED_PROVIDER) -> LocationManager.FUSED_PROVIDER
            precise && lm.isProviderEnabled(LocationManager.GPS_PROVIDER) -> LocationManager.GPS_PROVIDER
            lm.isProviderEnabled(LocationManager.NETWORK_PROVIDER) -> LocationManager.NETWORK_PROVIDER
            fine && lm.isProviderEnabled(LocationManager.GPS_PROVIDER) -> LocationManager.GPS_PROVIDER
            else -> return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        }
        val fix = withTimeoutOrNull(timeoutMs) { currentFix(lm, provider) } ?: return PhoneCompletion.of(PhoneOutcome.TIMEOUT)
        if (!foreground()) return PhoneCompletion.of(PhoneOutcome.CANCELLED)
        val shown = shownLocation(fix.latitude, fix.longitude, fix.accuracy.toDouble(), precise && fine)
        val ageMs = ((android.os.SystemClock.elapsedRealtimeNanos() - fix.elapsedRealtimeNanos) / 1_000_000).coerceAtLeast(0)
        if (!ui.confirmSend("Your location", listOf(shown.text), egress)) return PhoneCompletion.of(PhoneOutcome.DENIED)
        return PhoneCompletion.ok(buildJsonObject {
            put("precision", if (shown.precise) "precise" else "approximate")
            put("accuracy_m", shown.accuracyM)
            put("fix_age_ms", ageMs)
            put("latitude", shown.latitude)
            put("longitude", shown.longitude)
        })
    }

    @Suppress("MissingPermission", "DEPRECATION")
    private suspend fun currentFix(lm: LocationManager, provider: String): Location? =
        suspendCancellableCoroutine { cont ->
            if (Build.VERSION.SDK_INT >= 30) {
                val signal = CancellationSignal()
                cont.invokeOnCancellation { signal.cancel() }
                lm.getCurrentLocation(provider, signal, ContextCompat.getMainExecutor(app)) { cont.resume(it) }
            } else {
                val listener = android.location.LocationListener { if (cont.isActive) cont.resume(it) }
                cont.invokeOnCancellation { lm.removeUpdates(listener) }
                lm.requestSingleUpdate(provider, listener, Looper.getMainLooper())
            }
        }

    // --- Clipboard -----------------------------------------------------------------------------

    private suspend fun paste(maxChars: Int, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        val cm = app.getSystemService(ClipboardManager::class.java)
        // The description is read without reading the clip itself.
        if (cm?.primaryClipDescription?.extras?.getBoolean(EXTRA_IS_SENSITIVE) == true) {
            return PhoneCompletion.of(PhoneOutcome.DENIED)
        }
        val text = ui.paste(maxChars) ?: return PhoneCompletion.of(PhoneOutcome.DENIED)
        if (!ui.confirmSend("Pasted text", listOf(text), egress)) return PhoneCompletion.of(PhoneOutcome.DENIED)
        return PhoneCompletion.ok(buildJsonObject {
            put("text", text)
            put("chars", text.length)
        })
    }

    private suspend fun copy(text: String): PhoneCompletion = withContext(Dispatchers.Main) {
        val cm = app.getSystemService(ClipboardManager::class.java) ?: return@withContext PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        val clip = ClipData.newPlainText("mux", text)
        clip.description.extras = PersistableBundle().apply { putBoolean(EXTRA_IS_SENSITIVE, true) }
        cm.setPrimaryClip(clip)
        PhoneCompletion.ok(buildJsonObject { put("copied", true) })
    }

    // --- Photos, camera and contacts -----------------------------------------------------------

    private suspend fun pickPhotos(maxItems: Int, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        val req = PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly)
        val launcher = when (maxItems) {
            1 -> pickOne
            2 -> pickTwo
            else -> pickThree
        }
        @Suppress("UNCHECKED_CAST")
        val uris = (handOff(launcher, req) as? List<Uri>).orEmpty().take(maxItems)
        if (uris.isEmpty()) return PhoneCompletion.of(PhoneOutcome.CANCELLED)
        val images = withContext(Dispatchers.IO) {
            uris.mapNotNull { uri -> runCatching { app.contentResolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull() }
                .mapNotNull { encodeForModel(it) }
        }
        return imagesResult("count", uris.size, images, if (uris.size == 1) "Picked photo" else "Picked photos", ui, egress)
    }

    private suspend fun capture(requestId: String, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        if (!granted(Manifest.permission.CAMERA)) return PhoneCompletion.of(PhoneOutcome.PERMISSION_MISSING)
        val dir = File(app.cacheDir, "picked").apply { mkdirs() }
        val file = File(dir, "phone-capture-${requestId.take(16)}.jpg")
        return try {
            val uri = FileProvider.getUriForFile(app, app.packageName + ".files", file)
            val taken = try {
                handOff(takePicture, uri) == true
            } catch (_: ActivityNotFoundException) {
                return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            }
            if (!taken || file.length() == 0L) return PhoneCompletion.of(PhoneOutcome.CANCELLED)
            val image = withContext(Dispatchers.IO) { encodeForModel(file.readBytes()) }
            imagesResult("captured", 1, listOfNotNull(image), "Your photo", ui, egress)
        } finally {
            file.delete()
        }
    }

    private suspend fun pickContact(field: String, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        val (contentUri, column, title) = when (field) {
            "phone" -> Triple(ContactsContract.CommonDataKinds.Phone.CONTENT_URI, ContactsContract.CommonDataKinds.Phone.NUMBER, "Phone number")
            "email" -> Triple(ContactsContract.CommonDataKinds.Email.CONTENT_URI, ContactsContract.CommonDataKinds.Email.ADDRESS, "Email address")
            else -> Triple(ContactsContract.Contacts.CONTENT_URI, ContactsContract.Contacts.DISPLAY_NAME, "Contact")
        }
        val picked = try {
            handOff(pickContact, Intent(Intent.ACTION_PICK, contentUri)) as? Uri
        } catch (_: ActivityNotFoundException) {
            return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        } ?: return PhoneCompletion.of(PhoneOutcome.CANCELLED)
        // The picker grants read access to the one picked row; only the one field is read.
        val value = withContext(Dispatchers.IO) {
            runCatching {
                app.contentResolver.query(picked, arrayOf(column), null, null, null)?.use { c ->
                    if (c.moveToFirst()) c.getString(0) else null
                }
            }.getOrNull()
        }
        if (value.isNullOrBlank()) return PhoneCompletion.of(PhoneOutcome.PERMISSION_MISSING)
        val shown = value.take(256)
        if (!ui.confirmSend(title, listOf(shown), egress)) return PhoneCompletion.of(PhoneOutcome.DENIED)
        return PhoneCompletion.ok(buildJsonObject {
            put("picked", true)
            put("field", field)
            put("value", shown)
        })
    }

    /**
     * Shows the images and sends them only when the user chooses Send; otherwise the result is
     * a receipt with the count.
     */
    private suspend fun imagesResult(
        countKey: String, count: Int, images: List<EncodedImage>, title: String, ui: PhoneUi, egress: PhoneEgress,
    ): PhoneCompletion {
        val send = images.isNotEmpty() &&
            ui.confirmSend(title, listOf("${images.size} photo(s), downscaled, without location or other metadata."), egress,
                images.map { it.bytes })
        return PhoneCompletion.ok(buildJsonObject {
            if (countKey == "count") put("count", count) else put("captured", true)
            put("sent", send)
            if (send) putJsonArray("images") {
                images.forEach { img ->
                    add(buildJsonObject {
                        put("mime", "image/jpeg")
                        put("data", android.util.Base64.encodeToString(img.bytes, android.util.Base64.NO_WRAP))
                        put("width", img.width)
                        put("height", img.height)
                    })
                }
            }
        })
    }

    // --- Clock, torch and speech ---------------------------------------------------------------

    private suspend fun openClock(): PhoneCompletion = withContext(Dispatchers.Main) {
        val intent = Intent(AlarmClock.ACTION_SHOW_ALARMS)
        try {
            activity.startActivity(intent)
            PhoneCompletion.ok(buildJsonObject { put("opened", true) })
        } catch (_: ActivityNotFoundException) {
            PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        } catch (_: SecurityException) {
            PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        }
    }

    private fun torchCamera(cm: CameraManager): String? = cm.cameraIdList.firstOrNull { id ->
        val ch = cm.getCameraCharacteristics(id)
        ch.get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true &&
            ch.get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK
    }

    private fun setTorch(id: String, on: Boolean) {
        runCatching { app.getSystemService(CameraManager::class.java)?.setTorchMode(id, on) }
    }

    /** The torch shows no popup; it turns off on request, after 30 seconds or on release (phone-tools.md). */
    private suspend fun flashlight(enabled: Boolean): PhoneCompletion = withContext(Dispatchers.Main) {
        val cm = app.getSystemService(CameraManager::class.java) ?: return@withContext PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        if (!enabled) {
            releaseAll()
            return@withContext PhoneCompletion.ok(buildJsonObject { put("enabled", false) })
        }
        if (!granted(Manifest.permission.CAMERA)) return@withContext PhoneCompletion.of(PhoneOutcome.PERMISSION_MISSING)
        val id = runCatching { torchCamera(cm) }.getOrNull() ?: return@withContext PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        try {
            cm.setTorchMode(id, true)
        } catch (e: CameraAccessException) {
            return@withContext PhoneCompletion.of(
                if (e.reason == CameraAccessException.CAMERA_IN_USE || e.reason == CameraAccessException.MAX_CAMERAS_IN_USE) PhoneOutcome.BUSY
                else PhoneOutcome.UNAVAILABLE,
            )
        }
        torch.started(id)
        PhoneCompletion.ok(buildJsonObject {
            put("enabled", true)
            put("auto_off_ms", AUTO_OFF_MS)
        })
    }

    private fun ttsEngineVisible(): Boolean = runCatching {
        app.packageManager.queryIntentServices(Intent(TextToSpeech.Engine.INTENT_ACTION_TTS_SERVICE), 0).isNotEmpty()
    }.getOrDefault(false)

    private suspend fun speak(text: String, locale: String?, ui: PhoneUi): PhoneCompletion {
        val ready = CompletableDeferred<Boolean>()
        val tts = withContext(Dispatchers.Main) { TextToSpeech(app) { ready.complete(it == TextToSpeech.SUCCESS) } }
        try {
            if (withTimeoutOrNull(5_000) { ready.await() } != true) return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            val want = locale?.let { Locale.forLanguageTag(it) } ?: Locale.getDefault()
            // Offline voices only: never fall back to network synthesis.
            val voice = tts.voices.orEmpty().filter { v ->
                !v.isNetworkConnectionRequired &&
                    TextToSpeech.Engine.KEY_FEATURE_NOT_INSTALLED !in v.features.orEmpty() &&
                    TextToSpeech.Engine.KEY_FEATURE_NETWORK_SYNTHESIS !in v.features.orEmpty() &&
                    v.locale.language == want.language
            }.minByOrNull { if (it.locale.country == want.country) 0 else 1 }
                ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            if (tts.setVoice(voice) != TextToSpeech.SUCCESS) return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            val finished = CompletableDeferred<String>()
            tts.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
                override fun onStart(utteranceId: String?) {}
                override fun onDone(utteranceId: String?) { finished.complete("spoken") }
                override fun onStop(utteranceId: String?, interrupted: Boolean) { finished.complete("stopped") }
                @Deprecated("Deprecated in Java")
                override fun onError(utteranceId: String?) { finished.complete("error") }
                override fun onError(utteranceId: String?, errorCode: Int) { finished.complete("error") }
            })
            ui.effectStarted(PhoneEffect(SPEECH_EFFECT, "Speaking") { tts.stop(); finished.complete("stopped") })
            if (tts.speak(text, TextToSpeech.QUEUE_FLUSH, null, "phone-tts") != TextToSpeech.SUCCESS) {
                return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            }
            val status = finished.await()
            if (status == "error") return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            return PhoneCompletion.ok(buildJsonObject { put("status", status) })
        } finally {
            ui.effectEnded(SPEECH_EFFECT)
            runCatching { tts.stop(); tts.shutdown() }
        }
    }

    companion object {
        private const val AUTO_OFF_MS = 30_000L
        private const val SPEECH_EFFECT = "speech"
        // ClipDescription.EXTRA_IS_SENSITIVE (API 33); older versions read the same key.
        private const val EXTRA_IS_SENSITIVE = "android.content.extra.IS_SENSITIVE"
        private val SENSORS = mapOf(
            "accelerometer" to Sensor.TYPE_ACCELEROMETER,
            "gyroscope" to Sensor.TYPE_GYROSCOPE,
            "light" to Sensor.TYPE_LIGHT,
        )
        private val VALUE_TOOLS = setOf(
            "phone.location.current", "phone.clipboard.paste_text", "phone.photo.pick", "phone.camera.capture_photo",
            "phone.contacts.pick",
        )
        private val HANDOFF_TOOLS = setOf("phone.photo.pick", "phone.camera.capture_photo", "phone.contacts.pick", "phone.alarm.open_clock")
        private val FOREGROUND_TOOLS = setOf(
            "phone.sensors.sample", "phone.location.current", "phone.clipboard.paste_text", "phone.clipboard.copy_text",
            "phone.photo.pick", "phone.camera.capture_photo", "phone.contacts.pick", "phone.alarm.open_clock",
            "phone.flashlight.on", "phone.flashlight.off", "phone.tts.speak",
        )
    }
}

private fun JsonObject.str(key: String) = (this[key] as? JsonPrimitive)?.contentOrNull
private fun JsonObject.long(key: String) = (this[key] as? JsonPrimitive)?.longOrNull

internal fun transport(caps: NetworkCapabilities?): String = when {
    caps == null -> "none"
    caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
    caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cellular"
    caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "ethernet"
    else -> "other"
}

/** Minimum, maximum and mean per axis of a sensor capture; never the series. */
internal fun sensorSummary(kind: String, samples: List<FloatArray>): JsonObject = buildJsonObject {
    put("kind", kind)
    put("samples", samples.size)
    if (samples.isEmpty()) return@buildJsonObject
    val axes = samples.minOf { it.size }
    fun stat(name: String, f: (List<Float>) -> Double) = putJsonArray(name) {
        for (i in 0 until axes) add(JsonPrimitive(round(f(samples.map { it[i] }) * 1000) / 1000))
    }
    stat("min") { l -> l.min().toDouble() }
    stat("max") { l -> l.max().toDouble() }
    stat("mean") { l -> l.average() }
}

/** What the user sees for a fix. An approximate fix is snapped to a grid of about 2 km. */
internal data class ShownLocation(
    val text: String,
    val accuracyM: Double,
    val precise: Boolean,
    val latitude: Double,
    val longitude: Double,
)

internal fun shownLocation(lat: Double, lon: Double, accuracyM: Double, precise: Boolean): ShownLocation {
    if (precise) {
        return ShownLocation("%.5f, %.5f (±%d m)".format(Locale.ROOT, lat, lon, accuracyM.toInt()), accuracyM, true, lat, lon)
    }
    val grid = 0.02
    fun snap(v: Double) = round(v / grid) * grid
    val acc = maxOf(accuracyM, 2000.0)
    val sLat = round(snap(lat) * 100) / 100
    val sLon = round(snap(lon) * 100) / 100
    return ShownLocation("%.2f, %.2f (about ±%d km)".format(Locale.ROOT, sLat, sLon, (acc / 1000).toInt()), acc, false, sLat, sLon)
}

/** A JPEG re-encode for the model. */
internal class EncodedImage(val bytes: ByteArray, val width: Int, val height: Int)

private const val MODEL_IMAGE_SIDE = 1600
private const val MODEL_IMAGE_BYTES = 1_500_000

/**
 * Decodes an image upright, downscales it to at most 1,600 pixels on a side and re-encodes it as
 * JPEG. A fresh encode carries no Exif, so no location or camera metadata leaves the device.
 */
internal fun encodeForModel(original: ByteArray): EncodedImage? = runCatching {
    val bounds = android.graphics.BitmapFactory.Options().apply { inJustDecodeBounds = true }
    android.graphics.BitmapFactory.decodeByteArray(original, 0, original.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    while (maxOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= MODEL_IMAGE_SIDE) sample *= 2
    val decoded = android.graphics.BitmapFactory.decodeByteArray(original, 0, original.size,
        android.graphics.BitmapFactory.Options().apply { inSampleSize = sample }) ?: return null
    val rotation = runCatching {
        when (android.media.ExifInterface(original.inputStream()).getAttributeInt(
            android.media.ExifInterface.TAG_ORIENTATION, android.media.ExifInterface.ORIENTATION_NORMAL)) {
            android.media.ExifInterface.ORIENTATION_ROTATE_90 -> 90f
            android.media.ExifInterface.ORIENTATION_ROTATE_180 -> 180f
            android.media.ExifInterface.ORIENTATION_ROTATE_270 -> 270f
            else -> 0f
        }
    }.getOrDefault(0f)
    val scale = minOf(1f, MODEL_IMAGE_SIDE.toFloat() / maxOf(decoded.width, decoded.height))
    val matrix = android.graphics.Matrix().apply { postScale(scale, scale); postRotate(rotation) }
    val bitmap = android.graphics.Bitmap.createBitmap(decoded, 0, 0, decoded.width, decoded.height, matrix, true)
    var quality = 85
    var out: ByteArray
    do {
        val buf = java.io.ByteArrayOutputStream()
        bitmap.compress(android.graphics.Bitmap.CompressFormat.JPEG, quality, buf)
        out = buf.toByteArray()
        quality -= 15
    } while (out.size > MODEL_IMAGE_BYTES && quality >= 40)
    if (out.size > MODEL_IMAGE_BYTES) null else EncodedImage(out, bitmap.width, bitmap.height)
}.getOrNull()
