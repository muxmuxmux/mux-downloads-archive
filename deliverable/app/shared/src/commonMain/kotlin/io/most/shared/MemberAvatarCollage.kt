package io.most.shared

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.ClipOp
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.serialization.Serializable
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.roundToInt
import kotlin.math.sin

@Serializable
data class AvatarMember(val personId: Long, val name: String = "", val avatar: String = "")

internal fun PersonSummary.avatarMember() = AvatarMember(id, displayName, avatar)

data class MemberCircle(val center: Offset, val radius: Float)

/** Normalized circle positions shared by the app and Android conversation notifications. */
fun memberAvatarCircles(count: Int): List<MemberCircle> {
    if (count < 1) return emptyList()
    if (count == 1) return listOf(MemberCircle(Offset(.5f, .5f), .5f))

    val halfChord = sin(PI / count)
    // The neighboring circles overlap by 15% of a face diameter, and meet the outer edge.
    val radius = .5 * halfChord / (halfChord + .85)
    val ring = .5 - radius
    val start = when (count) {
        2 -> PI
        4 -> -3 * PI / 4
        else -> -PI / 2
    }
    return List(count) { index ->
        val angle = start + index * 2 * PI / count
        MemberCircle(Offset((.5 + ring * cos(angle)).toFloat(), (.5 + ring * sin(angle)).toFloat()), radius.toFloat())
    }
}

fun orderedAvatarMembers(members: List<AvatarMember>): List<AvatarMember> =
    members.distinctBy { it.personId }.sortedBy { it.personId }

private val memberAvatarDecodes = Semaphore(3)

/** A single accessible avatar, with each neighbor taking its turn in front around the ring. */
@Composable
internal fun MemberAvatarCollage(title: String, members: List<AvatarMember>, api: Api, size: Int = 40) {
    val people = remember(members) { orderedAvatarMembers(members) }
    val circles = remember(people.size) { memberAvatarCircles(people.size) }
    if (circles.isEmpty()) {
        Avatar(title, "", api = api, size = size)
        return
    }
    val faceDp = circles.first().radius * 2 * size
    val uris = remember(people, faceDp >= 10f) {
        if (faceDp >= 10f) people.map { it.avatar }.filter { it.isNotBlank() }.toSet() else emptySet()
    }
    val pictures = remember(api) { mutableStateMapOf<String, ImageBitmap?>() }
    LaunchedEffect(api, uris) {
        pictures.keys.filter { it !in uris }.forEach { pictures.remove(it) }
        for (uri in uris) {
            if (uri !in pictures) pictures[uri] = memberAvatarDecodes.withPermit { avatarBitmap(api, uri, 132) }
        }
    }
    val theme = MaterialTheme.colorScheme
    val fills = listOf(theme.primaryContainer, theme.secondaryContainer, theme.tertiaryContainer)
    val foregrounds = listOf(theme.onPrimaryContainer, theme.onSecondaryContainer, theme.onTertiaryContainer)
    val text = rememberTextMeasurer()
    Canvas(Modifier.size(size.dp).semantics { contentDescription = title.ifBlank { "Group members" } }) {
        val width = this.size.minDimension
        val centers = circles.map { it.center * width }
        val radius = circles.first().radius * width
        val paths = centers.map { Path().apply { addOval(Rect(it, radius)) } }
        for ((index, member) in people.withIndex()) {
            val center = centers[index]
            val paletteIndex = member.personId.hashCode().mod(fills.size)
            clipPath(paths[index]) {
                val drawFace: DrawScope.() -> Unit = {
                    drawCircle(fills[paletteIndex], radius, center)
                    val image = pictures[member.avatar]
                    if (image != null) {
                        val side = minOf(image.width, image.height)
                        val diameter = (2 * radius).roundToInt().coerceAtLeast(1)
                        drawImage(image, srcOffset = IntOffset((image.width - side) / 2, (image.height - side) / 2),
                            srcSize = IntSize(side, side),
                            dstOffset = IntOffset((center.x - radius).roundToInt(), (center.y - radius).roundToInt()),
                            dstSize = IntSize(diameter, diameter))
                    } else if (faceDp >= 10f) {
                        val letter = avatarLetter(member.name)
                        val label = text.measure(letter, style = TextStyle(
                            fontSize = avatarTextSize(faceDp, letter).sp, fontWeight = FontWeight.Bold,
                            color = foregrounds[paletteIndex],
                        ), maxLines = 1, softWrap = false)
                        drawText(label, topLeft = center - Offset(label.size.width / 2f, label.size.height / 2f))
                    }
                    if (people.size > 1) {
                        drawCircle(theme.surface, radius, center, style = Stroke((radius / 7).coerceAtMost(1.5.dp.toPx())))
                    }
                }
                if (people.size >= 3) {
                    clipPath(paths[(index + 1) % paths.size], clipOp = ClipOp.Difference, block = drawFace)
                } else {
                    drawFace()
                }
            }
        }
    }
}

