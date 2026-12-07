package io.most.app

import io.most.shared.ArchiveExportFailure
import io.most.shared.ArchiveTransferFiles
import io.most.shared.CoreClient
import io.most.shared.CoreError
import io.most.shared.exportAfterChoosing
import java.io.ByteArrayInputStream
import java.io.File
import java.io.OutputStream
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class AndroidArchivePickerTransferTest {
    @get:Rule val temporary = TemporaryFolder()
    private val fixture = "authenticated archive fixture".encodeToByteArray()

    private fun core(calls: MutableList<String>, fail: Boolean = false) = object : CoreClient {
        override val events = MutableSharedFlow<JsonObject>()
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method
            val file = File(params.getValue("path").jsonPrimitive.content)
            if (fail) throw CoreError("private diagnostic", "archive_integrity")
            if (method == "archive.current.export") file.writeBytes(fixture)
            else assertArrayEquals(fixture, file.readBytes())
            val digest = ArchiveTransferFiles.copy(ByteArrayInputStream(fixture), OutputStream.nullOutputStream())
            return buildJsonObject { put("sha256", digest.sha256); put("bytes", digest.bytes) }
        }
    }

    @Test fun chooserCancellationDoesNotTouchCoreOrProvider() = runBlocking {
        val calls = mutableListOf<String>()
        val saved = exportAfterChoosing<Boolean>(core(calls), choose = { null }, scratch = { error("scratch") }) { _, _, _, _ ->
            error("publish")
        }
        assertFalse(saved)
        assertTrue(calls.isEmpty())
    }

    @Test fun chooserPrecedesFailedPreflightAndProviderCreatesNothing() = runBlocking {
        val calls = mutableListOf<String>()
        val result = runCatching {
            exportAfterChoosing(core(calls, fail = true), choose = { calls += "chooser"; true },
                scratch = { temporary.newFolder() }) { _, _, _, _ -> error("publish") }
        }
        assertEquals(listOf("chooser", "archive.current.export"), calls)
        val error = result.exceptionOrNull()
        assertTrue(error is ArchiveExportFailure)
        assertTrue(error!!.message!!.contains("archive preparation (archive_integrity)"))
        assertFalse(error.message!!.contains("private diagnostic"))
    }

    @Test fun providerReadbackMustBeNonemptyAndAuthenticated() = runBlocking {
        for (validReadback in listOf(false, true)) {
            val calls = mutableListOf<String>()
            val result = runCatching {
                exportAfterChoosing(core(calls), choose = { calls += "chooser"; true },
                    scratch = { temporary.newFolder() }) { _, draft, _, verify ->
                    calls += "provider write"
                    assertArrayEquals(fixture, draft.readBytes())
                    verify(ByteArrayInputStream(if (validReadback) fixture else byteArrayOf()))
                }
            }
            val beforeReadback = listOf("chooser", "archive.current.export", "archive.current.verify_export", "provider write")
            if (validReadback) {
                assertEquals(true, result.getOrThrow())
                assertEquals(beforeReadback, calls)
            } else {
                assertEquals(beforeReadback, calls)
                assertTrue(result.exceptionOrNull()!!.message!!.contains("saved archive verification"))
            }
        }
    }

    @Test fun pickedImportStillStagesExactBytes() = runBlocking {
        val imported = stagePickedArchive(temporary.newFile("import-input")) { ByteArrayInputStream(fixture) }
        assertArrayEquals(fixture, File(imported.path).readBytes())
        imported.remove()
        assertFalse(File(imported.path).exists())
    }
}
