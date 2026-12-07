package io.most.app

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothGattServer
import android.bluetooth.BluetoothGattServerCallback
import android.bluetooth.BluetoothGattService
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothProfile
import android.bluetooth.le.AdvertiseCallback
import android.bluetooth.le.AdvertiseData
import android.bluetooth.le.AdvertiseSettings
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanFilter
import android.bluetooth.le.ScanResult
import android.bluetooth.le.ScanSettings
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelUuid
import android.util.Base64
import android.util.Log
import io.most.shared.BitchatStatus
import io.most.shared.MostJson
import io.most.shared.bitchatStateOf
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put
import java.util.ArrayDeque
import java.util.UUID

/**
 * The Bitchat radio (bitchat.md): a GATT server and client with Bitchat's service and
 * characteristic, a scanner and an advertiser. It knows nothing of the protocol: each frame it
 * receives goes to the core (bitchat.rx), and each frame the core emits (bitchat.tx) is written to
 * its link. It runs only while Bitchat is on, the Bluetooth permissions are granted, and the app is
 * open or the mode is Always.
 */
@SuppressLint("MissingPermission") // every entry point checks granted() first
object BitchatRadio {
    private const val TAG = "most"
    val SERVICE: UUID = UUID.fromString("F47B5E2D-4A9E-4C5A-9B3F-8E1D2C3A4B5C")
    val CHARACTERISTIC: UUID = UUID.fromString("A1B2C3D4-E5F6-4A5B-8C9D-0E1F2A3B4C5D")
    private val CCCD: UUID = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb")
    private const val MAX_LINKS = 6
    private const val MAX_FRAME = 512
    private const val CONNECT_TIMEOUT_MS = 10_000L
    private const val RETRY_AFTER_MS = 15_000L
    private const val WRITE_TIMEOUT_MS = 2_000L
    private const val MAX_QUEUE = 256
    // Duty cycle in the background (Always mode): scan 5 s, pause 10 s.
    private const val SCAN_ON_MS = 5_000L
    private const val SCAN_OFF_MS = 10_000L

    private val thread = HandlerThread("bitchat").apply { start() }
    private val h = Handler(thread.looper)
    private lateinit var app: Context

    @Volatile private var status = BitchatStatus()
    @Volatile private var appVisible = false
    /**
     * Whether mux is on screen now. [appVisible] also covers the grace after leaving the screen;
     * the radio keeps running then, but scans and advertises as in the background (bitchat.md
     * "Battery": continuous scanning only while the app is on screen).
     */
    private val onScreen: Boolean get() = appVisible && io.most.shared.AppForeground.visible.value
    private var running = false
    private var runningVisible = false
    private var lastConnectedDevice = false

    private var server: BluetoothGattServer? = null
    private var serverChar: BluetoothGattCharacteristic? = null
    private var advertising = false
    private var scanning = false
    private val links = HashMap<String, Link>()
    private val recentlyTried = HashMap<String, Long>()

    /** One link: a peer we connected to (out) or one connected to our server (in). */
    private class Link(val id: String, val device: BluetoothDevice, val outbound: Boolean) {
        var gatt: BluetoothGatt? = null
        var char: BluetoothGattCharacteristic? = null
        var ready = false
        var mtu = 23
        var busy = false
        val queue = ArrayDeque<ByteArray>()
        val prepared = java.io.ByteArrayOutputStream()
    }

    private fun linkId(device: BluetoothDevice, outbound: Boolean) = (if (outbound) "out:" else "in:") + device.address

    // ---- control ----

    /** Starts watching Bitchat's state; called when the app process starts. */
    fun init(context: Context) {
        if (::app.isInitialized) return
        app = context.applicationContext
        app.registerReceiver(object : BroadcastReceiver() {
            override fun onReceive(c: Context, i: Intent) { h.post { update() } }
        }, IntentFilter(BluetoothAdapter.ACTION_STATE_CHANGED))
        h.post {
            try {
                status = MostJson.decodeFromJsonElement(AndroidCore.callBlocking("bitchat.status", JsonObject(emptyMap())))
            } catch (e: Exception) {
                Log.w(TAG, "Bitchat: could not read the state", e)
            }
            update()
        }
    }

