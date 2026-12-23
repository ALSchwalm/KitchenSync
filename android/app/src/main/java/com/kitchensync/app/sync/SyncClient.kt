package com.kitchensync.app.sync

import com.kitchensync.app.data.PairedCredentials
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.BufferedSink
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

@Serializable
data class PairResponse(
    @SerialName("device_id") val deviceId: String,
    @SerialName("device_name") val deviceName: String,
    @SerialName("device_token") val deviceToken: String,
)

@Serializable
data class RemoteFolderDto(
    @SerialName("folder_id") val folderId: String,
    val label: String,
    val mode: String,
    val paused: Boolean = false,
    @SerialName("current_seq") val currentSeq: Long = 0,
    @SerialName("last_synced_seq") val lastSyncedSeq: Long = -1,
    @SerialName("ignore_patterns") val ignorePatterns: String = "",
)

@Serializable
data class FolderListResponse(val folders: List<RemoteFolderDto> = emptyList())

@Serializable
data class FileEntryDto(
    @SerialName("rel_path") val relPath: String,
    val size: Long,
    @SerialName("mtime_ns") val mtimeNs: Long,
    val sha256: String,
    val deleted: Boolean = false,
    val seq: Long = 0,
)

@Serializable
data class ManifestResponse(
    @SerialName("folder_id") val folderId: String,
    @SerialName("current_seq") val currentSeq: Long,
    val entries: List<FileEntryDto> = emptyList(),
)

@Serializable
data class StatusIssueDto(
    @SerialName("rel_path") val relPath: String,
    val state: String,
    @SerialName("error_message") val errorMessage: String,
)

@Serializable
data class StatusReportRequest(
    @SerialName("last_synced_seq") val lastSyncedSeq: Long,
    val issues: List<StatusIssueDto>,
)

@Serializable
data class InitUploadResponse(
    @SerialName("upload_id") val uploadId: String,
    val offset: Long,
)

data class BatchMeta(
    val completedBytes: Long = 0L,
    val totalBytes: Long = 0L,
    val fileIndex: Int = 0,
    val totalFiles: Int = 0,
)

class SyncClient {
    private val json = Json { ignoreUnknownKeys = true; encodeDefaults = true }
    private val jsonMedia = "application/json; charset=utf-8".toMediaType()
    private val octetMedia = "application/octet-stream".toMediaType()

    val http: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(20, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .writeTimeout(60, TimeUnit.SECONDS)
        .pingInterval(30, TimeUnit.SECONDS)
        .build()

    fun pair(pairingUri: String, deviceName: String): PairedCredentials {
        val parsed = PairingUri.parse(pairingUri)
        val payload = """{"token":${json.encodeToString(parsed.token)},"device_name":${json.encodeToString(deviceName)},"app_version":"kitchensync-android/0.1.0"}"""
        val req = Request.Builder()
            .url("${parsed.serverUrl}/api/v1/pair")
            .post(payload.toRequestBody(jsonMedia))
            .build()
        http.newCall(req).execute().use { resp ->
            val body = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) {
                throw IOException("Pairing failed (${resp.code}): $body")
            }
            val res = json.decodeFromString<PairResponse>(body)
            return PairedCredentials(
                serverUrl = parsed.serverUrl,
                deviceId = res.deviceId,
                deviceName = res.deviceName,
                deviceToken = res.deviceToken,
            )
        }
    }

