package io.most.app

internal data class BackupDocumentId(val authority: String, val tree: String, val document: String)

internal enum class BackupDocumentPresence { Present, ConfirmedMissing, Unknown }

internal fun isNewBackupDestination(
    candidate: BackupDocumentId,
    folder: BackupDocumentId,
    existing: Set<BackupDocumentId>,
    tracked: Set<BackupDocumentId>,
    requestedName: String,
    actualName: String?,
): Boolean = candidate.authority == folder.authority && candidate.tree == folder.tree &&
    candidate.document != folder.document && candidate !in existing && candidate !in tracked &&
    requestedName == actualName

internal fun removeUnwrittenBackup(
    attemptedWrite: Boolean,
    confirmCreated: () -> Boolean,
    readFirstByte: () -> Int,
    delete: () -> Boolean,
    confirmMissing: () -> Boolean,
): Boolean = !attemptedWrite && runCatching {
    confirmCreated() && readFirstByte() == -1 && delete() && confirmMissing()
}.getOrDefault(false)

internal fun reconcileMissingCopies(
    tracked: List<VerifiedBackup>,
    completeListing: Set<BackupDocumentId>?,
    identity: (VerifiedBackup) -> BackupDocumentId?,
    presence: (VerifiedBackup) -> BackupDocumentPresence,
): List<VerifiedBackup> {
    if (completeListing == null) return tracked
    return tracked.filterNot { copy ->
        val id = identity(copy)
        id != null && id !in completeListing && presence(copy) == BackupDocumentPresence.ConfirmedMissing
    }
}

/** Explicit local recovery can forget only absent direct children that still fail verification. */
internal fun forgettableBackupCopies(
    tracked: List<VerifiedBackup>,
    completeListing: Set<BackupDocumentId>?,
    identity: (VerifiedBackup) -> BackupDocumentId?,
    verify: (VerifiedBackup) -> Boolean,
): Set<VerifiedBackup> {
    if (completeListing == null) return emptySet()
    return tracked.filterTo(mutableSetOf()) { copy ->
        val id = identity(copy)
        id != null && id !in completeListing && !verify(copy)
    }
}

internal enum class FolderListingFailure { Loading, Denied, Unconfirmed }

internal suspend fun <T> retryFolderLoading(
    isLoading: (Exception) -> Boolean,
    query: suspend () -> T,
    wait: suspend (Long) -> Unit = { kotlinx.coroutines.delay(it) },
): T {
    for (delayMs in listOf(250L, 500L, 1000L, 2000L)) {
        try {
            return query()
        } catch (failure: Exception) {
            if (!isLoading(failure)) throw failure
        }
        wait(delayMs)
    }
    return query()
}