    /** The Bluetooth permissions Bitchat asks for when the user turns it on. */
    fun permissions(): Array<String> = if (Build.VERSION.SDK_INT >= 31) {
        arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_ADVERTISE, Manifest.permission.BLUETOOTH_CONNECT)
    } else {
        arrayOf(Manifest.permission.ACCESS_FINE_LOCATION) // scanning needs it before Android 12
    }

    fun granted(context: Context) = permissions().all { context.checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }

    /** The foreground-service type Bitchat adds: connectedDevice while it runs in Always mode. */
    fun foregroundType(context: Context): Int =
        if (Build.VERSION.SDK_INT >= 34 && status.enabled && status.mode == "always" && granted(context))
            ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE else 0

    /** A bitchat.state event: start, stop or retune the radio. */
    fun onState(context: Context, evt: JsonObject) {
        val st = bitchatStateOf(evt) ?: return
        val wasOn = status.enabled
        status = st
        val wantsType = foregroundType(context) != 0
        if (wantsType != lastConnectedDevice) {
            lastConnectedDevice = wantsType
            // The service restarts itself in the foreground with the new type.
            MostService.start(context)
        }
        // A switch to off lets the leave the core just sent reach the air first.
        if (wasOn && !st.enabled) h.postDelayed({ update() }, 400) else h.post { update() }
    }

    /**
     * Whether the app is on screen, or within the nearby grace after leaving it (the core's
     * nearby.visible); Only-while-open mode runs the radio only then.
     */
    fun setAppVisible(context: Context, visible: Boolean) {
        init(context)
        appVisible = visible
        h.post { update() }
    }

    /** mux came on screen or left it: retune scanning and advertising if the radio runs. */
    fun screenChanged() {
        if (!::app.isInitialized) return
        h.post { update() }
    }

    /** A bitchat.tx event: one frame for one link. */
    fun onTx(evt: JsonObject) {
        val link = (evt["link"] as? JsonPrimitive)?.content ?: return
        val data = (evt["data"] as? JsonPrimitive)?.content ?: return
        val frame = Base64.decode(data, Base64.NO_WRAP)
        h.post { send(link, frame) }
    }

    private fun adapter(): BluetoothAdapter? = (app.getSystemService(Context.BLUETOOTH_SERVICE) as? BluetoothManager)?.adapter

    private fun update() {
        if (!::app.isInitialized) return
        val want = status.enabled && granted(app) && adapter()?.isEnabled == true && (status.mode == "always" || appVisible)
        if (want && !running) start()
        else if (!want && running) stop()
        else if (want && runningVisible != onScreen) {
            // Retune advertising and scanning for the foreground or the background.
            runningVisible = onScreen
            stopAdvertising(); startAdvertising()
            h.removeCallbacks(dutyCycle)
            stopScan(); startScan()
        }
    }

    private fun start() {
        adapter() ?: return
        running = true
        runningVisible = onScreen
        Log.i(TAG, "Bitchat radio on")
        openServer()
        startAdvertising()
        startScan()
    }

    private fun stop() {
        running = false
        Log.i(TAG, "Bitchat radio off")
        h.removeCallbacks(dutyCycle)
        stopScan()
        stopAdvertising()
        for (l in links.values.toList()) dropLink(l)
        links.clear()
        try { server?.close() } catch (_: Exception) {}
        server = null
        serverChar = null
    }

    // ---- core calls (on this thread) ----

    private fun core(method: String, build: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit) {
        try {
            AndroidCore.callBlocking(method, buildJsonObject(build))
        } catch (e: Exception) {
            Log.d(TAG, "Bitchat: $method failed: ${e.message}")
        }
    }

    private fun linkUp(l: Link) {
        if (l.ready) return
        l.ready = true
        core("bitchat.link_up") { put("link", l.id); put("max_frame", minOf(MAX_FRAME, l.mtu - 3)) }
    }

    private fun receive(l: Link, frame: ByteArray) {
        if (!l.ready) return
        core("bitchat.rx") { put("link", l.id); put("data", Base64.encodeToString(frame, Base64.NO_WRAP)) }
    }

    private fun dropLink(l: Link) {
        links.remove(l.id)
        if (l.ready) core("bitchat.link_down") { put("link", l.id) }
        l.ready = false
        if (l.outbound) {
            try { l.gatt?.disconnect(); l.gatt?.close() } catch (_: Exception) {}
        } else {
            try { server?.cancelConnection(l.device) } catch (_: Exception) {}
        }
    }

    // ---- GATT server (peripheral role) ----

    private fun openServer() {
        val bm = app.getSystemService(Context.BLUETOOTH_SERVICE) as BluetoothManager
        val s = bm.openGattServer(app, serverCallback) ?: return
        val ch = BluetoothGattCharacteristic(
            CHARACTERISTIC,
            BluetoothGattCharacteristic.PROPERTY_READ or BluetoothGattCharacteristic.PROPERTY_WRITE or
                BluetoothGattCharacteristic.PROPERTY_WRITE_NO_RESPONSE or BluetoothGattCharacteristic.PROPERTY_NOTIFY,
            BluetoothGattCharacteristic.PERMISSION_READ or BluetoothGattCharacteristic.PERMISSION_WRITE,
        )
        ch.addDescriptor(BluetoothGattDescriptor(CCCD, BluetoothGattDescriptor.PERMISSION_READ or BluetoothGattDescriptor.PERMISSION_WRITE))
        val svc = BluetoothGattService(SERVICE, BluetoothGattService.SERVICE_TYPE_PRIMARY)
        svc.addCharacteristic(ch)
        s.addService(svc)
        server = s
        serverChar = ch
    }

    private fun inbound(device: BluetoothDevice): Link {
        val id = linkId(device, false)
        return links.getOrPut(id) { Link(id, device, false) }
    }

    private val serverCallback = object : BluetoothGattServerCallback() {
        override fun onConnectionStateChange(device: BluetoothDevice, status: Int, newState: Int) {
            h.post {
                if (newState == BluetoothProfile.STATE_DISCONNECTED) links[linkId(device, false)]?.let { dropLink(it) }
            }
        }

        override fun onMtuChanged(device: BluetoothDevice, mtu: Int) {
            h.post { links[linkId(device, false)]?.mtu = mtu }
        }

        override fun onCharacteristicReadRequest(device: BluetoothDevice, requestId: Int, offset: Int, characteristic: BluetoothGattCharacteristic) {
            server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, ByteArray(0))
        }

        override fun onCharacteristicWriteRequest(
            device: BluetoothDevice, requestId: Int, characteristic: BluetoothGattCharacteristic,
            preparedWrite: Boolean, responseNeeded: Boolean, offset: Int, value: ByteArray?,
        ) {
            if (responseNeeded) server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, value)
            val data = value ?: return
            h.post {
                if (!running || characteristic.uuid != CHARACTERISTIC) return@post
                val l = inbound(device)
                if (preparedWrite) {
                    l.prepared.write(data)
                    return@post
                }
                // A central that writes before subscribing still reaches the mesh.
                if (!l.ready && links.size <= MAX_LINKS) linkUp(l)
                receive(l, data)
            }
        }

        override fun onExecuteWrite(device: BluetoothDevice, requestId: Int, execute: Boolean) {
            server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, 0, null)
            h.post {
                val l = links[linkId(device, false)] ?: return@post
                val data = l.prepared.toByteArray()
                l.prepared.reset()
                if (execute && data.isNotEmpty()) {
                    if (!l.ready) linkUp(l)
                    receive(l, data)
                }
            }
        }

        override fun onDescriptorReadRequest(device: BluetoothDevice, requestId: Int, offset: Int, descriptor: BluetoothGattDescriptor) {
            server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, BluetoothGattDescriptor.DISABLE_NOTIFICATION_VALUE)
        }

        override fun onDescriptorWriteRequest(
            device: BluetoothDevice, requestId: Int, descriptor: BluetoothGattDescriptor,
            preparedWrite: Boolean, responseNeeded: Boolean, offset: Int, value: ByteArray?,
        ) {
            if (responseNeeded) server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, value)
            val on = value != null && value.isNotEmpty() && value[0].toInt() != 0
            h.post {
                if (!running || descriptor.uuid != CCCD) return@post
                val l = inbound(device)
                if (on) {
                    if (links.count { it.value.ready } < MAX_LINKS) linkUp(l) else dropLink(l)
                } else dropLink(l)
            }
        }

        override fun onNotificationSent(device: BluetoothDevice, status: Int) {
            h.post { links[linkId(device, false)]?.let { it.busy = false; pump(it) } }
        }
    }

    // ---- GATT client (central role) ----

    private fun connect(device: BluetoothDevice) {
        val id = linkId(device, true)
        val now = System.currentTimeMillis()
        if (links.containsKey(id) || links.containsKey(linkId(device, false))) return
        if (links.size >= MAX_LINKS || now - (recentlyTried[device.address] ?: 0L) < RETRY_AFTER_MS) return
        recentlyTried[device.address] = now
        val l = Link(id, device, true)
        links[id] = l
        l.gatt = device.connectGatt(app, false, clientCallback, BluetoothDevice.TRANSPORT_LE)
        h.postDelayed({ if (links[id] === l && !l.ready) dropLink(l) }, CONNECT_TIMEOUT_MS)
    }

    private fun outbound(gatt: BluetoothGatt): Link? = links[linkId(gatt.device, true)]?.takeIf { it.gatt === gatt || it.gatt == null }

    private val clientCallback = object : BluetoothGattCallback() {
        override fun onConnectionStateChange(gatt: BluetoothGatt, status: Int, newState: Int) {
            h.post {
                val l = outbound(gatt)
                if (l == null) {
                    gatt.close(); return@post
                }
                l.gatt = gatt
                if (newState == BluetoothProfile.STATE_CONNECTED && status == BluetoothGatt.GATT_SUCCESS) {
                    if (!gatt.requestMtu(517)) gatt.discoverServices()
                } else dropLink(l)
            }
        }

        override fun onMtuChanged(gatt: BluetoothGatt, mtu: Int, status: Int) {
            h.post {
                val l = outbound(gatt) ?: return@post
                if (status == BluetoothGatt.GATT_SUCCESS) l.mtu = mtu
                gatt.discoverServices()
            }
        }

        override fun onServicesDiscovered(gatt: BluetoothGatt, status: Int) {
            h.post {
                val l = outbound(gatt) ?: return@post
                val ch = gatt.getService(SERVICE)?.getCharacteristic(CHARACTERISTIC)
                if (status != BluetoothGatt.GATT_SUCCESS || ch == null) {
                    dropLink(l); return@post
                }
                l.char = ch
                gatt.setCharacteristicNotification(ch, true)
                val d = ch.getDescriptor(CCCD)
                if (d == null) {
                    linkUp(l); return@post
                }
                val ok = if (Build.VERSION.SDK_INT >= 33) {
                    gatt.writeDescriptor(d, BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE) == BluetoothGatt.GATT_SUCCESS
                } else {
                    @Suppress("DEPRECATION")
                    d.value = BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE
                    @Suppress("DEPRECATION")
                    gatt.writeDescriptor(d)
                }
                if (!ok) linkUp(l)
            }
        }

        override fun onDescriptorWrite(gatt: BluetoothGatt, descriptor: BluetoothGattDescriptor, status: Int) {
            h.post { outbound(gatt)?.let { linkUp(it); pump(it) } }
        }

        override fun onCharacteristicWrite(gatt: BluetoothGatt, characteristic: BluetoothGattCharacteristic, status: Int) {
            h.post { outbound(gatt)?.let { it.busy = false; pump(it) } }
        }

        override fun onCharacteristicChanged(gatt: BluetoothGatt, characteristic: BluetoothGattCharacteristic, value: ByteArray) {
            h.post { outbound(gatt)?.let { receive(it, value) } }
        }

        @Deprecated("Before Android 13")
        override fun onCharacteristicChanged(gatt: BluetoothGatt, characteristic: BluetoothGattCharacteristic) {
            @Suppress("DEPRECATION")
            val value = characteristic.value ?: return
            val copy = value.copyOf()
            h.post { outbound(gatt)?.let { receive(it, copy) } }
        }
    }

    // ---- writing frames ----

    private fun send(linkId: String, frame: ByteArray) {
        val l = links[linkId] ?: return
        if (!l.ready) return
        if (l.queue.size >= MAX_QUEUE) l.queue.poll() // the mesh re-sends what matters
        l.queue.add(frame)
        pump(l)
    }

    /** Writes the next queued frame; Android allows one GATT operation at a time per link. */
    private fun pump(l: Link) {
        if (l.busy || !l.ready) return
        val frame = l.queue.poll() ?: return
        val ok = if (l.outbound) writeOut(l, frame) else notifyIn(l, frame)
        if (ok) {
            l.busy = true
            h.postDelayed({ if (l.busy) { l.busy = false; pump(l) } }, WRITE_TIMEOUT_MS)
        } else {
            h.postDelayed({ pump(l) }, 50)
            l.queue.addFirst(frame)
        }
    }

    private fun writeOut(l: Link, frame: ByteArray): Boolean {
        val gatt = l.gatt ?: return false
        val ch = l.char ?: return false
        return if (Build.VERSION.SDK_INT >= 33) {
            gatt.writeCharacteristic(ch, frame, BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE) == BluetoothGatt.GATT_SUCCESS
        } else {
            @Suppress("DEPRECATION")
            ch.writeType = BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE
            @Suppress("DEPRECATION")
            ch.value = frame
            @Suppress("DEPRECATION")
            gatt.writeCharacteristic(ch)
        }
    }

    private fun notifyIn(l: Link, frame: ByteArray): Boolean {
        val s = server ?: return false
        val ch = serverChar ?: return false
        return if (Build.VERSION.SDK_INT >= 33) {
            s.notifyCharacteristicChanged(l.device, ch, false, frame) == BluetoothGatt.GATT_SUCCESS
        } else {
            @Suppress("DEPRECATION")
            ch.value = frame
            @Suppress("DEPRECATION")
            s.notifyCharacteristicChanged(l.device, ch, false)
        }
    }

    // ---- advertising and scanning ----

    private val advertiseCallback = object : AdvertiseCallback() {
        override fun onStartFailure(errorCode: Int) {
            Log.w(TAG, "Bitchat: advertising failed ($errorCode)")
            h.post { advertising = false }
        }
    }

    private fun startAdvertising() {
        val adv = adapter()?.bluetoothLeAdvertiser ?: return
        if (advertising) return
        val settings = AdvertiseSettings.Builder()
            .setAdvertiseMode(if (onScreen) AdvertiseSettings.ADVERTISE_MODE_BALANCED else AdvertiseSettings.ADVERTISE_MODE_LOW_POWER)
            .setTxPowerLevel(AdvertiseSettings.ADVERTISE_TX_POWER_MEDIUM)
            .setConnectable(true).setTimeout(0).build()
        // Only the service UUID: no device name, so the advertisement carries nothing personal.
        val data = AdvertiseData.Builder().addServiceUuid(ParcelUuid(SERVICE)).setIncludeDeviceName(false).build()
        try {
            adv.startAdvertising(settings, data, advertiseCallback)
            advertising = true
        } catch (e: Exception) {
            Log.w(TAG, "Bitchat: could not advertise", e)
        }
    }

    private fun stopAdvertising() {
        if (!advertising) return
        advertising = false
        try { adapter()?.bluetoothLeAdvertiser?.stopAdvertising(advertiseCallback) } catch (_: Exception) {}
    }

    private val scanCallback = object : ScanCallback() {
        override fun onScanResult(callbackType: Int, result: ScanResult) {
            val device = result.device ?: return
            h.post { if (running) connect(device) }
        }

        override fun onBatchScanResults(results: MutableList<ScanResult>) {
            for (r in results) onScanResult(0, r)
        }

        override fun onScanFailed(errorCode: Int) {
            Log.w(TAG, "Bitchat: scan failed ($errorCode)")
            h.post { scanning = false }
        }
    }

    private val dutyCycle = object : Runnable {
        override fun run() {
            if (!running) return
            if (scanning) {
                stopScan()
                h.postDelayed(this, SCAN_OFF_MS)
            } else {
                startScan()
            }
        }
    }

    private fun startScan() {
        val scanner = adapter()?.bluetoothLeScanner ?: return
        if (scanning) return
        val filter = ScanFilter.Builder().setServiceUuid(ParcelUuid(SERVICE)).build()
        val settings = ScanSettings.Builder()
            .setScanMode(if (onScreen) ScanSettings.SCAN_MODE_LOW_LATENCY else ScanSettings.SCAN_MODE_BALANCED).build()
        try {
            scanner.startScan(listOf(filter), settings, scanCallback)
            scanning = true
        } catch (e: Exception) {
            Log.w(TAG, "Bitchat: could not scan", e)
            return
        }
        // On screen it scans continuously; in the background it duty-cycles.
        if (!onScreen) h.postDelayed(dutyCycle, SCAN_ON_MS)
    }

    private fun stopScan() {
        if (!scanning) return
        scanning = false
        try { adapter()?.bluetoothLeScanner?.stopScan(scanCallback) } catch (_: Exception) {}
    }
}
