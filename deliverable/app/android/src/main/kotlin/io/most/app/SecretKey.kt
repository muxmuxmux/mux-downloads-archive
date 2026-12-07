package io.most.app

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import java.io.File
import java.security.KeyStore
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * The data key of the core's encrypted secret store (data-model.md, "Secrets"). A random 32-byte
 * key is kept on disk only wrapped (AES-GCM) by an AES key that lives in the Android Keystore and
 * never leaves it. The unwrapped key is handed to the core in memory and never logged.
 */
object SecretKey {
    private const val TAG = "most"
    private const val KEYSTORE = "AndroidKeyStore"
    private const val ALIAS = "most_secrets_wrap"
    private const val WRAPPED_FILE = "secrets.key"
    private const val GCM_TAG_BITS = 128

    /** Returns the data key, creating and wrapping a new one on first use; null if the Keystore fails. */
    fun dataKey(dataDir: File): ByteArray? = try {
        val file = File(dataDir, WRAPPED_FILE)
        val wrapKey = keystoreKey()
        val existing = if (file.exists()) {
            try {
                unwrap(wrapKey, file.readBytes())
            } catch (e: javax.crypto.AEADBadTagException) {
                // The Keystore key that wrapped it is gone, so the old secrets cannot be read. Keep
                // the file aside; the core then keeps its unreadable store aside too (data-model.md).
                Log.e(TAG, "Secret store key cannot be unwrapped; starting a new one")
                file.renameTo(File(dataDir, "$WRAPPED_FILE.unreadable-" + System.currentTimeMillis()))
                null
            }
        } else null
        if (existing != null) {
            existing
        } else {
            val key = ByteArray(32).also { SecureRandom().nextBytes(it) }
            dataDir.mkdirs()
            val tmp = File(dataDir, "$WRAPPED_FILE.tmp")
            java.io.FileOutputStream(tmp).use { out ->
                out.write(wrap(wrapKey, key))
                out.fd.sync()
            }
            if (!tmp.renameTo(file)) throw IllegalStateException("could not save $WRAPPED_FILE")
            key
        }
    } catch (e: Exception) {
        // Without a key the core keeps its secrets in the plaintext store; nothing is lost.
        Log.e(TAG, "Secret store key unavailable: ${e.javaClass.simpleName}")
        null
    }

    fun dataKeyBase64(dataDir: File): String? =
        dataKey(dataDir)?.let { Base64.encodeToString(it, Base64.NO_WRAP).also { _ -> it.fill(0) } }

    fun wrapBackupRecoveryCode(code: String): String {
        val bytes = code.encodeToByteArray()
        return try {
            Base64.encodeToString(wrap(keystoreKey("most_backup_wrap"), bytes), Base64.NO_WRAP)
        } finally {
            bytes.fill(0)
        }
    }

    fun unwrapBackupRecoveryCode(wrapped: String): String {
        val ks = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        val key = ks.getKey("most_backup_wrap", null) as? SecretKey ?: error("Backup key unavailable")
        val bytes = unwrap(key, Base64.decode(wrapped, Base64.NO_WRAP))
        return try {
            bytes.decodeToString()
        } finally {
            bytes.fill(0)
        }
    }

    private fun keystoreKey(alias: String = ALIAS): SecretKey {
        val ks = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        (ks.getKey(alias, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE)
        gen.init(
            KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                // The service unwraps it after a reboot with the screen locked, so no user auth.
                .setUserAuthenticationRequired(false)
                .build(),
        )
        return gen.generateKey()
    }

    /** iv length (1 byte) + iv + ciphertext with tag. */
    private fun wrap(wrapKey: SecretKey, key: ByteArray): ByteArray {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, wrapKey)
        val iv = cipher.iv
        return byteArrayOf(iv.size.toByte()) + iv + cipher.doFinal(key)
    }

    private fun unwrap(wrapKey: SecretKey, blob: ByteArray): ByteArray {
        val ivLen = blob[0].toInt()
        val iv = blob.copyOfRange(1, 1 + ivLen)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, wrapKey, GCMParameterSpec(GCM_TAG_BITS, iv))
        return cipher.doFinal(blob, 1 + ivLen, blob.size - 1 - ivLen)
    }
}
