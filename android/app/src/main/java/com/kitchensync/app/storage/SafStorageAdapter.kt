package com.kitchensync.app.storage

import android.content.ContentResolver
import android.net.Uri
import android.provider.DocumentsContract
import com.kitchensync.app.sync.FileState
import com.kitchensync.app.sync.FolderMode
import com.kitchensync.app.sync.IgnoreMatcher
import java.io.IOException
import java.io.InputStream
import java.security.DigestInputStream
import java.security.MessageDigest
import kotlin.math.abs

data class SafFileRef(
    val relPath: String,
    val docId: String,
    val uri: Uri,
    val size: Long,
    val lastModifiedMs: Long,
)

/**
 * Sandboxed Storage Access Framework (SAF) adapter.
 * Strictly confined to the user-selected ACTION_OPEN_DOCUMENT_TREE Uri.
 * Uses direct DocumentsContract ContentResolver queries for fast tree scanning.
 */
class SafStorageAdapter(private val resolver: ContentResolver) {

    companion object {
        // Matches AOSP FileUtils.isValidFatFilenameChar(): control chars (0x00-0x1F, 0x7F) + FAT/FUSE reserved chars.
        private val ILLEGAL_ANDROID_CHARS = Regex("[\\u0000-\\u001F\\u007F:?*\"<>|\\\\]")

        fun sanitizeSegment(segment: String): String =
            segment.replace(ILLEGAL_ANDROID_CHARS, "_").trimEnd('.', ' ').ifEmpty { "_" }

        fun sanitizeRelPath(relPath: String): String =
            relPath.split('/').filter { it.isNotEmpty() }.joinToString("/") { sanitizeSegment(it) }
    }

    fun scanTree(
        treeUri: Uri,
        matcher: IgnoreMatcher,
        baseFiles: Map<String, FileState>,
        remoteFiles: Map<String, FileState> = emptyMap(),
        mode: FolderMode = FolderMode.SEND_RECEIVE,
        onScanStatus: ((String) -> Unit)? = null,
    ): Pair<Map<String, FileState>, Map<String, SafFileRef>> {
        val rootDocId = DocumentsContract.getTreeDocumentId(treeUri)
        val states = mutableMapOf<String, FileState>()
        val refs = mutableMapOf<String, SafFileRef>()

        // Map sanitized Android SAF paths back to canonical server relPaths (e.g. ':' -> '_').
        val sanitizedToCanonical = mutableMapOf<String, String>()
        for (k in baseFiles.keys) {
            sanitizedToCanonical[sanitizeRelPath(k).lowercase()] = k
        }
        for (k in remoteFiles.keys) {
            sanitizedToCanonical[sanitizeRelPath(k).lowercase()] = k
        }

        var lastEmit = 0L
        walkDir(treeUri, rootDocId, "", matcher, baseFiles, remoteFiles, sanitizedToCanonical, mode, states, refs) { msg, force ->
            val now = System.currentTimeMillis()
            if (onScanStatus != null && (force || now - lastEmit >= 150L)) {
                lastEmit = now
                onScanStatus(msg)
            }
        }
        return states to refs
    }

    private fun walkDir(
        treeUri: Uri,
        parentDocId: String,
        prefix: String,
        matcher: IgnoreMatcher,
        baseFiles: Map<String, FileState>,
        remoteFiles: Map<String, FileState>,
        sanitizedToCanonical: Map<String, String>,
        mode: FolderMode,
        states: MutableMap<String, FileState>,
        refs: MutableMap<String, SafFileRef>,
        emit: (String, Boolean) -> Unit,
    ) {
        val childrenUri = DocumentsContract.buildChildDocumentsUriUsingTree(treeUri, parentDocId)
        val projection = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID,
            DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE,
            DocumentsContract.Document.COLUMN_SIZE,
            DocumentsContract.Document.COLUMN_LAST_MODIFIED,
        )

