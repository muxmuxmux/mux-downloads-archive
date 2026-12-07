package io.most.shared

import androidx.compose.ui.graphics.Color
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** Quick Share arrivals in the shared UI (nearby-share.md), with a fake core and no phone. */
class ArrivalsTest {
    private val uri = "content://com.android.externalstorage.documents/tree/primary%3ADownload%2FQuick%20Share/document/primary%3ADownload%2FQuick%20Share%2FIMG_0001.jpg"

    private fun arrival(msgtype: String = "m.image", mime: String = "image/jpeg") = Item(
        id = 1, accountId = "quickshare:device", kind = "message", blobRef = uri, summary = "Photo",
        payload = buildJsonObject { put("msgtype", msgtype); put("body", "IMG_0001.jpg"); put("most.content_uri", uri)
            put("info", buildJsonObject { put("mimetype", mime) }) },
    )

    @Test
    fun theNetworkHasItsOwnLabelGlyphAndColour() {
        assertEquals("Quick Share", networkLabel("quickshare"))
        assertSame(OfficialMarks.QuickShare, networkGlyph("quickshare"))
        assertEquals(Color(0xFF1E88E5), networkColours("quickshare")?.background)
    }

    @Test
    fun anArrivalReferencesItsFileAndOpensOutsideTheViewer() {
        val item = arrival()
        assertTrue(item.isArrival())
        assertFalse(item.opensInViewer())
        assertFalse(item.isAlbumMedia())
        val stored = Item(id = 2, blobRef = "abc123", payload = buildJsonObject { put("msgtype", "m.image") })
        assertFalse(stored.isArrival())
        assertTrue(stored.opensInViewer())
    }

    @Test
    fun aFileArrivalKeepsTheFileChip() {
        assertTrue(arrival("m.file", "application/pdf").hasFileChip())
    }

    @Test
    fun theMediaPathOfAnArrivalIsItsContentUriWithoutAskingTheCore() = runTest {
        val api = Api(FakeCore())
        assertEquals(uri, api.mediaPath("mxc://most.local/$uri"))
        // A blob the fake core does not hold still goes to the core.
        assertNull(api.mediaPath("mxc://most.local/abc123"))
    }

    @Test
    fun theRailHasAQuickShareEntryAfterPhoneOnceTheAccountExists() {
        val chat = Account(id = "whatsapp:1", kind = "chat", network = "whatsapp")
        val phone = Account(id = "androidcalllog:device", kind = "calls", network = "androidcalllog")
        val arrivals = Account(id = "quickshare:device", kind = "files", network = "quickshare")
        assertFalse(ArrivalsChannel in railChannels(listOf(chat, phone)))
        val rail = railChannels(listOf(arrivals, chat, phone))
        assertEquals(listOf("net:androidcalllog", "net:whatsapp", "net:quickshare"), rail.map { it.key })
        assertEquals(RailGroup.Nearby, railGroupOf(ArrivalsChannel))
        assertTrue(arrivalsPromptShown(ArrivalsAccess.Off))
        assertFalse(arrivalsPromptShown(ArrivalsAccess.Unavailable))
    }

    @Test
    fun aQuickShareDeviceIsNotASendChannel() {
        assertFalse(PersonChannel(id = 1, network = "quickshare").canSend())
        assertTrue(PersonChannel(id = 2, network = "whatsapp").canSend())
    }
}
