package io.most.shared

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp

// The contact profile's layout (views.md "Contact profile"): the sections in their fixed order, the
// ⋮ menu's model and the header's summary line. The sections' contents live with their features;
// this file only places them.

/** The profile's sections, in the order they show (views.md "Sections"). */
enum class ProfileSection(val title: String) {
    Connections("Connections"),
    Map("Map"),
    About("About"),
    Contact("Contact info"),
    Work("Work & profiles"),
    Places("Places"),
    Photos("In your photos"),
    Channels("Channels and identities"),
}

/** What the profile knows before drawing, to decide which sections can have anything in them. */
data class ProfileContent(
    val isSelf: Boolean = false,
    val identityRows: Int = 0,
    /** Networks where the person is known with no conversation yet. */
    val reachable: Int = 0,
    val graphOn: Boolean = false,
    /** Graph's facts for About (everything but the places together). */
    val aboutFacts: Int = 0,
    val showContactLanguage: Boolean = false,
    val contactFields: Set<ProfileSection> = emptySet(),
    val places: Int = 0,
    val github: Boolean = false,
    val googlePhotos: Boolean = false,
    val hasMap: Boolean = false,
)

/**
 * The sections that can show, in order. A section listed here still disappears when its content
 * turns out empty ([ProfileCard]); one left out has nothing that could fill it.
 */
fun profileSections(c: ProfileContent): List<ProfileSection> = ProfileSection.entries.filter { s ->
    when (s) {
        ProfileSection.Channels -> c.identityRows > 0 || c.reachable > 0
        // Graph's sections are absent for the user's own person, except About (graph.md "On the profile").
        ProfileSection.About -> c.showContactLanguage || c.identityRows > 0 || c.aboutFacts > 0 || (c.graphOn && !c.isSelf)
        ProfileSection.Photos -> c.googlePhotos && !c.isSelf
        ProfileSection.Contact -> s in c.contactFields
        ProfileSection.Work -> s in c.contactFields || c.github
        ProfileSection.Places -> s in c.contactFields || c.places > 0
        ProfileSection.Connections -> c.graphOn && !c.isSelf
        ProfileSection.Map -> c.graphOn && !c.isSelf && c.hasMap
    }
}

/**
 * Whether the person can be written to (views.md "Contact profile"): a 1:1 or email thread, one of
 * their email addresses, or a network where a 1:1 can be started. A person known only from Google
 * Photos has none of these.
 */
fun canMessage(p: PersonDetail, emails: List<EmailAddressOption>): Boolean =
    !p.isSelf && (p.channels.isNotEmpty() || emails.isNotEmpty() || p.newChats.any { it.available })

internal fun profileMessageLabel(p: PersonDetail, emails: List<EmailAddressOption>, accounts: List<Account>): String? = when {
    p.isSelf && p.forPersonComposer(accounts).channels.isNotEmpty() -> "Message me"
    canMessage(p, emails) -> "Message"
    else -> null
}

/**
 * Where opening a person lands (views.md "Opening a person"): the person view while there is a way
 * to message them, else their contact profile, so nobody lands on an empty chat.
 */
fun personEntryScreen(p: PersonDetail, emails: List<EmailAddressOption>): Screen =
    if (canMessage(p, emails)) Screen.Person(p.id) else Screen.Profile(p.id)

/**
 * Where a merge suggestion's candidate opens (views.md "Merge suggestions page"): always their
 * contact profile, since the user is deciding who the person is, not reading their chat.
 */
fun suggestionCandidateScreen(personId: Long): Screen = Screen.Profile(personId)

/** The person view's state with no chat to show and no way to write: "No chats with Alice yet". */
fun noChatsLine(name: String): String = "No chats with ${name.substringBefore(' ').ifBlank { "this person" }} yet"

