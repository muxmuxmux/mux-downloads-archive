package io.most.app

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.lifecycle.lifecycleScope
import io.most.shared.AccountExportFolders
import io.most.shared.App
import io.most.shared.AppNavigation
import io.most.shared.CallHistoryHook
import io.most.shared.requestBatteryExemption
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

class MainActivity : ComponentActivity() {
    private var mainOpened = false
    private val settingsExchange = SettingsExchangeActivity(this)
    // Phone tools for the on-device agent (phone-tools.md); its launchers register before start.
    private val phoneTools = AndroidPhoneTools(this)
    private var phoneToolsHost by mutableStateOf<io.most.shared.PhoneToolsHost?>(null)
    /** Why the core could not start, shown instead of the app; null while it opens or once open. */
    private var coreStartError by mutableStateOf<String?>(null)
    private val archiveTransfer = AndroidArchiveTransfer(this)
    private val archiveSchedules = AndroidArchiveSchedules(this)
    private var legacyPhotos by mutableStateOf(false)
    private val dataImport = registerForActivityResult(ActivityResultContracts.OpenDocument()) {
        DataArchivePanel.read(applicationContext, it)
    }
    private val backupImport = registerForActivityResult(ActivityResultContracts.OpenDocument()) {
        PortableBackup.read(applicationContext, it)
    }

