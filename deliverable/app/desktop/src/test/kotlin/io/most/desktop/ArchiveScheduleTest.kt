package io.most.desktop

import io.most.shared.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.*
import java.io.File
import java.nio.file.Files
import java.nio.file.Path
import kotlin.io.path.name
import kotlin.test.*

class ArchiveScheduleTest {
    private val start = 1_000_000L

    private class Store(var record: ArchiveScheduleRecord)
    private class Core : CoreClient {
        val methods = mutableListOf<String>()
        override val events = MutableSharedFlow<JsonObject>()
        var profile = "everything"
        var emptyExport = false
        var nextExport = 1
        var verifications = 0
        var onVerify: suspend () -> Unit = {}
        val previewed = mutableListOf<String>()
        private var preview = ""
        private val applied = mutableSetOf<String>()

        override suspend fun call(method: String, params: JsonObject): JsonElement {
            methods += method
            fun text(key: String) = params.getValue(key).jsonPrimitive.content
            return when (method) {
                "prefs.get" -> buildJsonObject { put("profile.active", profile) }
                "archive.current.preview" -> {
                    assertEquals(profile, text("profile_id"))
                    val file = File(text("path"))
                    preview = file.readText()
                    previewed += preview
                    when (preview) {
                        "locked" -> throw CoreError("", "archive_wrong_key")
                        "corrupt" -> throw CoreError("", "archive_corrupt")
                    }
                    val fingerprint = file.inputStream().use { it.copyArchive() }
                    buildJsonObject {
                        put("token", "synthetic")
                        put("profile_id", "global")
                        put("sha256", fingerprint.sha256)
                        put("own_origin", preview == "own")
                    }
                }
                "archive.current.apply" -> {
                    assertEquals("global", text("profile_id"))
                    buildJsonObject { putJsonObject("added") { put("contacts", if (applied.add(preview)) 1 else 0) } }
                }
                "archive.current.discard" -> JsonObject(emptyMap())
                "archive.current.export" -> {
                    val file = File(text("path"))
                    assertFalse(file.exists())
                    file.writeText(if (emptyExport) "" else "export-${nextExport++}")
                    if (emptyExport) buildJsonObject { put("sha256", "0".repeat(64)); put("bytes", 0) }
                    else file.inputStream().use { it.copyArchive() }.json()
                }
                "archive.current.verify_export" -> {
                    onVerify()
                    verifications++
                    File(text("path")).inputStream().use { it.copyArchive() }.also {
                        assertEquals(it.sha256, text("sha256"))
                        assertEquals(it.bytes, text("bytes").toLong())
                    }.json()
                }
                "archive.key.reveal" -> buildJsonObject { put("encryption_key", "fixture-key") }
                "archive.import_key.status", "archive.key.status", "archive.key.rotate" -> buildJsonObject { put("configured", true) }
                else -> error(method)
            }
        }

        private fun ArchiveFingerprint.json() = buildJsonObject {
            put("sha256", sha256)
            put("bytes", bytes)
        }
    }

    private class Scheduler(
        core: Core, private val store: Store, private val scratch: Path, private val provider: ArchiveScheduleFolder,
        var time: Long,
    ) : ArchiveScheduler(core) {
        var registeredWake: Long? = null
        override fun load() = store.record
        override fun save(record: ArchiveScheduleRecord) { store.record = record }
        override fun folder(id: String) = provider
        override fun stage() = Files.createTempDirectory(scratch, "op-").resolve("stage.mux").toFile()
        override fun wake(at: Long?) { registeredWake = at }
        override fun now() = time
        override fun chooseFolder() = Unit
    }

    private fun scenario(block: suspend (Path, Path) -> Unit) {
        val temp = Files.createTempDirectory("mux-schedule-test-")
        try {
            runBlocking { block(Files.createDirectory(temp.resolve("files")), Files.createDirectory(temp.resolve("scratch"))) }
        } finally {
            temp.toFile().deleteRecursively()
        }
    }

    @Test fun macOneOffChoosesBeforeStagingAndPreservesAnExistingDestination() = scenario { dir, scratch ->
        val core = Core()
        val folder = MacArchiveScheduleFolder(dir)
        val original = dir.resolve("existing.mux").toFile().apply { writeText("keep me") }
        val result = runCatching {
            exportAfterChoosing(core, choose = {
                assertTrue(core.methods.isEmpty())
                original.name
            }, scratch = { Files.createTempDirectory(scratch, "op-").toFile() }) { name, draft, receipt, verify ->
                folder.publish(name, draft, ArchiveFingerprint(receipt.sha256, receipt.bytes)) { verify(folder.open(it)) }
            }
        }
        assertTrue(result.exceptionOrNull()!!.message!!.contains("destination_exists"))
        assertEquals("keep me", original.readText())
        assertEquals(listOf(original.name), dir.toFile().list()!!.toList())
    }