/** An item of the profile's ⋮ menu (views.md "Profile menu"). */
enum class ProfileAction(val label: String) {
    Pin("Pin"), Unpin("Unpin"), AllActivity("All activity"),
    ChooseName("Choose name"), ChoosePhoto("Choose photo"), Merge("Merge with…"), Compare("Compare"),
    Mute("Mute"), Unmute("Unmute"), Snooze("Snooze…"), Unsnooze("Unsnooze"), ClearSnooze("Clear"),
    Archive("Archive conversation"), Unarchive("Unarchive conversation"),
    Labels("Labels…"), Translation("Translation"), RemoteImages("Remote images"), VoiceClone("Voice clone"),
    AlwaysShow("Always show"), AutomaticVisibility("Use automatic visibility"),
    ThisIsMe("This is me"), ThisIsntMe("This isn't me"),
    /** A note, never enabled: marks from accounts cannot be undone (people.md "Marking yourself"). */
    FromAccounts("From your accounts: can't be undone"),
    Share("Share contact"), Copy("Copy details"),
    SaveToPhone("Save to phone contacts"), AddToPhoneContact("Add to existing contact"), EditPhoneName("Edit name in phone contacts"),
}

/** Whether a person can be saved to, or has a name in, the phone's contacts (contacts.md "Saving and editing phone contacts"). */
enum class PhoneContactState { Unavailable, Unsaved, Saved }

/** A person's phone contact state: Saved with a phone contact card, Unsaved with a number or address to save. */
fun phoneContactState(canSave: Boolean, identities: List<IdentityInfo>, isSelf: Boolean): PhoneContactState = when {
    !canSave || isSelf -> PhoneContactState.Unavailable
    phoneContactKeys(identities).isNotEmpty() -> PhoneContactState.Saved
    identities.any { it.phones.isNotEmpty() || it.emails.isNotEmpty() } -> PhoneContactState.Unsaved
    else -> PhoneContactState.Unavailable
}

/** The person's state that decides the ⋮ menu's items. */
data class ProfileMenuState(
    val isSelf: Boolean = false,
    /** The person has a hub thread (the user's own person has none). */
    val hasThread: Boolean = true,
    val pinned: Boolean = false,
    /** The person's chat conversations (not email), which Mute applies to. */
    val chats: Int = 0,
    val muted: Boolean = false,
    val archived: Boolean = false,
    val reminder: ReminderInfo? = null,
    val identityRows: Int = 0,
    val canShare: Boolean = false,
    val canCompare: Boolean = false,
    val canTranslate: Boolean = false,
    /** Friends' voices are available on this device (talk-mode.md "The Voice clone page"). */
    val canVoiceClone: Boolean = false,
    val loadsRemoteImages: Boolean = false,
    val discovery: DiscoveryPreference = DiscoveryPreference(),
    /** The user's own person's identities the user marked (This isn't me removes those marks). */
    val selfMarked: Int = 0,
    val canMarkSelf: Boolean = true,
    /** The user's own person holds identities from accounts, which cannot be unmarked. */
    val selfFromAccounts: Boolean = false,
    val phoneContact: PhoneContactState = PhoneContactState.Unavailable,
)

