package io.most.shared

import kotlinx.serialization.decodeFromString
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/** A Matrix account's Encryption section and network settings (matrix.md). */
class MatrixSettingsTest {
    @Test
    fun unverifiedWithSecureBackupAsksForTheKey() {
        val lines = matrixEncryptionLines(MatrixEncryption(deviceId = "ABCDEF", fingerprint = "aaaabbbbccccdd", secretStorage = true))
        assertEquals("This device is not verified yet. Enter your recovery key below.", lines[0])
        assertEquals("Device ID: ABCDEF", lines[1])
        assertEquals("Fingerprint: aaaa bbbb cccc dd", lines[2])
        assertEquals(3, lines.size)
    }

    @Test
    fun verifiedShowsTheBackup() {
        val lines = matrixEncryptionLines(MatrixEncryption(deviceId = "D", verified = true, secretStorage = true, backupVersion = "3", backupKeys = 1))
        assertEquals("This device is verified.", lines[0])
        assertEquals("Key backup restored: 1 key", lines.last())
    }

    @Test
    fun withoutSecureBackupSaysWhy() {
        assertTrue(matrixEncryptionLines(MatrixEncryption()).first().contains("no secure backup"))
    }

    @Test
    fun recoveryMessages() {
        assertEquals("Verified. Restored 12 keys from the backup.", matrixRecoveryMessage(MatrixRecovery(true, "1", 12)))
        assertEquals("Verified. The key backup held no keys.", matrixRecoveryMessage(MatrixRecovery(true, "1", 0)))
        assertEquals("Verified. The account has no key backup.", matrixRecoveryMessage(MatrixRecovery(true)))
    }

    @Test
    fun coreJsonParses() {
        val e = MostJson.decodeFromString<MatrixEncryption>(
            """{"device_id":"DEV","fingerprint":"f","verified":true,"secret_storage":true,"backup_version":"2","backup_keys":5}""",
        )
        assertEquals(MatrixEncryption("DEV", "f", true, true, "2", 5), e)
        val s = MostJson.decodeFromString<NetworkSettings>(
            """{"slack_unmute_channels":false,"linkedin_sync_conversations":0,"matrix_private_receipts":true,"matrix_unmute_large_rooms":true,"applies":"next_start"}""",
        )
        assertTrue(s.matrixPrivateReceipts && s.matrixUnmuteLargeRooms)
        assertEquals("Matrix", networkLabel("matrix"))
    }
}
