package io.most.app

/** Exact current browser evidence, not a provider date or a reusable download URL. */
internal data class ProviderReimportIdentity(
    val rowKey: String,
    val receiptKey: String,
    val sessionFingerprint: String,
    val navigation: Int,
    val documentSignature: String,
) {
    val complete: Boolean get() = rowKey.isNotBlank() && receiptKey.isNotBlank() &&
        sessionFingerprint.isNotBlank() && documentSignature.isNotBlank()
}

/** One deliberate row action. Continuations belong to the resulting bound attempt. */
internal class ProviderReimportAuthorization(private val identity: ProviderReimportIdentity) {
    private var consumed = false

    @Synchronized fun consume(current: ProviderReimportIdentity): Boolean {
        if (consumed || !identity.complete || current != identity) return false
        consumed = true
        return true
    }
}

internal class ProviderReimportAttempt(
    val identity: ProviderReimportIdentity,
    val receipt: ProviderBrowserReceipt,
) {
    private val authorization = ProviderReimportAuthorization(identity)
    var started = false
        private set
    private var initialRead = true

    private var invalidated = false
    val valid: Boolean get() = !invalidated
    val bound: Boolean get() = started && !initialRead
    fun invalidate() { invalidated = true }

    fun authorizeRead(current: ProviderReimportIdentity, continuing: Boolean): Boolean {
        if (invalidated || !started || current != identity) return false
        if (initialRead) { initialRead = false; return true }
        return continuing
    }

    fun start(current: ProviderReimportIdentity): Boolean {
        if (invalidated || current != identity || started) return false
        return authorization.consume(current).also { if (it) started = true }
    }
}

/** A metadata rescan is not a new selection; changed or missing evidence retires its alias. */
internal fun retainProviderReceiptBindings(
    bindings: Map<String, String>, verifiedDocuments: Map<String, String>, currentDocuments: Map<String, String>,
): Map<String, String> = bindings.filterKeys { row ->
    val original = verifiedDocuments[row]
    !original.isNullOrBlank() && currentDocuments[row] == original
}
