package io.most.app

import kotlinx.serialization.Serializable

@Serializable
internal data class VerifiedBackup(val document: String, val digest: String, val bytes: Long)

internal const val DefaultBackupRetention = 2
internal const val BackupIntervalMillis = 7L * 24 * 60 * 60 * 1000
internal const val BackupFlexMillis = 12L * 60 * 60 * 1000

internal fun needsWeeklyBackupRegistration(
    scheduleId: String,
    registeredScheduleId: String?,
    registeredInterval: Long?,
    registeredFlex: Long?,
    registeredCadence: Long?,
): Boolean = registeredScheduleId != scheduleId || registeredInterval != BackupIntervalMillis ||
    registeredFlex != BackupFlexMillis || registeredCadence != BackupIntervalMillis

internal fun estimatedBackupRetentionBytes(keep: Int, backupBytes: Long?): Long? =
    backupBytes?.takeIf { keep in 1..10 && it in 1..(Long.MAX_VALUE / keep) }?.times(keep)

/** Written order is authoritative even if the wall clock moves backwards. */
internal suspend fun pruneVerifiedBackups(
    copies: List<VerifiedBackup>,
    keep: Int,
    verify: suspend (VerifiedBackup) -> Boolean,
    delete: suspend (VerifiedBackup) -> Boolean,
): List<VerifiedBackup> {
    require(keep in 1..10)
    require(copies.map { it.document }.toSet().size == copies.size)
    if (copies.size <= keep || !verify(copies.last())) return copies
    val removed = copies.dropLast(keep).filter { verify(it) && delete(it) }.toSet()
    return copies.filterNot { it in removed }
}

// Coalesce a periodic callback waiting behind the initial write or delivered shortly after it.
internal fun acceptBackupTrigger(firstJob: Boolean, firstPending: Boolean, firstFinishedAt: Long, requestedAt: Long): Boolean =
    if (firstJob) firstPending else firstPending || firstFinishedAt == 0L ||
        requestedAt > firstFinishedAt + 60L * 60 * 1000
