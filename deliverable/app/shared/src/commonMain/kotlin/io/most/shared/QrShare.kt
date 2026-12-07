package io.most.shared

import androidx.compose.runtime.Composable

/**
 * One code to share (views.md "Connect"): [content] is what the QR encodes, [title] and [caption]
 * are printed under it in the picture (the person's name, the network and handle), and [text] goes
 * with it, the link itself so it can be tapped without scanning. [slot] names the one cached
 * picture it overwrites, one per network.
 */
data class QrSharePayload(val slot: String, val content: String, val title: String, val caption: String, val text: String)

/**
 * Opens the system share sheet with the code as a picture on white with the name and network under
 * it, and the link as text. [onError] says why it couldn't.
 */
@Composable
expect fun rememberQrSharer(onError: (String) -> Unit): (QrSharePayload) -> Unit
