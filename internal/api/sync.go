package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"kitchensync/internal/auth"
	"kitchensync/internal/db"
	"kitchensync/internal/syncengine"
)

type SyncHandler struct {
	store           *db.Store
	hub             *Hub
	uploads         *uploadManager
	Transfers       *TransferTracker
	onEvent         func(ev db.Event)
	OnStatusUpdated func(deviceID, folderID string)
	pairLimiter     *rateLimiter
}

func NewSyncHandler(store *db.Store, hub *Hub, tempDir string, onEvent func(ev db.Event)) *SyncHandler {
	return &SyncHandler{
		store:       store,
		hub:         hub,
		uploads:     newUploadManager(tempDir),
		Transfers:   NewTransferTracker(nil),
		onEvent:     onEvent,
		pairLimiter: newRateLimiter(15, time.Minute),
	}
}

func (s *SyncHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/pair", s.handlePair)
	mux.HandleFunc("GET /api/v1/sync/folders", s.withDeviceAuth(s.handleListFolders))
	mux.HandleFunc("GET /api/v1/sync/folders/{id}/manifest", s.withDeviceAuth(s.handleManifest))
	mux.HandleFunc("GET /api/v1/sync/folders/{id}/files", s.withDeviceAuth(s.handleDownloadFile))
	mux.HandleFunc("PUT /api/v1/sync/folders/{id}/files", s.withDeviceAuth(s.handleUploadFile))
	mux.HandleFunc("DELETE /api/v1/sync/folders/{id}/files", s.withDeviceAuth(s.handleDeleteFile))
	mux.HandleFunc("POST /api/v1/sync/folders/{id}/uploads", s.withDeviceAuth(s.handleCreateUpload))
	mux.HandleFunc("PATCH /api/v1/sync/folders/{id}/uploads/{upload_id}", s.withDeviceAuth(s.handlePatchUpload))
	mux.HandleFunc("POST /api/v1/sync/folders/{id}/uploads/{upload_id}/commit", s.withDeviceAuth(s.handleCommitUpload))
	mux.HandleFunc("POST /api/v1/sync/folders/{id}/status", s.withDeviceAuth(s.handleReportStatus))
	mux.HandleFunc("GET /api/v1/sync/events", s.withDeviceAuth(s.handleWS))
}