    @Test fun macOneOffRejectsFailedReadbackAndRemovesOnlyItsNewOutput() = scenario { dir, scratch ->
        val core = Core()
        val folder = MacArchiveScheduleFolder(dir)
        val original = dir.resolve("existing.mux").toFile().apply { writeText("keep me") }
        val result = runCatching {
            exportAfterChoosing(core, choose = { "new.mux" },
                scratch = { Files.createTempDirectory(scratch, "op-").toFile() }) { name, draft, receipt, verify ->
                folder.publish(name, draft, ArchiveFingerprint(receipt.sha256, receipt.bytes)) {
                    verify("corrupt provider bytes".byteInputStream())
                }
            }
        }
        assertTrue(result.exceptionOrNull()!!.message!!.contains("saved archive verification (archive_integrity)"))
        assertEquals(1, core.verifications)
        assertEquals(listOf(original.name), dir.toFile().list()!!.toList())
    }

    @Test fun forcedExportWithoutFolderPersistsFailureAndNeverCallsCore() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord())
        val folder = MacArchiveScheduleFolder(dir)
        val scheduler = Scheduler(core, store, scratch, folder, start)
        scheduler.exportNow()
        assertFalse(store.record.exporting.due != null)
        assertNull(store.record.exporting.success)
        assertTrue(core.methods.isEmpty())
        val restarted = Scheduler(core, store, scratch, folder, start)
        restarted.rearm()
        assertTrue("destination selection (invalid_result)" in restarted.state.value.exportSchedule.message)
        assertTrue(restarted.state.value.exportFiles.isEmpty())
    }

    @Test fun refreshUpdatesTheSharedFolderWithoutRunningEitherSchedule() = scenario { dir, scratch ->
        val core = Core()
        val scheduler = Scheduler(core, Store(ArchiveScheduleRecord(folder = dir.toString())), scratch,
            MacArchiveScheduleFolder(dir), start)
        scheduler.refresh()
        assertTrue(scheduler.state.value.folderAccessible)
        assertTrue(scheduler.state.value.exportFiles.isEmpty())

        val file = dir.resolve("new.mux").toFile().apply { writeText("synthetic") }
        scheduler.refresh()
        assertEquals(listOf(file.name), scheduler.state.value.exportFiles.map { it.name })
        assertTrue(file.delete())
        scheduler.refresh()
        assertTrue(scheduler.state.value.exportFiles.isEmpty())
        assertTrue(core.methods.all { it == "archive.import_key.status" || it == "archive.key.status" })
    }

    @Test fun scheduledExportFinishesReadbackBeforeQueuedRotation() = scenario { dir, scratch ->
        val core = Core()
        val verifying = CompletableDeferred<Unit>()
        val continueExport = CompletableDeferred<Unit>()
        core.onVerify = {
            verifying.complete(Unit)
            continueExport.await()
        }
        val scheduler = Scheduler(core, Store(ArchiveScheduleRecord(folder = dir.toString())), scratch,
            MacArchiveScheduleFolder(dir), start)
        scheduler.setExportEnabled(true)

        coroutineScope {
            val export = launch { scheduler.tick() }
            verifying.await()
            val rotation = launch(start = CoroutineStart.UNDISPATCHED) { scheduler.rotateExportKey() }
            continueExport.complete(Unit)
            export.join()
            rotation.join()
        }
        val finalVerification = core.methods.lastIndexOf("archive.current.verify_export")
        assertTrue(finalVerification > core.methods.indexOf("archive.current.export"))
        assertTrue(core.methods.indexOf("archive.key.rotate") > finalVerification)
    }

    @Test fun restartKeepsAnOverdueWeeklyDateAndRunsImportBeforeExport() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord(folder = dir.toString()))
        val original = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start)
        original.setImportEnabled(true, "everything", setOf("contacts"))
        original.setExportEnabled(true)
        original.tick()
        val due = start + ArchiveWeekMillis
        assertEquals(due, original.registeredWake)
        dir.resolve("foreign.age").toFile().writeText("foreign")
        core.methods.clear()

        store.record = MostJson.decodeFromString(
            ArchiveScheduleRecord.serializer(), MostJson.encodeToString(ArchiveScheduleRecord.serializer(), store.record),
        )
        val afterRestart = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), due + 10_000)
        afterRestart.refresh()
        assertEquals(due, afterRestart.registeredWake)
        afterRestart.tick()
        assertTrue(core.methods.indexOf("archive.current.apply") in 0 until core.methods.indexOf("archive.current.export"))
        assertEquals(due + ArchiveWeekMillis, afterRestart.registeredWake)
    }

    @Test fun importSkipsOwnDuplicateLockedCorruptAndPendingFilesAndAcceptsReplacement() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord(folder = dir.toString()))
        val scheduler = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start)
        for ((name, body) in mapOf("a.mux" to "foreign", "b.most" to "foreign", "c.age" to "own",
                "d.mux" to "locked", "e.mux" to "corrupt", "pending-f.mux.part" to "pending", "empty.mux" to "")) {
            dir.resolve(name).toFile().writeText(body)
        }
        scheduler.setImportEnabled(true, "everything", setOf("contacts"))
        scheduler.tick()
        assertEquals(1, core.methods.count { it == "archive.current.apply" })
        assertEquals(1, core.previewed.count { it == "foreign" })
        assertFalse("pending" in core.previewed)
        assertTrue("1 locked" in scheduler.state.value.importSchedule.message)
        assertTrue("1 corrupt" in scheduler.state.value.importSchedule.message)
        assertEquals(ArchiveScheduleFileStatus.Empty, scheduler.state.value.exportFiles.single { it.name == "empty.mux" }.status)
        dir.resolve("a.mux").toFile().writeText("replacement")
        scheduler.time += ArchiveWeekMillis
        scheduler.tick()
        assertTrue("replacement" in core.previewed)
        assertTrue("1 imported" in scheduler.state.value.importSchedule.message)
    }

    @Test fun activeProfileChangeFailsClosedAndKeepsTheDueDate() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord(folder = dir.toString()))
        val scheduler = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start)
        dir.resolve("foreign.mux").toFile().writeText("foreign")
        scheduler.setImportEnabled(true, "everything", setOf("contacts"))
        core.profile = "global"
        scheduler.tick()
        assertFalse("archive.current.preview" in core.methods)
        assertEquals(start, scheduler.state.value.importSchedule.nextDueAt)
        assertTrue(checkNotNull(scheduler.registeredWake) > start)
    }

    @Test fun emptyStageAndFailedProviderReadbackPreservePreviousVerifiedExport() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord(folder = dir.toString()))
        val provider = MacArchiveScheduleFolder(dir)
        var corruptReadback = false
        val broken = object : ArchiveScheduleFolder by provider {
            override fun open(entry: ArchiveFolderEntry) =
                if (corruptReadback) "bad provider data".byteInputStream() else provider.open(entry)
        }
        val scheduler = Scheduler(core, store, scratch, broken, start)
        scheduler.setExportRetention(1)
        scheduler.exportNow()
        val old = store.record.owned.single()
        core.emptyExport = true
        scheduler.exportNow()
        assertEquals(listOf(old.entry.name), dir.toFile().list()!!.toList())
        assertEquals(1, store.record.owned.size)
        core.emptyExport = false
        corruptReadback = true
        scheduler.exportNow()
        assertEquals(listOf(old.entry.name), dir.toFile().list()!!.toList())
        assertTrue("saved archive verification (archive_integrity)" in scheduler.state.value.exportSchedule.message)
        val restarted = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start)
        restarted.rearm()
        assertTrue("saved archive verification (archive_integrity)" in restarted.state.value.exportSchedule.message)
        assertEquals(start, restarted.state.value.exportSchedule.lastSuccessAt)
    }

    @Test fun restartAdoptsAnAuthenticatedPublishedExportWithoutWritingAnother() = scenario { dir, scratch ->
        val core = Core()
        val path = dir.resolve("mux-interrupted.mux").toFile().apply { writeText("complete-archive") }
        val fingerprint = path.inputStream().use { it.copyArchive() }
        val store = Store(ArchiveScheduleRecord(folder = dir.toString(),
            exporting = ArchiveScheduleSlot(due = start),
            pendingExport = PendingArchiveExport(path.name, fingerprint, scheduled = true),
        ))
        val restarted = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start + 1)
        restarted.tick()
        assertFalse("archive.current.export" in core.methods)
        assertFalse("archive.current.verify_export" in core.methods)
        assertEquals(fingerprint, store.record.owned.single().fingerprint)
        assertEquals(start + ArchiveWeekMillis, restarted.registeredWake)
        assertNull(store.record.pendingExport)
    }

    @Test fun retentionNeverDeletesAnUntrackedFileOrAReplacementAtAnOwnedPath() = scenario { dir, scratch ->
        val core = Core()
        val store = Store(ArchiveScheduleRecord(folder = dir.toString()))
        val scheduler = Scheduler(core, store, scratch, MacArchiveScheduleFolder(dir), start)
        scheduler.setExportRetention(1)
        scheduler.exportNow()
        val replaced = dir.resolve(store.record.owned.single().entry.name)
        replaced.toFile().writeText("replacement")
        val unrelated = dir.resolve("unrelated.mux").toFile().apply { writeText("unrelated") }
        scheduler.exportNow()
        val verified = dir.resolve(store.record.owned.last().entry.name)
        scheduler.exportNow()
        assertEquals("replacement", replaced.toFile().readText())
        assertEquals("unrelated", unrelated.readText())
        assertFalse(Files.exists(verified), verified.name)
        assertTrue("older files could not be removed safely" in scheduler.state.value.exportSchedule.message)
    }
}
