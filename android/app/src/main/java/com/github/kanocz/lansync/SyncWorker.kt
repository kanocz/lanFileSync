package com.github.kanocz.lansync

import android.content.Context
import androidx.work.CoroutineWorker
import androidx.work.WorkerParameters

/** A background pass. When Android stops the work, the pass is cancelled. */
class SyncWorker(ctx: Context, params: WorkerParameters) : CoroutineWorker(ctx, params) {
    override suspend fun doWork(): Result {
        val failed = Syncer.run(applicationContext) == Outcome.FAILED
        // The periodic work comes round again by itself; a single pass
        // after a network event is tried a few more times.
        return if (failed && inputData.getBoolean(ONCE, false) && runAttemptCount < 4) Result.retry()
        else Result.success()
    }

    companion object {
        const val ONCE = "once"
    }
}
