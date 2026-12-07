package io.most.app

import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Shader
import android.graphics.Typeface
import androidx.compose.ui.graphics.toArgb
import io.most.shared.AvatarMember
import io.most.shared.Conversation
import io.most.shared.avatarLetter
import io.most.shared.avatarTextSize
import io.most.shared.memberAvatarCircles
import io.most.shared.mostColorScheme
import io.most.shared.orderedAvatarMembers

private const val MaxNotificationAvatarMembers = 4

internal data class NotificationConversationAppearance(
    val members: List<AvatarMember>,
    val group: Boolean,
    val newestEmailSenderIcon: Boolean,
    val directSenderIcon: Boolean,
)

internal fun notificationConversationAppearance(
    conversation: Conversation,
    email: Boolean,
    unreadEmailSenders: Int,
): NotificationConversationAppearance {
    val members = if (conversation.kind == "dm") emptyList() else orderedAvatarMembers(conversation.avatarMembers)
        .take(MaxNotificationAvatarMembers)
        .takeIf { it.size >= 2 }.orEmpty()
    return NotificationConversationAppearance(
        members = if (conversation.avatar.isBlank()) members else emptyList(),
        group = if (email) members.isNotEmpty() || unreadEmailSenders > 1 else conversation.kind != "dm",
        newestEmailSenderIcon = email && members.isEmpty() && conversation.avatar.isBlank(),
        directSenderIcon = !email && conversation.kind == "dm",
    )
}

/** The app's member arrangement and palette, drawn with local photos for Android's icon slots. */
internal fun drawNotificationMemberAvatar(
    members: List<AvatarMember>,
    size: Int,
    dark: Boolean,
    localPhoto: (String) -> Bitmap?,
): Bitmap {
    val bitmap = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
    val canvas = Canvas(bitmap)
    val circles = memberAvatarCircles(members.size)
    val paths = circles.map { circle ->
        Path().apply {
            addCircle(circle.center.x * size, circle.center.y * size, circle.radius * size, Path.Direction.CW)
        }
    }
    val theme = mostColorScheme(dark)
    val fills = listOf(theme.primaryContainer.toArgb(), theme.secondaryContainer.toArgb(), theme.tertiaryContainer.toArgb())
    val inks = listOf(theme.onPrimaryContainer.toArgb(), theme.onSecondaryContainer.toArgb(), theme.onTertiaryContainer.toArgb())
    val edge = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = theme.surface.toArgb()
        style = Paint.Style.STROKE
        strokeWidth = size * (1.5f / 40f)
    }
    val paint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
    val text = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        typeface = Typeface.DEFAULT_BOLD
        textAlign = Paint.Align.CENTER
    }
    for ((index, member) in members.withIndex()) {
        val circle = circles[index]
        val x = circle.center.x * size
        val y = circle.center.y * size
        val radius = circle.radius * size
        val palette = member.personId.hashCode().mod(fills.size)
        val saved = canvas.save()
        if (paths.size >= 3) canvas.clipOutPath(paths[(index + 1) % paths.size])
        paint.color = fills[palette]
        canvas.drawCircle(x, y, radius, paint)
        val photo = member.avatar.takeIf { it.isNotBlank() }?.let(localPhoto)
        if (photo != null) {
            val scale = 2 * radius / minOf(photo.width, photo.height)
            val matrix = Matrix().apply {
                setScale(scale, scale)
                postTranslate(x - photo.width * scale / 2, y - photo.height * scale / 2)
            }
            paint.shader = BitmapShader(photo, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP).apply { setLocalMatrix(matrix) }
            canvas.drawCircle(x, y, radius, paint)
            paint.shader = null
        } else {
            val letter = avatarLetter(member.name)
            text.color = inks[palette]
            text.textSize = avatarTextSize(2 * radius, letter)
            canvas.drawText(letter, x, y - (text.ascent() + text.descent()) / 2, text)
        }
        canvas.drawCircle(x, y, radius - edge.strokeWidth / 2, edge)
        canvas.restoreToCount(saved)
    }
    return bitmap
}
