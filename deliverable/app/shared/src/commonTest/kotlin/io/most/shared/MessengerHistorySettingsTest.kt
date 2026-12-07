package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class MessengerHistorySettingsTest {
    @Test
    fun linkedMessengerAccountShowsRestoreButPlaceholderDoesNot() {
        val linked = Account("messenger:fixture", network = "messenger", loginId = "fixture")
        assertTrue(messengerHistoryEligible(linked))
        assertFalse(messengerHistoryEligible(linked.copy(importedPlaceholder = true)))
        assertFalse(messengerHistoryEligible(linked.copy(loginId = "")))
        assertFalse(messengerHistoryEligible(linked.copy(network = "instagram")))
        assertEquals("Reconnect your Messenger account to check its Secure Storage PIN backup",
            encryptedHistorySummary(EncryptedHistoryProgress(supported = true, connected = false)))
    }

    @Test
    fun pasteCannotTruncateARecoveryCodeIntoAPIN() {
        assertEquals("", editMessengerPIN("123456", "1234567890".repeat(4)))
        assertEquals("", editMessengerPIN("", "123 456"))
        assertEquals("123456", editMessengerPIN("", "123456"))
        assertEquals("123", editMessengerPIN("123", "123a"))
    }

    @Test
    fun restoreNeedsSixDigitsAndAttemptsLeft() {
        assertTrue(encryptedHistoryCanAttempt("123456", null, false))
        assertTrue(encryptedHistoryCanAttempt("123456", 5, false))
        assertFalse(encryptedHistoryCanAttempt("12345", 5, false))
        assertFalse(encryptedHistoryCanAttempt("12a456", 5, false))
        assertFalse(encryptedHistoryCanAttempt("123456", 0, true))
    }

    @Test
    fun fewAttemptsLeftNeedTheRiskConfirmed() {
        assertFalse(encryptedHistoryCanAttempt("123456", 2, false))
        assertFalse(encryptedHistoryCanAttempt("123456", 1, false))
        assertTrue(encryptedHistoryCanAttempt("123456", 2, true))
        assertTrue(encryptedHistoryCanAttempt("123456", 3, false))
    }

    @Test
    fun summaryShowsProgress() {
        assertEquals("3 of 10 chats · 75 messages restored",
            encryptedHistorySummary(EncryptedHistoryProgress(supported = true, active = true, total = 10, done = 3, messages = 75)))
        assertEquals("Paused · 3 of 10 chats · 75 messages",
            encryptedHistorySummary(EncryptedHistoryProgress(supported = true, active = true, paused = true, total = 10, done = 3, messages = 75)))
        assertEquals("Restored 75 messages from 10 chats.",
            encryptedHistorySummary(EncryptedHistoryProgress(supported = true, status = "Restored 75 messages from 10 chats.")))
    }
}
