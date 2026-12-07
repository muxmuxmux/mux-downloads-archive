package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class TelegramSetupTest {
    private val phone = LoginFlow("phone", "Phone")
    private val qr = LoginFlow("qr", "QR")
    private val ready = NetworkInfo(
        "telegram", "Telegram", running = true,
        flows = listOf(phone, LoginFlow("bot", "Bot"), qr),
    )

    @Test
    fun addUsesTheRefreshedPersonalFlowsAndReturnsToAccounts() {
        val stack = BackStack(Screen.Accounts, Screen.TelegramAddSetup(hasAccount = false))
        val network = assertNotNull(telegramSignInNetwork(listOf(ready)))
        assertEquals(listOf(phone, qr), network.flows)
        for (flow in network.flows) {
            stack.replace(Screen.Login(network.id, flow.id, flow.name))
            assertEquals(Screen.Login("telegram", flow.id, flow.name), stack.top.screen)
            assertTrue(stack.pop())
            assertEquals(Screen.Accounts, stack.top.screen)
            stack.push(Screen.TelegramAddSetup(hasAccount = false))
        }
    }

    @Test
    fun unavailableOrNonPersonalFlowsDoNotStartSignIn() {
        assertNull(telegramSignInNetwork(emptyList()))
        assertNull(telegramSignInNetwork(listOf(ready.copy(running = false))))
        assertNull(telegramSignInNetwork(listOf(ready.copy(needsConfig = "telegram_api_keys"))))
        assertNull(telegramSignInNetwork(listOf(ready.copy(flows = listOf(LoginFlow("manual", "Manual"))))))
        assertEquals(listOf(qr), telegramSignInNetwork(listOf(ready.copy(flows = listOf(qr))))?.flows)
    }

    @Test
    fun editingKeysKeepsTheExistingSettingsBackRoute() {
        val settings = Screen.AccountSettings("telegram:fixture")
        val stack = BackStack(settings, Screen.TelegramSetup)
        assertTrue(stack.pop())
        assertEquals(settings, stack.top.screen)
    }
}
