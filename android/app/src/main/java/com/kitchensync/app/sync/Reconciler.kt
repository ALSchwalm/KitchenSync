package com.kitchensync.app.sync

import java.time.Instant
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter

data class FileState(
    val relPath: String,
    val size: Long,
    val mtimeMs: Long,
    val sha256: String,
    val deleted: Boolean = false,
) {
    fun exists(): Boolean = !deleted
}

enum class FolderMode {
    SEND_RECEIVE,
    SEND_ONLY,
    RECEIVE_ONLY;

    companion object {
        fun fromWire(value: String): FolderMode = when (value) {
            "send_only" -> SEND_ONLY
            "receive_only" -> RECEIVE_ONLY
            else -> SEND_RECEIVE
        }
    }
}

enum class ActionType {
    UPDATE_BASE,
    DOWNLOAD,
    DELETE_LOCAL,
    UPLOAD,
    DELETE_REMOTE,
    CONFLICT,
    LOCAL_CHANGE_BLOCKED,
    LOCAL_ONLY_FILE,
    REMOTE_DIVERGED_IGNORED,
}

data class SyncAction(
    val relPath: String,
    val type: ActionType,
    val reason: String,
    val base: FileState?,
    val local: FileState?,
    val remote: FileState?,
    val conflictName: String? = null,
)

class IgnoreMatcher(rawPatterns: String) {
    private val patterns: List<String>

    init {
        val list = mutableListOf(
            ".kitchensync-tmp-*",
            ".stfolder",
            ".stversions",
            ".stversions/**",
            ".stignore",
            ".DS_Store",
            "Thumbs.db",
        )
        rawPatterns.lineSequence()
            .map { it.trim() }
            .filter { it.isNotEmpty() && !it.startsWith("#") }
            .forEach { list.add(it.removePrefix("/")) }
        patterns = list
    }

    fun matches(relPath: String): Boolean {
        val clean = relPath.replace('\\', '/').trimStart('/')
        if (clean.isEmpty()) return false
        val segments = clean.split('/')
        for (rawPat in patterns) {
            val pat = rawPat.trimEnd('/')
            if (pat.isEmpty()) continue
            if (pat.endsWith("/**")) {
                val prefix = pat.removeSuffix("/**")
                if (clean == prefix || clean.startsWith("$prefix/")) return true
                continue
            }
            if ('/' in pat) {
                if (globMatch(pat, clean)) return true
            } else {
                if (segments.any { globMatch(pat, it) }) return true
            }
        }
        return false
    }

    private fun globMatch(pattern: String, text: String): Boolean {
        val regex = buildString {
            append('^')
            for (ch in pattern) {
                when (ch) {
                    '*' -> append(".*")
                    '?' -> append('.')
                    '.', '+', '(', ')', '[', ']', '{', '}', '^', '$', '|', '\\' -> append('\\').append(ch)
                    else -> append(ch)
                }
            }
            append('$')
        }
        return Regex(regex).matches(text)
    }
}

object Reconciler {
    private val conflictFormatter = DateTimeFormatter.ofPattern("yyyyMMdd-HHmmss").withZone(ZoneOffset.UTC)

    private fun statesEqual(a: FileState?, b: FileState?): Boolean {
        val aExists = a != null && a.exists()
        val bExists = b != null && b.exists()
        if (!aExists && !bExists) return true
        if (aExists != bExists) return false
        return a!!.sha256 == b!!.sha256 && a.size == b.size
    }

