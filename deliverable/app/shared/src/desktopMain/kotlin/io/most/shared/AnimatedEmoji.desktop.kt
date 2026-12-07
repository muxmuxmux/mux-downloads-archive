package io.most.shared

import androidx.compose.runtime.Composable

actual fun readFileHeader(path: String, count: Int): ByteArray? = readHeaderJvm(path, count)

actual fun readLottieJson(path: String, maxBytes: Int): String? = readLottieJsonJvm(path, maxBytes)

/** The desktop has no system-wide reduce-motion or battery saver setting mux reads. */
@Composable
actual fun rememberMotionAllowed(): Boolean = true
