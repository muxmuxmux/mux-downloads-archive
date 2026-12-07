package io.most.baselineprofile

import androidx.benchmark.macro.MacrobenchmarkScope
import androidx.benchmark.macro.junit4.BaselineProfileRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.BySelector
import androidx.test.uiautomator.StaleObjectException
import androidx.test.uiautomator.Until
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * The journeys behind the app's Baseline Profile. They need no account and no data: a fresh
 * install of io.most.app.benchmark sets up an empty library, then opens the hub and Settings.
 * Nothing is sent, and no real account exists on the device.
 */
@RunWith(AndroidJUnit4::class)
class BaselineProfileGenerator {
    @get:Rule
    val rule = BaselineProfileRule()

    private val target: String =
        InstrumentationRegistry.getArguments().getString("targetAppId") ?: "io.most.app.benchmark"

    @Test
    fun generate() = rule.collect(packageName = target, includeInStartupProfile = true) {
        // The setup screen's notification prompt would cover the hub: grant it up front.
        device.executeShellCommand("pm grant $target android.permission.POST_NOTIFICATIONS")
        pressHome()
        startActivityAndWait()
        // A fresh install asks how to set up; an empty library is enough. Later runs skip it.
        tap(By.text("Set up without restoring"), timeoutMs = 5_000)
        // The hub's overflow ("More", or "More, …" while QA checks are pending) leads to Settings.
        if (tap(By.descStartsWith("More"), timeoutMs = 20_000) && tap(By.text("Settings"))) {
            if (tap(By.text("Developer"))) {
                tap(By.text("Performance & battery"))
                device.pressBack()
                device.waitForIdle()
            }
            device.pressBack()
            device.waitForIdle()
        }
        device.pressBack()
        device.waitForIdle()
    }

    /**
     * Finds the object afresh and clicks it, again if Compose redrew it in between; then waits for
     * the screen to settle. False when it never appeared.
     */
    private fun MacrobenchmarkScope.tap(selector: BySelector, timeoutMs: Long = 5_000): Boolean {
        repeat(3) {
            val node = device.wait(Until.findObject(selector), timeoutMs) ?: return false
            try {
                node.click()
                device.waitForIdle()
                return true
            } catch (_: StaleObjectException) {
                device.waitForIdle()
            }
        }
        return false
    }
}
