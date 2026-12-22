package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"kitchensync/internal/api"
	"kitchensync/internal/auth"
	"kitchensync/internal/db"
	"kitchensync/internal/syncengine"
)

const (
	sessionCookieName   = "ks_session"
	adminPasswordKey    = "admin_password_hash"
	sessionDuration     = 7 * 24 * time.Hour
	pairingTokenDefault = 5 * time.Minute
)

type AdminHandler struct {
	store     *db.Store
	mgr       *syncengine.Manager
	hub       *api.Hub
	transfers *api.TransferTracker
	sse       *SSEBroker
	publicURL string
}

func NewAdminHandler(store *db.Store, mgr *syncengine.Manager, hub *api.Hub, transfers *api.TransferTracker, sse *SSEBroker, publicURL string) *AdminHandler {
	return &AdminHandler{
		store:     store,
		mgr:       mgr,
		hub:       hub,
		transfers: transfers,
		sse:       sse,
		publicURL: strings.TrimRight(publicURL, "/"),
	}
}

func (a *AdminHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/api/auth/status", a.handleAuthStatus)
	mux.HandleFunc("POST /admin/api/auth/setup", a.handleAuthSetup)
	mux.HandleFunc("POST /admin/api/auth/login", a.handleAuthLogin)
	mux.HandleFunc("POST /admin/api/auth/logout", a.handleAuthLogout)

	mux.HandleFunc("GET /admin/api/overview", a.withAdmin(a.handleOverview))
	mux.HandleFunc("GET /admin/api/events/stream", a.withAdmin(a.sse.ServeHTTP))
	mux.HandleFunc("GET /admin/api/events", a.withAdmin(a.handleListEvents))
	mux.HandleFunc("GET /admin/api/fs/complete", a.withAdmin(a.handleFSComplete))

	mux.HandleFunc("POST /admin/api/pairing-tokens", a.withAdmin(a.handleCreatePairingToken))
	mux.HandleFunc("PATCH /admin/api/devices/{id}", a.withAdmin(a.handleRenameDevice))
	mux.HandleFunc("POST /admin/api/devices/{id}/revoke", a.withAdmin(a.handleRevokeDevice))
	mux.HandleFunc("DELETE /admin/api/devices/{id}", a.withAdmin(a.handleDeleteDevice))

	mux.HandleFunc("POST /admin/api/folders", a.withAdmin(a.handleCreateFolder))
	mux.HandleFunc("PATCH /admin/api/folders/{id}", a.withAdmin(a.handleUpdateFolder))
	mux.HandleFunc("DELETE /admin/api/folders/{id}", a.withAdmin(a.handleDeleteFolder))
	mux.HandleFunc("POST /admin/api/folders/{id}/rescan", a.withAdmin(a.handleRescanFolder))
	mux.HandleFunc("GET /admin/api/folders/{id}/inspect", a.withAdmin(a.handleInspectFolder))
	mux.HandleFunc("PUT /admin/api/folders/{id}/devices/{device_id}", a.withAdmin(a.handleSetDeviceFolder))
	mux.HandleFunc("DELETE /admin/api/folders/{id}/devices/{device_id}", a.withAdmin(a.handleRemoveDeviceFolder))
}

func (a *AdminHandler) isAuthenticated(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	ok, err := a.store.ValidateAdminSession(r.Context(), auth.HashToken(c.Value))
	return err == nil && ok
}

func (a *AdminHandler) withAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.isAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication required"})
			return
		}
		next(w, r)
	}
}

func (a *AdminHandler) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	_, hasPass, _ := a.store.GetSetting(r.Context(), adminPasswordKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required": !hasPass,
		"authenticated":  a.isAuthenticated(r),
		"public_url":     a.inferPublicURL(r),
	})
}

func (a *AdminHandler) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	_, hasPass, err := a.store.GetSetting(r.Context(), adminPasswordKey)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if hasPass {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "admin password already configured"})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := a.store.SetSetting(r.Context(), adminPasswordKey, hash); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	a.issueSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	hash, hasPass, err := a.store.GetSetting(r.Context(), adminPasswordKey)
	if err != nil || !hasPass {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "admin password not set up yet"})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if !auth.VerifyPassword(req.Password, hash) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid password"})
		return
	}
	a.issueSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = a.store.DeleteAdminSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) issueSessionCookie(w http.ResponseWriter, r *http.Request) {
	tok, err := auth.GenerateToken()
	if err != nil {
		return
	}
	exp := time.Now().UTC().Add(sessionDuration)
	_ = a.store.CreateAdminSession(r.Context(), auth.HashToken(tok), exp)
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
	})
}

