package io.most.shared

enum class MediaScope { Unavailable, Selected, Full }

data class PhotoLibraryAccess(
    val images: MediaScope = MediaScope.Unavailable,
    val videos: MediaScope = MediaScope.Unavailable,
) {
    val any: Boolean get() = images != MediaScope.Unavailable || videos != MediaScope.Unavailable
}

internal fun mediaAccessAction(access: PhotoLibraryAccess): String = when {
    access.images == MediaScope.Full && access.videos == MediaScope.Full -> "Manage photo and video access"
    access.images == MediaScope.Full -> "Allow video access"
    access.videos == MediaScope.Full -> "Allow photo access"
    else -> "Allow photos and videos"
}

internal fun MediaScope.label(): String = when (this) {
    MediaScope.Unavailable -> "No access"
    MediaScope.Selected -> "Selected items"
    MediaScope.Full -> "Full access"
}
