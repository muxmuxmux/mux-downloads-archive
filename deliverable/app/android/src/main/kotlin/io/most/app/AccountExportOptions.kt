package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.PageControl
import io.most.shared.PageDateInput
import io.most.shared.PageSnapshot
import java.net.URI
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.util.Locale

internal fun exportPolicy(guide: AccountExportGuide): ExportBrowserPolicy = when (guide) {
    AccountExportGuide.LinkedIn -> ExportBrowserPolicy(
        setOf("www.linkedin.com", "linkedin.com"),
        "www.linkedin.com",
        Regex("/mypreferences/(?:[dm]/)?download-my-data/?"),
        "Account:",
    )
    AccountExportGuide.Facebook -> metaExportPolicy("facebook.com")
    AccountExportGuide.Instagram -> metaExportPolicy("instagram.com")
}

private fun metaExportPolicy(domain: String) = ExportBrowserPolicy(
    setOf(domain, "www.$domain", "m.$domain", "accountscenter.$domain"),
    "accountscenter.$domain",
    Regex("/info_and_permissions(?:/.*)?"),
    "Account:",
    inspectFacebookProfileChooser = domain == "facebook.com",
)

internal data class AccountExportOption(
    val control: PageControl,
    val requiredLines: Set<String>,
    val requiredControl: PageControl? = null,
    val requiredDates: List<PageDateInput> = emptyList(),
    val exactPage: Boolean = false,
)

internal data class MetaExportDateRange(val start: LocalDate, val end: LocalDate) {
    init { require(!end.isBefore(start)) }

    private val displayDate = DateTimeFormatter.ofPattern("MMM d, uuuu", Locale.US)
    val display: String get() = "${displayDate.format(start)} - ${displayDate.format(end)}"

    fun startValue(field: PageDateInput): String? = fieldValue(field, start)
    fun endValue(field: PageDateInput): String? = fieldValue(field, end)

    private fun fieldValue(field: PageDateInput, date: LocalDate): String? = when (field.type) {
        "date" -> date.toString()
        "text" -> if (field.value.isBlank() || runCatching {
                displayDate.format(LocalDate.parse(field.value, displayDate)) == field.value
            }.getOrDefault(false)) displayDate.format(date) else null
        else -> null
    }
}

internal sealed interface GuidedExportStep {
    data object SignIn : GuidedExportStep
    data class Review(val message: String, val canApproveAllInformation: Boolean = false) : GuidedExportStep
    data class AwaitArchive(val message: String, val ready: Boolean = false) : GuidedExportStep
    data class SetDates(
        val range: MetaExportDateRange,
        val start: PageDateInput,
        val end: PageDateInput,
        val requiredLines: Set<String>,
    ) : GuidedExportStep
    data class Click(
        val key: String,
        val label: String,
        val option: AccountExportOption,
        val submit: Boolean = false,
        val requireNoDialog: Boolean = false,
        val metaAllInformation: Boolean? = null,
    ) : GuidedExportStep
}

internal const val FACEBOOK_PROFILE_SELECTION_GUIDANCE = "Select the matching Facebook profile on the provider page."

private fun String.pageLine() = replace(Regex("[\\s\\u00a0]+"), " ").trim()

internal fun isMetaPermissionsPage(guide: AccountExportGuide, url: String): Boolean =
    guide != AccountExportGuide.LinkedIn && exportPolicy(guide).acceptsSetup(url) &&
        URI(url).path.orEmpty() in setOf("/info_and_permissions", "/info_and_permissions/")

/** This entry only opens the export form. The user still chooses which profile to export. */
internal fun metaExportEntry(guide: AccountExportGuide, page: PageSnapshot): AccountExportOption? {
    val heading = "Your information and permissions"
    if (page.dialogOpen || !isMetaPermissionsPage(guide, page.url) ||
        page.text.lineSequence().none { it.pageLine() == heading }) return null
    val control = page.controls.singleOrNull {
        !it.disabled && it.checked == null && it.role in setOf("button", "link") &&
            it.label.pageLine() == "Export your information"
    } ?: return null
    return AccountExportOption(control, setOf(heading))
}

/**
 * Accounts Center's profile chooser, with exactly one profile matching the linked account. Selecting
 * it is navigation only; it is safe even when the user opened the form, since no export is submitted.
 */
internal fun metaVerifiedProfileSelection(guide: AccountExportGuide, accountName: String, page: PageSnapshot): GuidedExportStep.Click? {
    if (guide == AccountExportGuide.LinkedIn || accountName.isBlank()) return null
    if (guide == AccountExportGuide.Facebook && page.facebookProfileChooser) {
        return facebookChooserSelection(accountName.pageLine(), page)
    }
    val lines = page.text.lineSequence().map { it.pageLine() }.toSet()
    if ("Choose a profile" !in lines || lines.any { it in setOf("Confirm your export", "Choose where to export", "Format", "Date range") }) return null
    return (metaGuidedExportStep(guide, accountName, page) as? GuidedExportStep.Click)
        ?.takeIf { it.key == "meta-profile" && !it.submit }
}