@Composable
internal fun GroupPicture(
    title: String,
    uri: String,
    members: List<AvatarMember>,
    api: Api,
    size: Int = 44,
    networks: List<String> = emptyList(),
) {
    if (uri.isBlank() && members.isNotEmpty()) {
        Box {
            MemberAvatarCollage(title, members, api, size)
            AvatarBadges(networks, size)
        }
    } else {
        Avatar(title, networks.firstOrNull().orEmpty(), uri, api, size, networks)
    }
}

@Composable
internal fun ThreadPicture(thread: Thread, title: String, api: Api, size: Int = 44, networks: List<String> = badgeNetworks(thread)) {
    when {
        thread.kind != "person" && thread.conversationKind == "email_thread" ->
            EmailThreadPicture(title, thread.avatarMembers, api, size, networks)
        thread.kind == "standalone" && thread.conversationKind == "event" ->
            CalendarEventPicture(thread.avatarMembers, api, size, networks)
        thread.kind != "person" && thread.conversationKind == "thread" && "github" in thread.networks ->
            GitHubThreadPicture(title, thread.avatar, thread.avatarMembers, api, size, networks)
        else -> GroupPicture(title, thread.avatar, thread.avatarMembers, api, size, networks)
    }
}

@Composable
internal fun EmailThreadPicture(title: String, members: List<AvatarMember>, api: Api, size: Int, networks: List<String>) {
    when (val shown = emailThreadFaces(members)) {
        EmailThreadFaces.GitHub -> ThreadPicturePlaceholder(BrandMarks.GitHub, size, networks)
        EmailThreadFaces.Mail -> ThreadPicturePlaceholder(Glyphs.Mail, size, networks)
        is EmailThreadFaces.People -> GroupPicture(title, "", shown.members, api, size, networks)
    }
}

/** A thread face that stands for GitHub itself; the core sends it for GitHub's notification addresses. */
internal const val GitHubMarkAvatar = "brand:github"

internal sealed interface EmailThreadFaces {
    data object GitHub : EmailThreadFaces
    data object Mail : EmailThreadFaces
    data class People(val members: List<AvatarMember>) : EmailThreadFaces
}

/** People faces first; GitHub's own addresses show the GitHub mark; only no participants at all shows the mail glyph. */
internal fun emailThreadFaces(members: List<AvatarMember>): EmailThreadFaces {
    val people = members.filter { it.avatar != GitHubMarkAvatar }
    return when {
        people.isNotEmpty() -> EmailThreadFaces.People(people)
        members.isNotEmpty() -> EmailThreadFaces.GitHub
        else -> EmailThreadFaces.Mail
    }
}

@Composable
internal fun GitHubThreadPicture(title: String, uri: String, members: List<AvatarMember>, api: Api, size: Int, networks: List<String>) {
    if (uri.isNotBlank() || members.isNotEmpty()) {
        GroupPicture(title, uri, members, api, size, networks)
    } else {
        ThreadPicturePlaceholder(BrandMarks.GitHub, size, networks)
    }
}

@Composable
private fun ThreadPicturePlaceholder(mark: ImageVector, size: Int, networks: List<String>) {
    Box {
        Box(Modifier.size(size.dp).background(MaterialTheme.colorScheme.secondaryContainer, CircleShape),
            contentAlignment = Alignment.Center) {
            Icon(mark, contentDescription = null, modifier = Modifier.size((size * 0.48f).dp),
                tint = MaterialTheme.colorScheme.onSecondaryContainer)
        }
        AvatarBadges(networks, size)
    }
}
