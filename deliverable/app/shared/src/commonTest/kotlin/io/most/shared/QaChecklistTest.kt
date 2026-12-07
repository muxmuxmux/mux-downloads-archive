package io.most.shared

import kotlinx.serialization.json.Json
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse

class QaChecklistTest {
    @Test
    fun pendingAndDismissedItemsSurviveRestartUpgradeAndRollback() {
        var saved: String? = null
        fun open(build: String, items: String) =
            QaChecklist("""{"buildId":"$build","items":[$items]}""", saved) { saved = it }

        val map = item("map-change", "map")
        val calendar = item("calendar-change", "calendar")
        val initial = open("first", "$map,$map,$calendar")
        assertEquals(listOf("map-change", "calendar-change"), initial.pending.map { it.id })
        initial.dismiss("map-change")
        assertEquals(initial.pending, open("first", "$map,$calendar").pending)

        val upgraded = open("second", "$map,${item("picker-change", "new-conversation")}")
        assertEquals(
            listOf("picker-change", "calendar-change"),
            upgraded.pending.map { it.id },
        )
        assertFalse(open("first", "$map,$calendar").pending.any { it.id == "map-change" })
    }

    @Test
    fun onlyManifestFeaturesBecomeUpdates() {
        assertEquals(emptyList(), qaBuildItems("""{"buildId":"one","items":[]}"""))
        assertEquals(emptyList(), qaBuildItems(null))
        assertEquals(emptyList(), qaBuildItems("invalid JSON"))
        assertEquals(emptyList(), qaBuildItems("""{"schemaVersion":2,"buildId":"one"}"""))
        assertEquals(
            listOf("feature"),
            qaBuildItems("""{"buildId":"two","items":[${item("feature", "inbox")}]}""").map { it.id },
        )
    }

    @Test
    fun replacesPendingTestAssignmentsWithFeatureUpdatesAndKeepsDismissals() {
        val instructions = "Confirm the Inbox loads and you can scroll it when it has entries."
        val description = "Check that this build (0.1, one) opens the Inbox."
        val inboxFeature = QaItem("inbox-feature", description, QaDestination.Inbox, instructions)
        val legacyRelease = inboxFeature.copy(id = "build:release:one")
        val legacyLocal = legacyRelease.copy(
            id = "build:local:1:0.1:abc1234",
            description = "Check that this build (0.1, local 1:0.1:abc1234) opens the Inbox.",
        )
        val differentShape = legacyRelease.copy(id = "build:release:two", instructions = "Check a feature.")
        val update = QaItem("first-update", "Search shows saved contacts.", QaDestination.Inbox)
        val dismissed = setOf("dismissed-feature", "build:release:old")
        var saved = Json.encodeToString(QaProgress(listOf(legacyRelease, legacyLocal, inboxFeature, differentShape, update), dismissed))
        val first = QaChecklist(null, saved) { saved = it }
        assertEquals(listOf(update), first.pending)
        assertEquals(dismissed, Json.decodeFromString<QaProgress>(saved).dismissed)
        val upgraded = QaChecklist(
            """{"buildId":"current","items":[${item("dismissed-feature", "inbox")}]}""",
            saved,
        ) { saved = it }
        assertEquals(first.pending, upgraded.pending)
    }

    @Test
    fun onlyAllowlistedDestinationsAndNonReservedIdsAreAccepted() {
        val manifest = """
            {"buildId":"one","items":[
                ${item("valid", "accounts")},
                ${item("url", "https://example.com")},
                ${item("send", "send")},
                ${item("archive", "archive")},
                ${item("rsvp", "rsvp")},
                ${item("authorize", "authorize")},
                ${item("build:release:one", "inbox")}
            ]}
        """.trimIndent()
        assertEquals(listOf("valid"), qaBuildItems(manifest).map { it.id })
    }

    @Test
    fun eachAllowedDestinationResolvesToItsSafeEntryPoint() {
        assertEquals(
            listOf(Screen.Hub, Screen.GraphMap(), Screen.Hub, Screen.GraphNetwork(), Screen.Accounts,
                Screen.Settings, Screen.NewConversation, Screen.Qa),
            QaDestination.entries.map { it.screen() },
        )
    }

    @Test
    fun moreIndicatorTracksNewUpdatesThroughLastDismissal() {
        val manifest = """{"buildId":"one","items":[${item("one", "inbox")},${item("two", "calendar")}]}"""
        val checklist = QaChecklist(manifest, null) {}
        assertEquals("2 new updates", qaPendingLabel(checklist.pending.size))
        checklist.dismiss("one")
        assertEquals("1 new update", qaPendingLabel(checklist.pending.size))
        checklist.dismiss("two")
        assertEquals(null, qaPendingLabel(checklist.pending.size))
    }

    private fun item(id: String, target: String) =
        """{"id":"$id","description":"A feature has changed.","destination":"$target"}"""
}
