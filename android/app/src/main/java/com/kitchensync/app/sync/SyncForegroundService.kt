package com.kitchensync.app.sync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.Uri
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import com.kitchensync.app.R
import com.kitchensync.app.data.FolderMapping
import com.kitchensync.app.data.LocalDb
import com.kitchensync.app.data.LocalLogEntry
import com.kitchensync.app.data.SecurePrefs
import com.kitchensync.app.ui.MainActivity
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.WebSocket
import java.util.concurrent.atomic.AtomicBoolean

data class SyncUiState(
    val serviceRunning: Boolean = false,
    val online: Boolean = false,
    val syncing: Boolean = false,
    val syncPhase: String? = null,
    val activeTransfer: TransferProgress? = null,
    val folders: List<RemoteFolderDto> = emptyList(),
    val mappings: Map<String, FolderMapping> = emptyMap(),
    val summaries: Map<String, FolderSyncSummary> = emptyMap(),
    val logs: List<LocalLogEntry> = emptyList(),
    val statusError: String? = null,
    val wsError: String? = null,
    val revoked: Boolean = false,
)

object SyncRuntime {
    private val _state = MutableStateFlow(SyncUiState())
    val state: StateFlow<SyncUiState> = _state.asStateFlow()

    internal fun update(block: (SyncUiState) -> SyncUiState) {
        _state.update(block)
    }

    fun start(context: Context) {
        val intent = Intent(context, SyncForegroundService::class.java).setAction(SyncForegroundService.ACTION_START)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.startForegroundService(intent)
        } else {
            context.startService(intent)
        }
    }

    fun syncNow(context: Context) {
        val intent = Intent(context, SyncForegroundService::class.java).setAction(SyncForegroundService.ACTION_SYNC_NOW)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.startForegroundService(intent)
        } else {
            context.startService(intent)
        }
    }

    fun revertFolder(context: Context, folderId: String) {
        val intent = Intent(context, SyncForegroundService::class.java)
            .setAction(SyncForegroundService.ACTION_REVERT_FOLDER)
            .putExtra(SyncForegroundService.EXTRA_FOLDER_ID, folderId)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.startForegroundService(intent)
        } else {
            context.startService(intent)
        }
    }

    fun stop(context: Context) {
        val intent = Intent(context, SyncForegroundService::class.java).setAction(SyncForegroundService.ACTION_STOP)
        context.startService(intent)
    }
}

class SyncForegroundService : Service() {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private lateinit var prefs: SecurePrefs
    private lateinit var db: LocalDb
    private val client = SyncClient()
    private lateinit var manager: SyncManager

    private val syncInFlight = AtomicBoolean(false)
    private val syncQueued = AtomicBoolean(false)
    private val wsStarted = AtomicBoolean(false)
    private var activeWs: WebSocket? = null
    private var lastNotifUpdateMs = 0L

