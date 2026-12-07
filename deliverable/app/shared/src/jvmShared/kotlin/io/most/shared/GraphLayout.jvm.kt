package io.most.shared

import java.security.MessageDigest

internal actual fun hashGraphLayout(value: String): String = MessageDigest.getInstance("SHA-256")
    .digest(value.encodeToByteArray())
    .joinToString("") { "%02x".format(it.toInt() and 0xff) }
