package io.most.shared

import kotlinx.serialization.Serializable

// Setup's automation of Takeout's export page (google-photos.md "Setup"): after the user signs in
// and confirms the account, most fills in the export's settings and creates it, with each step
// ticked in the panel. The page is read as its accessible controls (role, label, state), never by
// CSS class; every click is verified by reading the page again. When a control is missing or a
// click does not take, the automation stops and the panel shows what is left to do by hand. The
// labels below are Takeout's English wording and are [unverified] against the live page.

/** One control of the page, as the browser's snapshot script reports it. */
@Serializable
data class PageControl(
    /** Its index in the snapshot, which the click script uses. */
    val i: Int,
    /** "button", "checkbox", "radio", "option", "combobox", "link", … */
    val role: String,
    /** Its accessible name: aria-label, the label it is labelled by, else its text. */
    val label: String,
    /** Checked or selected, when the control has that state. */
    val checked: Boolean? = null,
    val disabled: Boolean = false,
    /** The visible name and provider subtitle inside an identified Facebook export chooser. */
    val profileChoice: List<String>? = null,
)

/** One visible editable account export date field and its current value. */
@Serializable
data class PageDateInput(val i: Int, val label: String, val value: String, val type: String = "date")

/** What the snapshot script reports: the controls, and the page's visible text. */
@Serializable
data class PageSnapshot(
    val controls: List<PageControl> = emptyList(),
    val text: String = "",
    val url: String = "",
    val account: String = "",
    val dialogOpen: Boolean = false,
    val dateInputs: List<PageDateInput> = emptyList(),
    val facebookProfileChooser: Boolean = false,
)

/** Setup's tasks on the page, in order. */
enum class SetupTask(val title: String) {
    DeselectAll("Deselect all"),
    SelectPhotos("Select Google Photos, all albums"),
    NextStep("Next step"),
    Destination("Send download link via email"),
    Frequency("Export every month for 1 year"),
    Incremental("Only new and updated items"),
    FileType("File type .zip"),
    FileSize("Size 50 GB"),
    Create("Create export"),
}

/** The next move of the automation. */
sealed class SetupMove {
    /** Click control [control] for [task]; the next snapshot checks it took. */
    data class Click(val task: SetupTask, val control: Int) : SetupMove()
    /** [task] is done on the page. [note] says how, when it differs from the plan. */
    data class Done(val task: SetupTask, val note: String = "") : SetupMove()
    /** [task] can't be found or verified: stop, and leave the rest to the user. */
    data class Stuck(val task: SetupTask, val reason: String) : SetupMove()
}

private fun PageControl.named(vararg words: String): Boolean = words.all { label.contains(it, ignoreCase = true) }

private fun PageSnapshot.find(role: Set<String>, vararg words: String): PageControl? =
    controls.singleOrNull { it.role in role && !it.disabled && it.named(*words) }

private val clickable = setOf("button", "link")
private val choice = setOf("radio", "option", "checkbox", "menuitemradio")
private val product = setOf("checkbox")

/** Whether a product checkbox is Google Photos. */
private fun PageControl.isPhotos(): Boolean = named("Google Photos")

/**
 * The move for [task] on [page]. A task is done when the page shows its effect; otherwise the
 * control that does it is clicked, unless [tries] clicks already failed to.
 */
