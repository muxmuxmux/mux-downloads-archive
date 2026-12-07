package io.most.shared

internal fun isMediaStoreVideo(uri: String): Boolean {
    val prefix = "content://media/"
    if (!uri.startsWith(prefix)) return false
    val collection = uri.removePrefix(prefix).substringAfter('/', "")
    return collection.startsWith("video/media/")
}

internal inline fun <T> loadPhotoTilePreview(uri: String, image: (String) -> T?, video: (String) -> T?): T? = when {
    uri.isBlank() -> null
    isMediaStoreVideo(uri) -> video(uri)
    else -> image(uri)
}
