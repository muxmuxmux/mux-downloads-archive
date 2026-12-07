package io.most.desktop

import io.most.shared.PhoneCompletion
import io.most.shared.PhoneEgress
import io.most.shared.PhoneEffect
import io.most.shared.PhoneOutcome
import io.most.shared.PhonePlatform
import io.most.shared.PhoneToolRequest
import io.most.shared.PhoneUi
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import java.awt.FileDialog
import java.awt.Frame

/**
 * The Mac's phone tools (phone-tools.md "Mac"). The Swift host serves device facts, copy, Clock and
 * speech; this app serves paste and photo selection, which need its window.
 */
internal class MacPhonePlatform(
    private val client: HostClient,
    private val window: Frame,
    private val scope: CoroutineScope,
    hostTools: Collection<String>,
) : PhonePlatform {
    override val tools: Set<String> = hostTools.filter { it in HOST_TOOLS }.toSet() + LOCAL_TOOLS

    override fun handsOff(tool: String) = tool == "phone.photo.pick" || tool == "phone.alarm.open_clock"

    override fun releaseAll() {
        scope.launch { runCatching { client.call("desktop.phone.stop") } }
    }

    override suspend fun run(request: PhoneToolRequest, ui: PhoneUi): PhoneCompletion = when (request.tool) {
        "phone.clipboard.paste_text" -> {
            val max = (request.args["maxChars"] as? JsonPrimitive)?.longOrNull?.toInt() ?: 1024
            val egress = request.egress
            val text = ui.paste(max)
            if (egress == null || text == null || !ui.confirmSend("Pasted text", listOf(text), egress)) PhoneCompletion.of(PhoneOutcome.DENIED)
            else PhoneCompletion.ok(buildJsonObject { put("text", text); put("chars", text.length) })
        }
        "phone.photo.pick" -> request.egress?.let { pickPhotos((request.args["maxItems"] as? JsonPrimitive)?.longOrNull?.toInt() ?: 1, ui, it) }
            ?: PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
        in HOST_TOOLS -> host(request, ui)
        else -> PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
    }

    private suspend fun host(request: PhoneToolRequest, ui: PhoneUi): PhoneCompletion {
        val speech = request.tool == "phone.tts.speak"
        if (speech) ui.effectStarted(PhoneEffect(SPEECH, "Speaking") { releaseAll() })
        try {
            val answer = client.call("desktop.phone.run", buildJsonObject {
                put("tool", request.tool)
                put("args", request.args)
            }) as? JsonObject ?: return PhoneCompletion.of(PhoneOutcome.UNAVAILABLE)
            val outcome = (answer["outcome"] as? JsonPrimitive)?.contentOrNull ?: PhoneOutcome.UNAVAILABLE
            return PhoneCompletion(outcome, answer["result"] as? JsonObject)
        } catch (e: CancellationException) {
            if (speech) withContext(NonCancellable) { runCatching { client.call("desktop.phone.stop") } }
            throw e
        } finally {
            if (speech) ui.effectEnded(SPEECH)
        }
    }

    /**
     * A system file dialog limited to images. The images go to the model only when the user
     * chooses Send; otherwise only the count does.
     */
    private suspend fun pickPhotos(maxItems: Int, ui: PhoneUi, egress: PhoneEgress): PhoneCompletion {
        val files = withContext(Dispatchers.Main) {
            val dialog = FileDialog(window, "Choose photos", FileDialog.LOAD)
            try {
                dialog.isMultipleMode = maxItems > 1
                dialog.setFilenameFilter { _, name -> name.substringAfterLast('.', "").lowercase() in IMAGE_TYPES }
                dialog.isVisible = true
                dialog.files.orEmpty().filter { it.extension.lowercase() in IMAGE_TYPES }.take(maxItems)
            } finally {
                dialog.dispose()
            }
        }
        if (files.isEmpty()) return PhoneCompletion.of(PhoneOutcome.CANCELLED)
        val images = withContext(Dispatchers.IO) { files.mapNotNull { encodeForModel(it) } }
        val send = images.isNotEmpty() && ui.confirmSend(if (files.size == 1) "Picked photo" else "Picked photos",
            listOf("${images.size} photo(s), downscaled, without location or other metadata."), egress, images.map { it.bytes })
        return PhoneCompletion.ok(buildJsonObject {
            put("count", files.size)
            put("sent", send)
            if (send) putJsonArray("images") {
                images.forEach { img ->
                    add(buildJsonObject {
                        put("mime", "image/jpeg")
                        put("data", java.util.Base64.getEncoder().encodeToString(img.bytes))
                        put("width", img.width)
                        put("height", img.height)
                    })
                }
            }
        })
    }

    companion object {
        private const val SPEECH = "speech"
        private val IMAGE_TYPES = setOf("jpg", "jpeg", "png", "heic", "heif", "gif", "webp", "tif", "tiff")
        val HOST_TOOLS = setOf(
            "phone.battery.get", "phone.network.get", "phone.device.get", "phone.notifications.status",
            "phone.clipboard.copy_text", "phone.alarm.open_clock", "phone.tts.speak",
        )
        val LOCAL_TOOLS = setOf("phone.clipboard.paste_text", "phone.photo.pick")

        /** The host tools the Swift host reports. */
        suspend fun hostTools(client: HostClient): List<String> =
            (runCatching { client.call("desktop.phone.tools") }.getOrNull() as? JsonArray)
                ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }.orEmpty()
    }
}

internal class EncodedImage(val bytes: ByteArray, val width: Int, val height: Int)

/**
 * Reads an image, downscales it to at most 1,600 pixels on a side and writes a fresh JPEG, which
 * carries none of the original's metadata.
 */
internal fun encodeForModel(file: java.io.File): EncodedImage? = runCatching {
    val source = javax.imageio.ImageIO.read(file) ?: return null
    val scale = minOf(1.0, 1600.0 / maxOf(source.width, source.height))
    val w = maxOf(1, (source.width * scale).toInt())
    val h = maxOf(1, (source.height * scale).toInt())
    val target = java.awt.image.BufferedImage(w, h, java.awt.image.BufferedImage.TYPE_INT_RGB)
    val g = target.createGraphics()
    g.setRenderingHint(java.awt.RenderingHints.KEY_INTERPOLATION, java.awt.RenderingHints.VALUE_INTERPOLATION_BILINEAR)
    g.drawImage(source, 0, 0, w, h, java.awt.Color.WHITE, null)
    g.dispose()
    val out = java.io.ByteArrayOutputStream()
    if (!javax.imageio.ImageIO.write(target, "jpg", out) || out.size() > 1_500_000) return null
    EncodedImage(out.toByteArray(), w, h)
}.getOrNull()
