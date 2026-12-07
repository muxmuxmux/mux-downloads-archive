package io.most.shared

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertTrue

/** A platform whose download is driven by the test. */
class FakeMuxPlatform : MuxVoicesPlatform {
    var installedFlag = false
    var saved = 0L
    var meteredNow = false
    var failWith: String? = null
    /** Bytes the next install transfers before it polls shouldStop again. */
    var steps = listOf(20_000_000L, 40_000_000L, 50_000_000L)
    var unmetered: (() -> Unit)? = null
    /** Runs before each step of an install, with the step's index. */
    var onStep: (Int) -> Unit = {}
    var deleted = 0
    val speech = FakeSpeechOutput()
    override val downloadBytes = 50_000_000L
    override fun isInstalled() = installedFlag
    override fun installedBytes() = if (installedFlag) 61_000_000L else 0
    override fun downloadedBytes() = saved
    override fun install(shouldStop: () -> Boolean, progress: (Long, Long) -> Unit) {
        for ((i, s) in steps.withIndex()) {
            if (s <= saved) continue
            onStep(i)
            if (shouldStop()) throw IllegalStateException("Stopped")
            saved = s
            progress(s, downloadBytes)
            failWith?.let { throw IllegalStateException(it) }
        }
        installedFlag = true
        saved = 0
    }
    override fun delete() { installedFlag = false; saved = 0; deleted++ }
    override fun metered() = meteredNow
    override fun watchUnmetered(onUnmetered: () -> Unit): () -> Unit { unmetered = onUnmetered; return { unmetered = null } }
    override val output: SpeechOutput get() = speech
}

@OptIn(ExperimentalCoroutinesApi::class)
class MuxVoicesTest {
    @AfterTest
    fun reset() {
        MuxVoices.platform = null
        MuxVoices.refresh()
    }

    private fun TestScope.setup(p: FakeMuxPlatform = FakeMuxPlatform()): FakeMuxPlatform {
        val d = StandardTestDispatcher(testScheduler)
        MuxVoices.scope = this
        MuxVoices.io = d
        MuxVoices.platform = p
        MuxVoices.refresh()
        return p
    }

    // ---- which voice reads ----

    @Test
    fun theVoiceSettingResolves() {
        assertEquals(TalkVoiceRoute(true, "mux:kristin"), resolveTalkVoice("", muxInstalled = true), "Kristin by default once installed")
        assertEquals(TalkVoiceRoute(false, ""), resolveTalkVoice("", muxInstalled = false), "the system voice before")
        assertEquals(TalkVoiceRoute(true, "mux:john"), resolveTalkVoice("mux:john", true))
        assertEquals(TalkVoiceRoute(false, ""), resolveTalkVoice("mux:john", false), "a deleted mux voice falls back")
        assertEquals(TalkVoiceRoute(false, ""), resolveTalkVoice("mux:nobody", true))
        assertEquals(TalkVoiceRoute(false, ""), resolveTalkVoice(TalkSettings.SYSTEM_VOICE, true), "an explicit system choice wins")
        assertEquals(TalkVoiceRoute(false, "en-us-x-iom-local"), resolveTalkVoice("en-us-x-iom-local", true))
    }

    @Test
    fun theRouterSendsEachUtteranceToItsEngine() {
        val system = FakeSpeechOutput()
        val mux = FakeSpeechOutput()
        var installed = true
        val r = TalkSpeechRouter(system, { mux }, { installed })
        r.speak("one", "", 1f, 1f)
        r.speak("two", TalkSettings.SYSTEM_VOICE, 1f, 1f)
        installed = false
        r.speak("three", "mux:john", 1f, 1f)
        assertEquals(listOf("one"), mux.spoken)
        assertEquals(listOf("two", "three"), system.spoken)
        r.stop()
        assertEquals(1, system.stops)
        assertEquals(1, mux.stops)
    }

    // ---- the download ----

    @Test
    fun onWifiTheDownloadStartsAtOnceAndInstalls() = runTest {
        val p = setup()
        assertEquals(MuxVoicesState.NotInstalled(0), MuxVoices.state)
        MuxVoices.requestDownload()
        assertIs<MuxVoicesState.Downloading>(MuxVoices.state)
        advanceUntilIdle()
        assertEquals(MuxVoicesState.Installed(61_000_000), MuxVoices.state)
        assertTrue(MuxVoices.installed && p.installedFlag)
    }