    fun reconcile(
        base: Map<String, FileState>,
        local: Map<String, FileState>,
        remote: Map<String, FileState>,
        mode: FolderMode,
        deviceLabel: String,
        now: Instant = Instant.now(),
    ): List<SyncAction> {
        val allPaths = (base.keys + local.keys + remote.keys).sorted()
        val actions = mutableListOf<SyncAction>()

        for (p in allPaths) {
            val b = base[p]
            val l = local[p]
            val r = remote[p]

            if (statesEqual(l, r)) {
                if (!statesEqual(b, l)) {
                    actions.add(
                        SyncAction(
                            relPath = p,
                            type = ActionType.UPDATE_BASE,
                            reason = "local and remote already match; recording base snapshot",
                            base = b,
                            local = l,
                            remote = r,
                        )
                    )
                }
                continue
            }

            val localUnchanged = statesEqual(l, b)
            val remoteUnchanged = statesEqual(r, b)

            if (localUnchanged && !remoteUnchanged) {
                if (mode == FolderMode.SEND_ONLY) {
                    actions.add(
                        SyncAction(p, ActionType.REMOTE_DIVERGED_IGNORED, "server changed, but folder is Send Only", b, l, r)
                    )
                } else if (r != null && r.exists()) {
                    actions.add(SyncAction(p, ActionType.DOWNLOAD, "updated on server", b, l, r))
                } else {
                    actions.add(SyncAction(p, ActionType.DELETE_LOCAL, "deleted on server", b, l, r))
                }
                continue
            }

            if (remoteUnchanged && !localUnchanged) {
                if (mode == FolderMode.RECEIVE_ONLY) {
                    if ((r == null || !r.exists()) && l != null && l.exists()) {
                        actions.add(
                            SyncAction(p, ActionType.LOCAL_ONLY_FILE, "local-only file (not uploaded in Server → Device mode)", b, l, r)
                        )
                        continue
                    }
                    val reason = when {
                        l == null || !l.exists() -> "local file deleted in Receive Only folder"
                        else -> "local file modified in Receive Only folder"
                    }
                    actions.add(SyncAction(p, ActionType.LOCAL_CHANGE_BLOCKED, reason, b, l, r))
                } else if (l != null && l.exists()) {
                    actions.add(SyncAction(p, ActionType.UPLOAD, "modified locally", b, l, r))
                } else {
                    actions.add(SyncAction(p, ActionType.DELETE_REMOTE, "deleted locally", b, l, r))
                }
                continue
            }

            // Both changed independently
            when (mode) {
                FolderMode.RECEIVE_ONLY -> actions.add(
                    SyncAction(
                        p,
                        ActionType.LOCAL_CHANGE_BLOCKED,
                        "both local and server changed in Receive Only folder; revert local changes to accept server version",
                        b, l, r,
                    )
                )
                FolderMode.SEND_ONLY -> if (l != null && l.exists()) {
                    actions.add(SyncAction(p, ActionType.UPLOAD, "local version overrides server in Send Only folder", b, l, r))
                } else {
                    actions.add(SyncAction(p, ActionType.DELETE_REMOTE, "local deletion overrides server in Send Only folder", b, l, r))
                }
                FolderMode.SEND_RECEIVE -> {
                    val lExists = l != null && l.exists()
                    val rExists = r != null && r.exists()
                    when {
                        lExists && rExists -> actions.add(
                            SyncAction(
                                p,
                                ActionType.CONFLICT,
                                "modified on both device and server since last sync",
                                b, l, r,
                                conflictName = buildConflictPath(p, deviceLabel, now),
                            )
                        )
                        lExists -> actions.add(SyncAction(p, ActionType.UPLOAD, "modified locally while deleted on server", b, l, r))
                        rExists -> actions.add(SyncAction(p, ActionType.DOWNLOAD, "deleted locally while modified on server", b, l, r))
                    }
                }
            }
        }
        return actions
    }

    fun buildConflictPath(relPath: String, deviceLabel: String, now: Instant): String {
        val slash = relPath.lastIndexOf('/')
        val dir = if (slash >= 0) relPath.substring(0, slash) else ""
        val base = if (slash >= 0) relPath.substring(slash + 1) else relPath
        val dot = base.lastIndexOf('.')
        val stem = if (dot > 0) base.substring(0, dot) else base
        val ext = if (dot > 0) base.substring(dot) else ""

        val safeDev = deviceLabel.lowercase()
            .map { if (it in 'a'..'z' || it in '0'..'9' || it == '-') it else if (it == ' ' || it == '_') '-' else '\u0000' }
            .filter { it != '\u0000' }
            .joinToString("")
            .take(16)
            .trim('-')
            .ifEmpty { "device" }
        val stamp = conflictFormatter.format(now)
        val name = "$stem.sync-conflict-$stamp-$safeDev$ext"
        return if (dir.isEmpty()) name else "$dir/$name"
    }
}
