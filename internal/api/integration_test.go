package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kitchensync/internal/api"
	"kitchensync/internal/auth"
	"kitchensync/internal/client"
	"kitchensync/internal/db"
	"kitchensync/internal/syncengine"
)

func setupTestServer(t *testing.T) (*db.Store, *syncengine.Manager, *api.Hub, *httptest.Server) {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	hub := api.NewHub(store, nil)
	mgr := syncengine.NewManager(store, func(folderID string, seq int64) {
		hub.NotifyFolderUpdated(context.Background(), folderID, seq, "")
	})
	t.Cleanup(func() { mgr.StopAll() })

	mux := http.NewServeMux()
	h := api.NewSyncHandler(store, hub, t.TempDir(), nil)
	h.RegisterRoutes(mux)

	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return store, mgr, hub, ts
}

func pairTestClient(t *testing.T, store *db.Store, serverURL, name string) *client.Client {
	t.Helper()
	rawTok, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePairingToken(context.Background(), auth.HashToken(rawTok), name, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	uri := auth.BuildPairingURI(serverURL, rawTok)
	c, err := client.Pair(context.Background(), nil, uri, name)
	if err != nil {
		t.Fatalf("pair %s: %v", name, err)
	}
	// Re-using the same pairing token must fail.
	if _, err := client.Pair(context.Background(), nil, uri, name+"-dup"); err == nil {
		t.Fatal("expected single-use pairing token reuse to fail")
	}
	return c
}

func TestEndToEndSyncModesAndSecurity(t *testing.T) {
	ctx := context.Background()
	store, mgr, hub, ts := setupTestServer(t)

	serverDir := t.TempDir()
	folder, err := store.CreateFolder(ctx, "Docs", serverDir, "")
	if err != nil {
		t.Fatal(err)
	}

	// Pre-populate a file on the server (simulating an existing folder).
	if err := os.WriteFile(filepath.Join(serverDir, "welcome.txt"), []byte("hello from server"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ScanFolder(ctx, folder.ID); err != nil {
		t.Fatal(err)
	}

	// Pair two devices: Phone (send_receive) and Reader (receive_only).
	phone := pairTestClient(t, store, ts.URL, "Pixel")
	reader := pairTestClient(t, store, ts.URL, "Tablet")

	if err := store.SetDeviceFolder(ctx, phone.Config.DeviceID, folder.ID, db.ModeSendReceive, false); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeviceFolder(ctx, reader.Config.DeviceID, folder.ID, db.ModeReceiveOnly, false); err != nil {
		t.Fatal(err)
	}

	phoneDir := t.TempDir()
	readerDir := t.TempDir()

	// Pre-populate identical file on phoneDir to verify zero-transfer migration!
	if err := os.WriteFile(filepath.Join(phoneDir, "welcome.txt"), []byte("hello from server"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Also add a new file on phoneDir.
	if err := os.WriteFile(filepath.Join(phoneDir, "note.md"), []byte("phone note"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Phone syncs: welcome.txt matches (0 download), note.md uploads.
	pFolders, err := phone.ListFolders(ctx)
	if err != nil || len(pFolders) != 1 {
		t.Fatalf("phone ListFolders: %v (%d)", err, len(pFolders))
	}
	sum, err := phone.SyncFolder(ctx, pFolders[0], phoneDir)
	if err != nil {
		t.Fatalf("phone sync: %v", err)
	}
	if sum.Downloaded != 0 || sum.Uploaded != 1 {
		t.Fatalf("expected 0 downloaded (migration dedup) and 1 uploaded, got %+v", sum)
	}

	// 2. Reader (receive_only) syncs: downloads both welcome.txt and note.md.
	rFolders, err := reader.ListFolders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sum, err = reader.SyncFolder(ctx, rFolders[0], readerDir)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Downloaded != 2 || sum.Uploaded != 0 {
		t.Fatalf("expected 2 downloaded on reader, got %+v", sum)
	}

	// 3. Reader edits a file locally -> must be flagged blocked, NOT uploaded!
	if err := os.WriteFile(filepath.Join(readerDir, "note.md"), []byte("rogue edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err = reader.SyncFolder(ctx, rFolders[0], readerDir)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Blocked != 1 || sum.Uploaded != 0 {
		t.Fatalf("expected 1 blocked local change on receive_only, got %+v", sum)
	}
	// Verify server recorded the diagnostic issue!
	statuses, err := store.ListDeviceFileStatuses(ctx, folder.ID)
	if err != nil || len(statuses) != 1 || statuses[0].State != "local_change_blocked" {
		t.Fatalf("expected server to record local_change_blocked status, got %+v (err=%v)", statuses, err)
	}
	// Verify server also enforces receive_only at HTTP layer if a malicious client tries PUT.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, ts.URL+"/api/v1/sync/folders/"+folder.ID+"/files?path=note.md", bytes.NewReader([]byte("hack")))
	req.Header.Set("Authorization", "Bearer "+reader.Config.DeviceToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for receive_only upload, got %d", resp.StatusCode)
	}

	// 4. Test chunked resumable upload (> 4 MiB).
	bigData := bytes.Repeat([]byte("KITCHENSYNC!"), 400*1024) // ~4.8 MiB
	if err := os.WriteFile(filepath.Join(phoneDir, "big.bin"), bigData, 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err = phone.SyncFolder(ctx, pFolders[0], phoneDir)
	if err != nil || sum.Uploaded != 1 {
		t.Fatalf("chunked upload failed: sum=%+v err=%v", sum, err)
	}
	gotBig, err := os.ReadFile(filepath.Join(serverDir, "big.bin"))
	if err != nil || !bytes.Equal(gotBig, bigData) {
		t.Fatalf("server big.bin mismatch: err=%v len=%d", err, len(gotBig))
	}

	// 5. Test conflict handling (both server and phone edit note.md).
	if err := os.WriteFile(filepath.Join(serverDir, "note.md"), []byte("server version"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ScanFolder(ctx, folder.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(phoneDir, "note.md"), []byte("phone version"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err = phone.SyncFolder(ctx, pFolders[0], phoneDir)
	if err != nil || sum.Conflicts != 1 {
		t.Fatalf("expected 1 conflict, got sum=%+v err=%v", sum, err)
	}
	// Phone's note.md should now have the server version, and a .sync-conflict file should exist on both phone and server.
	gotNote, _ := os.ReadFile(filepath.Join(phoneDir, "note.md"))
	if string(gotNote) != "server version" {
		t.Fatalf("expected server version in note.md, got %q", string(gotNote))
	}

	// 6. Test device revocation immediately blocks further API calls.
	if err := store.RevokeDevice(ctx, phone.Config.DeviceID); err != nil {
		t.Fatal(err)
	}
	hub.DisconnectDevice(phone.Config.DeviceID, "revoked")
	if _, err := phone.ListFolders(ctx); err == nil {
		t.Fatal("expected revoked device to be rejected with 401")
	}
}

func TestResumableDownloadAndUpload(t *testing.T) {
	ctx := context.Background()
	store, mgr, _, ts := setupTestServer(t)

	serverDir := t.TempDir()
	folder, err := store.CreateFolder(ctx, "Media", serverDir, "")
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), 1024) // 16 KiB
	if err := os.WriteFile(filepath.Join(serverDir, "movie.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ScanFolder(ctx, folder.ID); err != nil {
		t.Fatal(err)
	}

	dev := pairTestClient(t, store, ts.URL, "Fold")
	if err := store.SetDeviceFolder(ctx, dev.Config.DeviceID, folder.ID, db.ModeSendReceive, false); err != nil {
		t.Fatal(err)
	}

	// 1. Verify Range download resume returns 206 with exact tail bytes.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/sync/folders/"+folder.ID+"/files?path=movie.bin", nil)
	req.Header.Set("Authorization", "Bearer "+dev.Config.DeviceToken)
	req.Header.Set("Range", "bytes=8192-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	var tail bytes.Buffer
	_, _ = tail.ReadFrom(resp.Body)
	if !bytes.Equal(tail.Bytes(), payload[8192:]) {
		t.Fatalf("resumed download tail mismatch: got %d bytes", tail.Len())
	}

	// 2. Verify chunked upload resume returns the same upload_id and offset.
	initBody := []byte(`{"rel_path":"up.bin","size":10,"mtime_ns":0,"expected_sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08","expected_base_sha256":"NONE"}`)
	initReq1, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/sync/folders/"+folder.ID+"/uploads", bytes.NewReader(initBody))
	initReq1.Header.Set("Authorization", "Bearer "+dev.Config.DeviceToken)
	initResp1, err := http.DefaultClient.Do(initReq1)
	if err != nil || initResp1.StatusCode != http.StatusOK {
		t.Fatalf("init upload 1 failed: err=%v resp=%v", err, initResp1)
	}
	var sess1 struct {
		UploadID string `json:"upload_id"`
		Offset   int64  `json:"offset"`
	}
	_ = json.NewDecoder(initResp1.Body).Decode(&sess1)
	initResp1.Body.Close()

	patchReq, _ := http.NewRequestWithContext(ctx, http.MethodPatch, ts.URL+"/api/v1/sync/folders/"+folder.ID+"/uploads/"+sess1.UploadID, bytes.NewReader([]byte("te")))
	patchReq.Header.Set("Authorization", "Bearer "+dev.Config.DeviceToken)
	patchReq.Header.Set("X-Upload-Offset", "0")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch failed: err=%v resp=%v", err, patchResp)
	}
	patchResp.Body.Close()

	// Re-initiate for the same file + sha256 -> must resume at offset 2!
	initReq2, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/sync/folders/"+folder.ID+"/uploads", bytes.NewReader(initBody))
	initReq2.Header.Set("Authorization", "Bearer "+dev.Config.DeviceToken)
	initResp2, err := http.DefaultClient.Do(initReq2)
	if err != nil || initResp2.StatusCode != http.StatusOK {
		t.Fatalf("init upload 2 failed: err=%v resp=%v", err, initResp2)
	}
	var sess2 struct {
		UploadID string `json:"upload_id"`
		Offset   int64  `json:"offset"`
	}
	_ = json.NewDecoder(initResp2.Body).Decode(&sess2)
	initResp2.Body.Close()
	if sess2.UploadID != sess1.UploadID || sess2.Offset != 2 {
		t.Fatalf("expected resumed session %s at offset 2, got %+v", sess1.UploadID, sess2)
	}
}
