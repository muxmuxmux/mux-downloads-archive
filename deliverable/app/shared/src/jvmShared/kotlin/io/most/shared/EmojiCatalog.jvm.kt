package io.most.shared

internal actual fun emojiCatalogText(): String? =
    EmojiCatalog::class.java.getResourceAsStream("/io/most/shared/emoji/catalog.tsv")
        ?.bufferedReader()?.use { it.readText() }
