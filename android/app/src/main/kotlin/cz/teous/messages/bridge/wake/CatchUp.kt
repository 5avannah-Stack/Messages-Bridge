package cz.teous.messages.bridge.wake

import android.content.Context
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.Worker
import androidx.work.WorkerParameters
import cz.teous.messages.bridge.core.Hub
import cz.teous.messages.bridge.hub
import java.util.concurrent.TimeUnit

/**
 * The periodic catch-up: every half hour, when the phone has a network, connect everything logged in, wait until the
 * networks go quiet, and let go. It catches what no notification announced, such as muted chats.
 */
class CatchUp(context: Context, params: WorkerParameters) : Worker(context, params) {
    override fun doWork(): Result {
        run(applicationContext.hub, System::currentTimeMillis, ::isStopped, Thread::sleep)
        return Result.success()
    }

    companion object {
        private const val NAME = "catch-up"

        /** Longer than the pause between two of Instagram's pages, five seconds, with a slow answer on top. */
        const val QUIET_MS = 15_000L
        const val MAX_MS = 90_000L

        /**
         * One catch-up. Quiet counts only once every network is up, since a slow connection says nothing meanwhile, and
         * it lets go at the end: this job is what keeps the phone awake.
         */
        fun run(hub: Hub, now: () -> Long, stopped: () -> Boolean, pause: (Long) -> Unit) {
            if (!hub.startCatchUp()) return
            try {
                val start = now()
                var up = start
                while (!stopped() && now() - start < MAX_MS) {
                    pause(1_000)
                    if (hub.comingUp) up = now()
                    if (now() - maxOf(up, hub.lastActivity) >= QUIET_MS) break
                }
            } finally {
                hub.endCatchUp()
            }
        }

        fun schedule(context: Context) {
            val request = PeriodicWorkRequestBuilder<CatchUp>(30, TimeUnit.MINUTES)
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            WorkManager.getInstance(context).enqueueUniquePeriodicWork(NAME, ExistingPeriodicWorkPolicy.KEEP, request)
        }
    }
}
