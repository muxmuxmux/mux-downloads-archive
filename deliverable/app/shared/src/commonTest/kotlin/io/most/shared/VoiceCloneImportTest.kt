package io.most.shared

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class VoiceCloneImportTest {
    private val video = PickedFile("/fixture/sample.mp4", "video/mp4", "sample.mp4")

    @Test
    fun slowCopyShowsProgressBeforeDeliveringVideo() = runTest {
        val copy = CompletableDeferred<PickedFile?>()
        val events = mutableListOf<Any>()
        val import = launch { importVoiceClip({ copy.await() }, { events += it }, { events += it }, { error(it) }) }

        runCurrent()
        assertEquals(listOf<Any>(true), events)
        copy.complete(video)
        import.join()
        assertEquals(listOf<Any>(true, video, false), events)
    }

    @Test
    fun unreadableCopyShowsFeedbackAndClearsProgress() = runTest {
        for (copy in listOf<suspend () -> PickedFile?>({ null }, { error("fixture stream failed") })) {
            val events = mutableListOf<Any>()
            importVoiceClip(copy, { events += it }, { error("An unreadable file was delivered") }, { events += it })
            assertEquals(listOf<Any>(true, "Couldn't read this file. Try selecting another copy.", false), events)
        }
    }

    @Test
    fun cancellingAnImportClearsProgressWithoutDeliveringOrReportingAnError() = runTest {
        val copy = CompletableDeferred<PickedFile?>()
        val progress = mutableListOf<Boolean>()
        val import = launch {
            importVoiceClip({ copy.await() }, { progress += it }, { error("Cancelled import delivered a file") }, { error(it) })
        }

        runCurrent()
        assertEquals<List<Boolean>>(listOf(true), progress)
        import.cancelAndJoin()
        assertTrue(import.isCancelled)
        assertEquals<List<Boolean>>(listOf(true, false), progress)
    }
}