    @Test
    fun onMobileDataItAsksFirst() = runTest {
        val p = setup(FakeMuxPlatform().apply { meteredNow = true })
        MuxVoices.requestDownload()
        assertEquals(MuxVoicesState.AskMobileData, MuxVoices.state)
        assertEquals(0, p.saved, "nothing downloads before the choice")
        MuxVoices.useMobileData()
        advanceUntilIdle()
        assertIs<MuxVoicesState.Installed>(MuxVoices.state)
    }

    @Test
    fun waitForWifiStartsWhenWifiComesBack() = runTest {
        val p = setup(FakeMuxPlatform().apply { meteredNow = true })
        MuxVoices.requestDownload()
        MuxVoices.waitForWifi()
        assertEquals(MuxVoicesState.WaitingForWifi, MuxVoices.state)
        advanceUntilIdle()
        assertEquals(0, p.saved)
        p.meteredNow = false
        p.unmetered!!.invoke()
        advanceUntilIdle()
        assertIs<MuxVoicesState.Installed>(MuxVoices.state)
    }

    @Test
    fun losingWifiPausesAndKeepsWhatWasSaved() = runTest {
        val p = setup()
        p.steps = listOf(20_000_000L, 50_000_000L)
        // Wi-Fi gives way to mobile data after the first part.
        p.onStep = { i -> if (i == 1) p.meteredNow = true }
        MuxVoices.requestDownload()
        advanceUntilIdle()
        assertEquals(MuxVoicesState.WaitingForWifi, MuxVoices.state)
        assertEquals(20_000_000, p.saved, "the saved part stays")
        p.onStep = {}
        p.meteredNow = false
        p.unmetered!!.invoke()
        advanceUntilIdle()
        assertIs<MuxVoicesState.Installed>(MuxVoices.state)
    }

    @Test
    fun aFailureShowsItsReasonAndRetryContinues() = runTest {
        val p = setup()
        p.failWith = "kristin failed its integrity check"
        MuxVoices.requestDownload()
        advanceUntilIdle()
        assertEquals(MuxVoicesState.Failed("kristin failed its integrity check", 20_000_000), MuxVoices.state)
        p.failWith = null
        MuxVoices.requestDownload()
        advanceUntilIdle()
        assertIs<MuxVoicesState.Installed>(MuxVoices.state)
    }

    @Test
    fun cancelKeepsTheSavedPart() = runTest {
        val p = setup()
        MuxVoices.requestDownload()
        MuxVoices.cancel()
        advanceUntilIdle()
        assertEquals(MuxVoicesState.NotInstalled(p.saved), MuxVoices.state)
        assertTrue(!p.installedFlag)
    }

    @Test
    fun deleteReturnsToTheSystemVoice() = runTest {
        val p = setup(FakeMuxPlatform().apply { installedFlag = true })
        assertIs<MuxVoicesState.Installed>(MuxVoices.state)
        MuxVoices.delete()
        advanceUntilIdle()
        assertEquals(MuxVoicesState.NotInstalled(0), MuxVoices.state)
        assertEquals(1, p.deleted)
        assertEquals(1, p.speech.stops, "speaking stops first")
        assertEquals(TalkVoiceRoute(false, ""), resolveTalkVoice("", MuxVoices.installed))
    }

    @Test
    fun withoutAPlatformThereAreNoMuxVoices() {
        MuxVoices.platform = null
        MuxVoices.refresh()
        assertEquals(MuxVoicesState.Unavailable, MuxVoices.state)
        MuxVoices.requestDownload()
        assertEquals(MuxVoicesState.Unavailable, MuxVoices.state)
    }

    @Test
    fun settingThePlatformReadsNothingUntilRefresh() {
        var reads = 0
        val p = object : MuxVoicesPlatform by FakeMuxPlatform() {
            override fun isInstalled(): Boolean { reads++; return false }
            override fun downloadedBytes(): Long { reads++; return 0 }
        }
        MuxVoices.platform = p
        assertEquals(0, reads, "nothing is read from disk at app start")
        MuxVoices.refresh()
        assertTrue(reads > 0)
        assertEquals(MuxVoicesState.NotInstalled(0), MuxVoices.state)
    }
}
