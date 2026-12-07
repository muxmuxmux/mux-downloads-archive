package io.most.shared

// The Takeout browser's guide panel and the import notification (google-photos.md "The Takeout
// browser", "The import notification"), as pure functions of their state, so both are tested
// without a device.

/** "1,240". */
fun groupThousands(n: Long): String {
    val digits = kotlin.math.abs(n).toString()
    val out = StringBuilder()
    for ((i, c) in digits.withIndex()) {
        if (i > 0 && (digits.length - i) % 3 == 0) out.append(',')
        out.append(c)
    }
    return if (n < 0) "-$out" else out.toString()
}

private const val MB = 1024L * 1024
private const val GB = 1024L * MB

/** One decimal, without a trailing ".0": "1.4", "50". */
private fun oneDecimal(v: Double): String {
    val tenths = kotlin.math.round(v * 10).toLong()
    return if (tenths % 10 == 0L) (tenths / 10).toString() else "${tenths / 10}.${tenths % 10}"
}

/** "1.4 of 50 GB" or "340 of 800 MB": the unit follows the total. */
fun bytesOf(read: Long, total: Long): String =
    if (total >= GB) "${oneDecimal(read.toDouble() / GB)} of ${oneDecimal(total.toDouble() / GB)} GB"
    else "${read / MB} of ${total / MB} MB"

/** "1.4 GB" or "340 MB". */
fun bytesRead(read: Long): String = if (read >= GB) "${oneDecimal(read.toDouble() / GB)} GB" else "${read / MB} MB"

private val runningStates = setOf("reading", "waiting", "queued")

/** A part being read or waiting its turn; a queued part with an error was stopped. */
fun GPhotosPart.isRunning(): Boolean = state in runningStates && !(state == "queued" && error.isNotBlank())

/**
 * How far one part is, 0..1: read in full; in precision mode its sidecars read of all it holds (the
 * bytes skipped are not progress); streamed, its bytes of its size; else nothing yet.
 */
fun partFraction(p: GPhotosPart): Float = when {
    p.state == "done" -> 1f
    p.mode == "ranges" && p.sidecarsTotal > 0 -> (p.sidecars.toFloat() / p.sidecarsTotal).coerceIn(0f, 1f)
    p.size > 0 -> (p.bytes.toFloat() / p.size).coerceIn(0f, 1f)
    else -> 0f
}

/** The overall progress of an import: its one line and its bar (null: no total, the bar has no end). */
data class ImportProgress(val label: String, val fraction: Float?)

/**
 * The overall line of [parts], one export's or one run's: "Part 2 of 6 · 1.4 of 50 GB · 1,240
 * photos". [total] is the number of parts when known (the page's links or the email); "of 50 GB"
 * only when every part's size is known.
 */
fun importProgress(parts: List<GPhotosPart>, total: Int = 0): ImportProgress {
    val n = maxOf(total, parts.size)
    val done = parts.count { it.state == "done" }
    val running = parts.filter { it.isRunning() }
    val current = running.firstOrNull { it.state == "reading" } ?: running.firstOrNull()
    val k = when {
        current != null && current.index >= 0 -> current.index + 1
        running.isNotEmpty() -> minOf(done + 1, n)
        else -> done
    }
    val read = parts.sumOf { if (it.state == "done") maxOf(it.bytes, it.size) else it.bytes }
    val sizesKnown = n > 0 && parts.size >= n && parts.all { it.size > 0 }
    val size = parts.sumOf { it.size }
    val photos = parts.sumOf { it.sidecars.toLong() }
    // Parts read side by side (Parts at once): how many, and how many of the export are done.
    val reading = running.filter { it.state == "reading" }
    // Precision mode skips the media: the bytes passed are not progress. The bar follows each part's
    // sidecars, and the line says what was fetched of the export's size.
    val precise = parts.any { it.mode == "ranges" }
    val pieces = buildList {
        if (reading.size > 1) add("${reading.size} parts at once · $done of $n done")
        else if (n > 1) add("Part $k of $n")
        if (!precise) {
            if (sizesKnown) add(bytesOf(read, size)) else if (read > 0) add(bytesRead(read))
        }
        if (photos > 0) add(if (photos == 1L) "1 photo" else "${groupThousands(photos)} photos")
        if (precise) add("${bytesRead(parts.sumOf { it.fetched })} fetched" + if (sizesKnown) " of ${bytesRead(size)}" else "")
    }
    val fraction = when {
        precise && n > 0 -> (parts.sumOf { partFraction(it).toDouble() } / n).coerceIn(0.0, 1.0).toFloat()
        sizesKnown && size > 0 -> (read.toDouble() / size).coerceIn(0.0, 1.0).toFloat()
        total > 0 -> (done.toFloat() / total).coerceIn(0f, 1f)
        else -> null
    }
    return ImportProgress(pieces.joinToString(" · ").ifBlank { "Starting…" }, fraction)
}