internal fun metaGuidedExportStep(
    guide: AccountExportGuide,
    accountName: String,
    page: PageSnapshot,
    allowAllInformation: Boolean = false,
    monthlyRange: MetaExportDateRange? = null,
): GuidedExportStep {
    if (!exportPolicy(guide).acceptsSetup(page.url)) return GuidedExportStep.SignIn
    val pageLines = page.text.lineSequence().map { it.pageLine() }.filter(String::isNotEmpty).toList()
    val lines = pageLines.toSet()
    val name = accountName.pageLine()
    if (guide == AccountExportGuide.Facebook && page.facebookProfileChooser) {
        return facebookChooserSelection(name, page)
            ?: GuidedExportStep.Review(FACEBOOK_PROFILE_SELECTION_GUIDANCE)
    }
    val receiptProfile = "$name (${guide.provider})"
    if (name.isNotEmpty() && lines.containsAll(setOf(
            "Export your information", "Requested", "Your information is being prepared for export.",
        )) && pageLines.count { it == receiptProfile } == 1 &&
        "Export to Device · Once · JSON" in pageLines.drop(pageLines.indexOf(receiptProfile) + 1).take(2)
    ) return GuidedExportStep.AwaitArchive(
        "Mux will wait for the export. Download it when it is ready, then choose the file or put it in your watched folder.",
    )

    if (monthlyRange != null && "Date range" in lines && "Confirm your export" !in lines) {
        return metaCustomDateStep(guide, name, page, lines, monthlyRange)
    }
    metaSavedOption(guide, name, page, lines)?.let {
        if (monthlyRange == null || "Format" in it.option.requiredLines) return it
    }
    if ("Format" in lines || "Date range" in lines) {
        accountExportOption(guide, accountName, page)?.let {
            return if ("Format" in it.requiredLines) GuidedExportStep.Click("meta-json", "Choosing JSON format", it)
            else if (monthlyRange == null) GuidedExportStep.Click("meta-date", "Choosing All time", it)
            else GuidedExportStep.Review("Choose the exact Custom range on the provider page.")
        }
    }
    if ("Confirm your export" in lines) return metaReviewStep(guide, name, page, pageLines, allowAllInformation, monthlyRange)
    if ("Choose a profile" in lines) {
        if (name.isEmpty()) return GuidedExportStep.Review("Confirm and select the intended profile on the provider page.")
        return metaNavigation(page, lines, "meta-profile", "Selecting the verified profile",
            setOf("Choose a profile", "Profiles"), setOf("$name ${guide.provider}", "$name • ${guide.provider}"))
            ?: GuidedExportStep.Review("Select the matching profile on the provider page.")
    }
    if ("Choose where to export" in lines) {
        return accountExportOption(guide, accountName, page)?.let {
            GuidedExportStep.Click("meta-device", "Choosing a device export", it)
        } ?: GuidedExportStep.Review("Verify the selected profile and choose Export to device on the provider page.")
    }
    return GuidedExportStep.Review(when {
        "Choose specific info to export" in lines && guide == AccountExportGuide.Instagram ->
            "Select Followers and following on the provider page."
        "Choose specific info to export" in lines -> "Select Friends on the provider page."
        "Format" in lines || "Date range" in lines -> "Review and save the selected option on the provider page."
        "Export your information" in lines && (page.dialogOpen || "Current activity" in lines || "Past activity" in lines) -> {
            val activity = when {
                "Current activity" in lines -> setOf("Current activity")
                "Past activity" in lines -> setOf("Past activity")
                else -> emptySet()
            }
            return metaNavigation(page, lines, "meta-create", "Opening the profile chooser",
                setOf("Export your information") + activity, setOf("Create export"))
                ?: GuidedExportStep.Review("Open Create export on the provider page.")
        }
        "Your information and permissions" in lines -> "Open Export your information on the provider page."
        else -> "Review your export options and submit on the provider page."
    })
}

/** Modern Facebook labels are scoped to the same visible row in the active dialog. */
private fun facebookChooserSelection(name: String, page: PageSnapshot): GuidedExportStep.Click? {
    if (name.isBlank() || !page.dialogOpen || !exportPolicy(AccountExportGuide.Facebook).acceptsSetup(page.url)) return null
    val wanted = listOf(name, AccountExportGuide.Facebook.provider)
    val choice = page.controls.singleOrNull { it.profileChoice == wanted } ?: return null
    if (choice.disabled || choice.checked != null || choice.role !in setOf("button", "link")) return null
    return GuidedExportStep.Click("meta-profile", "Selecting the verified profile", AccountExportOption(choice, emptySet()))
}

