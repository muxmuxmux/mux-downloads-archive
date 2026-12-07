package io.most.app

import android.app.job.JobParameters
import android.app.job.JobService
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

class ScheduledBackupJob : JobService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private var running: Pair<JobParameters, Job>? = null

    override fun onStartJob(params: JobParameters): Boolean {
        if (params.jobId != AndroidArchiveScheduler.JobId && params.jobId != ScheduledBackup.FirstJobId) return false
        if (running != null) return false
        val scheduler = AndroidArchiveScheduler.get(applicationContext)
        scheduler.started()
        val task = scope.launch(start = kotlinx.coroutines.CoroutineStart.LAZY) {
            var reschedule = false
            try {
                withContext(Dispatchers.IO) { AndroidCore.ensureStarted(applicationContext) }
                scheduler.tick()
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                reschedule = true
            } finally {
                if (running?.first === params) {
                    running = null
                    jobFinished(params, reschedule)
                    if (reschedule) scheduler.stopped() else scheduler.finished()
                }
            }
        }
        running = params to task
        task.start()
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean {
        val task = running?.takeIf { it.first === params }?.second ?: return false
        running = null
        task.cancel()
        AndroidArchiveScheduler.get(applicationContext).stopped()
        return true
    }

    override fun onDestroy() {
        running = null
        scope.cancel()
        AndroidArchiveScheduler.get(applicationContext).stopped()
        super.onDestroy()
    }
}