func (a *AdminHandler) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	devices, err := a.store.ListDevices(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	folders, err := a.store.ListFolders(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	events, _ := a.store.ListEvents(ctx, 50, "", "", "")

	type deviceView struct {
		db.Device
		Online  bool                  `json:"online"`
		Folders []db.DeviceFolderView `json:"folders"`
	}
	devOut := make([]deviceView, 0, len(devices))
	for _, d := range devices {
		links, _ := a.store.ListFoldersForDevice(ctx, d.ID)
		if links == nil {
			links = []db.DeviceFolderView{}
		}
		devOut = append(devOut, deviceView{
			Device:  d,
			Online:  a.hub.IsOnline(d.ID),
			Folders: links,
		})
	}

	type folderView struct {
		db.Folder
		Stats   db.FolderStats        `json:"stats"`
		Devices []db.DeviceFolderView `json:"devices"`
		Issues  []db.DeviceFileStatus `json:"issues"`
	}
	folderOut := make([]folderView, 0, len(folders))
	for _, f := range folders {
		st, _ := a.store.GetFolderStats(ctx, f.ID)
		links, _ := a.store.ListDevicesForFolder(ctx, f.ID)
		if links == nil {
			links = []db.DeviceFolderView{}
		}
		issues, _ := a.store.ListDeviceFileStatuses(ctx, f.ID)
		if issues == nil {
			issues = []db.DeviceFileStatus{}
		}
		folderOut = append(folderOut, folderView{
			Folder:  f,
			Stats:   st,
			Devices: links,
			Issues:  issues,
		})
	}

	if events == nil {
		events = []db.Event{}
	}
	var activeTransfers []api.ActiveTransfer
	if a.transfers != nil {
		activeTransfers = a.transfers.Snapshot()
	}
	if activeTransfers == nil {
		activeTransfers = []api.ActiveTransfer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices":          devOut,
		"folders":          folderOut,
		"events":           events,
		"active_transfers": activeTransfers,
		"public_url":       a.inferPublicURL(r),
	})
}

func (a *AdminHandler) handleCreatePairingToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label     string `json:"label"`
		PublicURL string `json:"public_url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	rawTok, err := auth.GenerateToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	pt, err := a.store.CreatePairingToken(r.Context(), auth.HashToken(rawTok), strings.TrimSpace(req.Label), pairingTokenDefault)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	pub := strings.TrimRight(strings.TrimSpace(req.PublicURL), "/")
	if pub == "" {
		pub = a.inferPublicURL(r)
	}
	uri := auth.BuildPairingURI(pub, rawTok)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         pt.ID,
		"token":      rawTok,
		"uri":        uri,
		"expires_at": pt.ExpiresAt,
	})
}

func (a *AdminHandler) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name is required"})
		return
	}
	if err := a.store.RenameDevice(r.Context(), id, strings.TrimSpace(req.Name)); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	a.sse.Broadcast("devices_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := a.store.RevokeDevice(r.Context(), id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	a.hub.DisconnectDevice(id, "revoked by admin")
	ev, _ := a.store.AddEvent(r.Context(), "warn", id, "", "", "Device revoked by admin")
	a.sse.Broadcast("event", ev)
	a.sse.Broadcast("devices_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a.hub.DisconnectDevice(id, "deleted by admin")
	if err := a.store.DeleteDevice(r.Context(), id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	a.sse.Broadcast("devices_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label          string `json:"label"`
		Path           string `json:"path"`
		IgnorePatterns string `json:"ignore_patterns"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	req.Label = strings.TrimSpace(req.Label)
	req.Path = strings.TrimSpace(req.Path)
	if req.Label == "" || req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "label and path are required"})
		return
	}
	if err := os.MkdirAll(req.Path, 0o755); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("cannot access/create path: %v", err)})
		return
	}
	if readErr, _ := syncengine.CheckDirAccess(req.Path); readErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("server cannot read directory: %v", readErr)})
		return
	}
	f, err := a.store.CreateFolder(r.Context(), req.Label, req.Path, req.IgnorePatterns)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	go func(folderID string) {
		ctx := context.Background()
		_, _ = a.mgr.ScanFolder(ctx, folderID)
		_ = a.mgr.StartWatching(ctx, folderID)
		a.sse.Broadcast("folders_changed", nil)
	}(f.ID)

	ev, _ := a.store.AddEvent(r.Context(), "info", "", f.ID, "", fmt.Sprintf("Added folder %q (%s)", f.Label, f.Path))
	a.sse.Broadcast("event", ev)
	a.sse.Broadcast("folders_changed", nil)
	writeJSON(w, http.StatusOK, f)
}