        resolver.query(childrenUri, projection, null, null, null)?.use { cursor ->
            while (cursor.moveToNext()) {
                val docId = cursor.getString(0) ?: continue
                val name = cursor.getString(1) ?: continue
                val mime = cursor.getString(2) ?: ""
                val size = cursor.getLong(3)
                val mtime = cursor.getLong(4)
                val rawRelPath = if (prefix.isEmpty()) name else "$prefix/$name"

                if (matcher.matches(rawRelPath)) continue

                if (mime == DocumentsContract.Document.MIME_TYPE_DIR) {
                    emit("Scanning directory $rawRelPath (${states.size} files)...", false)
                    walkDir(treeUri, docId, rawRelPath, matcher, baseFiles, remoteFiles, sanitizedToCanonical, mode, states, refs, emit)
                } else {
                    val relPath = sanitizedToCanonical[sanitizeRelPath(rawRelPath).lowercase()] ?: rawRelPath
                    val docUri = DocumentsContract.buildDocumentUriUsingTree(treeUri, docId)
                    refs[relPath] = SafFileRef(relPath, docId, docUri, size, mtime)

                    val prev = baseFiles[relPath]
                    val remote = remoteFiles[relPath]
                    if (prev != null && prev.exists() && prev.size == size && abs(prev.mtimeMs - mtime) <= 2000L && prev.sha256.isNotEmpty()) {
                        // Fast path: unchanged since last sync.
                        states[relPath] = prev
                        emit("Scanning local files (${states.size} checked)...", false)
                    } else if (prev == null && remote != null && remote.exists() && remote.size == size && abs(remote.mtimeMs - mtime) <= 2000L && remote.sha256.isNotEmpty()) {
                        // Fast initial-sync path: size and mtime already match the server's record.
                        states[relPath] = FileState(
                            relPath = relPath,
                            size = size,
                            mtimeMs = mtime,
                            sha256 = remote.sha256,
                            deleted = false,
                        )
                        emit("Matched ${states.size} existing files by size & timestamp...", false)
                    } else if (mode == FolderMode.RECEIVE_ONLY && (remote == null || !remote.exists())) {
                        // Local-only file in Server -> Device mode: never uploaded, no need to hash.
                        states[relPath] = FileState(
                            relPath = relPath,
                            size = size,
                            mtimeMs = mtime,
                            sha256 = "local-only",
                            deleted = false,
                        )
                        emit("Scanning local files (${states.size} checked)...", false)
                    } else {
                        emit("Hashing $relPath...", true)
                        val sha = hashUri(docUri, size) { hashed ->
                            if (size >= 4L * 1024L * 1024L) {
                                val pct = ((hashed * 100L) / size.coerceAtLeast(1L)).toInt()
                                emit("Hashing $relPath ($pct% of ${size / (1024 * 1024)} MB)...", false)
                            }
                        }
                        states[relPath] = FileState(
                            relPath = relPath,
                            size = size,
                            mtimeMs = mtime,
                            sha256 = sha,
                            deleted = false,
                        )
                    }
                }
            }
        }
    }

    fun openInputStream(docUri: Uri): InputStream {
        return resolver.openInputStream(docUri) ?: throw IOException("Cannot open SAF input stream: $docUri")
    }

    /**
     * Writes stream into relPath under treeUri, verifying expectedSha256, and returns the post-write FileState
     * (including actual SAF lastModifiedMs so subsequent scans avoid unnecessary re-hashing).
     */
    fun writeFile(
        treeUri: Uri,
        relPath: String,
        input: InputStream,
        expectedSha256: String,
        onBytesWritten: ((Long) -> Unit)? = null,
    ): FileState {
        val segments = relPath.split('/').filter { it.isNotEmpty() }.map { sanitizeSegment(it) }
        require(segments.isNotEmpty()) { "Empty relPath" }
        var parentDocId = DocumentsContract.getTreeDocumentId(treeUri)

        for (dirName in segments.dropLast(1)) {
            parentDocId = findOrCreateDir(treeUri, parentDocId, dirName)
        }
        val fileName = segments.last()

        // Use a custom unregistered MIME type so Android's ExternalStorageProvider NEVER appends ".bin"
        // to files with custom extensions (like .nsz, .xci, .zst, or extensionless files).
        val createMime = "application/x-unknown"

        // Find existing file or create a new document (using sanitized FAT-safe name).
        val existing = findChild(treeUri, parentDocId, fileName)
        var createdNew = false
        var targetUri = if (existing != null && existing.second != DocumentsContract.Document.MIME_TYPE_DIR) {
            DocumentsContract.buildDocumentUriUsingTree(treeUri, existing.first)
        } else {
            val parentUri = DocumentsContract.buildDocumentUriUsingTree(treeUri, parentDocId)
            createdNew = true
            DocumentsContract.createDocument(resolver, parentUri, createMime, fileName)
                ?: throw IOException("Failed to create SAF document $relPath (sanitized: $fileName)")
        }

        // Guard against SAF silently creating "(1)" duplicates or appending ".bin".
        if (createdNew) {
            val actualName = queryDisplayName(targetUri)
            if (actualName != null && !actualName.equals(fileName, ignoreCase = true)) {
                try {
                    DocumentsContract.deleteDocument(resolver, targetUri)
                } catch (_: Exception) {
                }
                throw IOException("SAF renamed \"$fileName\" to \"$actualName\"; aborted to prevent duplicate files")
            }
        }

        val outStream = try {
            resolver.openOutputStream(targetUri, "wt") ?: resolver.openOutputStream(targetUri, "w")
        } catch (_: Exception) {
            null
        } ?: run {
            // If opening an existing document failed, try recreating it cleanly.
            if (existing != null) {
                try {
                    DocumentsContract.deleteDocument(resolver, targetUri)
                } catch (_: Exception) {
                }
                val parentUri = DocumentsContract.buildDocumentUriUsingTree(treeUri, parentDocId)
                createdNew = true
                targetUri = DocumentsContract.createDocument(resolver, parentUri, createMime, fileName)
                    ?: throw IOException("Failed to recreate SAF document $relPath")
                resolver.openOutputStream(targetUri, "w")
            } else {
                null
            }
        } ?: throw IOException("Cannot open SAF output stream for $relPath (sanitized: $fileName)")

        val md = MessageDigest.getInstance("SHA-256")
        var written = 0L
        var lastReportMs = 0L
        try {
            outStream.use { out ->
                val buf = ByteArray(64 * 1024)
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    md.update(buf, 0, n)
                    out.write(buf, 0, n)
                    written += n
                    val now = System.currentTimeMillis()
                    if (onBytesWritten != null && now - lastReportMs >= 200L) {
                        lastReportMs = now
                        onBytesWritten(written)
                    }
                }
                out.flush()
                onBytesWritten?.invoke(written)
            }
        } catch (e: Throwable) {
            // Never leave a half-written newly created SAF file behind if copying fails mid-way.
            if (createdNew) {
                try {
                    DocumentsContract.deleteDocument(resolver, targetUri)
                } catch (_: Exception) {
                }
            }
            throw e
        }

        val gotSha = md.digest().joinToString("") { "%02x".format(it) }
        if (expectedSha256.isNotEmpty() && !gotSha.equals(expectedSha256, ignoreCase = true)) {
            DocumentsContract.deleteDocument(resolver, targetUri)
            throw IOException("SHA-256 mismatch for $relPath: expected $expectedSha256, got $gotSha")
        }

        val postMtime = queryLastModified(targetUri)
        return FileState(
            relPath = relPath,
            size = written,
            mtimeMs = postMtime,
            sha256 = gotSha,
            deleted = false,
        )
    }

    fun deleteFile(docUri: Uri): Boolean {
        return try {
            DocumentsContract.deleteDocument(resolver, docUri)
        } catch (_: Exception) {
            false
        }
    }

    private fun findChild(treeUri: Uri, parentDocId: String, displayName: String): Pair<String, String>? {
        val childrenUri = DocumentsContract.buildChildDocumentsUriUsingTree(treeUri, parentDocId)
        val proj = arrayOf(
            DocumentsContract.Document.COLUMN_DOCUMENT_ID,
            DocumentsContract.Document.COLUMN_DISPLAY_NAME,
            DocumentsContract.Document.COLUMN_MIME_TYPE,
        )
        resolver.query(childrenUri, proj, null, null, null)?.use { c ->
            while (c.moveToNext()) {
                val name = c.getString(1) ?: continue
                if (name.equals(displayName, ignoreCase = true)) {
                    return c.getString(0) to (c.getString(2) ?: "")
                }
            }
        }
        return null
    }

    private fun findOrCreateDir(treeUri: Uri, parentDocId: String, dirName: String): String {
        val existing = findChild(treeUri, parentDocId, dirName)
        if (existing != null && existing.second == DocumentsContract.Document.MIME_TYPE_DIR) {
            return existing.first
        }
        val parentUri = DocumentsContract.buildDocumentUriUsingTree(treeUri, parentDocId)
        val created = DocumentsContract.createDocument(
            resolver,
            parentUri,
            DocumentsContract.Document.MIME_TYPE_DIR,
            dirName,
        ) ?: throw IOException("Failed to create directory $dirName")
        return DocumentsContract.getDocumentId(created)
    }

    private fun queryDisplayName(docUri: Uri): String? {
        val proj = arrayOf(DocumentsContract.Document.COLUMN_DISPLAY_NAME)
        resolver.query(docUri, proj, null, null, null)?.use { c ->
            if (c.moveToFirst()) return c.getString(0)
        }
        return null
    }

    private fun queryLastModified(docUri: Uri): Long {
        val proj = arrayOf(DocumentsContract.Document.COLUMN_LAST_MODIFIED)
        resolver.query(docUri, proj, null, null, null)?.use { c ->
            if (c.moveToFirst()) return c.getLong(0)
        }
        return System.currentTimeMillis()
    }

    private fun hashUri(docUri: Uri, totalSize: Long = 0L, onHashed: ((Long) -> Unit)? = null): String {
        val md = MessageDigest.getInstance("SHA-256")
        var totalRead = 0L
        var lastReport = 0L
        openInputStream(docUri).use { raw ->
            DigestInputStream(raw, md).use { dis ->
                val buf = ByteArray(64 * 1024)
                while (true) {
                    val n = dis.read(buf)
                    if (n < 0) break
                    totalRead += n
                    if (onHashed != null && totalSize >= 4L * 1024L * 1024L) {
                        val now = System.currentTimeMillis()
                        if (now - lastReport >= 200L) {
                            lastReport = now
                            onHashed(totalRead)
                        }
                    }
                }
            }
        }
        return md.digest().joinToString("") { "%02x".format(it) }
    }
}