func (s *SyncHandler) logEvent(ctx context.Context, level, deviceID, folderID, relPath, msg string) {
	ev, err := s.store.AddEvent(ctx, level, deviceID, folderID, relPath, msg)
	if err == nil && s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *SyncHandler) handlePair(w http.ResponseWriter, r *http.Request) {
	clientIP := extractClientIP(r)
	if !s.pairLimiter.Allow(clientIP) {
		writeJSONError(w, http.StatusTooManyRequests, "too many pairing attempts; try again later")
		return
	}

	var req struct {
		Token      string `json:"token"`
		DeviceName string `json:"device_name"`
		AppVersion string `json:"app_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if req.Token == "" {
		writeJSONError(w, http.StatusBadRequest, "token is required")
		return
	}

	deviceToken, err := auth.GenerateToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate device token")
		return
	}

	dev, err := s.store.ConsumePairingTokenAndCreateDevice(
		r.Context(),
		auth.HashToken(req.Token),
		strings.TrimSpace(req.DeviceName),
		auth.HashToken(deviceToken),
		clientIP,
		strings.TrimSpace(req.AppVersion),
	)
	if errors.Is(err, db.ErrTokenInvalid) {
		s.logEvent(r.Context(), "warn", "", "", "", fmt.Sprintf("Rejected invalid/expired pairing attempt from %s", clientIP))
		writeJSONError(w, http.StatusUnauthorized, "pairing token is invalid, expired, or already used")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "pairing failed")
		return
	}

	s.logEvent(r.Context(), "info", dev.ID, "", "", fmt.Sprintf("Device %q paired from %s", dev.Name, clientIP))
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":    dev.ID,
		"device_name":  dev.Name,
		"device_token": deviceToken,
	})
}

type authedHandler func(w http.ResponseWriter, r *http.Request, dev db.Device)

func (s *SyncHandler) withDeviceAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hdr := r.Header.Get("Authorization")
		if !strings.HasPrefix(hdr, "Bearer ") {
			writeJSONError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		rawTok := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
		if rawTok == "" {
			writeJSONError(w, http.StatusUnauthorized, "empty bearer token")
			return
		}
		dev, err := s.store.GetDeviceByTokenHash(r.Context(), auth.HashToken(rawTok))
		if err != nil || dev.Status != db.DeviceStatusActive {
			writeJSONError(w, http.StatusUnauthorized, "device token invalid or revoked")
			return
		}
		_ = s.store.UpdateDeviceSeen(r.Context(), dev.ID, extractClientIP(r), r.Header.Get("X-App-Version"))
		next(w, r, dev)
	}
}

func (s *SyncHandler) handleWS(w http.ResponseWriter, r *http.Request, dev db.Device) {
	s.hub.ServeWS(w, r, dev)
}

func (s *SyncHandler) handleListFolders(w http.ResponseWriter, r *http.Request, dev db.Device) {
	links, err := s.store.ListFoldersForDevice(r.Context(), dev.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type folderResp struct {
		FolderID       string `json:"folder_id"`
		Label          string `json:"label"`
		Mode           string `json:"mode"`
		Paused         bool   `json:"paused"`
		CurrentSeq     int64  `json:"current_seq"`
		LastSyncedSeq  int64  `json:"last_synced_seq"`
		IgnorePatterns string `json:"ignore_patterns"`
	}
	out := make([]folderResp, 0, len(links))
	for _, l := range links {
		f, err := s.store.GetFolder(r.Context(), l.FolderID)
		if err != nil {
			continue
		}
		out = append(out, folderResp{
			FolderID:       l.FolderID,
			Label:          f.Label,
			Mode:           l.Mode,
			Paused:         l.Paused || f.Paused,
			CurrentSeq:     f.CurrentSeq,
			LastSyncedSeq:  l.LastSyncedSeq,
			IgnorePatterns: f.IgnorePatterns,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": out})
}

func (s *SyncHandler) handleManifest(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	if _, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID); err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	var sinceSeq int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		sinceSeq, _ = strconv.ParseInt(raw, 10, 64)
	}
	entries, curSeq, err := s.store.ListFileEntries(r.Context(), folderID, sinceSeq)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []db.FileEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"folder_id":   folderID,
		"current_seq": curSeq,
		"entries":     entries,
	})
}

func (s *SyncHandler) handleDownloadFile(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	link, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	relPath, err := syncengine.CleanRelPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	entry, err := s.store.GetFileEntry(r.Context(), folderID, relPath)
	if errors.Is(err, db.ErrNotFound) || entry.Deleted {
		writeJSONError(w, http.StatusNotFound, "file not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	fullPath, err := syncengine.SafeJoin(link.FolderPath, relPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	f, err := os.Open(fullPath)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "file missing on server disk")
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("X-Accel-Buffering", "no") // Stream directly through Nginx so server progress/speed matches client pace
	w.Header().Set("X-File-SHA256", entry.SHA256)
	w.Header().Set("X-File-Mtime-Ns", strconv.FormatInt(entry.MtimeNs, 10))
	w.Header().Set("X-File-Size", strconv.FormatInt(info.Size(), 10))

	if s.Transfers != nil {
		tid := s.Transfers.Start(dev.ID, dev.Name, folderID, relPath, "download", info.Size(), parseBatchHeaders(r))
		if rangeHdr := r.Header.Get("Range"); strings.HasPrefix(rangeHdr, "bytes=") {
			spec := strings.TrimPrefix(rangeHdr, "bytes=")
			if startStr, _, ok := strings.Cut(spec, "-"); ok {
				if startOffset, err := strconv.ParseInt(startStr, 10, 64); err == nil && startOffset > 0 && startOffset < info.Size() {
					s.Transfers.SetInitialOffset(tid, startOffset)
				}
			}
		}
		defer s.Transfers.Finish(tid)
		cw := &countingResponseWriter{ResponseWriter: w, tracker: s.Transfers, id: tid}
		http.ServeContent(cw, r, filepath.Base(fullPath), info.ModTime(), f)
		return
	}
	http.ServeContent(w, r, filepath.Base(fullPath), info.ModTime(), f)
}

func (s *SyncHandler) handleUploadFile(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	link, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	if link.Mode == db.ModeReceiveOnly {
		s.logEvent(r.Context(), "warn", dev.ID, folderID, r.URL.Query().Get("path"),
			fmt.Sprintf("Blocked upload from %q: folder is Receive Only", dev.Name))
		writeJSONError(w, http.StatusForbidden, "uploads are not allowed in receive_only mode")
		return
	}
	relPath, err := syncengine.CleanRelPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	expectedBase := r.Header.Get("X-Expected-Base-SHA256")
	if err := s.checkOptimisticBase(r.Context(), folderID, relPath, expectedBase, link.Mode); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}

	expectedSHA := r.Header.Get("X-File-SHA256")
	mtimeNs, _ := strconv.ParseInt(r.Header.Get("X-File-Mtime-Ns"), 10, 64)
	fullPath, err := syncengine.SafeJoin(link.FolderPath, relPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	var bodyReader = r.Body
	if s.Transfers != nil {
		tid := s.Transfers.Start(dev.ID, dev.Name, folderID, relPath, "upload", r.ContentLength, parseBatchHeaders(r))
		defer s.Transfers.Finish(tid)
		bodyReader = io.NopCloser(&countingReader{r: r.Body, tracker: s.Transfers, id: tid})
	}
	sha, size, err := syncengine.AtomicWrite(fullPath, bodyReader, expectedSHA, mtimeNs)
	if err != nil {
		s.logEvent(r.Context(), "error", dev.ID, folderID, relPath, fmt.Sprintf("Upload failed from %q: %v", dev.Name, err))
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if mtimeNs == 0 {
		if info, err := os.Stat(fullPath); err == nil {
			mtimeNs = info.ModTime().UnixNano()
		}
	}

	seq, err := s.store.UpsertFileEntry(r.Context(), db.FileEntry{
		FolderID:        folderID,
		RelPath:         relPath,
		Size:            size,
		MtimeNs:         mtimeNs,
		SHA256:          sha,
		Deleted:         false,
		UpdatedByDevice: dev.ID,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.logEvent(r.Context(), "info", dev.ID, folderID, relPath, fmt.Sprintf("Uploaded %s (%d bytes) from %q", relPath, size, dev.Name))
	s.hub.NotifyFolderUpdated(r.Context(), folderID, seq, dev.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"rel_path": relPath,
		"size":     size,
		"sha256":   sha,
		"seq":      seq,
	})
}

func (s *SyncHandler) handleCreateUpload(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	link, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	if link.Mode == db.ModeReceiveOnly {
		writeJSONError(w, http.StatusForbidden, "uploads are not allowed in receive_only mode")
		return
	}

	var req struct {
		RelPath            string `json:"rel_path"`
		Size               int64  `json:"size"`
		MtimeNs            int64  `json:"mtime_ns"`
		ExpectedSHA256     string `json:"expected_sha256"`
		ExpectedBaseSHA256 string `json:"expected_base_sha256"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	relPath, err := syncengine.CleanRelPath(req.RelPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkOptimisticBase(r.Context(), folderID, relPath, req.ExpectedBaseSHA256, link.Mode); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}

	sess, err := s.uploads.Create(dev.ID, folderID, relPath, req.Size, req.MtimeNs, req.ExpectedSHA256, req.ExpectedBaseSHA256)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"upload_id": sess.ID,
		"offset":    sess.Offset,
	})
}

