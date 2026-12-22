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
        val db = LocalDb(applicationContext)
        val client = SyncClient()
        val manager = SyncManager(applicationContext, db, client)

        return try {
            val mappings = db.getFolderMappings()
            val folders = client.listFolders(creds)
            for (f in folders) {
                val map = mappings[f.folderId] ?: continue
                if (map.paused || f.paused) continue
                manager.syncFolder(creds, f, Uri.parse(map.treeUri))
            }
            Result.success()
        } catch (e: Exception) {
            db.addLog("error", "", "", "Background sync failed: ${e.message}")
            Result.retry()
        } finally {
            db.close()
        }
    }
}