/** The ⋮ menu's groups, each shown between dividers; empty groups are left out. */
fun profileMenu(s: ProfileMenuState): List<List<ProfileAction>> {
    val thread = s.hasThread && !s.isSelf
    val groups = listOf(
        buildList {
            if (thread) add(if (s.pinned) ProfileAction.Unpin else ProfileAction.Pin)
            add(ProfileAction.AllActivity)
        },
        buildList {
            add(ProfileAction.ChooseName)
            add(ProfileAction.ChoosePhoto)
            if (!s.isSelf || s.identityRows > 1) add(ProfileAction.Merge)
            if (!s.isSelf && s.canCompare) add(ProfileAction.Compare)
            when (s.phoneContact) {
                PhoneContactState.Unsaved -> { add(ProfileAction.SaveToPhone); add(ProfileAction.AddToPhoneContact) }
                PhoneContactState.Saved -> add(ProfileAction.EditPhoneName)
                PhoneContactState.Unavailable -> {}
            }
        },
        buildList {
            if (thread && s.chats > 0) add(if (s.muted) ProfileAction.Unmute else ProfileAction.Mute)
            if (thread) {
                add(ProfileAction.Snooze)
                s.reminder?.let { add(if (it.firedTs > 0) ProfileAction.ClearSnooze else ProfileAction.Unsnooze) }
                add(if (s.archived) ProfileAction.Unarchive else ProfileAction.Archive)
            }
        },
        buildList {
            if (thread) add(ProfileAction.Labels)
            if (s.canTranslate && !s.isSelf) add(ProfileAction.Translation)
            if (s.loadsRemoteImages) add(ProfileAction.RemoteImages)
            // On the user's own profile it builds their own voice (talk-mode.md "Your own voice for mux").
            if (s.canVoiceClone) add(ProfileAction.VoiceClone)
            if (!s.isSelf && s.discovery.hasPhone) {
                add(if (s.discovery.alwaysShow) ProfileAction.AutomaticVisibility else ProfileAction.AlwaysShow)
            }
        },
        buildList {
            if (!s.isSelf && s.canMarkSelf) add(ProfileAction.ThisIsMe)
            if (s.isSelf && s.selfMarked > 0) add(ProfileAction.ThisIsntMe)
            if (s.isSelf && s.selfFromAccounts) add(ProfileAction.FromAccounts)
        },
        buildList {
            if (s.canShare) add(ProfileAction.Share)
            add(ProfileAction.Copy)
        },
    )
    return groups.filter { it.isNotEmpty() }
}

/** Whether a ⋮ item can be tapped: a note is shown but never acts. */
fun profileActionEnabled(a: ProfileAction): Boolean = a != ProfileAction.FromAccounts

/** The icon of a ⋮ item, the same as for the action in every other menu (views.md "Buttons"). */
fun profileActionIcon(a: ProfileAction): ImageVector = when (a) {
    ProfileAction.Pin, ProfileAction.Unpin -> Glyphs.Pin
    ProfileAction.AllActivity -> Glyphs.Layers
    ProfileAction.ChooseName -> MenuGlyphs.Edit
    ProfileAction.ChoosePhoto -> Glyphs.Gallery
    ProfileAction.Merge -> MenuGlyphs.Merge
    ProfileAction.Compare -> NetworkGlyph
    ProfileAction.Mute -> Glyphs.BellOff
    ProfileAction.Unmute -> MenuGlyphs.Bell
    ProfileAction.Snooze -> Glyphs.Snooze
    ProfileAction.Unsnooze, ProfileAction.ClearSnooze -> MenuGlyphs.Undo
    ProfileAction.Archive, ProfileAction.Unarchive -> Glyphs.Archive
    ProfileAction.Labels -> Glyphs.Tag
    ProfileAction.Translation -> Glyphs.Translate
    ProfileAction.VoiceClone -> Glyphs.Talk
    ProfileAction.RemoteImages, ProfileAction.AlwaysShow -> Glyphs.Eye
    ProfileAction.AutomaticVisibility -> MenuGlyphs.Undo
    ProfileAction.ThisIsMe -> Glyphs.Contact
    ProfileAction.ThisIsntMe -> MenuGlyphs.Undo
    ProfileAction.FromAccounts -> Glyphs.Contact
    ProfileAction.Share -> MenuGlyphs.Share
    ProfileAction.Copy -> MenuGlyphs.Copy
    ProfileAction.SaveToPhone, ProfileAction.AddToPhoneContact -> Glyphs.Contact
    ProfileAction.EditPhoneName -> MenuGlyphs.Edit
}

/**
 * The header's one-line summary (views.md "Header"): "Known since Mar 2015 · 34 photos · Vienna",
 * from Graph's facts; with none of those, the person's [networks] (already labelled).
 */
fun profileSummary(facts: List<GraphFact>, networks: List<String>): String {
    fun text(vararg predicates: String) = predicates.firstNotNullOfOrNull { p -> facts.firstOrNull { it.predicate == p }?.text?.ifBlank { null } }
    val parts = listOfNotNull(
        text("known_since")?.let { "Known since " + it.removeSuffix(" (photos)") },
        text("photos")?.substringBefore(" · "),
        text("lives_in", "photo_home")?.substringBefore(" · "),
    )
    if (parts.isNotEmpty()) return parts.joinToString(" · ")
    return networks.distinct().take(3).joinToString(" · ")
}

