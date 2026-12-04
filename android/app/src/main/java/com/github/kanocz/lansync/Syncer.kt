package com.github.kanocz.lansync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Environment
import android.util.Log
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.workDataOf
import com.github.kanocz.lansync.core.mobile.Listener
import com.github.kanocz.lansync.core.mobile.Mobile
import java.io.File
import java.io.IOException
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread
import kotlin.coroutines.cancellation.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.job
import kotlinx.coroutines.withContext

private const val TAG = "lansync"
private const val CONFLICTS = "conflicts"

/**
 * Runs passes of the core and keeps the status the screen shows. The
 * screen and the background work both go through run; the core refuses
 * to run two passes at once.
 */
object Syncer {
    private val state = MutableStateFlow(Status())
    val status: StateFlow<Status> = state
    private var loaded = false

    fun configFile(ctx: Context) = File(ctx.noBackupFilesDir, "client.json")

    /** The saved config, or null before the first save. */
    fun readConfig(ctx: Context): String? = try {
        configFile(ctx).readText()
    } catch (e: IOException) {
        null
    }

    private fun statusFile(ctx: Context) = File(ctx.filesDir, "status.json")

    /** Reads the saved status once per process and lines it up with the config. */
    @Synchronized
    fun load(ctx: Context) {
        if (!loaded) {
            loaded = true
            state.value = try {
                Status.fromJson(statusFile(ctx).readText())
            } catch (e: IOException) {
                Status()
            }
        }
        val names = readConfig(ctx)?.let { ConfigForm.fromJson(it).folders.map(FolderRow::name) } ?: emptyList()
        update(ctx) { it.withFolders(names) }
    }

    @Synchronized
    private fun update(ctx: Context, change: (Status) -> Status) {
        val next = change(state.value)
        if (next == state.value) return
        state.value = next
        try {
            val tmp = File(ctx.filesDir, "status.json.tmp")
            tmp.writeText(next.toJson())
            tmp.renameTo(statusFile(ctx))
        } catch (e: IOException) {
            Log.w(TAG, "status not saved", e)
        }
    }

    /**
     * One pass over every folder. It contacts nothing when no network
     * rule matches, and it does not start without all files access:
     * Android then lists only this app's own files, and the core would
     * take the rest for deleted and delete them on the server.
     */
    suspend fun run(context: Context): Outcome {
        val ctx = context.applicationContext
        load(ctx)
        val config = readConfig(ctx) ?: return Outcome.DONE
        if (!Environment.isExternalStorageManager()) {
            update(ctx) { it.copy(problem = "No file access") }
            return Outcome.FAILED
        }
        try {
            Mobile.check(config)
        } catch (e: Exception) {
            update(ctx) { it.copy(problem = e.message ?: "invalid config") }
            return Outcome.FAILED
        }
        var result = Outcome.FAILED
        try {
            val (ran, error) = pass(ctx, config)
            result = outcome(ran, error)
            if (error != null) Log.w(TAG, "pass ended: $error")
        } finally {
            if (result != Outcome.BUSY) update(ctx) { it.settled() }
            arm(ctx)
        }
        return result
    }