/** One part's line in the browser's Details: "Part 2 · reading 34% · 1,240 photos". */
fun partDetailLine(p: GPhotosPart): String {
    val state = when (p.state) {
        "done" -> "read"
        "reading" -> if (p.size > 0 && p.bytes > 0) "reading ${(p.bytes * 100 / p.size).coerceIn(0, 100)}%" else "reading"
        "waiting" -> p.error.ifBlank { "waiting" }
        "sign_in" -> "sign in again"
        "failed" -> "failed: ${p.error}"
        "queued" -> p.error.ifBlank { "queued" }
        else -> p.state
    }
    val photos = if (p.sidecars > 0) " · ${groupThousands(p.sidecars.toLong())} photos" else ""
    val fetched = if (p.mode == "ranges") " · ${bytesRead(p.fetched)} fetched" else ""
    return "Part ${p.index + 1} · $state$photos$fetched"
}

// ---- the Takeout browser's guide panel ----

enum class StepState { Done, Active, Attention, Todo }

data class PanelStep(val title: String, val state: StepState, val detail: String = "")

enum class PanelPrimary { None, ConfirmAccount, ContinueInBackground }

/** What the browser knows. */
data class TakeoutPanelInput(
    /** The export's page has loaded in an account. */
    val signedIn: Boolean = false,
    val confirmed: Boolean = false,
    /** The account the page is signed in with, shown on screen only. */
    val account: String = "",
    /** The number of parts, from the page's links or the email; 0 when unknown. */
    val total: Int = 0,
    /** Part indexes handed to the core by this browser. */
    val handed: Set<Int> = emptySet(),
    /** This export's parts as the core reports them. */
    val parts: List<GPhotosPart> = emptyList(),
    /** The part (index) Google wants the password again for, or -1. */
    val passwordPart: Int = -1,
    /** Google refused to sign in inside the browser. */
    val refused: Boolean = false,
    /** The keyboard is up. */
    val typing: Boolean = false,
)

data class TakeoutPanel(
    val steps: List<PanelStep>,
    val handedCount: Int,
    /** "2 of 6 handed over" or "2 parts so far". */
    val handedLabel: String,
    /** The hand-over bar, or null when the total is unknown. */
    val handedFraction: Float?,
    val progress: ImportProgress?,
    val safeToClose: Boolean,
    val primary: PanelPrimary,
    /** Cancel sits in the overflow menu once it is safe to close. */
    val cancelInOverflow: Boolean,
    /** The slim bar while typing. */
    val collapsed: Boolean,
    /** The slim bar's line: the current step. */
    val slimTitle: String,
    /** Shown in place of the steps when Google refuses the browser. */
    val notice: String? = null,
)

const val TakeoutRefusedText = "Google won't sign in inside mux's browser. Download the parts in your browser into a " +
    "watched folder instead (Settings → Import → Google Photos)."

/** The panel of [i]. */
fun takeoutPanel(i: TakeoutPanelInput): TakeoutPanel {
    val inCore = i.parts.filter { it.state == "done" || it.isRunning() }.map { it.index }
    val handedSet = i.handed + inCore
    val h = handedSet.size
    val safe = i.confirmed && i.total > 0 && (0 until i.total).all { it in handedSet }
    val handedLabel = if (i.total > 0) "$h of ${i.total} handed over" else if (h == 1) "1 part so far" else "$h parts so far"
    val who = i.account.ifBlank { "The Google account signed in here" }
    val promise = if (i.total > 0) "mux will download all ${i.total} parts with this account"
    else "mux will download this export's parts with this account"
    val signIn = PanelStep("Sign in to Google", if (i.signedIn) StepState.Done else StepState.Active,
        if (i.signedIn) "" else "Pick the account that made this export\n$TakeoutSignInNote")
    val confirm = when {
        !i.signedIn -> PanelStep("Confirm the account", StepState.Todo)
        !i.confirmed -> PanelStep("Confirm the account", StepState.Active, "$who\n$promise")
        else -> PanelStep("Confirm the account", StepState.Done, i.account)
    }
    val handing = when {
        !i.confirmed -> PanelStep("Handing parts to mux…", StepState.Todo)
        safe -> PanelStep("Handing parts to mux…", StepState.Done, handedLabel)
        i.passwordPart >= 0 -> PanelStep(
            "Google wants your password again (part ${i.passwordPart + 1}" + (if (i.total > 0) " of ${i.total})" else ")"),
            StepState.Attention, handedLabel)
        else -> PanelStep("Handing parts to mux…", StepState.Active, handedLabel)
    }
    val close = PanelStep("Safe to close", if (safe) StepState.Active else StepState.Todo,
        if (safe) "Downloads continue in the background" else "")
    val steps = listOf(signIn, confirm, handing, close)
    val primary = when {
        safe -> PanelPrimary.ContinueInBackground
        i.signedIn && !i.confirmed -> PanelPrimary.ConfirmAccount
        else -> PanelPrimary.None
    }
    val running = i.parts.isNotEmpty() && (h > 0 || i.parts.any { it.state == "done" })
    return TakeoutPanel(
        steps = steps,
        handedCount = h,
        handedLabel = handedLabel,
        handedFraction = if (i.total > 0) (h.toFloat() / i.total).coerceIn(0f, 1f) else null,
        progress = if (running) importProgress(i.parts, i.total) else null,
        safeToClose = safe,
        primary = primary,
        cancelInOverflow = safe,
        collapsed = i.typing,
        slimTitle = steps.firstOrNull { it.state == StepState.Attention || it.state == StepState.Active }?.title ?: "Safe to close",
        notice = if (i.refused) TakeoutRefusedText else null,
    )
}

