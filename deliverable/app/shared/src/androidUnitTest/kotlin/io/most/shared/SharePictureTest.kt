package io.most.shared

import android.content.Intent
import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

/**
 * The shared picture's hand-over (graph.md "Sharing a picture") matches the app's FileProvider: the
 * cache directory is one most_files.xml exposes, the authority is the manifest's, and only read
 * permission is granted.
 */
class SharePictureTest {
    private fun appFile(path: String): String {
        val f = listOf(File("../android/$path"), File("android/$path"), File("deliverable/app/android/$path")).first { it.exists() }
        return f.readText()
    }

    @Test
    fun handOverMatchesTheFileProvider() {
        val paths = appFile("src/main/res/xml/most_files.xml")
        assertTrue(Regex("""<cache-path\s+name="share"\s+path="${SharePicture.Dir}/"\s*/>""").containsMatchIn(paths), "most_files.xml exposes cache/${SharePicture.Dir}/")
        val manifest = appFile("src/main/AndroidManifest.xml")
        assertTrue(manifest.contains("android:authorities=\"\${applicationId}.files\""), "FileProvider authority")
        assertTrue(manifest.contains("android:grantUriPermissions=\"true\""))
        assertEquals("io.most.app.files", SharePicture.authority("io.most.app"))
        assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, SharePicture.Grant)
        assertEquals(0, SharePicture.Grant and Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
        assertEquals("image/png", SharePicture.Mime)
        assertTrue(SharePicture.File.endsWith(".png"))
    }
}
