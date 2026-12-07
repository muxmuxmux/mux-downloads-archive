package io.most.shared

import java.awt.image.BufferedImage
import java.io.File
import javax.imageio.ImageIO
import kotlin.io.path.createTempDirectory
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.serialization.json.buildJsonObject

class ReaderAvatarTest {
    @Test
    fun fallsBackFromAnUnusablePictureAndRetainsAnOpaqueDarkPhoto() = runTest {
        val directory = createTempDirectory("mux-reader-photo-test").toFile()
        try {
            val dark = File(directory, "dark.png")
            val transparent = File(directory, "transparent.png")
            val malformed = File(directory, "malformed.png").apply { writeText("not an image") }
            val portrait = BufferedImage(16, 16, BufferedImage.TYPE_INT_ARGB)
            ImageIO.write(portrait, "png", transparent)
            portrait.setRGB(8, 8, 0xff020202.toInt())
            ImageIO.write(portrait, "png", dark)
            val calls = mutableListOf<String>()
            val api = Api(object : CoreClient {
                override val events = MutableSharedFlow<JsonObject>()
                override suspend fun call(method: String, params: JsonObject): kotlinx.serialization.json.JsonElement {
                    assertEquals("media.path", method)
                    val uri = params.getValue("uri").jsonPrimitive.content
                    calls += uri
                    val path = when (uri.substringAfterLast('/')) {
                        "dark" -> dark.path
                        "malformed" -> malformed.path
                        "transparent" -> transparent.path
                        else -> return JsonNull
                    }
                    return buildJsonObject { put("path", path) }
                }
            })
            val prefix = "mxc://example.org/${directory.name}"
            val reader = GroupReadPosition(10, 12, 11, network = "signal", name = "Alice",
                avatar = "$prefix/transparent", fallbackAvatar = "$prefix/dark")
            assertNotNull(receiptAvatarBitmap(api, reader, 60))
            assertEquals(listOf("$prefix/transparent", "$prefix/dark"), calls)
            assertNull(receiptAvatarBitmap(api, reader.copy(avatar = "$prefix/malformed", fallbackAvatar = "$prefix/unloaded"), 60))
            assertNull(receiptAvatarBitmap(api, reader.copy(avatar = "", fallbackAvatar = ""), 60))
            assertEquals("A", avatarLetter(reader.label))
        } finally {
            directory.deleteRecursively()
        }
    }
}
