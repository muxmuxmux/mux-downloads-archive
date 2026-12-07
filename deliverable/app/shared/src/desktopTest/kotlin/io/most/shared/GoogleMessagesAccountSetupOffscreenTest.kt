package io.most.shared

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButtons
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.unit.Density
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalComposeUiApi::class)
class GoogleMessagesAccountSetupOffscreenTest {
    @Test
    fun macWithoutAFlowShowsGuidanceAndNeverDispatchesSignIn() {
        val unavailable = assertNotNull(googleMessagesSetupNote(mac = true, network = null))
        assertTrue(unavailable.contains("unavailable on Mac"))
        val choices = accountSetupChoices(emptyList(), emptySet(), emptySet(), emptySet(), mapOf("gmessages" to unavailable))
        val choice = choices.single()
        assertEquals(unavailable, choice.unavailable)
        assertEquals(0, tap(choice, enabled = true))
        assertNull(googleMessagesSetupNote(mac = false, network = null))
    }

    @Test
    fun markedAvailableFlowDispatchesExactlyOneCallback() {
        val marked = NetworkInfo("gmessages", running = true, flows = listOf(LoginFlow("google")))
        assertNull(googleMessagesSetupNote(mac = true, network = marked))
        val choice = accountSetupChoices(emptyList(), setOf(marked.id), emptySet(), emptySet()).single()
        assertEquals(1, tap(choice, marked.running))
    }

    @Test
    fun phoneSmsExplainsAndroidRequirementAndLeavesAndroidSetupAvailable() {
        val mac = unavailableMacAccountSetup(mac = true, messages = null)
        val macChoice = accountSetupChoices(emptyList(), emptySet(), emptySet(), emptySet(), mac)
            .single { it.network == PhoneSmsNetwork }
        assertTrue(assertNotNull(macChoice.unavailable).contains("reads texts from Android"))
        assertEquals(0, tap(macChoice, enabled = true))
        val imported = Account(id = "fixture-sms", kind = "sms", network = PhoneSmsNetwork,
            importedPlaceholder = true)
        assertEquals(0, tap { onClick ->
            AccountListRow(imported, nativeState = null, unavailable = mac[imported.network], onClick = onClick)
        })

        val android = unavailableMacAccountSetup(mac = false, messages = null)
        val androidChoice = accountSetupChoices(emptyList(), setOf(PhoneSmsNetwork), emptySet(), emptySet(), android).single()
        assertNull(androidChoice.unavailable)
        assertEquals(1, tap(androidChoice, enabled = true))
    }

    @Test
    fun importedSteamAccountAndPickerExplainAndroidSignInWithoutDispatching() {
        val imported = Account(id = "fixture-steam", kind = "chat", network = "steam",
            state = "needs_sign_in", importedPlaceholder = true)
        val mac = unavailableMacAccountSetup(mac = true, messages = null)
        val guidance = assertNotNull(mac[imported.network])
        assertTrue(guidance.contains("use mux on Android"))
        val picker = accountSetupChoices(listOf(imported), emptySet(), emptySet(), emptySet(), mac)
            .single { it.network == imported.network }
        assertEquals(guidance, picker.unavailable)
        assertEquals(0, tap(picker, enabled = true))
        assertEquals(0, tap { onClick ->
            AccountListRow(imported, nativeState = null, unavailable = guidance, onClick = onClick)
        })

        val android = unavailableMacAccountSetup(mac = false, messages = null)
        val androidChoice = accountSetupChoices(emptyList(), setOf("steam"), emptySet(), emptySet(), android).single()
        assertNull(androidChoice.unavailable)
        assertEquals(1, tap(androidChoice, enabled = true))
    }

    @Test
    fun nearbyArchiveRowsAndPickerExplainAndroidSetupWithoutDispatching() {
        val networks = setOf("bonjour", "bitchat", "localsend", "kdeconnect", ArrivalsNetwork)
        val imported = networks.map { network ->
            Account(id = "fixture-$network", network = network, state = "needs_sign_in", importedPlaceholder = true)
        }
        val mac = unavailableMacAccountSetup(mac = true, messages = null)
        val choices = accountSetupChoices(imported, emptySet(), emptySet(), emptySet(), mac)
            .filter { it.network in networks }.associateBy { it.network }
        assertEquals(networks, choices.keys)
        for (account in imported) {
            val choice = choices.getValue(account.network)
            val guidance = assertNotNull(choice.unavailable)
            assertTrue(guidance.contains("mux on Android"))
            assertEquals(1, choice.accountCount)
            assertEquals(0, tap(choice, enabled = true))
            assertEquals(0, tap { onClick ->
                AccountListRow(account, nativeState = null, unavailable = guidance, onClick = onClick)
            })
        }

        val android = unavailableMacAccountSetup(mac = false, messages = null)
        val androidChoices = accountSetupChoices(emptyList(), networks, emptySet(), emptySet(), android)
        assertEquals(networks, androidChoices.map { it.network }.toSet())
        assertTrue(androidChoices.all { it.unavailable == null })
    }

    private fun tap(choice: AccountSetupChoice, enabled: Boolean): Int =
        tap { onClick -> AccountSetupPickerRow(choice, enabled, restoreAccess = false, onClick = onClick) }

    private fun tap(content: @Composable (() -> Unit) -> Unit): Int {
        var calls = 0
        val scene = ImageComposeScene(360, 120, Density(1f)) {
            MaterialTheme { content { calls++ } }
        }
        try {
            scene.render(0).close()
            scene.render(16_000_000).close()
            scene.sendPointerEvent(PointerEventType.Press, Offset(90f, 24f), timeMillis = 24,
                type = PointerType.Mouse, buttons = PointerButtons(isPrimaryPressed = true))
            scene.sendPointerEvent(PointerEventType.Release, Offset(90f, 24f), timeMillis = 36,
                type = PointerType.Mouse, buttons = PointerButtons())
        } finally {
            scene.close()
        }
        return calls
    }
}