    override fun onCreate() {
        super.onCreate()
        prefs = SecurePrefs(applicationContext)
        db = LocalDb(applicationContext)
        manager = SyncManager(applicationContext, db, client)
        ensureChannel()
        startForegroundWithText("Starting KitchenSync...")
        SyncRuntime.update {
            it.copy(
                serviceRunning = true,
                mappings = db.getFolderMappings(),
                logs = db.listLogs(),
                revoked = false,
            )
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_SYNC_NOW -> {
                startWebSocketLoopIfNeeded()
                triggerSync(runSync = true)
            }
            ACTION_REVERT_FOLDER -> {
                val fid = intent.getStringExtra(EXTRA_FOLDER_ID)
                startWebSocketLoopIfNeeded()
                if (!fid.isNullOrBlank()) {
                    triggerRevert(fid)
                }
            }
            else -> {
                startWebSocketLoopIfNeeded()
                triggerSync(runSync = false)
            }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        activeWs?.close(1000, "service stopped")
        activeWs = null
        scope.cancel()
        db.close()
        SyncRuntime.update {
            it.copy(
                serviceRunning = false,
                online = false,
                syncing = false,
                syncPhase = null,
                activeTransfer = null,
            )
        }
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun startWebSocketLoopIfNeeded() {
        if (!wsStarted.compareAndSet(false, true)) return
        scope.launch {
            var backoffMs = 2000L
            while (isActive) {
                val creds = prefs.getCredentials()
                if (creds == null) {
                    stopSelf()
                    return@launch
                }
                val closed = CompletableDeferred<Unit>()
                var ws: WebSocket? = null
                try {
                    ws = client.connectWebSocket(
                        creds = creds,
                        onConnected = { isUp, errDetail ->
                            SyncRuntime.update {
                                it.copy(
                                    online = isUp,
                                    wsError = if (isUp) null else (errDetail ?: it.wsError),
                                )
                            }
                            if (isUp) {
                                backoffMs = 2000L
                                updateNotification("Connected · Live sync active", force = true)
                                triggerSync(runSync = true)
                            } else {
                                if (!errDetail.isNullOrBlank()) {
                                    db.addLog("warn", "", "", errDetail)
                                    SyncRuntime.update { it.copy(logs = db.listLogs()) }
                                }
                                updateNotification("Reconnecting to server...", force = true)
                                closed.complete(Unit)
                            }
                        },
                        onFolderUpdated = { triggerSync(runSync = true) },
                        onRevoked = {
                            prefs.clear()
                            SyncRuntime.update { it.copy(revoked = true) }
                            closed.complete(Unit)
                            stopSelf()
                        },
                    )
                    activeWs = ws
                    closed.await()
                } finally {
                    ws?.close(1000, "reconnecting")
                    if (activeWs === ws) activeWs = null
                }
                if (!isActive || prefs.getCredentials() == null) break
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
            }
        }
    }

    private fun triggerSync(runSync: Boolean) {
        if (!runSync) {
            // Lightweight folder list refresh without interfering with an active sync's UI state.
            scope.launch {
                try {
                    val creds = prefs.getCredentials() ?: return@launch
                    val remoteFolders = client.listFolders(creds)
                    val currentMaps = db.getFolderMappings()
                    SyncRuntime.update { it.copy(folders = remoteFolders, mappings = currentMaps, logs = db.listLogs()) }
                } catch (e: Exception) {
                    if (!syncInFlight.get()) {
                        SyncRuntime.update { it.copy(statusError = e.message ?: e.javaClass.simpleName) }
                    }
                }
            }
            return
        }
        if (!syncInFlight.compareAndSet(false, true)) {
            syncQueued.set(true)
            return
        }
        scope.launch {
            val wakeLock = acquireWakeLock()
            val wifiLock = acquireWifiLock()
            SyncRuntime.update { it.copy(syncing = true, statusError = null) }
            try {
                do {
                    syncQueued.set(false)
                    val creds = prefs.getCredentials() ?: break
                    val remoteFolders = client.listFolders(creds)
                    val currentMaps = db.getFolderMappings()
                    SyncRuntime.update { it.copy(folders = remoteFolders, mappings = currentMaps) }

                    val newSums = SyncRuntime.state.value.summaries.toMutableMap()
                    for (f in remoteFolders) {
                        val map = currentMaps[f.folderId]?.takeIf { it.treeUri.startsWith("content://") }
                        if (map == null) {
                            client.reportStatus(
                                creds,
                                f.folderId,
                                -1L,
                                listOf(
                                    StatusIssueDto(
                                        relPath = "(folder)",
                                        state = "unmapped",
                                        errorMessage = "Tap 'Pick Local Folder' on ${creds.deviceName} to choose where to store this folder",
                                    )
                                ),
                            )
                            continue
                        }
                        val sum = manager.syncFolder(
                            creds = creds,
                            folder = f,
                            treeUri = Uri.parse(map.treeUri),
                            onPhase = { phase ->
                                SyncRuntime.update { it.copy(syncPhase = phase) }
                                if (!phase.isNullOrBlank()) updateNotification(phase, force = false)
                            },
                            onProgress = { prog ->
                                SyncRuntime.update { it.copy(activeTransfer = prog) }
                                if (prog != null) {
                                    val pct = if (prog.batchTotalBytes > 0) {
                                        ((prog.batchCompletedBytes * 100L) / prog.batchTotalBytes).toInt()
                                    } else 0
                                    updateNotification(
                                        "Syncing ${prog.batchFileIndex}/${prog.batchTotalFiles} ($pct%) · ${prog.relPath}",
                                        force = false,
                                    )
                                }
                            },
                        )
                        newSums[f.folderId] = sum
                    }
                    val refreshed = client.listFolders(creds)
                    SyncRuntime.update { it.copy(summaries = newSums, folders = refreshed, logs = db.listLogs()) }
                } while (syncQueued.get())
            } catch (e: Exception) {
                SyncRuntime.update { it.copy(statusError = e.message ?: e.javaClass.simpleName) }
            } finally {
                syncInFlight.set(false)
                SyncRuntime.update { it.copy(syncing = false, syncPhase = null, activeTransfer = null) }
                val idleMsg = if (SyncRuntime.state.value.online) "Connected · All synced" else "Idle · Offline"
                updateNotification(idleMsg, force = true)
                releaseLocks(wakeLock, wifiLock)
            }
        }
    }

    private fun triggerRevert(folderId: String) {
        scope.launch {
            val creds = prefs.getCredentials() ?: return@launch
            val map = db.getFolderMappings()[folderId] ?: return@launch
            val folder = SyncRuntime.state.value.folders.find { it.folderId == folderId } ?: return@launch
            val wakeLock = acquireWakeLock()
            val wifiLock = acquireWifiLock()
            SyncRuntime.update { it.copy(syncing = true, statusError = null) }
            try {
                val sum = manager.syncFolder(
                    creds = creds,
                    folder = folder,
                    treeUri = Uri.parse(map.treeUri),
                    revertReceiveOnly = true,
                    onPhase = { phase -> SyncRuntime.update { it.copy(syncPhase = phase) } },
                    onProgress = { prog -> SyncRuntime.update { it.copy(activeTransfer = prog) } },
                )
                val refreshed = client.listFolders(creds)
                SyncRuntime.update {
                    it.copy(
                        summaries = it.summaries + (folderId to sum),
                        folders = refreshed,
                        logs = db.listLogs(),
                    )
                }
            } catch (e: Exception) {
                SyncRuntime.update { it.copy(statusError = e.message) }
            } finally {
                SyncRuntime.update { it.copy(syncing = false, syncPhase = null, activeTransfer = null) }
                releaseLocks(wakeLock, wifiLock)
            }
        }
    }

    private fun acquireWakeLock(): PowerManager.WakeLock? {
        return try {
            val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
            pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "KitchenSync:SyncWakeLock").apply {
                acquire(60 * 60 * 1000L) // 1 hour safety cap per sync pass
            }
        } catch (_: Exception) {
            null
        }
    }

    @Suppress("DEPRECATION")
    private fun acquireWifiLock(): WifiManager.WifiLock? {
        return try {
            val wm = applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            } else {
                WifiManager.WIFI_MODE_FULL_HIGH_PERF
            }
            wm.createWifiLock(mode, "KitchenSync:WifiLock").apply { acquire() }
        } catch (_: Exception) {
            null
        }
    }

