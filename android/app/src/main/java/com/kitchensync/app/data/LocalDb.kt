package com.kitchensync.app.data

import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import com.kitchensync.app.sync.FileState

data class FolderMapping(
    val folderId: String,
    val treeUri: String,
    val paused: Boolean = false,
)

data class LocalLogEntry(
    val id: Long,
    val timestampMs: Long,
    val level: String,
    val folderId: String,
    val relPath: String,
    val message: String,
)

class LocalDb(context: Context) : SQLiteOpenHelper(context, "kitchensync_local.db", null, 1) {
    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL(
            """
            CREATE TABLE folder_mappings (
                folder_id TEXT PRIMARY KEY,
                tree_uri TEXT NOT NULL,
                paused INTEGER NOT NULL DEFAULT 0
            )
            """.trimIndent()
        )
        db.execSQL(
            """
            CREATE TABLE base_files (
                folder_id TEXT NOT NULL,
                rel_path TEXT NOT NULL,
                size INTEGER NOT NULL,
                local_mtime_ms INTEGER NOT NULL,
                sha256 TEXT NOT NULL,
                deleted INTEGER NOT NULL DEFAULT 0,
                PRIMARY KEY (folder_id, rel_path)
            )
            """.trimIndent()
        )
        db.execSQL(
            """
            CREATE TABLE local_logs (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                timestamp_ms INTEGER NOT NULL,
                level TEXT NOT NULL,
                folder_id TEXT NOT NULL DEFAULT '',
                rel_path TEXT NOT NULL DEFAULT '',
                message TEXT NOT NULL
            )
            """.trimIndent()
        )
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) = Unit

    fun getFolderMappings(): Map<String, FolderMapping> {
        val out = mutableMapOf<String, FolderMapping>()
        readableDatabase.rawQuery("SELECT folder_id, tree_uri, paused FROM folder_mappings", null).use { c ->
            while (c.moveToNext()) {
                val m = FolderMapping(c.getString(0), c.getString(1), c.getInt(2) != 0)
                out[m.folderId] = m
            }
        }
        return out
    }

    fun setFolderMapping(folderId: String, treeUri: String, paused: Boolean = false) {
        val cv = ContentValues().apply {
            put("folder_id", folderId)
            put("tree_uri", treeUri)
            put("paused", if (paused) 1 else 0)
        }
        writableDatabase.insertWithOnConflict("folder_mappings", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
    }

    fun getBaseFiles(folderId: String): MutableMap<String, FileState> {
        val out = mutableMapOf<String, FileState>()
        readableDatabase.rawQuery(
            "SELECT rel_path, size, local_mtime_ms, sha256, deleted FROM base_files WHERE folder_id = ?",
            arrayOf(folderId),
        ).use { c ->
            while (c.moveToNext()) {
                val rel = c.getString(0)
                out[rel] = FileState(
                    relPath = rel,
                    size = c.getLong(1),
                    mtimeMs = c.getLong(2),
                    sha256 = c.getString(3),
                    deleted = c.getInt(4) != 0,
                )
            }
        }
        return out
    }

    fun upsertBaseFile(folderId: String, state: FileState) {
        val cv = ContentValues().apply {
            put("folder_id", folderId)
            put("rel_path", state.relPath)
            put("size", state.size)
            put("local_mtime_ms", state.mtimeMs)
            put("sha256", state.sha256)
            put("deleted", if (state.deleted) 1 else 0)
        }
        writableDatabase.insertWithOnConflict("base_files", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
    }

    fun deleteBaseFile(folderId: String, relPath: String) {
        writableDatabase.delete("base_files", "folder_id = ? AND rel_path = ?", arrayOf(folderId, relPath))
    }

    fun addLog(level: String, folderId: String, relPath: String, message: String) {
        val cv = ContentValues().apply {
            put("timestamp_ms", System.currentTimeMillis())
            put("level", level)
            put("folder_id", folderId)
            put("rel_path", relPath)
            put("message", message)
        }
        writableDatabase.insert("local_logs", null, cv)
        // Keep the latest 500 log lines to bound storage.
        writableDatabase.execSQL(
            "DELETE FROM local_logs WHERE id NOT IN (SELECT id FROM local_logs ORDER BY id DESC LIMIT 500)"
        )
    }

    fun listLogs(limit: Int = 100): List<LocalLogEntry> {
        val out = mutableListOf<LocalLogEntry>()
        readableDatabase.rawQuery(
            "SELECT id, timestamp_ms, level, folder_id, rel_path, message FROM local_logs ORDER BY id DESC LIMIT ?",
            arrayOf(limit.toString()),
        ).use { c ->
            while (c.moveToNext()) {
                out.add(
                    LocalLogEntry(
                        id = c.getLong(0),
                        timestampMs = c.getLong(1),
                        level = c.getString(2),
                        folderId = c.getString(3),
                        relPath = c.getString(4),
                        message = c.getString(5),
                    )
                )
            }
        }
        return out
    }
}
