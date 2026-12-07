package io.most.shared

import kotlinx.serialization.Serializable

@Serializable
internal data class ProviderArchiveEntry(
    val key: String,
    val state: String = "",
    val requested: String? = null,
    val ready: String? = null,
    val expires: String? = null,
    val rangeStart: String? = null,
    val rangeEnd: String? = null,
    val importedAt: Long = 0,
    val people: Int = 0,
    val messages: Int = 0,
    val invitations: Int = 0,
    val partCount: Int = 0,
    val completedParts: Int = 0,
)

internal enum class ProviderImportAction { SignIn, ConfirmPassword, Check, ImportReady, Request, Retry }

internal fun providerImportAction(status: FileImportStatus, history: List<ProviderArchiveEntry>?): ProviderImportAction {
    if (status.exportIssue == "reauth_required") return ProviderImportAction.ConfirmPassword
    if (status.exportIssue == "sign_in") return ProviderImportAction.SignIn
    // A superseded attempt keeps its evidence in history but is never outstanding work.
    val outstanding = history.orEmpty().filter { it.importedAt == 0L && it.state != "superseded" }
    if (outstanding.any { it.state == "ready" || it.state == "partial" }) {
        return if (status.exportIssue == "error") ProviderImportAction.Retry else ProviderImportAction.ImportReady
    }
    if (status.exportIssue == "error") return ProviderImportAction.Retry
    if (history != null && status.at == 0L && status.exportState.isBlank() && status.exportDetail.isBlank() && history.isEmpty()) {
        return ProviderImportAction.SignIn
    }
    if (outstanding.isNotEmpty() && outstanding.all { it.state in setOf("expired", "unavailable") }) {
        return ProviderImportAction.Request
    }
    return ProviderImportAction.Check
}

internal fun providerArchiveLabel(entry: ProviderArchiveEntry, status: FileImportStatus): String = when {
    entry.importedAt > 0L && entry.state in setOf("unavailable", "expired") -> "Imported · Download unavailable"
    entry.importedAt > 0L -> "Imported"
    entry.state == "partial" && entry.partCount > 0 ->
        "Partial · ${entry.completedParts.coerceIn(0, entry.partCount)} of ${entry.partCount} files verified"
    entry.key.isNotBlank() && entry.key == status.exportArchiveKey && entry.state == "ready" -> when {
        status.exportIssue == "reauth_required" && status.exportDetail == "checkpoint" -> "Ready · Waiting for provider verification"
        status.exportIssue == "reauth_required" -> "Ready · Waiting for password confirmation"
        status.exportDetail == "reading" -> "Importing…"
        else -> "Ready"
    }
    entry.state == "ready" -> "Ready"
    entry.state == "pending" -> "Pending"
    entry.state == "expired" -> "Expired"
    entry.state == "superseded" -> "Not imported · Replaced by a later attempt"
    else -> "Unavailable"
}

fun providerImportProblem(detail: String): String = when (detail) {
    "page" -> "Couldn’t verify the provider’s export page"
    "link" -> "Mux didn’t receive a verified download link"
    "link_timeout" -> "The provider didn’t start the archive download"
    "link_origin" -> "The download destination couldn’t be verified"
    "link_response" -> "The provider returned a page instead of an archive"
    "download" -> "The download didn’t finish"
    "provider_error" -> "The provider’s server failed to send this archive. Try again later. If it keeps failing, request a new export from the export list."
    "collection" -> "The archive files no longer match this import. Earlier imported data is kept."
    "instagram_archive_sign_in" -> "Sign in to Instagram again on the provider page to import this archive"
    "instagram_archive_html" -> "Instagram returned a webpage instead of the archive"
    "ranges" -> "The provider couldn’t supply the requested parts of this archive"
    "archive" -> "Couldn’t read the downloaded archive"
    "archive_html" -> "This export is in HTML format. Request a new export in JSON format."
    "archive_no_data" -> "The archive doesn’t contain the lists Mux imports. Request a new export that includes them."
    "archive_not_zip" -> "The provider sent a file that isn’t a ZIP archive. Try again."
    "archive_format" -> "The provider changed this archive’s format, so Mux couldn’t read it. Earlier imported data is kept."
    "archive_too_large" -> "A list in this archive is too large to import"
    "stalled" -> "The download stopped making progress. Try again."
    "save" -> "Couldn’t save the imported data. Try again."
    "unexpected" -> "The import stopped unexpectedly. Try again."
    "storage" -> "Couldn’t save the import. Check available storage."
    "expired" -> "The provider’s download expired"
    "unavailable" -> "The provider’s download is no longer available"
    "account", "sign_in" -> "Sign in with the same provider account as this Mux connection"
    "confirmation" -> "The provider hasn’t confirmed the download yet"
    else -> "Export import needs attention"
}
