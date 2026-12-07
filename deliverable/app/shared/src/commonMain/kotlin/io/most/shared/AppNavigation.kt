package io.most.shared

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

/**
 * Where a notification tap (or another app entry) sends the user (apps.md "Android notifications").
 * The platform posts a request; the running App applies it to its back stack, so a tap works the
 * same whether the app is open, in the background or starting.
 */
sealed interface NavRequest {
    /** Open a conversation on top of whatever is shown. */
    data class Conversation(val conversationId: Long, val title: String) : NavRequest

    /** An inbound message associated with a saved Blast. */
    data class Blast(val id: Long, val itemId: Long = 0) : NavRequest

    /** Go back to the hub, in a profile. */
    data class Hub(val profileId: String) : NavRequest

    /** The Map's Photos layer centred on a place (the photo viewer's Show on map, google-photos.md). */
    data class PhotoMap(val city: String) : NavRequest

    /** Open a person's conversation, optionally in the profile that owns a send notice. */
    data class Person(val personId: Long, val profileId: String? = null) : NavRequest

    /** Open a person's contact profile (a person chip in the photo viewer, google-photos.md). */
    data class Profile(val personId: Long) : NavRequest
    data class DialContact(val number: String) : NavRequest

    /** Open the existing import for a user-chosen account from a verified ready email. */
    data class EmailExportImport(val itemId: Long) : NavRequest

    data object ImportedArchive : NavRequest
    data object MuxArchives : NavRequest

    /** Back to the hub on the Requests filter (a new request's notification, requests.md "Notifications"). */
    data object Requests : NavRequest

    /** The rule choices opened by a one-time code notification's Not a code action. */
    data class CodeCorrection(val itemId: Long) : NavRequest

    /** The running live location shares (the live location notification, location-sharing.md "Sending"). */
    data object LiveShares : NavRequest

    /** A place in Settings by its route key ("codes", "battery"…), see SettingsRoutes.kt. */
    data class Settings(val route: String) : NavRequest
}

object AppNavigation {
    private val pending = MutableStateFlow<NavRequest?>(null)
    val requests: StateFlow<NavRequest?> = pending

    fun request(r: NavRequest) {
        pending.value = r
    }

    /** Clears [r] once applied, unless a newer request replaced it meanwhile. */
    fun consumed(r: NavRequest) {
        pending.compareAndSet(r, null)
    }
}

/** The request a notification's extras carry: a conversation wins over a profile. */
fun notificationRequest(conversationId: Long, title: String?, profileId: String?): NavRequest? = when {
    conversationId != 0L -> NavRequest.Conversation(conversationId, title.orEmpty())
    !profileId.isNullOrEmpty() -> NavRequest.Hub(profileId)
    else -> null
}

/** Old explanation intents are ignored. A correction always needs a valid source item. */
fun codeNotificationRequest(screen: String?, itemId: Long): NavRequest.CodeCorrection? =
    if (screen == "otp_not" && itemId > 0) NavRequest.CodeCorrection(itemId) else null

/**
 * Applies a request to the back stack: a conversation is pushed unless it is already on top; the
 * hub request clears the stack back to the hub.
 */
fun applyNavRequest(
    stack: BackStack,
    r: NavRequest,
    onCodeCorrection: (Long) -> Unit = {},
    onHubRail: (RailChannel) -> Unit = {},
) {
    when (r) {
        is NavRequest.Conversation -> {
            val top = stack.top.screen
            if (top is Screen.Channel && top.conversationId == r.conversationId) return
            stack.push(Screen.Channel(r.conversationId, r.title))
        }
        is NavRequest.Blast -> {
            val top = stack.top.screen
            if (top !is Screen.Blast || top.id != r.id) stack.push(Screen.Blast(r.id, r.itemId))
        }
        is NavRequest.Hub -> stack.popToRoot()
        NavRequest.LiveShares -> if (stack.top.screen != Screen.LiveShares) stack.push(Screen.LiveShares)
        is NavRequest.Person -> if (stack.top.screen != Screen.Person(r.personId)) stack.push(Screen.Person(r.personId))
        is NavRequest.Profile -> if (stack.top.screen != Screen.Profile(r.personId)) stack.push(Screen.Profile(r.personId))
        is NavRequest.DialContact -> {
            val screen = Screen.DialContactProfile(r.number)
            if (stack.top.screen != screen) stack.push(screen)
        }
        is NavRequest.EmailExportImport -> {
            val screen = Screen.EmailExportImport(r.itemId)
            if (stack.top.screen != screen) stack.push(screen)
        }
        NavRequest.ImportedArchive, NavRequest.MuxArchives -> {
            val screen = Screen.MuxAccount
            if (stack.top.screen != screen) stack.push(screen)
        }
        NavRequest.Requests -> stack.popToRoot()
        is NavRequest.CodeCorrection -> onCodeCorrection(r.itemId)
        is NavRequest.Settings -> {
            val channel = settingsRoute(r.route)?.hubChannel()
            if (channel != null) {
                onHubRail(channel)
                stack.popToRoot()
            } else {
                val screen = settingsRouteScreen(r.route)
                if (stack.top.screen != screen) stack.push(screen)
            }
        }
        is NavRequest.PhotoMap -> stack.push(Screen.GraphMap(r.city, photos = true))
    }
}