    fun listFolders(creds: PairedCredentials): List<RemoteFolderDto> {
        val req = authedBuilder(creds, "/api/v1/sync/folders").get().build()
        http.newCall(req).execute().use { resp ->
            val body = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) throw IOException("List folders failed (${resp.code}): $body")
            return json.decodeFromString<FolderListResponse>(body).folders
        }
    }

    fun fetchManifest(creds: PairedCredentials, folderId: String): ManifestResponse {
        val req = authedBuilder(creds, "/api/v1/sync/folders/$folderId/manifest").get().build()
        http.newCall(req).execute().use { resp ->
            val body = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) throw IOException("Manifest failed (${resp.code}): $body")
            return json.decodeFromString(body)
        }
    }

    /**
     * Resumable download into a local .part file using HTTP Range requests.
     * Reports cumulative bytes downloaded (including resumed offset) via onProgress(totalBytesSoFar, bytesThisSession).
     */
    fun downloadToPartFile(
        creds: PairedCredentials,
        folderId: String,
        relPath: String,
        expectedSize: Long,
        partFile: File,
        batch: BatchMeta = BatchMeta(),
        onProgress: ((Long, Long) -> Unit)? = null,
    ) {
        partFile.parentFile?.mkdirs()
        var existing = if (partFile.exists()) partFile.length() else 0L
        if (existing > expectedSize) {
            partFile.delete()
            existing = 0L
        }
        if (existing == expectedSize && expectedSize > 0L) {
            onProgress?.invoke(existing, 0L)
            return
        }

        val encoded = URLEncoder.encode(relPath, "UTF-8")
        val reqBuilder = authedBuilder(creds, "/api/v1/sync/folders/$folderId/files?path=$encoded")
            .applyBatchHeaders(batch.copy(completedBytes = batch.completedBytes + existing))
            .get()
        if (existing > 0L) {
            reqBuilder.header("Range", "bytes=$existing-")
        }

        http.newCall(reqBuilder.build()).execute().use { resp ->
            val append = resp.code == 206 && existing > 0L
            if (!resp.isSuccessful && resp.code != 206) {
                throw IOException("Download $relPath failed (${resp.code}): ${resp.body?.string().orEmpty()}")
            }
            val startOffset = if (append) existing else 0L
            val stream = resp.body?.byteStream() ?: throw IOException("Empty download body")
            var totalSoFar = startOffset
            var sessionBytes = 0L
            var lastReport = 0L

            FileOutputStream(partFile, append).use { out ->
                val buf = ByteArray(64 * 1024)
                while (true) {
                    val n = stream.read(buf)
                    if (n < 0) break
                    out.write(buf, 0, n)
                    totalSoFar += n
                    sessionBytes += n
                    val now = System.currentTimeMillis()
                    if (onProgress != null && now - lastReport >= 200L) {
                        lastReport = now
                        onProgress(totalSoFar, sessionBytes)
                    }
                }
                out.flush()
                onProgress?.invoke(totalSoFar, sessionBytes)
            }
        }
    }

    fun <T> downloadFile(
        creds: PairedCredentials,
        folderId: String,
        relPath: String,
        batch: BatchMeta = BatchMeta(),
        consumer: (InputStream) -> T,
    ): T {
        val encoded = URLEncoder.encode(relPath, "UTF-8")
        val req = authedBuilder(creds, "/api/v1/sync/folders/$folderId/files?path=$encoded")
            .applyBatchHeaders(batch)
            .get()
            .build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Download $relPath failed (${resp.code}): ${resp.body?.string().orEmpty()}")
            }
            val stream = resp.body?.byteStream() ?: throw IOException("Empty download body")
            return consumer(stream)
        }
    }

    fun uploadFile(
        creds: PairedCredentials,
        folderId: String,
        relPath: String,
        state: FileState,
        expectedBaseSha: String,
        batch: BatchMeta = BatchMeta(),
        onBytesSent: ((Long) -> Unit)? = null,
        openStream: () -> InputStream,
    ) {
        if (state.size > CHUNK_SIZE) {
            uploadChunked(creds, folderId, relPath, state, expectedBaseSha, batch, onBytesSent, openStream)
            return
        }
        val encoded = URLEncoder.encode(relPath, "UTF-8")
        val body = object : RequestBody() {
            override fun contentType() = octetMedia
            override fun contentLength() = state.size
            override fun writeTo(sink: BufferedSink) {
                openStream().use { input ->
                    val buf = ByteArray(64 * 1024)
                    var sent = 0L
                    var lastReport = 0L
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        sink.write(buf, 0, n)
                        sent += n
                        val now = System.currentTimeMillis()
                        if (onBytesSent != null && now - lastReport >= 200L) {
                            lastReport = now
                            onBytesSent(sent)
                        }
                    }
                    onBytesSent?.invoke(sent)
                }
            }
        }
        val req = authedBuilder(creds, "/api/v1/sync/folders/$folderId/files?path=$encoded")
            .applyBatchHeaders(batch)
            .header("X-File-SHA256", state.sha256)
            .header("X-File-Mtime-Ns", (state.mtimeMs * 1_000_000L).toString())
            .header("X-Expected-Base-SHA256", expectedBaseSha)
            .put(body)
            .build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Upload $relPath failed (${resp.code}): ${resp.body?.string().orEmpty()}")
            }
        }
    }

    private fun uploadChunked(
        creds: PairedCredentials,
        folderId: String,
        relPath: String,
        state: FileState,
        expectedBaseSha: String,
        batch: BatchMeta,
        onBytesSent: ((Long) -> Unit)?,
        openStream: () -> InputStream,
    ) {
        val initPayload = """{"rel_path":${json.encodeToString(relPath)},"size":${state.size},"mtime_ns":${state.mtimeMs * 1_000_000L},"expected_sha256":${json.encodeToString(state.sha256)},"expected_base_sha256":${json.encodeToString(expectedBaseSha)}}"""
        val initReq = authedBuilder(creds, "/api/v1/sync/folders/$folderId/uploads")
            .post(initPayload.toRequestBody(jsonMedia))
            .build()
        val initResp = http.newCall(initReq).execute().use { resp ->
            val body = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) throw IOException("Init upload failed (${resp.code}): $body")
            json.decodeFromString<InitUploadResponse>(body)
        }
        val uploadId = initResp.uploadId
        var offset = initResp.offset.coerceIn(0L, state.size)

        openStream().use { input ->
            // Skip already-uploaded bytes when resuming an existing upload session.
            if (offset > 0L) {
                var remainingToSkip = offset
                val skipBuf = ByteArray(64 * 1024)
                while (remainingToSkip > 0L) {
                    val skipped = input.skip(remainingToSkip)
                    if (skipped > 0L) {
                        remainingToSkip -= skipped
                    } else {
                        val r = input.read(skipBuf, 0, minOf(skipBuf.size.toLong(), remainingToSkip).toInt())
                        if (r < 0) break
                        remainingToSkip -= r
                    }
                }
                onBytesSent?.invoke(offset)
            }
            val buf = ByteArray(CHUNK_SIZE.toInt())
            while (true) {
                var filled = 0
                while (filled < buf.size) {
                    val n = input.read(buf, filled, buf.size - filled)
                    if (n < 0) break
                    filled += n
                }
                if (filled == 0) break
                val chunkReq = authedBuilder(creds, "/api/v1/sync/folders/$folderId/uploads/$uploadId")
                    .applyBatchHeaders(batch.copy(completedBytes = batch.completedBytes + offset))
                    .header("X-Upload-Offset", offset.toString())
                    .patch(buf.toRequestBody(octetMedia, 0, filled))
                    .build()
                http.newCall(chunkReq).execute().use { resp ->
                    if (!resp.isSuccessful) {
                        throw IOException("Chunk upload failed (${resp.code}): ${resp.body?.string().orEmpty()}")
                    }
                }
                offset += filled
                onBytesSent?.invoke(offset)
            }
        }

        val commitReq = authedBuilder(creds, "/api/v1/sync/folders/$folderId/uploads/$uploadId/commit")
            .post(ByteArray(0).toRequestBody(null))
            .build()
        http.newCall(commitReq).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Commit upload failed (${resp.code}): ${resp.body?.string().orEmpty()}")
            }
        }
    }

    fun deleteRemote(creds: PairedCredentials, folderId: String, relPath: String, expectedBaseSha: String) {
        val encoded = URLEncoder.encode(relPath, "UTF-8")
        val req = authedBuilder(creds, "/api/v1/sync/folders/$folderId/files?path=$encoded")
            .header("X-Expected-Base-SHA256", expectedBaseSha)
            .delete()
            .build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Delete $relPath failed (${resp.code}): ${resp.body?.string().orEmpty()}")
            }
        }
    }

    fun reportStatus(creds: PairedCredentials, folderId: String, seq: Long, issues: List<StatusIssueDto>) {
        val payload = json.encodeToString(StatusReportRequest(seq, issues))
        val req = authedBuilder(creds, "/api/v1/sync/folders/$folderId/status")
            .post(payload.toRequestBody(jsonMedia))
            .build()
        try {
            http.newCall(req).execute().close()
        } catch (_: Exception) {
            // best-effort status reporting
        }
    }

    fun connectWebSocket(
        creds: PairedCredentials,
        onConnected: (Boolean, String?) -> Unit,
        onFolderUpdated: () -> Unit,
        onRevoked: () -> Unit,
    ): WebSocket {
        val wsUrl = creds.serverUrl
            .replaceFirst("https://", "wss://")
            .replaceFirst("http://", "ws://") + "/api/v1/sync/events"
        val req = Request.Builder()
            .url(wsUrl)
            .header("Authorization", "Bearer ${creds.deviceToken}")
            .header("X-App-Version", "kitchensync-android/0.1.6")
            .build()
        return http.newWebSocket(
            req,
            object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    onConnected(true, null)
                }

                override fun onMessage(webSocket: WebSocket, text: String) {
                    if (text.contains("\"revoked\"")) {
                        onRevoked()
                    } else if (text.contains("\"folder_updated\"")) {
                        onFolderUpdated()
                    }
                }

                override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                    val detail = if (code == 1000) null else "WebSocket closed ($code): ${reason.ifBlank { "no reason" }}"
                    onConnected(false, detail)
                }

                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    val code = response?.code
                    val detail = when {
                        code != null && code != 101 ->
                            "Live sync (WebSocket) rejected with HTTP $code (${t.message ?: "handshake failed"}). If behind Nginx/reverse proxy, ensure Upgrade and Connection headers are forwarded for /api/v1/sync/events."
                        else ->
                            "Live sync (WebSocket) disconnected: ${t.message ?: t.javaClass.simpleName}"
                    }
                    onConnected(false, detail)
                }
            },
        )
    }

    private fun Request.Builder.applyBatchHeaders(batch: BatchMeta): Request.Builder {
        if (batch.totalBytes > 0) {
            header("X-Batch-Completed-Bytes", batch.completedBytes.toString())
            header("X-Batch-Total-Bytes", batch.totalBytes.toString())
            header("X-Batch-File-Index", batch.fileIndex.toString())
            header("X-Batch-Total-Files", batch.totalFiles.toString())
        }
        return this
    }

    private fun authedBuilder(creds: PairedCredentials, path: String): Request.Builder {
        return Request.Builder()
            .url(creds.serverUrl + path)
            .header("Authorization", "Bearer ${creds.deviceToken}")
            .header("X-App-Version", "kitchensync-android/0.1.0")
    }

    companion object {
        private const val CHUNK_SIZE = 4L * 1024L * 1024L // 4 MiB
    }
}
