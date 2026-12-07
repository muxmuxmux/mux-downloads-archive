package io.most.app

internal fun messageStackProfile(group: String?, base: String): String? = when {
    group == base -> ""
    group != null && group.startsWith("$base.") && !group.endsWith(".summary") ->
        group.removePrefix("$base.").takeIf { it.isNotEmpty() }
    else -> null
}

internal fun isStackConversation(id: Int, tag: String?, shortcut: String?, isSummary: Boolean): Boolean {
    if (isSummary || tag != null || shortcut?.startsWith("conversation_") != true) return false
    val conversationId = shortcut.removePrefix("conversation_").toLongOrNull() ?: return false
    return conversationId > 0 && id == (1000 + conversationId).toInt()
}

internal data class StackConversation<T>(
    val title: String?,
    val preview: String?,
    val channel: String,
    val destination: T?,
    val hasPrivateCollage: Boolean = false,
)

internal data class ConversationSummary<T>(
    val title: String,
    val preview: String?,
    val lines: List<String>,
    val publicTitle: String,
    val destination: T?,
    val mirrorChildCollage: Boolean,
)

// Children are supplied newest first, after applying the current category and channel policy.
internal fun <T> conversationSummary(children: List<StackConversation<T>>): ConversationSummary<T> {
    val count = when (children.size) {
        0 -> "Messages"
        1 -> "1 conversation"
        else -> "${children.size} conversations"
    }
    val only = children.singleOrNull()
    val title = only?.title?.takeIf { it.isNotBlank() } ?: count
    val preview = only?.preview?.trim()?.takeIf { it.isNotEmpty() }?.let {
        if (it.length > 200) it.take(199) + "…" else it
    }
    // A stack can span Global channels with different lock-screen settings.
    val lines = if (only == null) children.asSequence()
        .filter { it.channel == children.firstOrNull()?.channel }
        .mapNotNull { it.title?.takeIf(String::isNotBlank) }
        .take(6).toList() else emptyList()
    return ConversationSummary(title, preview, lines, count, only?.destination, only?.hasPrivateCollage == true)
}

internal fun canRemoveStackSummary(hasGroupedChild: Boolean, hasPendingPost: Boolean): Boolean =
    !hasGroupedChild && !hasPendingPost
