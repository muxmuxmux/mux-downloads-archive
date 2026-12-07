package io.most.shared

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The feedback report (login-and-health.md "Feedback"): what the user chose to attach, redacted,
// as named files that become one ZIP. mux never sends it; the user's email app does.

const val FEEDBACK_ADDRESS = "mux.feedback@smotana.com"
const val FEEDBACK_SUBJECT = "mux feedback"

/** One file in the report: text (already redacted) or binary bytes such as the screenshot. */
data class FeedbackFile(val name: String, val text: String? = null, val bytes: ByteArray? = null) {
    val size: Int get() = bytes?.size ?: text!!.encodeToByteArray().size
    fun content(): ByteArray = bytes ?: text!!.encodeToByteArray()
    override fun equals(other: Any?) = other is FeedbackFile && name == other.name && text == other.text &&
        (bytes?.contentEquals(other.bytes) ?: (other.bytes == null))
    override fun hashCode() = name.hashCode() * 31 + (text?.hashCode() ?: bytes?.contentHashCode() ?: 0)
}

/** What the sheet's toggles select. App version is always included. */
data class FeedbackChoices(
    val screenshot: Boolean = true,
    val logs: Boolean = true,
    val diagnostics: Boolean = true,
    val device: Boolean = true,
    val health: Boolean = true,
    val includePersonal: Boolean = false,
)

/** Everything gathered for a report, before the toggles and redaction apply. */
data class FeedbackInputs(
    val description: String,
    val build: AppBuildInfo,
    val buildId: String?,
    val platform: String,
    val device: Map<String, String>,
    val coreLog: List<String>,
    val appLog: List<String>,
    val diagnostics: JsonObject?,
    val accounts: List<Account>,
    val screenshotPng: ByteArray?,
    val createdAt: String,
)

/**
 * The per-network account health summary: counts and reason codes only, never account IDs,
 * names or addresses.
 */
internal fun accountHealthSummary(accounts: List<Account>): JsonObject = buildJsonObject {
    put("accounts", accounts.size)
    put("needing_attention", accounts.count { it.attention != null })
    put("networks", buildJsonArray {
        for ((network, group) in accounts.groupBy { it.network.ifBlank { "unknown" } }.toSortedMap()) {
            add(buildJsonObject {
                put("network", network)
                put("accounts", group.size)
                put("needing_attention", group.count { it.attention != null })
                val states = group.groupingBy { it.state.ifBlank { "unknown" } }.eachCount().toSortedMap()
                put("states", buildJsonObject { states.forEach { (k, v) -> put(k, v) } })
                val reasons = group.mapNotNull { it.attention?.reason?.ifBlank { null } }.groupingBy { it }.eachCount().toSortedMap()
                if (reasons.isNotEmpty()) put("attention_reasons", buildJsonObject { reasons.forEach { (k, v) -> put(k, v) } })
            })
        }
    })
}

private val prettyJson = kotlinx.serialization.json.Json { prettyPrint = true }

/** The files the report holds for [choices], each text file passed through the redactor. */
internal fun feedbackFiles(inputs: FeedbackInputs, choices: FeedbackChoices): List<FeedbackFile> {
    val personal = choices.includePersonal
    fun red(s: String) = FeedbackRedactor.redact(s, personal)
    val included = buildList {
        add("app version")
        if (choices.device) add("device and OS")
        if (choices.health) add("network and account health")
        if (choices.logs) add("recent logs")
        if (choices.diagnostics && inputs.diagnostics != null) add("diagnostics snapshot")
        if (choices.screenshot && inputs.screenshotPng != null) add("screenshot")
    }
    val app = buildJsonObject {
        put("platform", inputs.platform)
        put("version", inputs.build.versionName)
        put("build", inputs.build.versionCode)
        inputs.buildId?.let { put("whats_new_build", it) }
        inputs.build.commit?.let { put("commit", it) }
    }
    return buildList {
        add(FeedbackFile("report.txt", red(buildString {
            append("mux feedback\n")
            append("Created: ").append(inputs.createdAt).append('\n')
            append("Version: ").append(inputs.build.line)
            inputs.buildId?.let { append(", build ID ").append(it) }
            append('\n')
            append("Personal data: ").append(if (personal) "included" else "masked").append('\n')
            append("Includes: ").append(included.joinToString(", ")).append("\n\n")
            append(inputs.description.trim().ifBlank { "(no description)" }).append('\n')
        })))
        add(FeedbackFile("app.json", red(prettyJson.encodeToString(JsonObject.serializer(), app))))
        if (choices.device) {
            val device = buildJsonObject { inputs.device.toSortedMap().forEach { (k, v) -> put(k, v) } }
            add(FeedbackFile("device.json", red(prettyJson.encodeToString(JsonObject.serializer(), device))))
        }
        if (choices.health) {
            add(FeedbackFile("health.json", red(prettyJson.encodeToString(JsonObject.serializer(), accountHealthSummary(inputs.accounts)))))
        }
        if (choices.diagnostics && inputs.diagnostics != null) {
            add(FeedbackFile("diagnostics.json", red(prettyJson.encodeToString(JsonObject.serializer(), inputs.diagnostics))))
        }
        if (choices.logs) {
            add(FeedbackFile("logs/core.log", red(inputs.coreLog.joinToString("\n", postfix = "\n"))))
            add(FeedbackFile("logs/app.log", red(inputs.appLog.joinToString("\n", postfix = "\n"))))
        }
        if (choices.screenshot && inputs.screenshotPng != null) {
            add(FeedbackFile("screenshot.png", bytes = inputs.screenshotPng))
        }
    }
}

/** A short email body: the user's text is in the attachment, so the body only points to it. */
internal fun feedbackEmailBody(build: AppBuildInfo): String =
    "Feedback report for mux ${build.line} is attached as a ZIP.\n\nWhat happened:\n\n"

/** The ZIP's file name, from the report's creation time ("2026-12-02T09:27:24Z" → mux-feedback-20261202-092724.zip). */
internal fun feedbackZipName(createdAt: String): String {
    val digits = createdAt.filter { it.isDigit() }.take(14).padEnd(14, '0')
    return "mux-feedback-${digits.take(8)}-${digits.substring(8)}.zip"
}

/** A human size for the preview list. */
internal fun feedbackSizeLabel(bytes: Int): String = when {
    bytes < 1024 -> "$bytes B"
    bytes < 1024 * 1024 -> "${(bytes + 512) / 1024} KB"
    else -> "${((bytes / 1024.0 / 1024.0) * 10).toInt() / 10.0} MB"
}