    private fun releaseLocks(wakeLock: PowerManager.WakeLock?, wifiLock: WifiManager.WifiLock?) {
        try {
            if (wakeLock?.isHeld == true) wakeLock.release()
        } catch (_: Exception) {
        }
        try {
            if (wifiLock?.isHeld == true) wifiLock.release()
        } catch (_: Exception) {
        }
    }

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            val ch = NotificationChannel(CHANNEL_ID, "KitchenSync Background Sync", NotificationManager.IMPORTANCE_LOW).apply {
                description = "Keeps KitchenSync connected and syncing while the screen is off"
            }
            mgr.createNotificationChannel(ch)
        }
    }

    private fun buildNotification(text: String): Notification {
        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, SyncForegroundService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.mipmap.ic_launcher)
            .setContentTitle("KitchenSync")
            .setContentText(text)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(openIntent)
            .addAction(0, "Stop", stopIntent)
            .build()
    }

    private fun startForegroundWithText(text: String) {
        val notif = buildNotification(text)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ServiceCompat.startForeground(this, NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    private fun updateNotification(text: String, force: Boolean) {
        val now = System.currentTimeMillis()
        if (!force && now - lastNotifUpdateMs < 500L) return
        lastNotifUpdateMs = now
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        mgr.notify(NOTIF_ID, buildNotification(text))
    }

    companion object {
        const val CHANNEL_ID = "kitchensync_sync"
        const val NOTIF_ID = 1001
        const val ACTION_START = "com.kitchensync.app.ACTION_START"
        const val ACTION_SYNC_NOW = "com.kitchensync.app.ACTION_SYNC_NOW"
        const val ACTION_REVERT_FOLDER = "com.kitchensync.app.ACTION_REVERT_FOLDER"
        const val ACTION_STOP = "com.kitchensync.app.ACTION_STOP"
        const val EXTRA_FOLDER_ID = "folder_id"
    }
}
