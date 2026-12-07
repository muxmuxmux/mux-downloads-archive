package io.most.app

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.app.job.JobWorkItem
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.util.Log
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

class MultiSendRetryReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val target = MultiSendRetry.read(intent) ?: return
        if (!multiSendDeviceUnlocked(context)) return
        val scheduler = context.getSystemService(JobScheduler::class.java) ?: return
        val job = JobInfo.Builder(MultiSendRetryJob.Id, ComponentName(context, MultiSendRetryJob::class.java)).build()
        try {
            if (scheduler.enqueue(job, JobWorkItem(target.intent(context))) != JobScheduler.RESULT_SUCCESS) {
                Log.w("most", "Could not queue the multi-send retry action")
            }
        } catch (_: RuntimeException) {
            Log.w("most", "Could not queue the multi-send retry action")
        }
    }
}

class MultiSendRetryJob : JobService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var task: Job? = null

    override fun onStartJob(params: JobParameters): Boolean {
        task = scope.launch {
            while (true) {
                // An empty dequeue finishes a work-item job once every item is complete.
                val work = params.dequeueWork() ?: break
                val target = MultiSendRetry.read(work.intent)
                // A job redelivery after a stop is not another explicit Retry tap.
                if (target != null && work.deliveryCount == 1) {
                    try {
                        withContext(Dispatchers.IO) { MultiSendFailureNotifications.retry(applicationContext, target) }
                    } catch (cancelled: CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        Log.w("most", "Could not check the multi-send retry action")
                    }
                }
                params.completeWork(work)
            }
        }
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean {
        task?.cancel()
        task = null
        return false
    }

    override fun onDestroy() {
        scope.cancel()
        super.onDestroy()
    }

    companion object {
        const val Id = 117827
    }
}
