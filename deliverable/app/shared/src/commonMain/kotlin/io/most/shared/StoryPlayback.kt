package io.most.shared

/** How long a photo or text story shows before the viewer moves on (graph.md "Stories and statuses"). */
internal const val StoryStillMillis = 5_000L

/**
 * How full the current story's bar is, 0..1. A video's bar follows its playback position and
 * length, so a video that has not started stays empty; a still story fills over [StoryStillMillis].
 */
internal fun storyProgress(kind: String, elapsedMs: Long, positionMs: Long, durationMs: Long): Float =
    if (kind == "video") {
        if (durationMs <= 0L) 0f else (positionMs.toFloat() / durationMs).coerceIn(0f, 1f)
    } else (elapsedMs.toFloat() / StoryStillMillis).coerceIn(0f, 1f)

/** Where the viewer goes next. */
internal sealed interface StoryStep {
    data class Item(val index: Int) : StoryStep
    data object NextPerson : StoryStep
    data object PreviousPerson : StoryStep
    data object Close : StoryStep
}

/** After a story ends or the user taps right: the next story, else the next person, else close. */
internal fun storyForward(index: Int, count: Int, hasNextPerson: Boolean): StoryStep = when {
    index + 1 < count -> StoryStep.Item(index + 1)
    hasNextPerson -> StoryStep.NextPerson
    else -> StoryStep.Close
}

/** A left tap: the previous story, else the previous person, else the first story again. */
internal fun storyBackward(index: Int, hasPreviousPerson: Boolean): StoryStep = when {
    index > 0 -> StoryStep.Item(index - 1)
    hasPreviousPerson -> StoryStep.PreviousPerson
    else -> StoryStep.Item(0)
}

/**
 * The people the strip's story viewer plays through, left to right (views.md "Pinning"): the new
 * story tiles, statuses, then the viewed story tiles. Pinned people open their chat, so they are
 * not part of it. Friend statuses open a profile rather than the viewer, so they are skipped.
 */
internal fun storyViewOrder(pins: List<Thread>, stories: List<GraphStoryPerson>): List<GraphStoryPerson> {
    val tiles = stripTiles(pins, stories, emptyList(), emptyList(), emptyList()).mapNotNull {
        when (it) {
            is StripTile.Story -> it.entry
            is StripTile.Status -> it.entry
            else -> null
        }
    }
    val seen = HashSet<Long>()
    return tiles.filter { it.preview.key.isNotBlank() && !it.preview.isFriendStatus && seen.add(it.stripId) }
}

/** A story viewer opened from the strip keeps its original order during playback. */
internal data class StripStoryOpen(
    val entry: GraphStoryPerson, val key: String?, val order: List<GraphStoryPerson>, val direction: Int = 0,
) {
    fun move(to: GraphStoryPerson, direction: Int) = copy(entry = to, key = null, direction = direction)
}

/** The next available person in the given direction, or null at the end of the strip. */
internal fun storyNeighbour(
    order: List<GraphStoryPerson>, current: Long, step: Int, unavailable: Set<Long> = emptySet(),
): GraphStoryPerson? {
    val i = order.indexOfFirst { it.stripId == current }
    if (i < 0) return null
    return if (step < 0) order.subList(0, i).lastOrNull { it.stripId !in unavailable }
    else order.subList(i + 1, order.size).firstOrNull { it.stripId !in unavailable }
}

internal fun storyEntryIndex(stories: List<GraphStory>, key: String? = null, backwards: Boolean = false): Int? = when {
    stories.isEmpty() -> null
    key != null -> stories.indexOfFirst { it.key == key }.takeIf { it >= 0 }
    backwards -> stories.lastIndex
    else -> firstNewStory(stories)
}

internal fun adjacentStories(
    stories: List<GraphStory>, current: Int, nextAuthor: GraphStory?, previousAuthor: GraphStory?,
): List<GraphStory> = listOfNotNull(
    stories.getOrNull(current + 1) ?: nextAuthor,
    stories.getOrNull(current - 1) ?: previousAuthor,
)

/** What tapping the author's name in the story viewer's header does (views.md "Story viewer header"). */
internal sealed interface StoryAuthorAction {
    data class Chat(val personId: Long) : StoryAuthorAction
    data class Profile(val personId: Long) : StoryAuthorAction
    /** The viewer was opened inside this person's chat: closing returns to it. */
    data object Close : StoryAuthorAction
    data object None : StoryAuthorAction
}

internal fun storyAuthorAction(authorId: Long, chatPersonId: Long?, canOpenChat: Boolean, canOpenProfile: Boolean): StoryAuthorAction =
    when {
        authorId <= 0L -> StoryAuthorAction.None
        chatPersonId == authorId -> StoryAuthorAction.Close
        canOpenChat -> StoryAuthorAction.Chat(authorId)
        canOpenProfile -> StoryAuthorAction.Profile(authorId)
        else -> StoryAuthorAction.None
    }
