package io.most.app

import io.most.shared.AccountExportGuide
import io.most.shared.PageControl
import io.most.shared.PageSnapshot
import java.security.MessageDigest
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.time.format.ResolverStyle
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlinx.serialization.json.JsonPrimitive

internal sealed interface LinkedInArchiveAction {
    data class Ready(
        val requestTime: String,
        val partial: Boolean,
        val archiveKey: String?,
        val control: PageControl,
    ) : LinkedInArchiveAction
    data object Pending : LinkedInArchiveAction
    data class RequestNew(val requestTime: String, val control: PageControl, val archiveKey: String? = null) : LinkedInArchiveAction
    data object Unverified : LinkedInArchiveAction
}

private val linkedInReadySummary = Regex(
    """Your request that was made at\s+([\s\S]+?)\s+is now available for download\.\s+""" +
        """By clicking the button below you will begin downloading the following items:""",
)
private val linkedInRequestTime = DateTimeFormatter
    .ofPattern("MMMM d, uuuu 'at' h:mm a", Locale.US)
    .withResolverStyle(ResolverStyle.STRICT)
internal val linkedInExportHeadings = setOf("Download my data", "Download your data", "Export your data")
internal val linkedInLargerArchiveLabels = setOf(
    "Download larger data archive",
    "Download larger data archive, including connections, verifications, contacts, account history, " +
        "and information we infer about you based on your profile and activity.",
)
private val linkedInPendingLabels = setOf("Request pending", "Request in progress")
private val linkedInArchiveRoles = setOf("button", "link")
private val linkedInCategory = Regex("""[A-Za-z][A-Za-z &’'-]{0,63}""")
private val importedLinkedInSections = setOf("Connections", "Messages", "Invitations")

private fun String.linkedInLine() = replace(Regex("[\\s\\u00a0]+"), " ").trim()

internal fun hasLinkedInExportHeading(lines: Set<String>) = lines.any { it in linkedInExportHeadings }

internal fun linkedInArchiveKey(value: String): String =
    MessageDigest.getInstance("SHA-256").digest(value.toByteArray()).joinToString("") { "%02x".format(it) }

internal fun linkedInLargerArchiveSelection(page: PageSnapshot): AccountExportOption? =
    linkedInRequestForm(page)?.let { (context, larger, _) ->
        if (larger.checked == false) AccountExportOption(larger, context) else null
    }

internal fun linkedInRequestOption(page: PageSnapshot): AccountExportOption? =
    linkedInRequestForm(page)?.let { (context, larger, request) ->
        if (larger.checked == true && !request.disabled) AccountExportOption(request, context, requiredControl = larger) else null
    }

/** Recheck the dated summary and categories, not only the control, when applying an archive action. */
internal fun linkedInExactPageClickScript(
    page: PageSnapshot,
    control: PageControl,
    allowSubmit: Boolean,
    requiredControl: PageControl? = null,
): String {
    val click = ExportBrowser.clickScript(
        exportPolicy(AccountExportGuide.LinkedIn), page, control, allowSubmit = allowSubmit,
        requireNoDialog = true, requiredControl = requiredControl,
    )
    val expected = JsonPrimitive(page.text)
    return "(function(){if((document.body?document.body.innerText:'').slice(0,20000)!==" +
        expected + ")return false;return " + click + ";})()"
}

private fun linkedInRequestForm(page: PageSnapshot): Triple<Set<String>, PageControl, PageControl>? {
    if (!exportPolicy(AccountExportGuide.LinkedIn).acceptsSetup(page.url)) return null
    val lines = page.text.lineSequence().map { it.linkedInLine() }.toSet()
    val heading = lines.singleOrNull { it in linkedInExportHeadings } ?: return null
    if ("Request archive" !in lines || lines.any { it in linkedInPendingLabels }) return null
    if (linkedInReadySummary.containsMatchIn(lines.joinToString(" "))) return null
    if (page.controls.any { it.label.linkedInLine() in linkedInPendingLabels + setOf("Download archive", "Request new archive") }) return null
    val larger = page.controls.singleOrNull {
        it.role == "radio" && !it.disabled && it.label.linkedInLine() in linkedInLargerArchiveLabels
    } ?: return null
    val request = page.controls.singleOrNull {
        it.role == "button" && it.label.linkedInLine() == "Request archive"
    } ?: return null
    return Triple(setOf(heading, "Request archive"), larger, request)
}

/** Inspect the provider's latest ready archive before suggesting anything that could replace it. */
internal fun linkedInArchiveAction(page: PageSnapshot, now: Instant): LinkedInArchiveAction {
    if (!exportPolicy(AccountExportGuide.LinkedIn).acceptsSetup(page.url)) return LinkedInArchiveAction.Unverified
    val lines = page.text.lineSequence().map { it.linkedInLine() }.filter(String::isNotEmpty).toList()
    if (!hasLinkedInExportHeading(lines.toSet())) return LinkedInArchiveAction.Unverified

    val actions = page.controls.filter { it.role in linkedInArchiveRoles }
    if (actions.any { it.label.linkedInLine() in linkedInPendingLabels } || lines.any { it in linkedInPendingLabels }) {
        return LinkedInArchiveAction.Pending
    }
    val download = actions.singleOrNull { !it.disabled && it.label.linkedInLine() == "Download archive" }
        ?: return LinkedInArchiveAction.Unverified
    val body = lines.joinToString("\n")
    val summary = linkedInReadySummary.findAll(body).singleOrNull() ?: return LinkedInArchiveAction.Unverified
    val displayedTime = summary.groupValues[1].linkedInLine()
    val requested = runCatching { LocalDateTime.parse(displayedTime, linkedInRequestTime) }.getOrNull()
    val sections = body.substring(summary.range.last + 1)
        .substringBefore(download.label.linkedInLine(), "")
        .split(',', '\n')
        .map { it.trim().trimStart('•', '◦', '-').trim().removeSuffix(".") }
        .filter(String::isNotEmpty)
    val verifiedSections = sections.takeIf { parts ->
        parts.all(linkedInCategory::matches) && parts.distinct().size == parts.size &&
            // Concatenated list-items without punctuation do not reliably describe coverage.
            (parts.size > 1 || parts.singleOrNull() in importedLinkedInSections)
    }?.toSet().orEmpty()
    val partial = verifiedSections.isNotEmpty() &&
        (!verifiedSections.contains("Connections") || !verifiedSections.contains("Messages"))
    val archiveKey = requested?.takeIf {
        verifiedSections.any { it in importedLinkedInSections }
    }?.let {
        linkedInArchiveKey((listOf("linkedin-export", it.toString()) + verifiedSections.sorted()).joinToString("\n"))
    }
    // LinkedIn gives a 72-hour window from the request, but the page does not name a time zone.
    // Compare against the latest possible instant to avoid replacing a still-current request.
    val definitelyExpired = requested?.atOffset(ZoneOffset.ofHours(-12))?.toInstant()
        ?.plus(72, ChronoUnit.HOURS)?.isBefore(now) == true
    if (definitelyExpired) {
        val request = actions.singleOrNull { !it.disabled && it.label.linkedInLine() == "Request new archive" }
        if (request != null) return LinkedInArchiveAction.RequestNew(displayedTime, request, archiveKey)
        return LinkedInArchiveAction.Unverified
    }
    return LinkedInArchiveAction.Ready(displayedTime, partial, archiveKey, download)
}
