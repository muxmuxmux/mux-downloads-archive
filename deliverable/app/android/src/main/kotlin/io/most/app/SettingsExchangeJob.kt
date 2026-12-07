package io.most.app

import android.app.job.JobParameters
import android.app.job.JobService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.launch

class SettingsExchangeJob : JobService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var transfer: Job? = null

    override fun onStartJob(params: JobParameters): Boolean {
        if (params.jobId != SettingsExchangeAndroid.JobId || transfer != null) return false
        transfer = scope.launch {
            try {
                io.most.shared.AppBusy.during("settings exchange") { SettingsExchangeAndroid.sync(applicationContext) }
            } finally {
                if (transfer == currentCoroutineContext()[Job]) {
                    transfer = null
                    jobFinished(params, false)
                }
            }
        }
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean {
        if (params.jobId != SettingsExchangeAndroid.JobId) return false
        val job = transfer
        transfer = null
        job?.cancel()
        return false
    }

    override fun onDestroy() {
        transfer = null
        scope.cancel()
        super.onDestroy()
    }
}