/** Which sections the user collapsed; it holds for every profile while the app runs. */
object ProfileSectionPrefs {
    private val collapsed = mutableStateMapOf<ProfileSection, Boolean>()
    fun isCollapsed(s: ProfileSection): Boolean = collapsed[s] ?: false
    fun toggle(s: ProfileSection) { collapsed[s] = !isCollapsed(s) }
}

/**
 * False inside a profile card whose title already names the content, so a feature's own heading
 * ("About", "Connections", "Photos with Alice") is not repeated under the card's.
 */
val LocalShowSectionTitle = staticCompositionLocalOf { true }

/**
 * One titled, collapsible section card. [content] is the feature's own composable; when it draws
 * nothing (no facts, no photos, Graph off), the card takes no space at all, title included.
 * [action] is an optional control at the end of the title row (See all, On the map).
 */
@Composable
fun ProfileCard(section: ProfileSection, action: (@Composable () -> Unit)? = null, content: @Composable () -> Unit) {
    val collapsed = ProfileSectionPrefs.isCollapsed(section)
    val surface = MaterialTheme.colorScheme.surfaceContainerLow
    val gap = 8.dp
    val corner = 16.dp
    val title: @Composable () -> Unit = {
        val ends = if (collapsed) corner else 0.dp
        Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(corner, corner, ends, ends)).clickable(onClickLabel = if (collapsed) "Expand" else "Collapse") { ProfileSectionPrefs.toggle(section) }
            .padding(start = ProfileCardInset, end = 4.dp, top = 2.dp, bottom = 2.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Text(section.title, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold,
                modifier = Modifier.weight(1f).padding(vertical = 10.dp))
            if (!collapsed) action?.invoke()
            Icon(Glyphs.ArrowDown, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(8.dp).size(18.dp).rotate(if (collapsed) 0f else 180f))
        }
    }
    val inner: @Composable () -> Unit = { CompositionLocalProvider(LocalShowSectionTitle provides false) { content() } }
    Layout(
        contents = listOf(title, inner),
        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp).drawBehind {
            val h = size.height - gap.toPx()
            if (h > 0f) drawRoundRect(surface, size = Size(size.width, h), cornerRadius = CornerRadius(corner.toPx()))
        },
    ) { (header, body), constraints ->
        val loose = Constraints(maxWidth = constraints.maxWidth)
        // The body is measured even while collapsed, only to know whether it has anything.
        val bodies = body.map { it.measure(loose) }
        val bodyHeight = bodies.sumOf { it.height }
        if (bodyHeight == 0) return@Layout layout(constraints.minWidth, 0) {}
        val heads = header.map { it.measure(loose) }
        val headHeight = heads.sumOf { it.height }
        val bottom = 8.dp.roundToPx()
        val height = headHeight + (if (collapsed) 0 else bodyHeight + bottom) + gap.roundToPx()
        layout(constraints.maxWidth, height) {
            var y = 0
            for (p in heads) { p.place(0, y); y += p.height }
            if (!collapsed) for (p in bodies) { p.place(0, y); y += p.height }
        }
    }
}

/** A small heading inside a section card ("Default send channel"). */
@Composable
fun ProfileSubheading(text: String) {
    Text(text, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(start = ProfileCardInset, end = ProfileCardInset, top = 8.dp, bottom = 2.dp))
}

/** A thin divider between parts of one card. */
@Composable
fun ProfileCardDivider() {
    HorizontalDivider(Modifier.padding(horizontal = ProfileCardInset, vertical = 4.dp), color = MaterialTheme.colorScheme.outlineVariant)
}

/** A round header action with its word under it (views.md "Header"). */
@Composable
internal fun ProfileActionLabel(text: String) {
    Text(text, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}
