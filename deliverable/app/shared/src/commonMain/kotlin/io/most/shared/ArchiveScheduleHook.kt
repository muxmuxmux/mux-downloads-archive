package io.most.shared

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.flow.StateFlow

object ArchiveScheduleHook {
    var controller: ArchiveScheduleController? by mutableStateOf(null)
}

interface ArchiveScheduleController {
    val state: StateFlow<ArchiveScheduleState>
    fun chooseFolder()
    suspend fun setImportEnabled(enabled: Boolean, profileId: String, categories: Set<String>)
    suspend fun setExportEnabled(enabled: Boolean)
    suspend fun setExportRetention(keep: Int)
    suspend fun saveImportKey(key: String?)
    suspend fun revealExportKey(): String
    suspend fun revealPreviousExportKey(): String? = null
    suspend fun rotateExportKey(): String
    suspend fun refresh()
    suspend fun exportNow()
}

data class ArchiveScheduleState(
    val folderLabel: String? = null,
    val folderAccessible: Boolean = false,
    val folderMessage: String = "",
    val hasImportKey: Boolean = false,
    val hasExportKey: Boolean = false,
    val hasPreviousExportKey: Boolean = false,
    val importSchedule: ArchiveScheduleStatus = ArchiveScheduleStatus(),
    val exportSchedule: ArchiveScheduleStatus = ArchiveScheduleStatus(),
    val exportRetention: Int = 2,
    val exportFiles: List<ArchiveScheduleFile> = emptyList(),
)

data class ArchiveScheduleStatus(
    val enabled: Boolean = false,
    val nextDueAt: Long? = null,
    val lastSuccessAt: Long? = null,
    val running: Boolean = false,
    val message: String = "",
    val profileId: String? = null,
    val categories: Set<String> = emptySet(),
)

data class ArchiveScheduleFile(val name: String, val bytes: Long?, val status: ArchiveScheduleFileStatus)

enum class ArchiveScheduleFileStatus { VerifiedOwned, Detected, Empty, Unreadable, Pending }