func (s *SyncHandler) handlePatchUpload(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	uploadID := r.PathValue("upload_id")
	offset, err := strconv.ParseInt(r.Header.Get("X-Upload-Offset"), 10, 64)
	if err != nil || offset < 0 {
		writeJSONError(w, http.StatusBadRequest, "valid X-Upload-Offset header is required")
		return
	}

	var bodyReader = r.Body
	if s.Transfers != nil {
		tid := s.Transfers.Start(dev.ID, dev.Name, folderID, uploadID, "upload", r.ContentLength, parseBatchHeaders(r))
		defer s.Transfers.Finish(tid)
		bodyReader = io.NopCloser(&countingReader{r: r.Body, tracker: s.Transfers, id: tid})
	}
	newOffset, err := s.uploads.Append(dev.ID, folderID, uploadID, offset, bodyReader)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "offset": newOffset})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"upload_id": uploadID,
		"offset":    newOffset,
	})
}

func (s *SyncHandler) handleCommitUpload(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	uploadID := r.PathValue("upload_id")
	link, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	if link.Mode == db.ModeReceiveOnly {
		writeJSONError(w, http.StatusForbidden, "uploads are not allowed in receive_only mode")
		return
	}

	sess, err := s.uploads.Take(dev.ID, folderID, uploadID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	defer os.Remove(sess.TempPath)

	if err := s.checkOptimisticBase(r.Context(), folderID, sess.RelPath, sess.ExpectedBaseSHA256, link.Mode); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}

	sha, size, err := verifyAndHashTempFile(sess.TempPath, sess.ExpectedSHA256)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	fullPath, err := syncengine.SafeJoin(link.FolderPath, sess.RelPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	f, err := os.Open(sess.TempPath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()

	if _, _, err := syncengine.AtomicWrite(fullPath, f, sha, sess.MtimeNs); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mtimeNs := sess.MtimeNs
	if mtimeNs == 0 {
		if info, err := os.Stat(fullPath); err == nil {
			mtimeNs = info.ModTime().UnixNano()
		}
	}

	seq, err := s.store.UpsertFileEntry(r.Context(), db.FileEntry{
		FolderID:        folderID,
		RelPath:         sess.RelPath,
		Size:            size,
		MtimeNs:         mtimeNs,
		SHA256:          sha,
		Deleted:         false,
		UpdatedByDevice: dev.ID,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.logEvent(r.Context(), "info", dev.ID, folderID, sess.RelPath, fmt.Sprintf("Committed chunked upload %s (%d bytes) from %q", sess.RelPath, size, dev.Name))
	s.hub.NotifyFolderUpdated(r.Context(), folderID, seq, dev.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"rel_path": sess.RelPath,
		"size":     size,
		"sha256":   sha,
		"seq":      seq,
	})
}

func (s *SyncHandler) handleDeleteFile(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	link, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}
	if link.Mode == db.ModeReceiveOnly {
		s.logEvent(r.Context(), "warn", dev.ID, folderID, r.URL.Query().Get("path"),
			fmt.Sprintf("Blocked delete from %q: folder is Receive Only", dev.Name))
		writeJSONError(w, http.StatusForbidden, "deletes are not allowed in receive_only mode")
		return
	}
	relPath, err := syncengine.CleanRelPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	expectedBase := r.Header.Get("X-Expected-Base-SHA256")
	if err := s.checkOptimisticBase(r.Context(), folderID, relPath, expectedBase, link.Mode); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}

	fullPath, err := syncengine.SafeJoin(link.FolderPath, relPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	seq, err := s.store.UpsertFileEntry(r.Context(), db.FileEntry{
		FolderID:        folderID,
		RelPath:         relPath,
		Size:            0,
		MtimeNs:         0,
		SHA256:          "",
		Deleted:         true,
		UpdatedByDevice: dev.ID,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.logEvent(r.Context(), "info", dev.ID, folderID, relPath, fmt.Sprintf("Deleted %s by %q", relPath, dev.Name))
	s.hub.NotifyFolderUpdated(r.Context(), folderID, seq, dev.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"rel_path": relPath,
		"deleted":  true,
		"seq":      seq,
	})
}

func (s *SyncHandler) handleReportStatus(w http.ResponseWriter, r *http.Request, dev db.Device) {
	folderID := r.PathValue("id")
	if _, err := s.store.GetDeviceFolder(r.Context(), dev.ID, folderID); err != nil {
		writeJSONError(w, http.StatusForbidden, "folder not shared with this device")
		return
	}

	var req struct {
		LastSyncedSeq *int64                `json:"last_synced_seq"`
		Issues        []db.DeviceFileStatus `json:"issues"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.LastSyncedSeq != nil && *req.LastSyncedSeq >= 0 {
		_ = s.store.UpdateDeviceFolderSyncedSeq(r.Context(), dev.ID, folderID, *req.LastSyncedSeq)
	}
	if err := s.store.ReplaceDeviceFileStatuses(r.Context(), dev.ID, folderID, req.Issues); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.OnStatusUpdated != nil {
		s.OnStatusUpdated(dev.ID, folderID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *SyncHandler) checkOptimisticBase(ctx context.Context, folderID, relPath, expectedBase, mode string) error {
	if expectedBase == "" || mode == db.ModeSendOnly {
		return nil
	}
	entry, err := s.store.GetFileEntry(ctx, folderID, relPath)
	if errors.Is(err, db.ErrNotFound) || entry.Deleted {
		if expectedBase == "NONE" {
			return nil
		}
		return fmt.Errorf("file changed on server (now deleted, expected %s)", expectedBase)
	}
	if err != nil {
		return err
	}
	if expectedBase == "NONE" || !strings.EqualFold(entry.SHA256, expectedBase) {
		return fmt.Errorf("file changed on server (current %s, expected %s)", entry.SHA256, expectedBase)
	}
	return nil
}

func parseBatchHeaders(r *http.Request) BatchProgress {
	var bp BatchProgress
	bp.CompletedBytes, _ = strconv.ParseInt(r.Header.Get("X-Batch-Completed-Bytes"), 10, 64)
	bp.TotalBytes, _ = strconv.ParseInt(r.Header.Get("X-Batch-Total-Bytes"), 10, 64)
	bp.FileIndex, _ = strconv.Atoi(r.Header.Get("X-Batch-File-Index"))
	bp.TotalFiles, _ = strconv.Atoi(r.Header.Get("X-Batch-Total-Files"))
	return bp
}

func extractClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return strings.TrimSpace(xri)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

type rateLimiter struct {
	limit  int
	window time.Duration
	mu     sync.Mutex
	hits   map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:  limit,
		window: window,
		hits:   make(map[string][]time.Time),
	}
}

func (l *rateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-l.window)
	prev := l.hits[key]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}