func (a *AdminHandler) handleUpdateFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Label          string `json:"label"`
		IgnorePatterns string `json:"ignore_patterns"`
		Paused         bool   `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if err := a.store.UpdateFolder(r.Context(), id, strings.TrimSpace(req.Label), req.IgnorePatterns, req.Paused); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	a.sse.Broadcast("folders_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a.mgr.StopWatching(id)
	if err := a.store.DeleteFolder(r.Context(), id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	a.sse.Broadcast("folders_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleRescanFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := a.mgr.ScanFolder(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "folder not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	a.sse.Broadcast("folders_changed", nil)
	writeJSON(w, http.StatusOK, res)
}

func (a *AdminHandler) handleInspectFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	entries, curSeq, err := a.store.ListFileEntries(r.Context(), id, 0)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	issues, _ := a.store.ListDeviceFileStatuses(r.Context(), id)
	activeFiles := make([]db.FileEntry, 0, len(entries))
	for _, e := range entries {
		if !e.Deleted {
			activeFiles = append(activeFiles, e)
		}
	}
	if issues == nil {
		issues = []db.DeviceFileStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"folder_id":   id,
		"current_seq": curSeq,
		"files":       activeFiles,
		"issues":      issues,
	})
}

func (a *AdminHandler) handleSetDeviceFolder(w http.ResponseWriter, r *http.Request) {
	folderID := r.PathValue("id")
	deviceID := r.PathValue("device_id")
	var req struct {
		Mode   string `json:"mode"`
		Paused bool   `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if req.Mode == "" {
		req.Mode = db.ModeSendReceive
	}
	if err := a.store.SetDeviceFolder(r.Context(), deviceID, folderID, req.Mode, req.Paused); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	a.hub.SendToDevice(deviceID, api.WSMessage{Type: "folder_updated", FolderID: folderID})
	a.sse.Broadcast("folders_changed", nil)
	a.sse.Broadcast("devices_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleRemoveDeviceFolder(w http.ResponseWriter, r *http.Request) {
	folderID := r.PathValue("id")
	deviceID := r.PathValue("device_id")
	if err := a.store.RemoveDeviceFolder(r.Context(), deviceID, folderID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	a.hub.SendToDevice(deviceID, api.WSMessage{Type: "folder_updated", FolderID: folderID})
	a.sse.Broadcast("folders_changed", nil)
	a.sse.Broadcast("devices_changed", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminHandler) handleListEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	events, err := a.store.ListEvents(r.Context(), limit, q.Get("level"), q.Get("folder_id"), q.Get("device_id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if events == nil {
		events = []db.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (a *AdminHandler) handleFSComplete(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	home, _ := os.UserHomeDir()
	if q == "" {
		if home != "" {
			q = home + "/"
		} else {
			q = "/"
		}
	} else if q == "~" || strings.HasPrefix(q, "~/") {
		if home != "" {
			q = home + strings.TrimPrefix(q, "~")
		}
	}

	var dir, prefix string
	if strings.HasSuffix(q, "/") {
		dir = filepath.Clean(q)
		prefix = ""
	} else {
		dir = filepath.Dir(q)
		prefix = filepath.Base(q)
	}

	cleanQ := filepath.Clean(q)
	exists := false
	if info, err := os.Stat(cleanQ); err == nil && info.IsDir() {
		exists = true
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"query":       q,
			"exists":      exists,
			"suggestions": []string{},
		})
		return
	}

	showHidden := strings.HasPrefix(prefix, ".")
	lowerPrefix := strings.ToLower(prefix)
	suggestions := make([]string, 0, 32)
	for _, entry := range entries {
		name := entry.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(name), lowerPrefix) {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		full := filepath.Join(dir, name)
		suggestions = append(suggestions, full)
	}
	sort.Strings(suggestions)
	if len(suggestions) > 50 {
		suggestions = suggestions[:50]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"query":       q,
		"exists":      exists,
		"suggestions": suggestions,
	})
}

func (a *AdminHandler) inferPublicURL(r *http.Request) string {
	if a.publicURL != "" {
		return a.publicURL
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return fmt.Sprintf("%s://%s", scheme, host)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
