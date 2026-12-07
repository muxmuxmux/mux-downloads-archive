package io.most.app

import java.net.URI

/** Classify only the observed archive fetch, never a provider's unrelated subresources. */
internal fun linkedInArchiveHttpIssue(url: String, status: Int): String? = runCatching {
    val uri = URI(url)
    if (status in 500..599 && uri.scheme == "https" && uri.host == "www.linkedin.com" &&
        uri.port in setOf(-1, 443) && uri.rawUserInfo == null && uri.rawFragment == null &&
        uri.path in setOf("/mysettings-api/settingsApiArchivedMemberDataDownload/",
            "/mysettings-api/settingsApiArchivedMemberDataDownload")) "provider_error" else null
}.getOrNull()
