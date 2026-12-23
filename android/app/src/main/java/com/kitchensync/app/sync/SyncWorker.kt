package com.kitchensync.app.sync

import android.content.Context
import android.net.Uri
import androidx.work.CoroutineWorker
import androidx.work.WorkerParameters
import com.kitchensync.app.data.LocalDb
import com.kitchensync.app.data.SecurePrefs

class SyncWorker(
    appContext: Context,
    params: WorkerParameters,
) : CoroutineWorker(appContext, params) {

    override suspend fun doWork(): Result {
        val prefs = SecurePrefs(applicationContext)
        val creds = prefs.getCredentials() ?: return Result.success()

        // If the foreground service is already active, delegate to it so UI & notifications stay unified.
        if (SyncRuntime.state.value.serviceRunning) {
            SyncRuntime.syncNow(applicationContext)
            return Result.success()
        }

        val db = LocalDb(applicationContext)
        val client = SyncClient()
        val manager = SyncManager(applicationContext, db, client)

        SyncRuntime.update { it.copy(syncing = true, statusError = null) }
        return try {
            val mappings = db.getFolderMappings()
            val folders = client.listFolders(creds)
            SyncRuntime.update { it.copy(folders = folders, mappings = mappings) }
            val newSums = SyncRuntime.state.value.summaries.toMutableMap()
            for (f in folders) {
                val map = mappings[f.folderId]?.takeIf { it.treeUri.startsWith("content://") } ?: continue
                if (map.paused || f.paused) continue
                val sum = manager.syncFolder(
                    creds = creds,
                    folder = f,
                    treeUri = Uri.parse(map.treeUri),
                    onPhase = { phase -> SyncRuntime.update { it.copy(syncPhase = phase) } },
                    onProgress = { prog -> SyncRuntime.update { it.copy(activeTransfer = prog) } },
                )
                newSums[f.folderId] = sum
            }
            val refreshed = client.listFolders(creds)
            SyncRuntime.update { it.copy(summaries = newSums, folders = refreshed, logs = db.listLogs()) }
            Result.success()
        } catch (e: Exception) {
            db.addLog("error", "", "", "Background sync failed: ${e.message}")
            SyncRuntime.update { it.copy(statusError = e.message, logs = db.listLogs()) }
            Result.retry()
        } finally {
            SyncRuntime.update { it.copy(syncing = false, syncPhase = null, activeTransfer = null) }
            db.close()
        }
    }
}