/** The question Cancel asks, with its choices in order. */
data class CancelPrompt(val title: String, val message: String, val choices: List<String>)

/** Cancel's confirmation, or null when nothing was handed over and Cancel just closes. */
fun takeoutCancelPrompt(panel: TakeoutPanel): CancelPrompt? =
    if (panel.handedCount == 0) null
    else CancelPrompt("Stop importing?", "Parts already handed over keep downloading.", listOf("Stop all", "Keep downloading", "Back"))

// ---- the import notification ----

enum class ImportNoticeKind { Running, WaitingWifi, WaitingBattery, Password, SignIn, Failed, Done }

data class ImportNotice(
    val kind: ImportNoticeKind,
    val title: String,
    val text: String,
    val ongoing: Boolean,
    /** The bar: null hides it. */
    val showProgress: Boolean = false,
    /** The bar's fill, or null for a bar without an end. */
    val fraction: Float? = null,
    /** The export the notification is about, "" for folder and picked parts. */
    val exportId: String = "",
    /** The export email's conversation the tap opens; 0 opens Google Photos settings. */
    val conversationId: Long = 0,
    /** Offers Stop. */
    val stop: Boolean = false,
    /** The tap opens the Takeout browser on the export. */
    val opensBrowser: Boolean = false,
)

const val ImportNoticeTitle = "Importing Google Photos"

/**
 * The import notification of [s]. [passwordPart] is the part the browser waits on a password for
 * (-1 for none) and [passwordTotal] the parts it knows. [lastExport] is the export (or "") whose
 * running notification was up, null when none was: only then do the end states show.
 */
fun importNotice(s: GPhotosStatus, passwordPart: Int = -1, passwordTotal: Int = 0, lastExport: String? = null): ImportNotice? {
    fun convOf(id: String) = s.exports.firstOrNull { it.id == id && id.isNotBlank() }?.conversationId ?: 0L
    val running = s.parts.filter { it.isRunning() }
    if (running.isNotEmpty()) {
        val current = running.firstOrNull { it.state == "reading" } ?: running.first()
        val export = current.exportId
        val group = if (export.isNotBlank()) s.parts.filter { it.exportId == export } else running
        val total = s.exports.firstOrNull { it.id == export && export.isNotBlank() }?.parts ?: 0
        val p = importProgress(group, total)
        val base = ImportNotice(ImportNoticeKind.Running, ImportNoticeTitle, p.label, ongoing = true, showProgress = true,
            fraction = p.fraction, exportId = export, conversationId = convOf(export), stop = true)
        return when {
            passwordPart >= 0 -> base.copy(kind = ImportNoticeKind.Password,
                text = "Google wants your password again (part ${passwordPart + 1}" + (if (passwordTotal > 0) " of $passwordTotal)" else ")"),
                opensBrowser = true)
            (s.metered && s.settings.wifiOnly) || running.all { it.state == "waiting" && it.error.contains("Wi-Fi") } ->
                base.copy(kind = ImportNoticeKind.WaitingWifi, text = "Waiting for Wi-Fi · ${p.label}", ongoing = false)
            s.batteryLow || running.all { it.state == "waiting" && it.error.contains("battery") } ->
                base.copy(kind = ImportNoticeKind.WaitingBattery, text = "Waiting for battery · ${p.label}", ongoing = false)
            else -> base
        }
    }
    // A download paused for a new sign-in ends its notification quietly: the Google Photos account
    // shows "needs sign-in" on the Accounts page instead (login-and-health.md).
    if (s.parts.any { it.state == "sign_in" && it.exportId == lastExport }) return null
    if (lastExport == null) return null
    // Folder and picked parts have no export: their run is not told apart from earlier ones, so only "Imported" shows.
    val group = if (lastExport.isNotBlank()) s.parts.filter { it.exportId == lastExport } else emptyList()
    group.firstOrNull { it.state == "failed" }?.let {
        val which = if (it.index >= 0) "Part ${it.index + 1}" else "A part"
        return ImportNotice(ImportNoticeKind.Failed, "Google Photos import stopped", "$which couldn't be read: ${it.error}", ongoing = false,
            exportId = lastExport, conversationId = convOf(lastExport))
    }
    // Stopped parts end the run without an "Imported".
    if (group.any { it.state == "queued" && it.error.isNotBlank() }) return null
    if (group.none { it.state == "done" } && lastExport.isNotBlank()) return null
    val st = s.stats
    return ImportNotice(ImportNoticeKind.Done,
        "Imported · ${groupThousands(st.photos.toLong())} photos · ${groupThousands(st.people.toLong())} people · " +
            "${groupThousands(st.places.toLong())} places",
        "Google Photos", ongoing = false, exportId = lastExport, conversationId = convOf(lastExport))
}