fun planSetup(task: SetupTask, page: PageSnapshot, tries: Int = 0): SetupMove {
    fun stuckOr(click: PageControl?, why: String): SetupMove =
        when {
            click == null -> SetupMove.Stuck(task, why)
            tries >= 2 -> SetupMove.Stuck(task, "Clicking “${click.label}” didn't take")
            else -> SetupMove.Click(task, click.i)
        }
    val products = page.controls.filter { it.role in product && it.checked != null }
    return when (task) {
        SetupTask.DeselectAll -> {
            val photos = products.singleOrNull { it.isPhotos() }
            when {
                products.size < 2 || photos == null -> SetupMove.Stuck(task, "The list of Google products wasn't found")
                products.none { it.checked == true } -> SetupMove.Done(task)
                else -> stuckOr(page.find(clickable, "Deselect all"), "“Deselect all” wasn't found")
            }
        }
        SetupTask.SelectPhotos -> {
            val photos = products.singleOrNull { it.isPhotos() }
            when {
                photos == null -> SetupMove.Stuck(task, "Google Photos wasn't found in the list")
                products.any { it.checked == true && !it.isPhotos() } -> SetupMove.Stuck(task, "Other products are still selected")
                photos.checked == true && page.text.contains("All photo albums included", ignoreCase = true) -> SetupMove.Done(task)
                photos.checked == true -> SetupMove.Stuck(task, "“All photo albums included” wasn't shown")
                else -> stuckOr(photos, "Google Photos wasn't found in the list")
            }
        }
        SetupTask.NextStep ->
            if (page.find(clickable, "Create export") != null || page.find(choice + setOf("combobox"), "every") != null) SetupMove.Done(task)
            else stuckOr(page.find(clickable, "Next step"), "“Next step” wasn't found")
        SetupTask.Destination -> {
            val email = page.controls.singleOrNull { !it.disabled && it.named("Send download link via email") }
            when {
                email == null -> SetupMove.Stuck(task, "The destination “Send download link via email” wasn't found")
                email.checked == true || email.role == "combobox" && email.checked == null -> SetupMove.Done(task)
                else -> stuckOr(email, "")
            }
        }
        SetupTask.Frequency -> {
            val monthly = page.find(choice, "every month", "1 year")
            val twoMonths = page.find(choice, "every 2 months", "1 year")
            when {
                monthly?.checked == true -> SetupMove.Done(task)
                monthly != null -> stuckOr(monthly, "")
                twoMonths?.checked == true -> SetupMove.Done(task, "Monthly isn't offered; every 2 months for 1 year instead")
                twoMonths != null -> stuckOr(twoMonths, "")
                else -> SetupMove.Stuck(task, "The frequency choices weren't found")
            }
        }
        SetupTask.Incremental -> {
            val only = page.find(choice, "Only new and updated items")
            when {
                only == null -> SetupMove.Stuck(task, "“Only new and updated items” wasn't found")
                only.checked == true -> SetupMove.Done(task)
                else -> stuckOr(only, "")
            }
        }
        SetupTask.FileType -> pickFromList(task, page, tries, field = "File type", value = ".zip")
        SetupTask.FileSize -> pickFromList(task, page, tries, field = "size", value = "50 GB")
        SetupTask.Create ->
            if (tries > 0 && page.find(clickable, "Create export") == null &&
                listOf("Export progress", "export is being created", "Cancel export", "We're creating").any { page.text.contains(it, ignoreCase = true) }
            ) SetupMove.Done(task)
            else if (tries > 0) SetupMove.Stuck(task, "The export request hasn't been confirmed")
            else {
                val settings = listOf(SetupTask.Destination, SetupTask.Frequency, SetupTask.Incremental, SetupTask.FileType, SetupTask.FileSize)
                val create = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.equals("Create export", ignoreCase = true) }
                if (settings.any { planSetup(it, page) !is SetupMove.Done }) SetupMove.Stuck(task, "The export settings changed before submission")
                else stuckOr(create, "“Create export” wasn't found")
            }
    }
}

/**
 * A drop-down: done when the list's control shows [value]; else its option [value] is clicked when
 * the list is open, else the list is opened.
 */
private fun pickFromList(task: SetupTask, page: PageSnapshot, tries: Int, field: String, value: String): SetupMove {
    val list = page.controls.firstOrNull { it.role in setOf("combobox", "listbox", "button") && it.named(field) }
        ?: page.controls.firstOrNull { it.role == "combobox" && (if (value == ".zip") it.named(".tgz") || it.named(".zip") else it.named("GB")) }
    val option = page.controls.firstOrNull { it.role == "option" && it.label.trim().equals(value, ignoreCase = true) }
    return when {
        list != null && list.named(value) && option?.checked != false -> SetupMove.Done(task)
        option?.checked == true && list == null -> SetupMove.Done(task)
        tries >= 3 -> SetupMove.Stuck(task, "$field couldn't be set to $value")
        option != null -> SetupMove.Click(task, option.i)
        list != null -> SetupMove.Click(task, list.i)
        else -> SetupMove.Stuck(task, "$field wasn't found")
    }
}

