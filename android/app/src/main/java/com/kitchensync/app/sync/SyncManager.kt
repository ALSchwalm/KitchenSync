package com.kitchensync.app.sync

import android.content.Context
import android.net.Uri
import com.kitchensync.app.data.LocalDb
import com.kitchensync.app.data.PairedCredentials
import com.kitchensync.app.storage.SafStorageAdapter
import java.io.File
import java.io.FileInputStream
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

data class TransferProgress(
    val folderId: String,
    val relPath: String,
    val direction: String, // "download" or "upload"
    val bytesTransferred: Long,
    val totalBytes: Long,
    val batchCompletedBytes: Long,
    val batchTotalBytes: Long,
    val batchFileIndex: Int,
    val batchTotalFiles: Int,
    val bytesPerSec: Long,
)

data class BlockedFileInfo(
    val relPath: String,
    val reason: String,
    val willDeleteLocally: Boolean,
)

data class FolderSyncSummary(
    val downloaded: Int = 0,
    val uploaded: Int = 0,
    val deleted: Int = 0,
    val conflicts: Int = 0,
    val blocked: Int = 0,
    val blockedFiles: List<BlockedFileInfo> = emptyList(),
    val localOnly: Int = 0,
    val errors: Int = 0,
)

class SyncManager(
    context: Context,
    private val db: LocalDb,
    private val client: SyncClient,
) {
    private val saf = SafStorageAdapter(context.contentResolver)
    private val downloadCacheDir = File(context.cacheDir, "downloads")

    private fun pruneOldPartFiles() {
        val cutoff = System.currentTimeMillis() - 7L * 24L * 60L * 60L * 1000L
        downloadCacheDir.listFiles()?.forEach { f ->
            if (f.name.endsWith(".part") && f.lastModified() < cutoff) {
                f.delete()
            }
        }
    }

    fun syncFolder(
        creds: PairedCredentials,
        folder: RemoteFolderDto,
        treeUri: Uri,
        revertReceiveOnly: Boolean = false,
        onPhase: ((String?) -> Unit)? = null,
        onProgress: ((TransferProgress?) -> Unit)? = null,
    ): FolderSyncSummary = globalLock.withLock {
        if (folder.paused) return FolderSyncSummary()
        pruneOldPartFiles()

        // Clear any stale pre-sync status (such as "unmapped") as soon as syncing begins.
        client.reportStatus(creds, folder.folderId, -1L, emptyList())

        onPhase?.invoke("${folder.label}: Fetching server manifest...")
        val manifest = client.fetchManifest(creds, folder.folderId)
        val remoteMap = manifest.entries.associate { e ->
            e.relPath to FileState(
                relPath = e.relPath,
                size = e.size,
                mtimeMs = e.mtimeNs / 1_000_000L,
                sha256 = e.sha256,
                deleted = e.deleted,
            )
        }

        val baseMap = db.getBaseFiles(folder.folderId)
        val matcher = IgnoreMatcher(folder.ignorePatterns)
        val mode = FolderMode.fromWire(folder.mode)
        onPhase?.invoke("${folder.label}: Scanning local folder...")
        val (localMap, safRefs) = saf.scanTree(treeUri, matcher, baseMap, remoteMap, mode) { msg ->
            onPhase?.invoke("${folder.label}: $msg")
        }
        onPhase?.invoke("${folder.label}: Comparing ${localMap.size} local vs ${remoteMap.size} server entries...")
        val actions = Reconciler.reconcile(baseMap, localMap, remoteMap, mode, creds.deviceName)

        var down = 0
        var up = 0
        var del = 0
        var conflicts = 0
        var blocked = 0
        val blockedFiles = mutableListOf<BlockedFileInfo>()
        var localOnly = 0
        var errors = 0
        val issues = mutableListOf<StatusIssueDto>()

        // Pre-calculate total files and bytes to transfer in this folder sync pass.
        var batchTotalFiles = 0
        var batchTotalBytes = 0L
        for (a in actions) {
            when (a.type) {
                ActionType.DOWNLOAD -> {
                    batchTotalFiles++
                    batchTotalBytes += a.remote?.size ?: 0L
                }
                ActionType.UPLOAD -> {
                    batchTotalFiles++
                    batchTotalBytes += a.local?.size ?: 0L
                }
                ActionType.CONFLICT -> {
                    batchTotalFiles++
                    batchTotalBytes += (a.remote?.size ?: 0L) + (a.local?.size ?: 0L)
                }
                ActionType.LOCAL_CHANGE_BLOCKED -> {
                    if (revertReceiveOnly && a.remote != null && a.remote.exists()) {
                        batchTotalFiles++
                        batchTotalBytes += a.remote.size
                    }
                }
                else -> Unit
            }
        }
        var batchFileIndex = 0
        var batchCompletedBytes = 0L

        for (act in actions) {
            try {
                when (act.type) {
                    ActionType.UPDATE_BASE -> {
                        if (act.local != null && act.local.exists()) {
                            db.upsertBaseFile(folder.folderId, act.local)
                        } else {
                            db.deleteBaseFile(folder.folderId, act.relPath)
                        }
                    }

                    ActionType.DOWNLOAD -> {
                        batchFileIndex++
                        val written = downloadResumableToSaf(
                            creds = creds,
                            folder = folder,
                            treeUri = treeUri,
                            relPath = act.relPath,
                            remote = act.remote!!,
                            batch = BatchMeta(batchCompletedBytes, batchTotalBytes, batchFileIndex, batchTotalFiles),
                            onProgress = onProgress,
                        )
                        batchCompletedBytes += act.remote.size
                        db.upsertBaseFile(folder.folderId, written)
                        db.addLog("info", folder.folderId, act.relPath, "Downloaded (${written.size} bytes)")
                        down++
                    }

                    ActionType.DELETE_LOCAL -> {
                        safRefs[act.relPath]?.let { saf.deleteFile(it.uri) }
                        db.deleteBaseFile(folder.folderId, act.relPath)
                        db.addLog("info", folder.folderId, act.relPath, "Deleted locally (removed on server)")
                        del++
                    }

                    ActionType.UPLOAD -> {
                        batchFileIndex++
                        val ref = safRefs[act.relPath] ?: error("Missing SAF ref for ${act.relPath}")
                        val baseSha = if (act.base != null && act.base.exists()) act.base.sha256 else "NONE"
                        val startedMs = System.currentTimeMillis()
                        val total = act.local!!.size
                        val batch = BatchMeta(batchCompletedBytes, batchTotalBytes, batchFileIndex, batchTotalFiles)
                        client.uploadFile(
                            creds,
                            folder.folderId,
                            act.relPath,
                            act.local,
                            baseSha,
                            batch = batch,
                            onBytesSent = { bytes ->
                                val elapsedSec = ((System.currentTimeMillis() - startedMs).coerceAtLeast(1L)) / 1000.0
                                onProgress?.invoke(
                                    TransferProgress(
                                        folderId = folder.folderId,
                                        relPath = act.relPath,
                                        direction = "upload",
                                        bytesTransferred = bytes,
                                        totalBytes = total,
                                        batchCompletedBytes = batchCompletedBytes + bytes,
                                        batchTotalBytes = batchTotalBytes,
                                        batchFileIndex = batchFileIndex,
                                        batchTotalFiles = batchTotalFiles,
                                        bytesPerSec = (bytes / elapsedSec).toLong(),
                                    )
                                )
                            },
                        ) {
                            saf.openInputStream(ref.uri)
                        }
                        batchCompletedBytes += total
                        db.upsertBaseFile(folder.folderId, act.local)
                        db.addLog("info", folder.folderId, act.relPath, "Uploaded (${act.local.size} bytes)")
                        up++
                    }

                    ActionType.DELETE_REMOTE -> {
                        val baseSha = if (act.base != null && act.base.exists()) act.base.sha256 else "NONE"
                        client.deleteRemote(creds, folder.folderId, act.relPath, baseSha)
                        db.deleteBaseFile(folder.folderId, act.relPath)
                        db.addLog("info", folder.folderId, act.relPath, "Deleted on server")
                        del++
                    }

                    ActionType.CONFLICT -> {
                        batchFileIndex++
                        val conflictPath = act.conflictName!!
                        val localRef = safRefs[act.relPath] ?: error("Missing SAF ref for conflict ${act.relPath}")
                        // Copy local version to conflict file, download remote version via .part staging, then upload conflict file.
                        val confState = saf.openInputStream(localRef.uri).use { stream ->
                            saf.writeFile(treeUri, conflictPath, stream, act.local!!.sha256)
                        }
                        val writtenRemote = downloadResumableToSaf(
                            creds = creds,
                            folder = folder,
                            treeUri = treeUri,
                            relPath = act.relPath,
                            remote = act.remote!!,
                            batch = BatchMeta(batchCompletedBytes, batchTotalBytes, batchFileIndex, batchTotalFiles),
                            onProgress = onProgress,
                        )
                        db.upsertBaseFile(folder.folderId, writtenRemote)
                        // Upload conflict copy so server also sees it.
                        val (_, freshRefs) = saf.scanTree(treeUri, matcher, mapOf(conflictPath to confState))
                        freshRefs[conflictPath]?.let { confRef ->
                            client.uploadFile(creds, folder.folderId, conflictPath, confState, "NONE") {
                                saf.openInputStream(confRef.uri)
                            }
                            db.upsertBaseFile(folder.folderId, confState)
                        }
                        val msg = "Both sides modified; saved local copy as $conflictPath"
                        db.addLog("warn", folder.folderId, act.relPath, msg)
                        issues.add(StatusIssueDto(act.relPath, "conflict", msg))
                        conflicts++
                    }

                    ActionType.LOCAL_CHANGE_BLOCKED -> {
                        if (revertReceiveOnly) {
                            if (act.remote != null && act.remote.exists()) {
                                batchFileIndex++
                                val written = downloadResumableToSaf(
                                    creds = creds,
                                    folder = folder,
                                    treeUri = treeUri,
                                    relPath = act.relPath,
                                    remote = act.remote,
                                    batch = BatchMeta(batchCompletedBytes, batchTotalBytes, batchFileIndex, batchTotalFiles),
                                    onProgress = onProgress,
                                )
                                batchCompletedBytes += act.remote.size
                                db.upsertBaseFile(folder.folderId, written)
                                db.addLog("info", folder.folderId, act.relPath, "Reverted local change to server version")
                                down++
                            } else {
                                safRefs[act.relPath]?.let { saf.deleteFile(it.uri) }
                                db.deleteBaseFile(folder.folderId, act.relPath)
                                db.addLog("info", folder.folderId, act.relPath, "Removed extra local file (Receive Only revert)")
                                del++
                            }
                        } else {
                            blocked++
                            blockedFiles.add(
                                BlockedFileInfo(
                                    relPath = act.relPath,
                                    reason = act.reason,
                                    willDeleteLocally = act.remote == null || !act.remote.exists(),
                                )
                            )
                            issues.add(StatusIssueDto(act.relPath, "local_change_blocked", act.reason))
                            db.addLog("warn", folder.folderId, act.relPath, act.reason)
                        }
                    }

                    ActionType.LOCAL_ONLY_FILE -> {
                        // Local-only files in Server -> Device mode are not conflicts or server errors.
                        localOnly++
                    }

                    ActionType.REMOTE_DIVERGED_IGNORED -> {
                        // Expected in Send Only (Device -> Server) mode: server changes are intentionally not downloaded.
                    }
                }
            } catch (e: Exception) {
                errors++
                val msg = e.message ?: e.javaClass.simpleName
                issues.add(StatusIssueDto(act.relPath, "error", msg))
                db.addLog("error", folder.folderId, act.relPath, msg)
            }
        }

        onProgress?.invoke(null)
        onPhase?.invoke(null)
        client.reportStatus(creds, folder.folderId, manifest.currentSeq, issues)
        FolderSyncSummary(down, up, del, conflicts, blocked, blockedFiles, localOnly, errors)
    }

    private fun downloadResumableToSaf(
        creds: PairedCredentials,
        folder: RemoteFolderDto,
        treeUri: Uri,
        relPath: String,
        remote: FileState,
        batch: BatchMeta,
        onProgress: ((TransferProgress?) -> Unit)?,
    ): FileState {
        val startedMs = System.currentTimeMillis()
        val total = remote.size
        val safeKey = remote.sha256.ifBlank { relPath.hashCode().toString() }
        val partFile = File(downloadCacheDir, "$safeKey.part")

        client.downloadToPartFile(
            creds = creds,
            folderId = folder.folderId,
            relPath = relPath,
            expectedSize = total,
            partFile = partFile,
            batch = batch,
        ) { totalSoFar, sessionBytes ->
            val elapsedSec = ((System.currentTimeMillis() - startedMs).coerceAtLeast(1L)) / 1000.0
            onProgress?.invoke(
                TransferProgress(
                    folderId = folder.folderId,
                    relPath = relPath,
                    direction = "download",
                    bytesTransferred = totalSoFar,
                    totalBytes = total,
                    batchCompletedBytes = batch.completedBytes + totalSoFar,
                    batchTotalBytes = batch.totalBytes,
                    batchFileIndex = batch.fileIndex,
                    batchTotalFiles = batch.totalFiles,
                    bytesPerSec = (sessionBytes / elapsedSec).toLong(),
                )
            )
        }

        val written = try {
            FileInputStream(partFile).use { fis ->
                saf.writeFile(treeUri, relPath, fis, remote.sha256)
            }
        } catch (e: Exception) {
            if (e.message?.contains("SHA-256 mismatch", ignoreCase = true) == true) {
                partFile.delete()
            }
            throw e
        }
        partFile.delete()
        return written
    }

    companion object {
        // Process-wide lock so background WorkManager and foreground UI never sync concurrently.
        val globalLock = ReentrantLock()
    }
}
