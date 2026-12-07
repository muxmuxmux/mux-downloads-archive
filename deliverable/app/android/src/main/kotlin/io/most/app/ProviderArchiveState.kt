package io.most.app

import android.content.Context
import io.most.shared.AccountExportGuide
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

private val providerChecks = CoroutineScope(SupervisorJob() + Dispatchers.Main)

internal suspend fun checkProviderArchive(context: Context, guide: AccountExportGuide, accountId: String): Boolean =
    when (guide) {
        AccountExportGuide.LinkedIn -> LinkedInDeferredExports.scan(context, accountId)
        AccountExportGuide.Facebook, AccountExportGuide.Instagram -> MetaMonthlyExports.scan(context, accountId)
    }

internal fun launchProviderArchiveCheck(context: Context, guide: AccountExportGuide, accountId: String) {
    providerChecks.launch { checkProviderArchive(context, guide, accountId) }
}

internal suspend fun observeProviderArchive(
    accountId: String, key: String, state: String, requested: String? = null,
    rangeStart: String? = null, rangeEnd: String? = null,
) {
    AndroidCore.call("directory.archive_observation", buildJsonObject {
        put("account_id", accountId)
        putJsonObject("archive") {
            put("key", key)
            put("state", state)
            requested?.let { put("requested", it) }
            rangeStart?.let { put("range_start", it) }
            rangeEnd?.let { put("range_end", it) }
        }
    })
}

internal suspend fun archivePreviouslyImported(accountId: String, key: String): Boolean =
    (AndroidCore.call("directory.archive_history", buildJsonObject { put("account_id", accountId) }) as? JsonArray)
        ?.any {
            val row = it.jsonObject
            row["key"]?.jsonPrimitive?.content == key &&
                (row["imported_at"]?.jsonPrimitive?.content?.toLongOrNull() ?: 0L) > 0
        } == true

internal suspend fun setProviderExportPhase(
    accountId: String, state: String, detail: String = "", key: String? = null,
) {
    AndroidCore.call("directory.set_export_state", buildJsonObject {
        put("account_id", accountId)
        put("state", state)
        if (detail.isNotEmpty()) put("detail", detail)
        key?.let { put("archive_key", it) }
    })
}

internal suspend fun verifyMetaExportProfile(accountId: String, profileDigest: String): Boolean =
    AndroidCore.call("directory.verify_export_profile", buildJsonObject {
        put("account_id",accountId)
        put("profile",profileDigest)
    }).jsonObject["verified"]?.jsonPrimitive?.booleanOrNull == true

internal suspend fun verifyLinkedInExportProfile(accountId: String, cookie: String, userAgent: String): Boolean =
    AndroidCore.call("directory.verify_export_profile", buildJsonObject {
        put("account_id", accountId)
        put("cookie", cookie)
        put("user_agent", userAgent)
    }).jsonObject["verified"]?.jsonPrimitive?.booleanOrNull == true
