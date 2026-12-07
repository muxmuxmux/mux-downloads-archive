package io.most.shared

import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.input.PasswordVisualTransformation
import kotlinx.coroutines.flow.MutableStateFlow

data class ArchiveInboxStatus(
    val folder: String? = null,
    val codeSaved: Boolean? = null,
    val readingCode: Boolean = false,
    val checking: Boolean = false,
    val status: String = "",
    val review: String? = null,
    val credentialIssue: String = "",
    val updatingCode: Boolean = false,
)

object ArchiveInboxHook {
    val state = MutableStateFlow(ArchiveInboxStatus())
    var pickFolder: (() -> Unit)? = null
    var disconnect: (() -> Unit)? = null
    var changeCode: ((String?) -> Unit)? = null
    var check: (() -> Unit)? = null
    var review: (() -> Unit)? = null
}

@Composable
internal fun ArchiveFolderImport(preferencesBusy: Boolean) {
    val choose = ArchiveInboxHook.pickFolder ?: return
    val state by ArchiveInboxHook.state.collectAsState()
    var editingCode by remember { mutableStateOf(false) }
    val changeCode = ArchiveInboxHook.changeCode
    SettingsRow("Import folder", state.folder ?: "Choose where this Mac receives Mux archives", onClick = choose)
    if (changeCode != null) {
        val codeStatus = when {
            state.updatingCode -> "Updating Mac Keychain…"
            state.readingCode -> "Checking Mac Keychain…"
            state.codeSaved == true -> "Saved in Mac Keychain"
            state.codeSaved == false -> "No code saved"
            else -> "Mac Keychain status unavailable"
        }
        val codeLabel = when (state.codeSaved) {
            true -> "Change recovery code"
            false -> "Save recovery code"
            null -> "Set recovery code"
        }
        SettingsRow(codeLabel, codeStatus, enabled = !state.updatingCode && !state.readingCode, onClick = { editingCode = true })
        if (state.codeSaved == true) SettingsRow("Remove recovery code", enabled = !state.updatingCode, onClick = { changeCode(null) })
    }
    if (state.credentialIssue.isNotBlank()) SettingsRow(state.credentialIssue)
    if (state.folder != null) {
        val review = ArchiveInboxHook.review
        if (state.review != null && review != null) SettingsRow("Review latest backup", state.review.orEmpty(), onClick = review)
        SettingsRow("Check folder now", state.status, enabled = !state.checking, onClick = ArchiveInboxHook.check)
        SettingsRow("Disconnect import folder", enabled = !preferencesBusy, onClick = ArchiveInboxHook.disconnect)
    }
    if (editingCode && changeCode != null) {
        var code by remember { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { editingCode = false },
            title = { Text("Archive recovery code") },
            text = {
                OutlinedTextField(code, { code = it.take(256) }, label = { Text("Recovery code") },
                    singleLine = true, visualTransformation = PasswordVisualTransformation())
            },
            confirmButton = {
                TextButton(enabled = code.isNotBlank(), onClick = {
                    changeCode(code.trim())
                    code = ""
                    editingCode = false
                }) { Text("Save to Keychain") }
            },
            dismissButton = { TextButton(onClick = { editingCode = false }) { Text("Cancel") } },
        )
    }
}