    /**
     * Calls the core on a thread of its own and returns when the core
     * has returned, also when the coroutine is cancelled: the status
     * must not be settled, nor the watcher dropped, under a live pass.
     *
     * Connections must stop as soon as the network stops matching. The
     * core says which server it picked in its first event; from then on
     * every change of the network is checked against that address.
     */
    private suspend fun pass(ctx: Context, config: String): Pair<Boolean, String?> {
        val job = currentCoroutineContext().job
        val server = AtomicReference<String?>(null) // null until the core has picked
        val done = CompletableDeferred<Pair<Boolean, String?>>()
        val pickNow = {
            try {
                Mobile.pick(config, Net.json(ctx))
            } catch (e: Exception) {
                ""
            }
        }
        val watch = Net.watch(ctx) {
            val addr = server.get()
            if (addr != null && !done.isCompleted && shouldCancel(addr, pickNow())) Mobile.cancel()
        }
        try {
            val network = Net.json(ctx)
            thread(name = "lansync-pass") {
                val listener = Listener { line ->
                    val e = decodeEvent(line) ?: return@Listener
                    onEvent(ctx, e)
                    if (e.event == "network") {
                        val addr = e.server.orEmpty()
                        server.set(addr)
                        // The network may have changed since it was read, and
                        // a cancel sent before the core could take it was lost.
                        if (!job.isActive || shouldCancel(addr, pickNow())) Mobile.cancel()
                    }
                }
                done.complete(
                    try {
                        Mobile.sync(config, network, listener) to null
                    } catch (e: Exception) {
                        true to (e.message ?: "error")
                    },
                )
            }
            return try {
                done.await()
            } catch (e: CancellationException) {
                Mobile.cancel()
                withContext(NonCancellable) { done.await() }
                throw e
            }
        } finally {
            watch.close()
            // A pass cut short by a network change still shows the old server.
            val addr = server.get()
            val now = pickNow()
            if (addr != null && addr.isNotEmpty() && shouldCancel(addr, now)) {
                update(ctx) { it.apply(CoreEvent("network", null, null, null, now.ifEmpty { null }, emptyList()), 0) }
            }
        }
    }

    // Called on the core's threads.
    private fun onEvent(ctx: Context, e: CoreEvent) {
        update(ctx) { it.apply(e, System.currentTimeMillis()) }
        if (e.event == "conflict") notifyConflict(ctx, e)
    }

    private fun notifyConflict(ctx: Context, e: CoreEvent) {
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CONFLICTS, "Conflicts", NotificationManager.IMPORTANCE_DEFAULT))
        val open = PendingIntent.getActivity(
            ctx, 0, Intent(ctx, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
        )
        val n = Notification.Builder(ctx, CONFLICTS)
            .setSmallIcon(R.drawable.ic_sync)
            .setContentTitle("lansync: conflict")
            .setContentText("${e.folder}/${e.path}")
            .setContentIntent(open)
            .setAutoCancel(true)
            .build()
        // Without the notification permission this does nothing.
        nm.notify("${e.folder}/${e.path}".hashCode(), n)
    }

    /** The 15-minute background pass. It survives a reboot. */
    fun schedule(ctx: Context) {
        // No network constraint: WorkManager's means validated internet,
        // and a home network without internet is good enough here.
        WorkManager.getInstance(ctx).enqueueUniquePeriodicWork(
            "periodic", ExistingPeriodicWorkPolicy.KEEP,
            PeriodicWorkRequestBuilder<SyncWorker>(15, TimeUnit.MINUTES).build(),
        )
    }

    /**
     * One background pass. With replace, a pass that is running or
     * waiting gives way to this one: the network has changed under it.
     */
    fun enqueueOnce(ctx: Context, delaySeconds: Long, replace: Boolean) {
        WorkManager.getInstance(ctx).enqueueUniqueWork(
            "once", if (replace) ExistingWorkPolicy.REPLACE else ExistingWorkPolicy.KEEP,
            OneTimeWorkRequestBuilder<SyncWorker>()
                .setInitialDelay(delaySeconds, TimeUnit.SECONDS)
                .setInputData(workDataOf(SyncWorker.ONCE to true))
                .build(),
        )
    }

    /**
     * Asks Android to wake the app when Wi-Fi or a VPN appears. Android
     * sends such an event once and drops the registration, and sends it
     * at once for a network that is already up, so only the transports
     * that are absent now are armed.
     */
    fun arm(ctx: Context) {
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        for ((transport, action) in listOf(
            NetworkCapabilities.TRANSPORT_WIFI to "wifi",
            NetworkCapabilities.TRANSPORT_VPN to "vpn",
        )) {
            if (Net.has(ctx, transport)) continue
            val request = NetworkRequest.Builder()
                .addTransportType(transport)
                .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                .build()
            // Android tells registrations apart by the intent's action, and
            // fills the network into the intent, so it has to be mutable.
            val wake = PendingIntent.getBroadcast(
                ctx, 0, Intent(ctx, NetworkReceiver::class.java).setAction(action),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE,
            )
            try {
                cm.registerNetworkCallback(request, wake)
            } catch (e: RuntimeException) {
                Log.w(TAG, "network event for $action not armed", e)
            }
        }
    }
}
