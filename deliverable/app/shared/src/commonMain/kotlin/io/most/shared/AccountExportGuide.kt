package io.most.shared

/** The export setup destination and guidance for one account's import. */
enum class AccountExportGuide(val network: String, val provider: String, val url: String, val instructions: String) {
    LinkedIn(
        "linkedin", "LinkedIn", "https://www.linkedin.com/mypreferences/m/download-my-data/",
        "Choose Download larger data archive and review Request archive. Use a desktop browser if LinkedIn asks for one.",
    ),
    Facebook(
        "messenger", "Facebook", "https://accountscenter.facebook.com/info_and_permissions/",
        "Open Export your information, choose the Facebook profile, and choose a device export with Friends in JSON.",
    ),
    Instagram(
        "instagram", "Instagram", "https://accountscenter.instagram.com/info_and_permissions/",
        "Open Export your information, choose the Instagram profile, and choose a device export with Followers and following in JSON for All time.",
    );

    companion object {
        fun forNetwork(network: String): AccountExportGuide? = entries.firstOrNull { it.network == network }
    }
}

/** Android opens its guided WebView. Other platforms can open the provider in their browser. */
enum class AccountExportMode { Check, Resume, Request }

object AccountExportBrowserHook {
    var open: ((AccountExportGuide, String, String, AccountExportMode) -> Unit)? = null
    // False means the account needs the visible provider browser to continue.
    var check: (suspend (AccountExportGuide, String) -> Boolean)? = null
    var forgetSetup: (suspend (AccountExportGuide, String) -> Unit)? = null
}
