package com.kitchensync.app.ui

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AssistChip
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import com.kitchensync.app.data.FolderMapping
import com.kitchensync.app.data.LocalDb
import com.kitchensync.app.data.LocalLogEntry
import com.kitchensync.app.data.PairedCredentials
import com.kitchensync.app.data.SecurePrefs
import com.kitchensync.app.sync.FolderSyncSummary
import com.kitchensync.app.sync.RemoteFolderDto
import com.kitchensync.app.sync.SyncClient
import com.kitchensync.app.sync.SyncManager
import com.kitchensync.app.sync.SyncWorker
import com.kitchensync.app.sync.TransferProgress
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.WebSocket
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.TimeUnit

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        schedulePeriodicSync()

        setContent {
            MaterialTheme(
                colorScheme = darkColorScheme(
                    primary = Color(0xFF10B981),
                    background = Color(0xFF020617),
                    surface = Color(0xFF0F172A),
                )
            ) {
                KitchenSyncApp()
            }
        }
    }

    private fun schedulePeriodicSync() {
        val req = PeriodicWorkRequestBuilder<SyncWorker>(15, TimeUnit.MINUTES)
            .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
            .build()
        WorkManager.getInstance(this).enqueueUniquePeriodicWork(
            "kitchensync_periodic",
            ExistingPeriodicWorkPolicy.KEEP,
            req,
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun KitchenSyncApp() {
    val context = LocalContext.current
    val prefs = remember { SecurePrefs(context) }
    val db = remember { LocalDb(context) }
    val client = remember { SyncClient() }
    val manager = remember { SyncManager(context, db, client) }
    val scope = rememberCoroutineScope()

    var creds by remember { mutableStateOf(prefs.getCredentials()) }

    if (creds == null) {
        PairingScreen(
            onPaired = { newCreds ->
                prefs.saveCredentials(newCreds)
                creds = newCreds
            },
            client = client,
        )
        return
    }

    val activeCreds = creds!!
    var tab by remember { mutableIntStateOf(0) }
    var online by remember { mutableStateOf(false) }
    var folders by remember { mutableStateOf<List<RemoteFolderDto>>(emptyList()) }
    var mappings by remember { mutableStateOf<Map<String, FolderMapping>>(db.getFolderMappings()) }
    var summaries by remember { mutableStateOf<Map<String, FolderSyncSummary>>(emptyMap()) }
    var logs by remember { mutableStateOf<List<LocalLogEntry>>(db.listLogs()) }
    var syncing by remember { mutableStateOf(false) }
    var syncPhase by remember { mutableStateOf<String?>(null) }
    var activeTransfer by remember { mutableStateOf<TransferProgress?>(null) }
    var statusError by remember { mutableStateOf<String?>(null) }
    var wsError by remember { mutableStateOf<String?>(null) }
    var pickingForFolderId by remember { mutableStateOf<String?>(null) }
    val syncInFlight = remember { AtomicBoolean(false) }
    val syncQueued = remember { AtomicBoolean(false) }

    fun refreshAll(runSync: Boolean = false) {
        if (runSync && !syncInFlight.compareAndSet(false, true)) {
            syncQueued.set(true)
            return
        }
        scope.launch {
            syncing = true
            statusError = null
            try {
                do {
                    syncQueued.set(false)
                    val remoteFolders = withContext(Dispatchers.IO) { client.listFolders(activeCreds) }
                    folders = remoteFolders
                    val currentMaps = withContext(Dispatchers.IO) { db.getFolderMappings() }
                    mappings = currentMaps
                    if (runSync) {
                        val newSums = summaries.toMutableMap()
                        for (f in remoteFolders) {
                            val map = currentMaps[f.folderId]
                            if (map == null) {
                                withContext(Dispatchers.IO) {
                                    client.reportStatus(
                                        activeCreds,
                                        f.folderId,
                                        -1L,
                                        listOf(
                                            com.kitchensync.app.sync.StatusIssueDto(
                                                relPath = "(folder)",
                                                state = "unmapped",
                                                errorMessage = "Tap 'Pick Local Folder' on ${activeCreds.deviceName} to choose where to store this folder",
                                            )
                                        ),
                                    )
                                }
                                continue
                            }
                            val sum = withContext(Dispatchers.IO) {
                                manager.syncFolder(
                                    creds = activeCreds,
                                    folder = f,
                                    treeUri = Uri.parse(map.treeUri),
                                    onPhase = { phase -> scope.launch(Dispatchers.Main) { syncPhase = phase } },
                                    onProgress = { prog -> scope.launch(Dispatchers.Main) { activeTransfer = prog } },
                                )
                            }
                            newSums[f.folderId] = sum
                        }
                        summaries = newSums
                        // Re-fetch folders so lastSyncedSeq reflects the completed sync immediately.
                        folders = withContext(Dispatchers.IO) { client.listFolders(activeCreds) }
                    }
                    logs = withContext(Dispatchers.IO) { db.listLogs() }
                } while (runSync && syncQueued.get())
            } catch (e: Exception) {
                statusError = e.message
            } finally {
                if (runSync) syncInFlight.set(false)
                activeTransfer = null
                syncPhase = null
                syncing = false
            }
        }
    }

    val folderPicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        val fid = pickingForFolderId
        pickingForFolderId = null
        if (uri != null && fid != null) {
            val flags = Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION
            context.contentResolver.takePersistableUriPermission(uri, flags)
            db.setFolderMapping(fid, uri.toString())
            mappings = db.getFolderMappings()
            refreshAll(runSync = true)
        }
    }

    LaunchedEffect(activeCreds.deviceId) {
        // Always fetch initial folder state over HTTP even if WebSocket fails.
        refreshAll(runSync = false)
        var backoffMs = 2000L
        while (isActive) {
            val closed = CompletableDeferred<Unit>()
            var ws: WebSocket? = null
            try {
                ws = client.connectWebSocket(
                    creds = activeCreds,
                    onConnected = { isUp, errDetail ->
                        online = isUp
                        if (isUp) {
                            wsError = null
                            backoffMs = 2000L
                            refreshAll(runSync = true)
                        } else {
                            if (!errDetail.isNullOrBlank()) {
                                wsError = errDetail
                                scope.launch(Dispatchers.IO) {
                                    db.addLog("warn", "", "", errDetail)
                                    logs = db.listLogs()
                                }
                            }
                            closed.complete(Unit)
                        }
                    },
                    onFolderUpdated = { refreshAll(runSync = true) },
                    onRevoked = {
                        prefs.clear()
                        creds = null
                        closed.complete(Unit)
                    },
                )
                closed.await()
            } finally {
                ws?.close(1000, "reconnecting")
            }
            if (!isActive || creds == null) break
            delay(backoffMs)
            backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = {
                    Column {
                        Text("KitchenSync v0.1.8", fontWeight = FontWeight.Bold)
                        Text(
                            text = when {
                                online -> "Connected (Live) · ${activeCreds.deviceName}"
                                wsError != null -> "Live push unavailable · ${activeCreds.serverUrl}"
                                else -> "Connecting... · ${activeCreds.serverUrl}"
                            },
                            fontSize = 12.sp,
                            color = when {
                                online -> Color(0xFF34D399)
                                wsError != null -> Color(0xFFFBBF24)
                                else -> Color(0xFF94A3B8)
                            },
                        )
                    }
                },
                actions = {
                    TextButton(onClick = { refreshAll(runSync = true) }, enabled = !syncing) {
                        Text(if (syncing) "Syncing..." else "Sync Now")
                    }
                    TextButton(onClick = {
                        prefs.clear()
                        creds = null
                    }) {
                        Text("Unpair", color = Color(0xFFF87171))
                    }
                },
            )
        },
        bottomBar = {
            NavigationBar {
                NavigationBarItem(
                    selected = tab == 0,
                    onClick = { tab = 0 },
                    icon = { Text("📁") },
                    label = { Text("Folders") },
                )
                NavigationBarItem(
                    selected = tab == 1,
                    onClick = {
                        logs = db.listLogs()
                        tab = 1
                    },
                    icon = { Text("📋") },
                    label = { Text("Diagnostics") },
                )
            }
        },
    ) { pad ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(pad)
                .padding(16.dp),
        ) {
            statusError?.let { err ->
                Card(
                    colors = CardDefaults.cardColors(containerColor = Color(0xFF450A0A)),
                    modifier = Modifier.fillMaxWidth().padding(bottom = 12.dp),
                ) {
                    Text("Sync error: $err", color = Color(0xFFFCA5A5), fontSize = 12.sp, modifier = Modifier.padding(12.dp))
                }
            }

            if (!online && wsError != null) {
                Card(
                    colors = CardDefaults.cardColors(containerColor = Color(0xFF451A03)),
                    modifier = Modifier.fillMaxWidth().padding(bottom = 12.dp),
                ) {
                    Text(wsError!!, color = Color(0xFFFDE68A), fontSize = 12.sp, modifier = Modifier.padding(12.dp))
                }
            }

            if (tab == 0) {
                // Overall sync status banner so you can tell at a glance whether everything is synced.
                val unmappedCount = folders.count { mappings[it.folderId] == null }
                val outOfSyncCount = folders.count { f ->
                    mappings[f.folderId] != null && (f.lastSyncedSeq < 0 || f.lastSyncedSeq < f.currentSeq)
                }
                val issueCount = summaries.values.sumOf { it.blocked + it.conflicts + it.errors }

                val (bannerBg, bannerFg, bannerText) = when {
                    syncing -> Triple(Color(0xFF0C4A6E), Color(0xFF7DD3FC), syncPhase ?: "Syncing folders...")
                    statusError != null -> Triple(Color(0xFF450A0A), Color(0xFFFCA5A5), "Sync error — see details above")
                    folders.isEmpty() -> Triple(Color(0xFF1E293B), Color(0xFF94A3B8), "Connected — no folders shared yet")
                    issueCount > 0 -> Triple(Color(0xFF451A03), Color(0xFFFCD34D), "Attention needed: $issueCount file issue(s)")
                    unmappedCount > 0 -> Triple(Color(0xFF451A03), Color(0xFFFCD34D), "Setup needed: pick a local folder for $unmappedCount folder(s)")
                    outOfSyncCount > 0 -> Triple(Color(0xFF451A03), Color(0xFFFCD34D), "Out of sync: $outOfSyncCount folder(s) behind server")
                    else -> Triple(Color(0xFF064E3B), Color(0xFF6EE7B7), "All folders up to date")
                }

                Card(
                    colors = CardDefaults.cardColors(containerColor = bannerBg),
                    modifier = Modifier.fillMaxWidth().padding(bottom = 14.dp),
                ) {
                    Column(modifier = Modifier.fillMaxWidth()) {
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(bannerText, color = bannerFg, fontWeight = FontWeight.SemiBold, fontSize = 13.sp, modifier = Modifier.weight(1f))
                            if (!syncing && (outOfSyncCount > 0 || issueCount > 0)) {
                                TextButton(onClick = { refreshAll(runSync = true) }) {
                                    Text("Sync Now", color = bannerFg)
                                }
                            }
                        }
                        if (syncing && activeTransfer == null) {
                            LinearProgressIndicator(modifier = Modifier.fillMaxWidth())
                        }
                    }
                }

                activeTransfer?.let { tr ->
                    val filePct = if (tr.totalBytes > 0) (tr.bytesTransferred.toFloat() / tr.totalBytes.toFloat()).coerceIn(0f, 1f) else 0f
                    val batchPct = if (tr.batchTotalBytes > 0) (tr.batchCompletedBytes.toFloat() / tr.batchTotalBytes.toFloat()).coerceIn(0f, 1f) else filePct
                    val dirLabel = if (tr.direction == "download") "Downloading" else "Uploading"
                    Card(
                        colors = CardDefaults.cardColors(containerColor = Color(0xFF0C4A6E)),
                        modifier = Modifier.fillMaxWidth().padding(bottom = 14.dp),
                    ) {
                        Column(modifier = Modifier.padding(14.dp)) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                            ) {
                                Text(
                                    "Overall (${tr.batchFileIndex}/${tr.batchTotalFiles} files)",
                                    color = Color.White,
                                    fontWeight = FontWeight.SemiBold,
                                    fontSize = 13.sp,
                                )
                                Text(
                                    "${formatAndroidBytes(tr.bytesPerSec)}/s",
                                    color = Color(0xFF7DD3FC),
                                    fontFamily = FontFamily.Monospace,
                                    fontSize = 12.sp,
                                )
                            }
                            Spacer(Modifier.height(6.dp))
                            LinearProgressIndicator(
                                progress = { batchPct },
                                modifier = Modifier.fillMaxWidth(),
                            )
                            Spacer(Modifier.height(4.dp))
                            Text(
                                "${formatAndroidBytes(tr.batchCompletedBytes)} / ${formatAndroidBytes(tr.batchTotalBytes)} (${(batchPct * 100).toInt()}%)",
                                color = Color(0xFFBAE6FD),
                                fontFamily = FontFamily.Monospace,
                                fontSize = 11.sp,
                            )
                            Spacer(Modifier.height(8.dp))
                            Text(
                                "$dirLabel ${tr.relPath} (${formatAndroidBytes(tr.bytesTransferred)} / ${formatAndroidBytes(tr.totalBytes)})",
                                color = Color(0xFFE0F2FE),
                                fontFamily = FontFamily.Monospace,
                                fontSize = 11.sp,
                            )
                        }
                    }
                }

                if (folders.isEmpty()) {
                    Text(
                        "No folders shared with this device yet. Open the KitchenSync Web UI on your server to share a folder.",
                        color = Color(0xFF94A3B8),
                        fontSize = 14.sp,
                    )
                } else {
                    LazyColumn(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                        items(folders, key = { it.folderId }) { f ->
                            val mapping = mappings[f.folderId]
                            val sum = summaries[f.folderId]
                            val folderIssues = (sum?.blocked ?: 0) + (sum?.conflicts ?: 0) + (sum?.errors ?: 0)
                            val isBehind = f.lastSyncedSeq < 0 || f.lastSyncedSeq < f.currentSeq
                            val (stateText, stateColor) = when {
                                mapping == null -> "Not configured — pick a local folder" to Color(0xFFFBBF24)
                                syncing -> "Syncing..." to Color(0xFF38BDF8)
                                folderIssues > 0 -> "$folderIssues issue(s) — check Diagnostics tab" to Color(0xFFFBBF24)
                                f.lastSyncedSeq < 0 -> "Out of sync — never synced yet" to Color(0xFFFBBF24)
                                isBehind -> "Out of sync — behind server (seq ${f.lastSyncedSeq}/${f.currentSeq})" to Color(0xFFFBBF24)
                                else -> "Up to date (seq #${f.currentSeq})" to Color(0xFF34D399)
                            }
                            Card(modifier = Modifier.fillMaxWidth()) {
                                Column(modifier = Modifier.padding(16.dp)) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(f.label, fontWeight = FontWeight.SemiBold, fontSize = 16.sp)
                                        val modeDisplay = when (f.mode) {
                                            "send_only" -> "Device → Server"
                                            "receive_only" -> "Server → Device"
                                            else -> "Send & Receive"
                                        }
                                        AssistChip(onClick = {}, label = { Text(modeDisplay) })
                                    }
                                    Text(
                                        text = stateText,
                                        fontSize = 12.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = stateColor,
                                    )
                                    Spacer(Modifier.height(4.dp))
                                    Text(
                                        text = mapping?.treeUri ?: "No local folder selected (SAF)",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = Color(0xFF94A3B8),
                                    )
                                    sum?.let { s ->
                                        Spacer(Modifier.height(6.dp))
                                        Text(
                                            text = "↓${s.downloaded}  ↑${s.uploaded}  ✕${s.deleted}" +
                                                if (s.blocked + s.conflicts + s.errors > 0) "  ⚠${s.blocked + s.conflicts + s.errors}" else "",
                                            fontSize = 12.sp,
                                            color = if (s.blocked + s.conflicts + s.errors > 0) Color(0xFFFBBF24) else Color(0xFF34D399),
                                        )
                                        if (s.localOnly > 0) {
                                            Text(
                                                text = "${s.localOnly} local-only file${if (s.localOnly > 1) "s" else ""} (not uploaded)",
                                                fontSize = 12.sp,
                                                color = Color(0xFF94A3B8),
                                            )
                                        }
                                    }
                                    Spacer(Modifier.height(10.dp))
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        OutlinedButton(onClick = {
                                            pickingForFolderId = f.folderId
                                            folderPicker.launch(null)
                                        }) {
                                            Text(if (mapping == null) "Pick Local Folder" else "Change Folder")
                                        }
                                        if (mapping != null && f.mode == "receive_only" && (sum?.blocked ?: 0) > 0) {
                                            Button(onClick = {
                                                scope.launch {
                                                    syncing = true
                                                    val reverted = withContext(Dispatchers.IO) {
                                                        manager.syncFolder(activeCreds, f, Uri.parse(mapping.treeUri), revertReceiveOnly = true)
                                                    }
                                                    summaries = summaries + (f.folderId to reverted)
                                                    logs = withContext(Dispatchers.IO) { db.listLogs() }
                                                    syncing = false
                                                }
                                            }) {
                                                Text("Revert Local Changes")
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            } else {
                LazyColumn(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    items(logs, key = { it.id }) { entry ->
                        Card(modifier = Modifier.fillMaxWidth()) {
                            Column(modifier = Modifier.padding(12.dp)) {
                                Text(
                                    "[${entry.level.uppercase()}] ${entry.relPath.ifEmpty { "general" }}",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = when (entry.level) {
                                        "error" -> Color(0xFFF87171)
                                        "warn" -> Color(0xFFFBBF24)
                                        else -> Color(0xFF34D399)
                                    },
                                )
                                Text(entry.message, fontSize = 13.sp)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun PairingScreen(
    client: SyncClient,
    onPaired: (PairedCredentials) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var uriText by remember { mutableStateOf("") }
    var deviceName by remember { mutableStateOf(Build.MODEL ?: "Android") }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }

    fun submitPair(rawUri: String) {
        scope.launch {
            busy = true
            error = null
            try {
                val creds = withContext(Dispatchers.IO) { client.pair(rawUri, deviceName) }
                onPaired(creds)
            } catch (e: Exception) {
                error = e.message ?: "Pairing failed"
            } finally {
                busy = false
            }
        }
    }

    val qrLauncher = rememberLauncherForActivityResult(ScanContract()) { result ->
        val contents = result.contents
        if (!contents.isNullOrBlank()) {
            uriText = contents
            submitPair(contents)
        }
    }

    Scaffold { pad ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(pad)
                .padding(24.dp),
            verticalArrangement = Arrangement.Center,
        ) {
            Text("KitchenSync", fontSize = 28.sp, fontWeight = FontWeight.Bold)
            Spacer(Modifier.height(6.dp))
            Text(
                "Pair with your KitchenSync server by scanning the QR code from the Web UI.",
                color = Color(0xFF94A3B8),
                fontSize = 14.sp,
            )
            Spacer(Modifier.height(24.dp))
            OutlinedTextField(
                value = deviceName,
                onValueChange = { deviceName = it },
                label = { Text("Device Name") },
                modifier = Modifier.fillMaxWidth(),
                singleLine = true,
            )
            Spacer(Modifier.height(12.dp))
            Button(
                onClick = {
                    val opts = ScanOptions().apply {
                        setDesiredBarcodeFormats(ScanOptions.QR_CODE)
                        setPrompt("Scan KitchenSync Pairing QR")
                        setBeepEnabled(false)
                    }
                    qrLauncher.launch(opts)
                },
                enabled = !busy,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text("Scan Pairing QR Code")
            }
            Spacer(Modifier.height(20.dp))
            OutlinedTextField(
                value = uriText,
                onValueChange = { uriText = it },
                label = { Text("Or paste kitchensync://pair?... URI") },
                modifier = Modifier.fillMaxWidth(),
                singleLine = true,
            )
            Spacer(Modifier.height(12.dp))
            OutlinedButton(
                onClick = { submitPair(uriText) },
                enabled = !busy && uriText.isNotBlank(),
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text(if (busy) "Pairing..." else "Pair with URI")
            }
            error?.let {
                Spacer(Modifier.height(12.dp))
                Text(it, color = Color(0xFFF87171), fontSize = 13.sp)
            }
        }
    }
}

private fun formatAndroidBytes(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB")
    var v = bytes.toDouble()
    var idx = 0
    while (v >= 1024.0 && idx < units.lastIndex) {
        v /= 1024.0
        idx++
    }
    return if (idx == 0) "${bytes} B" else String.format("%.1f %s", v, units[idx])
}
