package io.most.app

import android.content.Context
import io.most.shared.AndroidAddressGeocoder
import io.most.shared.Api
import io.most.shared.ApiGeocodeQueue
import io.most.shared.ExactAddressRunner
import io.most.shared.ExactAddressesHook
import io.most.shared.unmeteredNetwork
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Looks up contacts' street addresses in the background while the user has turned on Find exact
 * addresses on the map (graph.md "Exact addresses"): at app start, when the Map opens and when the
 * switch is turned on. One run at a time; the core hands out nothing while the switch is off.
 * Addresses and points are never logged.
 */
object ExactAddresses {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val running = AtomicBoolean(false)

    fun start(context: Context) {
        val app = context.applicationContext
        ExactAddressesHook.kick = { run(app) }
        run(app)
    }

    private fun run(app: Context) {
        if (!running.compareAndSet(false, true)) return
        scope.launch {
            try {
                AndroidCore.ensureStarted(app)
                ExactAddressRunner(ApiGeocodeQueue(Api(AndroidCore)), AndroidAddressGeocoder(app), unmetered = { unmeteredNetwork(app) }).run()
            } catch (e: Exception) {
                // Tried again at the next start or Map visit; the error may hold an address, so it is not logged.
            } finally {
                running.set(false)
            }
        }
    }
}