/** Where Setup is (google-photos.md "Setup"). */
enum class SetupPhase { SignIn, Confirm, Automating, Stuck, Created, Manual }

/** What the Setup panel knows. */
data class SetupPanelInput(
    val phase: SetupPhase = SetupPhase.SignIn,
    val account: String = "",
    /** The tasks done so far, with any note. */
    val done: Map<SetupTask, String> = emptyMap(),
    /** The task being done, or the one that stopped the automation. */
    val current: SetupTask? = null,
    val stuckReason: String = "",
)

/** The Setup panel's steps: Sign in → Confirm account → Choosing Google Photos → Settings → Creating export → Done. */
fun setupPanel(i: SetupPanelInput): List<PanelStep> {
    val choosing = listOf(SetupTask.DeselectAll, SetupTask.SelectPhotos, SetupTask.NextStep)
    val settings = listOf(SetupTask.Destination, SetupTask.Frequency, SetupTask.Incremental, SetupTask.FileType, SetupTask.FileSize)
    val started = i.phase == SetupPhase.Automating || i.phase == SetupPhase.Stuck || i.phase == SetupPhase.Created
    fun group(title: String, tasks: List<SetupTask>, detail: String): PanelStep = when {
        i.phase == SetupPhase.Created || tasks.all { it in i.done } -> PanelStep(title, StepState.Done,
            tasks.mapNotNull { i.done[it]?.takeIf { n -> n.isNotBlank() } }.joinToString("\n"))
        i.phase == SetupPhase.Stuck && i.current in tasks -> PanelStep(title, StepState.Attention, i.stuckReason)
        started && (i.current in tasks || tasks.any { it in i.done }) -> PanelStep(title, StepState.Active, detail)
        else -> PanelStep(title, StepState.Todo)
    }
    val signedIn = i.phase != SetupPhase.SignIn
    return listOf(
        PanelStep("Sign in to Google", if (signedIn) StepState.Done else StepState.Active,
            if (signedIn) "" else "Pick the Google account that holds your photos"),
        when {
            !signedIn -> PanelStep("Confirm the account", StepState.Todo)
            i.phase == SetupPhase.Confirm -> PanelStep("Confirm the account", StepState.Active,
                i.account.ifBlank { "The Google account signed in here" } + "\n" + TakeoutSignInNote)
            else -> PanelStep("Confirm the account", StepState.Done, i.account)
        },
        group("Choosing Google Photos", choosing, "Only Google Photos, all albums"),
        group("Settings", settings, "Monthly, new and updated only, .zip, 50 GB"),
        when {
            i.phase == SetupPhase.Created -> PanelStep("Creating export", StepState.Done)
            i.phase == SetupPhase.Stuck && i.current == SetupTask.Create -> PanelStep("Creating export", StepState.Attention, i.stuckReason)
            i.current == SetupTask.Create -> PanelStep("Creating export", StepState.Active)
            else -> PanelStep("Creating export", StepState.Todo)
        },
        if (i.phase == SetupPhase.Created) PanelStep("Done", StepState.Done, SetupDoneText) else PanelStep("Done", StepState.Todo),
    )
}

const val SetupDoneText = "Export requested. Google will email you when it's ready, and mux will download it automatically. " +
    "The first export can take hours to days."

const val SetupAutomatingText = "mux is filling in the export settings for you."

/** The steps left by hand once the automation stopped at [from]: the guide's lines from there on. */
fun setupStepsLeft(from: SetupTask?): List<String> {
    val start = when (from) {
        null, SetupTask.DeselectAll -> 0
        SetupTask.SelectPhotos -> 1
        SetupTask.NextStep -> 2
        SetupTask.Destination -> 3
        SetupTask.Frequency -> 4
        SetupTask.Incremental -> 5
        SetupTask.FileType, SetupTask.FileSize -> 6
        SetupTask.Create -> 7
    }
    return TakeoutSetupSteps.drop(start)
}