private fun metaCustomDateStep(
    guide: AccountExportGuide,
    name: String,
    page: PageSnapshot,
    lines: Set<String>,
    range: MetaExportDateRange,
): GuidedExportStep {
    val profile = "$name • ${guide.provider}"
    val context = setOf("Date range", profile)
    val review = GuidedExportStep.Review("Set the exact Custom start and end dates on the provider page.")
    if (name.isEmpty() || profile !in lines) return review
    if ("Start date" in lines || "End date" in lines || page.dateInputs.isNotEmpty()) {
        return metaCustomDateEditor(page, lines, context, range)
    }
    if (!lines.containsAll(setOf("Last week", "Last month", "All time"))) return review
    val custom = page.controls.singleOrNull {
        val label = it.label.pageLine()
        it.role == "radio" && !it.disabled && (label == "Custom" ||
            Regex("Custom [A-Z][a-z]{2} \\d{1,2}, \\d{4} - [A-Z][a-z]{2} \\d{1,2}, \\d{4}").matches(label))
    } ?: return review
    if (custom.checked == false) return GuidedExportStep.Click("meta-custom-date", "Choosing Custom",
        AccountExportOption(custom, context))
    if (custom.checked != true) return review
    val ordered = page.text.lineSequence().map { it.pageLine() }.filter(String::isNotEmpty).toList()
    val exactSummary = custom.label.pageLine() == "Custom ${range.display}" ||
        ordered.zipWithNext().count { it == ("Custom" to range.display) } == 1
    if (!exactSummary) {
        val edit = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.pageLine() == "Edit" }
            ?: return review
        return GuidedExportStep.Click("meta-edit-custom-date", "Opening the Custom date editor",
            AccountExportOption(edit, context + "Edit", requiredControl = custom))
    }
    val save = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.pageLine() == "Save" }
        ?: return review
    return GuidedExportStep.Click("meta-save-custom-date", "Saving the verified date range",
        AccountExportOption(save, context + "Save", requiredControl = custom, exactPage = true))
}

private fun metaCustomDateEditor(
    page: PageSnapshot,
    lines: Set<String>,
    context: Set<String>,
    range: MetaExportDateRange,
): GuidedExportStep {
    val editorContext = context + setOf("Start date", "End date")
    val review = GuidedExportStep.Review("Set the exact Custom start and end dates on the provider page.")
    if (!lines.containsAll(editorContext)) return review
    val start = page.dateInputs.singleOrNull { it.label == "Start date" } ?: return review
    val end = page.dateInputs.singleOrNull { it.label == "End date" } ?: return review
    if (start.i == end.i) return review
    val expectedStart = range.startValue(start) ?: return review
    val expectedEnd = range.endValue(end) ?: return review
    if (start.value != expectedStart || end.value != expectedEnd) {
        return GuidedExportStep.SetDates(range, start, end, editorContext)
    }
    val save = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.pageLine() == "Save" }
        ?: return review
    return GuidedExportStep.Click("meta-save-date-editor", "Saving the verified start and end dates",
        AccountExportOption(save, editorContext + "Save", requiredDates = listOf(start, end)))
}

private fun metaSavedOption(guide: AccountExportGuide, name: String, page: PageSnapshot, lines: Set<String>): GuidedExportStep.Click? {
    if (name.isEmpty()) return null
    val heading = listOf("Format", "Date range").singleOrNull { it in lines } ?: return null
    val profile = "$name • ${guide.provider}"
    if (profile !in lines) return null
    val labels = if (heading == "Format") metaJsonLabels else metaAllTimeLabels
    val selection = page.controls.singleOrNull {
        it.role == "radio" && !it.disabled && it.checked == true && it.label.pageLine() in labels
    } ?: return null
    val save = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.pageLine() == "Save" }
        ?: return null
    val key = if (heading == "Format") "meta-save-json" else "meta-save-date"
    val option = AccountExportOption(save, setOf(heading, profile, "Save"), requiredControl = selection)
    return GuidedExportStep.Click(key, "Saving the selected option", option)
}

