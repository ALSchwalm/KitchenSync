package com.kitchensync.app

import com.kitchensync.app.storage.SafStorageAdapter
import com.kitchensync.app.sync.ActionType
import com.kitchensync.app.sync.FileState
import com.kitchensync.app.sync.FolderMode
import com.kitchensync.app.sync.IgnoreMatcher
import com.kitchensync.app.sync.PairingUri
import com.kitchensync.app.sync.Reconciler
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

class ReconcilerTest {

    @Test
    fun parsePairingUriValid() {
        val parsed = PairingUri.parse("kitchensync://pair?url=https%3A%2F%2Fsync.example.com%2F&token=abc123")
        assertEquals("https://sync.example.com", parsed.serverUrl)
        assertEquals("abc123", parsed.token)
    }

    @Test
    fun ignoreMatcherExcludesSyncthingAndTempFiles() {
        val m = IgnoreMatcher("*.tmp\ncache/**")
        assertTrue(m.matches(".stfolder"))
        assertTrue(m.matches(".stversions/old.txt"))
        assertTrue(m.matches(".kitchensync-tmp-123"))
        assertTrue(m.matches("cache/a/b.bin"))
        assertFalse(m.matches("DCIM/IMG_001.jpg"))
    }

    @Test
    fun reconcileMigrationZeroTransferAndModes() {
        val now = Instant.parse("2026-12-21T20:00:00Z")
        val local = mapOf(
            "same.jpg" to FileState("same.jpg", 100, 1000, "sha-same"),
            "phone_only.jpg" to FileState("phone_only.jpg", 50, 1000, "sha-phone"),
        )
        val remote = mapOf(
            "same.jpg" to FileState("same.jpg", 100, 2000, "sha-same"),
            "server_only.jpg" to FileState("server_only.jpg", 70, 2000, "sha-srv"),
        )

        val acts = Reconciler.reconcile(emptyMap(), local, remote, FolderMode.SEND_RECEIVE, "Pixel 9", now)
            .associateBy { it.relPath }
        assertEquals(ActionType.UPDATE_BASE, acts["same.jpg"]?.type)
        assertEquals(ActionType.UPLOAD, acts["phone_only.jpg"]?.type)
        assertEquals(ActionType.DOWNLOAD, acts["server_only.jpg"]?.type)

        val roActs = Reconciler.reconcile(emptyMap(), local, remote, FolderMode.RECEIVE_ONLY, "Pixel 9", now)
            .associateBy { it.relPath }
        assertEquals(ActionType.LOCAL_ONLY_FILE, roActs["phone_only.jpg"]?.type)
        assertEquals(ActionType.DOWNLOAD, roActs["server_only.jpg"]?.type)
    }

    @Test
    fun sanitizeAndroidFatCharacters() {
        assertEquals(
            "switch/Zelda_ Tears_ of_the_Kingdom_.nsz",
            SafStorageAdapter.sanitizeRelPath("switch/Zelda: Tears? of*the\"Kingdom|.nsz"),
        )
        assertEquals(
            "dir/file_name",
            SafStorageAdapter.sanitizeRelPath("dir/file\tname. "),
        )
    }
}