    private val notificationPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { }
    // Asked only after a "Use phone contacts" tap (contacts.md).
    private val contactsPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { PhoneContacts.start(this) }
    // Asked only when the user turns Bitchat on (bitchat.md "Permissions").
    private var bitchatResult: ((Boolean) -> Unit)? = null
    private val bitchatPermissions = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        val granted = BitchatRadio.granted(this)
        bitchatResult?.invoke(granted)
        bitchatResult = null
        BitchatRadio.setAppVisible(this, true)
    }
    // Asked only after a "Use phone call history" tap (phone.md). A refusal that comes back at once,
    // without the dialog, means Android blocked it (restricted settings, or "don't ask again").
    private var callLogAskedAt = 0L
    // The phone-app role and the phone permission (phone.md "Default phone app"), from the user's taps.
    private val phoneRoleRequest = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        PhoneRole.refresh(this)
    }
    private val phonePermission = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        PhoneRole.refresh(this)
    }
    private val callLogPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val instant = android.os.SystemClock.elapsedRealtime() - callLogAskedAt < 600
        val blocked = !granted && instant && !shouldShowRequestPermissionRationale(android.Manifest.permission.READ_CALL_LOG)
        CallHistory.start(this, blocked = blocked)
    }
    private val smsPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        PhoneSms.refresh(this, enable = granted, denied = !granted)
    }
    // Quick Share arrivals: one folder, picked only after a "Use Quick Share arrivals" tap (nearby-share.md).
    private val arrivalsFolder = registerForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri -> Arrivals.onFolderPicked(this, uri) }
    // Google Photos (google-photos.md): a watched folder, a picked archive part, and the photo
    // permission, each only after the user's tap.
    private val gphotosFolder = registerForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri -> GooglePhotos.onFolderPicked(this, uri) }
    private val gphotosFile = registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> GooglePhotos.onFilePicked(this, uri) }
    private val requestedMediaPermissions = mutableSetOf<String>()
    private val gphotosMedia = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        GooglePhotos.refreshMediaAccess(this, rescan = true)
    }
    private fun requestGooglePhotosMedia() {
        val missing = GooglePhotos.missingMediaPermissions(this)
        if (missing.all { it in requestedMediaPermissions && !shouldShowRequestPermissionRationale(it) }) {
            io.most.shared.CallHistoryHook.openAppSettings?.invoke()
        } else {
            requestedMediaPermissions.addAll(missing)
            gphotosMedia.launch(GooglePhotos.mediaPermissionRequest(missing))
        }
    }
    // Where photos were taken (google-photos.md "The phone's own photos"), asked only after a tap.
    private val photoLocation = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) GooglePhotos.indexNow(this)
        else if (!shouldShowRequestPermissionRationale(android.Manifest.permission.ACCESS_MEDIA_LOCATION)) {
            io.most.shared.CallHistoryHook.openAppSettings?.invoke()
        }
        io.most.shared.GPhotosHook.locationAccess.value = GooglePhotos.locationGranted(this)
    }
    // The Setup wizard's permissions (google-photos.md "Setup"), one after another; a refusal is fine.
    private var setupPermissionsDone: (() -> Unit)? = null
    private val setupNotifications = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        io.most.shared.GPhotosHook.notificationsAccess.value = notificationsGranted()
        setupPermissionsDone?.invoke()
        setupPermissionsDone = null
    }
    private val setupLocation = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        io.most.shared.GPhotosHook.locationAccess.value = GooglePhotos.locationGranted(this)
        if (it) GooglePhotos.indexNow(this)
        askSetupNotifications()
    }
    private fun notificationsGranted(): Boolean = android.os.Build.VERSION.SDK_INT < 33 ||
        ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    private fun askSetupNotifications() {
        if (notificationsGranted()) {
            io.most.shared.GPhotosHook.notificationsAccess.value = true
            setupPermissionsDone?.invoke()
            setupPermissionsDone = null
        } else setupNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
    }

    // Asked only after a "Use phone calendar" tap (calendar-meetings.md).
    private val calendarPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { PhoneCalendar.start(this) }
    private var calendarWriteResult: ((Boolean) -> Unit)? = null
    private val calendarWritePermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val result = calendarWriteResult
        calendarWriteResult = null
        result?.invoke(granted)
    }

    private val contactsWritePermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        PhoneContacts.refreshWriteAccess(this)
    }
    // Saving a new contact needs both: write to save it, read so it appears in mux (contacts.md
    // "Saving and editing phone contacts"). Asked only at the first save.
    private var contactsSaveResult: kotlinx.coroutines.CompletableDeferred<Boolean>? = null
    private val contactsSavePermission = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { result ->
        PhoneContacts.start(this)
        contactsSaveResult?.complete(result.values.all { it } &&
            checkSelfPermission(Manifest.permission.READ_CONTACTS) == android.content.pm.PackageManager.PERMISSION_GRANTED &&
            checkSelfPermission(Manifest.permission.WRITE_CONTACTS) == android.content.pm.PackageManager.PERMISSION_GRANTED)
        contactsSaveResult = null
    }

    private var contactAccountResult: kotlinx.coroutines.CompletableDeferred<io.most.shared.PhoneContactAccount?>? = null
    private val contactAccountChooser = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val name = result.data?.getStringExtra(android.accounts.AccountManager.KEY_ACCOUNT_NAME)
        val type = result.data?.getStringExtra(android.accounts.AccountManager.KEY_ACCOUNT_TYPE)
        val account = if (result.resultCode == RESULT_OK && !name.isNullOrBlank() && type != null && type in writableContactAccountTypes())
            io.most.shared.PhoneContactAccount(name, type, name) else null
        contactAccountResult?.complete(account)
        contactAccountResult = null
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        legacyPhotos = savedInstanceState?.getBoolean("backup.legacyPhotos") == true
        DataArchivePanel.initialize(applicationContext)
        if (!AndroidCore.hasStore(this)) {
            ScreenShareGuard.requireSecure(this, true)
            setContent {
                LaunchedEffect(DataArchivePanel.restored) {
                    if (DataArchivePanel.restored) startMain(savedInstanceState)
                }
                BackupFirstLaunch(
                    legacyPhotos = legacyPhotos,
                    onOpen = { startMain(savedInstanceState) },
                    onImport = { DataArchivePanel.open(DataArchivePanel.Screen.Import) },
                    onLegacyBack = {
                        legacyPhotos = false
                        PortableBackup.code = ""
                        DataArchivePanel.open(DataArchivePanel.Screen.Import)
                    },
                    onRestore = { runCatching { backupImport.launch(arrayOf("*/*")) }.onFailure { PortableBackup.pickerFailed() } },
                    onDiscard = { PortableBackup.discard(applicationContext) },
                    onConfirm = { PortableBackup.activate(applicationContext) },
                )
                StorageArchives()
            }
            return
        }
        startMain(savedInstanceState)
    }

    private fun startMain(savedInstanceState: Bundle?) {
        if (mainOpened) return
        mainOpened = true
        PortableBackup.code = ""
        ScreenShareGuard.requireSecure(this, false)
        // Hooks the screens use; none of them needs the core. Some are read while composing (the
        // Calendar channel), so they are in place before the first frame.
        settingsExchange.bind()
        McpAndroid.install(applicationContext)
        CalendarWorkspaceAndroid.connect(this)
        io.most.shared.PhoneContactsHook.request = { contactsPermission.launch(android.Manifest.permission.READ_CONTACTS) }
        io.most.shared.PhoneContactsHook.requestWrite = { contactsWritePermission.launch(Manifest.permission.WRITE_CONTACTS) }
        io.most.shared.PhoneContactsHook.requestSaveAccess = {
            val granted = { p: String -> checkSelfPermission(p) == android.content.pm.PackageManager.PERMISSION_GRANTED }
            if (granted(Manifest.permission.READ_CONTACTS) && granted(Manifest.permission.WRITE_CONTACTS)) true
            else {
                val waiting = kotlinx.coroutines.CompletableDeferred<Boolean>()
                contactsSaveResult?.complete(false)
                contactsSaveResult = waiting
                contactsSavePermission.launch(arrayOf(Manifest.permission.READ_CONTACTS, Manifest.permission.WRITE_CONTACTS))
                waiting.await()
            }
        }
        io.most.shared.PhoneContactsHook.chooseWritableAccount = {
            val types = writableContactAccountTypes().toTypedArray()
            if (types.isEmpty()) error("Android has no account that can sync contacts.")
            val waiting = kotlinx.coroutines.CompletableDeferred<io.most.shared.PhoneContactAccount?>()
            contactAccountResult?.complete(null)
            contactAccountResult = waiting
            try {
                contactAccountChooser.launch(android.accounts.AccountManager.newChooseAccountIntent(
                    null, null, types, "Choose an account to save this contact", null, null, null,
                ))
                waiting.await()
            } finally {
                if (contactAccountResult === waiting) contactAccountResult = null
            }
        }
        if (CallHistory.available(this)) {
            io.most.shared.CallHistoryHook.request = {
                callLogAskedAt = android.os.SystemClock.elapsedRealtime()
                callLogPermission.launch(android.Manifest.permission.READ_CALL_LOG)
            }
        }
        io.most.shared.CallHistoryHook.openAppSettings = {
            runCatching {
                startActivity(android.content.Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                    android.net.Uri.parse("package:$packageName")))
            }
        }
        // The hub's pull-to-refresh re-reads the phone's own providers (views.md "What refresh does").
        io.most.shared.DeviceRefreshHook.refresh = {
            PhoneCalendar.refresh()
            CallHistory.refresh()
            PhoneSms.refresh(applicationContext)
        }
        if (PhoneRole.available(this)) {
            io.most.shared.PhoneAppHook.requestRole = {
                PhoneRole.requestIntent(this)?.let { runCatching { phoneRoleRequest.launch(it) } }
            }
            io.most.shared.PhoneAppHook.openDefaultApps = { runCatching { startActivity(PhoneRole.defaultAppsIntent()) } }
            io.most.shared.PhoneAppHook.requestPhonePermission = {
                phonePermission.launch(arrayOf(Manifest.permission.READ_PHONE_STATE, Manifest.permission.CALL_PHONE))
            }
            io.most.shared.PhoneAppHook.placeCall = { number, pickSim ->
                runCatching {
                    startActivity(android.content.Intent(this, DialActivity::class.java)
                        .setData(android.net.Uri.fromParts("tel", number, null))
                        .putExtra(DialActivity.EXTRA_PLACE, true).putExtra(DialActivity.EXTRA_PICK_SIM, pickSim))
                }
            }
            io.most.shared.PhoneAppHook.dialContacts = { PhoneRole.dialContacts(applicationContext) }
            io.most.shared.PhoneAppHook.openDialPad = { number ->
                runCatching {
                    startActivity(android.content.Intent(this, DialActivity::class.java)
                        .setData(android.net.Uri.fromParts("tel", number, null)))
                }
            }
        }
        PhoneRole.refresh(this)
        if (PhoneSms.available(this)) {
            io.most.shared.PhoneSmsHook.request = {
                if (PhoneSms.granted(this)) PhoneSms.refresh(this, enable = true)
                else smsPermission.launch(Manifest.permission.READ_SMS)
            }
            io.most.shared.PhoneSmsHook.openAppSettings = CallHistoryHook.openAppSettings
        }
        io.most.shared.ArrivalsHook.chooseFolder = { runCatching { arrivalsFolder.launch(Arrivals.initialUri()) } }
        io.most.shared.ArrivalsHook.openNotificationAccess = { Arrivals.openNotificationAccess(this) }
        io.most.shared.ArrivalsHook.openAppSettings = io.most.shared.CallHistoryHook.openAppSettings
        io.most.shared.ArrivalsHook.stop = { Arrivals.stop(this) }
        io.most.shared.ArrivalsHook.showInFiles = { Arrivals.showInFiles(this) }
        io.most.shared.GPhotosHook.chooseFolder = { runCatching { gphotosFolder.launch(GooglePhotos.initialUri()) } }
        io.most.shared.GPhotosHook.pickFile = {
            runCatching { gphotosFile.launch(arrayOf("application/zip", "application/gzip", "application/x-gzip", "application/x-gtar", "application/x-compressed-tar", "application/octet-stream")) }
        }
        io.most.shared.GPhotosHook.scanNow = { GooglePhotos.scanNow(force = true) }
        io.most.shared.GPhotosHook.stopFolder = { GooglePhotos.stopFolder(this) }
        io.most.shared.GPhotosHook.openExport = { links, exportId -> GooglePhotos.openExport(this, links, exportId) }
        io.most.shared.GPhotosHook.matchPhotos = {
            if (GooglePhotos.mediaGranted(this)) GooglePhotos.matchPhotos(this)
            else requestGooglePhotosMedia()
        }
        io.most.shared.GPhotosHook.requestMediaAccess = { requestGooglePhotosMedia() }
        io.most.shared.GPhotosHook.facesNow = { GooglePhotos.facesNow(this) }
        io.most.shared.GPhotosHook.openPhoto = { uri -> GooglePhotos.openPhoto(this, uri) }
        io.most.shared.GPhotosHook.notificationsAccess.value = notificationsGranted()
        io.most.shared.GPhotosHook.requestOptionalSetupPermissions = { done ->
            setupPermissionsDone = done
            if (io.most.shared.GPhotosHook.libraryAccess.value.images != io.most.shared.MediaScope.Unavailable &&
                !GooglePhotos.locationGranted(this)) setupLocation.launch(android.Manifest.permission.ACCESS_MEDIA_LOCATION)
            else askSetupNotifications()
        }
        io.most.shared.GPhotosHook.requestLocation = { runCatching { photoLocation.launch(android.Manifest.permission.ACCESS_MEDIA_LOCATION) } }
        io.most.shared.GPhotosHook.openGooglePhotosPeople = {
            // The Google Photos app's People page through its App Link, else the site.
            val uri = android.net.Uri.parse("https://photos.google.com/people")
            val app = android.content.Intent(android.content.Intent.ACTION_VIEW, uri).setPackage("com.google.android.apps.photos")
            if (runCatching { startActivity(app) }.isFailure) runCatching { startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, uri)) }
        }
        // The chat status bars' expanded, seen and dismissed choices survive a restart (views.md "Chat status bar").
        run {
            val sp = getSharedPreferences("status_bars", MODE_PRIVATE)
            io.most.shared.StatusBarMemory.load(
                sp.getStringSet("expanded", emptySet()).orEmpty().associate { it.substringBeforeLast('=') to (it.substringAfterLast('=') == "1") },
                sp.getStringSet("seen", emptySet()).orEmpty(), sp.getStringSet("dismissed", emptySet()).orEmpty())
            io.most.shared.StatusBarMemory.persist = { expanded, seen, dismissed ->
                sp.edit().putStringSet("expanded", expanded.map { (k, v) -> k + "=" + (if (v) "1" else "0") }.toSet())
                    .putStringSet("seen", seen).putStringSet("dismissed", dismissed).apply()
            }
        }
        io.most.shared.GPhotosHook.openSetup = {
            startActivity(android.content.Intent(this, TakeoutBrowserActivity::class.java)
                .putStringArrayListExtra(TakeoutBrowserActivity.EXTRA_LINKS, arrayListOf(io.most.shared.TakeoutStartUrl))
                .putExtra(TakeoutBrowserActivity.EXTRA_SETUP, true))
        }
        io.most.shared.AccountExportBrowserHook.open = { guide, accountId, accountName, mode ->
            AccountExportBrowserActivity.open(this, guide, accountId, accountName, mode)
        }
        io.most.shared.AccountExportBrowserHook.forgetSetup = { guide, accountId ->
            if (guide == io.most.shared.AccountExportGuide.LinkedIn) LinkedInDeferredExports.forget(applicationContext, accountId)
            else MetaMonthlyExports.forget(applicationContext, accountId, guide)
        }
        io.most.shared.CalendarHook.request = { calendarPermission.launch(Manifest.permission.READ_CALENDAR) }
        io.most.shared.CalendarHook.requestWrite = { result ->
            if (checkSelfPermission(Manifest.permission.WRITE_CALENDAR) == android.content.pm.PackageManager.PERMISSION_GRANTED) {
                result(true)
            } else if (calendarWriteResult != null) {
                result(false)
            } else {
                calendarWriteResult = result
                calendarWritePermission.launch(Manifest.permission.WRITE_CALENDAR)
            }
        }
        // LocalSend needs no runtime permission (localsend.md "Protocol").
        io.most.shared.LocalSendHook.available = true
        // Direct Share targets and the share sheet's chooser (apps.md "Sharing to mux").
        ShareTargets.install(this)
        io.most.shared.KdeConnectHook.available = true
        io.most.shared.BitchatHook.requestPermissions = { onResult ->
            if (BitchatRadio.granted(this)) onResult(true)
            else {
                bitchatResult = onResult
                bitchatPermissions.launch(BitchatRadio.permissions())
            }
        }
        val qaChecklist = loadQaChecklist(this)
        // The core opens off the main thread, so the hub paints its snapshot meanwhile; calls to the
        // core wait for the open (views.md "Opening the app").
        lifecycleScope.launch {
            val error = withContext(Dispatchers.IO) {
                try {
                    AndroidCore.ensureStarted(this@MainActivity, allowFresh = true)
                    null
                } catch (e: Exception) {
                    e.message ?: "core failed to start"
                }
            }
            coreStarted(error, savedInstanceState)
        }
        setContent {
            val startError = coreStartError
            if (startError != null) {
                Text("mux could not start: $startError")
            } else {
                App(AndroidCore, qaChecklist = qaChecklist)
                phoneToolsHost?.let { io.most.shared.MostTheme { io.most.shared.PhoneToolsOverlay(it) } }
                BackupRestoredDialog()
                if (DataArchivePanel.restored) {
                    AlertDialog(
                        onDismissRequest = DataArchivePanel::acknowledge,
                        title = { Text("Selected data restored") },
                        text = { Text("Sign in again to reconnect your accounts.") },
                        confirmButton = {
                            TextButton(onClick = DataArchivePanel::acknowledge) { Text("Done") }
                        },
                    )
                }
            }
        }
    }

    /** The core opened (or failed to): start what needs it, then route a notification's tap. */
    private fun coreStarted(startError: String?, savedInstanceState: Bundle?) {
        if (isDestroyed) return
        MostService.start(this)
        firstRunPrompts()
        if (startError != null) {
            coreStartError = startError
            return
        }
        phoneToolsHost = phoneTools.start()
        archiveTransfer.bind()
        archiveSchedules.bind()
        if (lifecycle.currentState.isAtLeast(androidx.lifecycle.Lifecycle.State.RESUMED)) {
            Notifications.appResumed = true
            tellAppVisible(true)
        }
        PhoneContacts.start(this)
        if (CallHistory.available(this)) CallHistory.start(this)
        if (PhoneSms.available(this)) PhoneSms.refresh(this)
        Arrivals.start(this)
        GooglePhotos.start(this)
        GooglePhotos.matchDaily(this)
        PhoneCalendar.start(this)
        // Contacts' street addresses, only while Find exact addresses on the map is on (graph.md "Exact addresses").
        ExactAddresses.start(this)
        // A cold start from a notification opens its conversation (or profile hub).
        route(intent)
        // What another app shared opens the Share to chooser or its Direct Share target (views.md "Sharing to mux").
        if (savedInstanceState == null) ShareTargets.onShareIntent(this, intent)
    }

    @Composable
    private fun StorageArchives() {
        DataArchiveDialog(
            applicationContext,
            onImport = {
                runCatching { dataImport.launch(arrayOf("*/*")) }.onFailure {
                    DataArchivePanel.message = "Android could not open a document picker."
                }
            },
            onLegacyPhotos = {
                DataArchivePanel.close()
                legacyPhotos = true
            },
        )
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putBoolean("backup.legacyPhotos", legacyPhotos && !mainOpened)
    }

    override fun onResume() {
        super.onResume()
        io.most.shared.AppForeground.set(true)
        BitchatRadio.screenChanged()
        if (mainOpened) PhoneContacts.refreshWriteAccess(this)
        if (mainOpened) PhoneRole.refresh(this)
        if (!mainOpened) return
        lifecycleScope.launch { AccountExportFolders.scan(applicationContext, AndroidCore) }
        lifecycleScope.launch { LinkedInDeferredExports.scan(applicationContext) }
        lifecycleScope.launch { MetaMonthlyExports.scan(applicationContext) }
        Notifications.appResumed = true
        tellAppVisible(true)
        AppDiagnostics.watchFrames(this)
        phoneTools.onResumed(true)
        // Back from Settings (restricted settings, Call logs permission): pick up a change of access.
        if (CallHistoryHook.access.value != io.most.shared.CallHistoryAccess.Unavailable) CallHistory.start(this)
        if (PhoneSms.available(this)) PhoneSms.refresh(this)
        if (io.most.shared.CalendarHook.workspaceAvailable) PhoneCalendar.start(this)
        // Back from notification access or the files app: pick up device names and new files.
        if (io.most.shared.ArrivalsHook.access.value != io.most.shared.ArrivalsAccess.Unavailable) Arrivals.start(this)
        if (io.most.shared.GPhotosHook.access.value != io.most.shared.GPhotosAccess.Unavailable) GooglePhotos.start(this)
    }

    override fun onUserInteraction() {
        super.onUserInteraction()
        AndroidAppUpdate.Input.touched()
    }

    override fun onPause() {
        io.most.shared.AppForeground.set(false)
        BitchatRadio.screenChanged()
        Notifications.appResumed = false
        AppDiagnostics.stopFrames(this)
        if (mainOpened) tellAppVisible(false)
        phoneTools.onResumed(false)
        super.onPause()
    }

    override fun onDestroy() {
        archiveTransfer.unbind()
        phoneTools.onDestroy()
        super.onDestroy()
    }

    /**
     * Tells the core whether the app is on screen; GitHub polls every minute then (github.md). Bitchat's
     * radio and the multicast lock follow the core's nearby.visible, which adds the grace period.
     */
    private fun tellAppVisible(visible: Boolean) {
        Thread {
            runCatching {
                AndroidCore.callBlocking("app.visible", kotlinx.serialization.json.buildJsonObject {
                    put("visible", kotlinx.serialization.json.JsonPrimitive(visible))
                })
                if (visible) LocalNetwork.resumeLocalSend(applicationContext)
            }
        }.start()
    }

    /** A notification tapped while the activity exists (open or in the background). */
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        if (!mainOpened) return
        if (ShareTargets.onShareIntent(this, intent)) return
        route(intent)
    }

    /**
     * Routes a notification's intent once. Each tap intent carries its own tap ID, because Android
     * hands the same intent to onCreate again when it restores the activity later; a tap already
     * routed is not routed twice.
     */
    private fun route(intent: Intent) {
        if (intent.action == ACTION_SAVE_CONTACT) {
            // From the in-call screen: mux's new contact form for the caller's number. Once.
            val number = intent.getStringExtra(EXTRA_SAVE_NUMBER).orEmpty()
            val existing = intent.getBooleanExtra(EXTRA_SAVE_EXISTING, false)
            val openProfile = intent.getBooleanExtra(EXTRA_OPEN_PROFILE, false)
            intent.action = null
            if (number.isNotBlank()) {
                if (openProfile) AppNavigation.request(io.most.shared.NavRequest.DialContact(number))
                else io.most.shared.SaveContactRequests.pending.value =
                    io.most.shared.SaveContactRequest(phone = number, existing = existing)
            }
            return
        }
        if (intent.action == io.most.shared.LiveActionShowShares) {
            // Once: a restored activity gets the same intent again.
            intent.action = null
            AppNavigation.request(io.most.shared.NavRequest.LiveShares)
            return
        }
        val tap = intent.getStringExtra(Notifications.EXTRA_TAP) ?: return
        val prefs = getSharedPreferences("most", Context.MODE_PRIVATE)
        if (tap != Notifications.TAP_SHORTCUT && prefs.getString("last_tap", null) == tap) return
        val request = Notifications.navRequestOf(intent) ?: return
        if (tap != Notifications.TAP_SHORTCUT) prefs.edit().putString("last_tap", tap).apply()
        AppNavigation.request(request)
    }

    /** First run: ask for notifications and the battery-optimization exemption (apps.md). */
    private fun firstRunPrompts() {
        val prefs = getSharedPreferences("most", Context.MODE_PRIVATE)
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        if (!prefs.getBoolean("asked_battery", false)) {
            prefs.edit().putBoolean("asked_battery", true).apply()
            requestBatteryExemption(this)
        }
    }

    companion object {
        const val ACTION_SAVE_CONTACT = "io.most.app.SAVE_CONTACT"
        const val EXTRA_SAVE_NUMBER = "number"
        const val EXTRA_SAVE_EXISTING = "existing"
        const val EXTRA_OPEN_PROFILE = "open_profile"
    }
}