private fun metaReviewStep(
    guide: AccountExportGuide,
    name: String,
    page: PageSnapshot,
    lines: List<String>,
    allowAllInformation: Boolean,
    monthlyRange: MetaExportDateRange?,
): GuidedExportStep {
    val adjacent = lines.zipWithNext()
    val profile = name to guide.provider
    val destination = "Export to Device · Once"
    if (name.isEmpty() || adjacent.count { it == profile } != 1 || destination !in lines) {
        return GuidedExportStep.Review("Verify the profile and device destination on the provider page.")
    }
    fun value(label: String): String? = adjacent.singleOrNull { it.first == label }?.second
    val format = value("Format")
    val range = value("Date range")
    val category = value("Customize information")
    val required = setOf("Confirm your export", name, guide.provider, destination)
    if (format == "HTML") return metaNavigation(page, lines.toSet(), "meta-open-format", "Opening Format",
        required + setOf("Format", format), setOf("Format", "Format HTML"))
        ?: GuidedExportStep.Review("Open Format and select JSON on the provider page.")
    if (format != "JSON") return GuidedExportStep.Review("Confirm JSON format on the provider page.")
    val intendedRange = monthlyRange?.display ?: "All time"
    if (range != intendedRange && range in setOf("Last year", "All time")) {
        return metaNavigation(page, lines.toSet(), "meta-open-date", "Opening Date range",
            required + setOf("Date range", requireNotNull(range)), setOf("Date range", "Date range $range"))
            ?: GuidedExportStep.Review("Open Date range and choose the intended date range on the provider page.")
    }
    val rangeEvidence = when {
        range == intendedRange -> setOf(range)
        monthlyRange != null && range == "Custom $intendedRange" -> setOf(range)
        monthlyRange != null && range == "Custom" &&
            lines.windowed(3).count { it == listOf("Date range", "Custom", intendedRange) } == 1 ->
            setOf(range, intendedRange)
        else -> return GuidedExportStep.Review("Confirm the intended date range on the provider page.")
    }
    val expected = if (guide == AccountExportGuide.Instagram) "Followers and following" else "Friends"
    val all = if (guide == AccountExportGuide.Instagram) "All available information" else "All available information excluding data logs"
    if (category == all && !allowAllInformation) {
        return GuidedExportStep.Review("Choose $expected or approve all available information.", canApproveAllInformation = true)
    }
    if (monthlyRange != null && category != (if (allowAllInformation) all else expected)) {
        return GuidedExportStep.Review("Confirm the original export information for this recurring request.")
    }
    if (category != expected && category != all) {
        return GuidedExportStep.Review("Confirm the information to export on the provider page.")
    }
    val submit = page.controls.singleOrNull { it.role == "button" && !it.disabled && it.label.pageLine() == "Start export" }
        ?: return GuidedExportStep.Review("Review and start the export on the provider page.")
    val evidence = required + rangeEvidence + setOf("Format", format, "Date range", "Customize information", requireNotNull(category))
    return GuidedExportStep.Click("meta-submit", "Starting the export", AccountExportOption(submit, evidence),
        submit = true, metaAllInformation = category == all)
}

private fun metaNavigation(
    page: PageSnapshot,
    lines: Set<String>,
    key: String,
    label: String,
    requiredLines: Set<String>,
    labels: Set<String>,
): GuidedExportStep.Click? {
    if (!lines.containsAll(requiredLines)) return null
    val option = page.controls.singleOrNull {
        !it.disabled && it.checked == null && it.role in setOf("button", "link") && it.label.pageLine() in labels
    } ?: return null
    return GuidedExportStep.Click(key, label, AccountExportOption(option, requiredLines))
}

private val metaJsonLabels = setOf("JSON", "JSON This format allows you to import your data into another site or app.")
private val metaAllTimeLabels = setOf("All time", "All time May take longer to export")

/** One reversible option on the page the user is reviewing. Submit and Save are never candidates. */
internal fun accountExportOption(guide: AccountExportGuide, accountName: String, page: PageSnapshot): AccountExportOption? {
    if (!exportPolicy(guide).acceptsSetup(page.url)) return null
    val lines = page.text.lineSequence().map { it.pageLine() }.toSet()
    val context: Set<String>
    val labels: Set<String>
    val role: String
    if (guide == AccountExportGuide.LinkedIn) {
        context = setOf("Download your data", "Request archive")
        labels = setOf("Download larger data archive")
        role = "radio"
    } else {
        val name = accountName.pageLine()
        if (name.isEmpty()) return null
        val profile = "$name • ${guide.provider}"
        val heading = listOf("Choose where to export", "Format", "Date range").singleOrNull { it in lines } ?: return null
        context = setOf(profile, heading)
        role = if (heading == "Choose where to export") "button" else "radio"
        labels = when (heading) {
            "Choose where to export" -> setOf("Export to device")
            "Format" -> metaJsonLabels
            else -> metaAllTimeLabels
        }
    }
    if (!lines.containsAll(context)) return null
    val control = page.controls.singleOrNull { !it.disabled && it.role == role && it.label.pageLine() in labels }
        ?: return null
    if (role == "radio" && control.checked != false) return null
    return AccountExportOption(control, context)
}
