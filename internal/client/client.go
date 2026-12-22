package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kitchensync/internal/auth"
	"kitchensync/internal/db"
	"kitchensync/internal/syncengine"
)

const ChunkThresholdBytes = 4 * 1024 * 1024 // 4 MiB

type Config struct {
	ServerURL   string            `json:"server_url"`
	DeviceID    string            `json:"device_id"`
	DeviceName  string            `json:"device_name"`
	DeviceToken string            `json:"device_token"`
	Folders     map[string]string `json:"folders"` // folder_id -> local dir path
}

type BaseSnapshot map[string]map[string]*syncengine.FileState // folder_id -> rel_path -> FileState

type Client struct {
	HTTP       *http.Client
	Config     Config
	Base       BaseSnapshot
	AppVersion string
}

func New(cfg Config) *Client {
	if cfg.Folders == nil {
		cfg.Folders = map[string]string{}
	}
	return &Client{
		HTTP:       &http.Client{Timeout: 60 * time.Second},
		Config:     cfg,
		Base:       BaseSnapshot{},
		AppVersion: "kitchensync-cli/0.1",
	}
}

// Pair redeems a kitchensync://pair?... URI and returns a configured Client.
func Pair(ctx context.Context, httpClient *http.Client, pairingURI, deviceName string) (*Client, error) {
	serverURL, token, err := auth.ParsePairingURI(pairingURI)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	body, _ := json.Marshal(map[string]string{
		"token":       token,
		"device_name": deviceName,
		"app_version": "kitchensync-cli/0.1",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/api/v1/pair", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("pair failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		DeviceID    string `json:"device_id"`
		DeviceName  string `json:"device_name"`
		DeviceToken string `json:"device_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	c := New(Config{
		ServerURL:   serverURL,
		DeviceID:    out.DeviceID,
		DeviceName:  out.DeviceName,
		DeviceToken: out.DeviceToken,
	})
	c.HTTP = httpClient
	return c, nil
}

type RemoteFolder struct {
	FolderID       string `json:"folder_id"`
	Label          string `json:"label"`
	Mode           string `json:"mode"`
	Paused         bool   `json:"paused"`
	CurrentSeq     int64  `json:"current_seq"`
	IgnorePatterns string `json:"ignore_patterns"`
}

func (c *Client) ListFolders(ctx context.Context) ([]RemoteFolder, error) {
	req, err := c.newReq(ctx, http.MethodGet, "/api/v1/sync/folders", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("list folders (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		Folders []RemoteFolder `json:"folders"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Folders, nil
}

type SyncSummary struct {
	Downloaded int
	Uploaded   int
	Deleted    int
	Conflicts  int
	Blocked    int
	LocalOnly  int
	Errors     int
}

func (c *Client) SyncFolder(ctx context.Context, folder RemoteFolder, localDir string) (SyncSummary, error) {
	var sum SyncSummary
	if folder.Paused {
		return sum, nil
	}
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return sum, err
	}

	// 1. Fetch remote manifest
	remoteEntries, curSeq, err := c.fetchManifest(ctx, folder.FolderID)
	if err != nil {
		return sum, err
	}
	remoteMap := make(map[string]*syncengine.FileState, len(remoteEntries))
	for _, e := range remoteEntries {
		remoteMap[e.RelPath] = &syncengine.FileState{
			RelPath: e.RelPath,
			Size:    e.Size,
			MtimeNs: e.MtimeNs,
			SHA256:  e.SHA256,
			Deleted: e.Deleted,
		}
	}

	// 2. Scan local directory
	if c.Base[folder.FolderID] == nil {
		c.Base[folder.FolderID] = map[string]*syncengine.FileState{}
	}
	baseMap := c.Base[folder.FolderID]
	localMap, err := scanLocal(localDir, folder.IgnorePatterns, baseMap)
	if err != nil {
		return sum, err
	}

	// 3. Reconcile
	actions := syncengine.Reconcile(baseMap, localMap, remoteMap, folder.Mode, c.Config.DeviceName, time.Now())
	var issues []db.DeviceFileStatus

	for _, act := range actions {
		switch act.Type {
		case syncengine.ActionNoopUpdateBase:
			if act.Local.Exists() {
				baseMap[act.RelPath] = act.Local
			} else {
				delete(baseMap, act.RelPath)
			}

		case syncengine.ActionDownload:
			if err := c.downloadFile(ctx, folder.FolderID, act.RelPath, localDir, act.Remote); err != nil {
				sum.Errors++
				issues = append(issues, db.DeviceFileStatus{RelPath: act.RelPath, State: "error", ErrorMessage: err.Error()})
				continue
			}
			baseMap[act.RelPath] = act.Remote
			sum.Downloaded++

		case syncengine.ActionDeleteLocal:
			full, err := syncengine.SafeJoin(localDir, act.RelPath)
			if err == nil {
				_ = os.Remove(full)
			}
			delete(baseMap, act.RelPath)
			sum.Deleted++

		case syncengine.ActionUpload:
			baseSHA := "NONE"
			if act.Base.Exists() {
				baseSHA = act.Base.SHA256
			}
			if err := c.uploadFile(ctx, folder.FolderID, act.RelPath, localDir, act.Local, baseSHA); err != nil {
				sum.Errors++
				issues = append(issues, db.DeviceFileStatus{RelPath: act.RelPath, State: "error", ErrorMessage: err.Error()})
				continue
			}
			baseMap[act.RelPath] = act.Local
			sum.Uploaded++

		case syncengine.ActionDeleteRemote:
			baseSHA := "NONE"
			if act.Base.Exists() {
				baseSHA = act.Base.SHA256
			}
			if err := c.deleteRemote(ctx, folder.FolderID, act.RelPath, baseSHA); err != nil {
				sum.Errors++
				issues = append(issues, db.DeviceFileStatus{RelPath: act.RelPath, State: "error", ErrorMessage: err.Error()})
				continue
			}
			delete(baseMap, act.RelPath)
			sum.Deleted++

		case syncengine.ActionConflict:
			// Rename local file to conflict name, download remote version, upload conflict file.
			origFull, err := syncengine.SafeJoin(localDir, act.RelPath)
			confFull, err2 := syncengine.SafeJoin(localDir, act.ConflictName)
			if err != nil || err2 != nil {
				sum.Errors++
				continue
			}
			if err := os.Rename(origFull, confFull); err != nil {
				sum.Errors++
				issues = append(issues, db.DeviceFileStatus{RelPath: act.RelPath, State: "error", ErrorMessage: err.Error()})
				continue
			}
			if err := c.downloadFile(ctx, folder.FolderID, act.RelPath, localDir, act.Remote); err != nil {
				sum.Errors++
				issues = append(issues, db.DeviceFileStatus{RelPath: act.RelPath, State: "error", ErrorMessage: err.Error()})
				continue
			}
			baseMap[act.RelPath] = act.Remote
			confState := *act.Local
			confState.RelPath = act.ConflictName
			if err := c.uploadFile(ctx, folder.FolderID, act.ConflictName, localDir, &confState, "NONE"); err == nil {
				baseMap[act.ConflictName] = &confState
			}
			sum.Conflicts++
			issues = append(issues, db.DeviceFileStatus{
				RelPath:      act.RelPath,
				State:        "conflict",
				ErrorMessage: fmt.Sprintf("Both sides modified; saved local copy as %s", act.ConflictName),
			})

		case syncengine.ActionLocalChangeBlocked:
			sum.Blocked++
			issues = append(issues, db.DeviceFileStatus{
				RelPath:      act.RelPath,
				State:        "local_change_blocked",
				ErrorMessage: act.Reason,
			})

		case syncengine.ActionLocalOnlyFile:
			sum.LocalOnly++

		case syncengine.ActionRemoteDivergedIgnor:
			// Expected in Send Only (Device -> Server) mode: server changes are intentionally not downloaded.
		}
	}

	_ = c.reportStatus(ctx, folder.FolderID, curSeq, issues)
	return sum, nil
}

func (c *Client) fetchManifest(ctx context.Context, folderID string) ([]db.FileEntry, int64, error) {
	req, err := c.newReq(ctx, http.MethodGet, "/api/v1/sync/folders/"+folderID+"/manifest", nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, 0, fmt.Errorf("manifest (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		CurrentSeq int64          `json:"current_seq"`
		Entries    []db.FileEntry `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, 0, err
	}
	return out.Entries, out.CurrentSeq, nil
}

func (c *Client) downloadFile(ctx context.Context, folderID, relPath, localDir string, remote *syncengine.FileState) error {
	q := url.Values{"path": {relPath}}.Encode()
	req, err := c.newReq(ctx, http.MethodGet, "/api/v1/sync/folders/"+folderID+"/files?"+q, nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("download %s (%d): %s", relPath, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	full, err := syncengine.SafeJoin(localDir, relPath)
	if err != nil {
		return err
	}
	_, _, err = syncengine.AtomicWrite(full, resp.Body, remote.SHA256, remote.MtimeNs)
	return err
}

func (c *Client) uploadFile(ctx context.Context, folderID, relPath, localDir string, local *syncengine.FileState, baseSHA string) error {
	full, err := syncengine.SafeJoin(localDir, relPath)
	if err != nil {
		return err
	}
	if local.Size > ChunkThresholdBytes {
		return c.uploadChunked(ctx, folderID, relPath, full, local, baseSHA)
	}
	f, err := os.Open(full)
	if err != nil {
		return err
	}
	defer f.Close()

	q := url.Values{"path": {relPath}}.Encode()
	req, err := c.newReq(ctx, http.MethodPut, "/api/v1/sync/folders/"+folderID+"/files?"+q, f)
	if err != nil {
		return err
	}
	req.Header.Set("X-File-SHA256", local.SHA256)
	req.Header.Set("X-File-Mtime-Ns", strconv.FormatInt(local.MtimeNs, 10))
	req.Header.Set("X-Expected-Base-SHA256", baseSHA)
	req.ContentLength = local.Size

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("upload %s (%d): %s", relPath, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (c *Client) uploadChunked(ctx context.Context, folderID, relPath, fullPath string, local *syncengine.FileState, baseSHA string) error {
	initBody, _ := json.Marshal(map[string]any{
		"rel_path":             relPath,
		"size":                 local.Size,
		"mtime_ns":             local.MtimeNs,
		"expected_sha256":      local.SHA256,
		"expected_base_sha256": baseSHA,
	})
	req, err := c.newReq(ctx, http.MethodPost, "/api/v1/sync/folders/"+folderID+"/uploads", bytes.NewReader(initBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("init upload (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var sess struct {
		UploadID string `json:"upload_id"`
		Offset   int64  `json:"offset"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		return err
	}

	f, err := os.Open(fullPath)
	if err != nil {
		return err
	}
	defer f.Close()

	buf := make([]byte, ChunkThresholdBytes)
	var offset int64
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			pReq, err := c.newReq(ctx, http.MethodPatch, "/api/v1/sync/folders/"+folderID+"/uploads/"+sess.UploadID, bytes.NewReader(buf[:n]))
			if err != nil {
				return err
			}
			pReq.Header.Set("X-Upload-Offset", strconv.FormatInt(offset, 10))
			pResp, err := c.HTTP.Do(pReq)
			if err != nil {
				return err
			}
			pResp.Body.Close()
			if pResp.StatusCode != http.StatusOK {
				return fmt.Errorf("patch upload failed (%d)", pResp.StatusCode)
			}
			offset += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}

	cReq, err := c.newReq(ctx, http.MethodPost, "/api/v1/sync/folders/"+folderID+"/uploads/"+sess.UploadID+"/commit", nil)
	if err != nil {
		return err
	}
	cResp, err := c.HTTP.Do(cReq)
	if err != nil {
		return err
	}
	defer cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(cResp.Body)
		return fmt.Errorf("commit upload (%d): %s", cResp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (c *Client) deleteRemote(ctx context.Context, folderID, relPath, baseSHA string) error {
	q := url.Values{"path": {relPath}}.Encode()
	req, err := c.newReq(ctx, http.MethodDelete, "/api/v1/sync/folders/"+folderID+"/files?"+q, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Expected-Base-SHA256", baseSHA)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete %s (%d): %s", relPath, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (c *Client) reportStatus(ctx context.Context, folderID string, seq int64, issues []db.DeviceFileStatus) error {
	body, _ := json.Marshal(map[string]any{
		"last_synced_seq": seq,
		"issues":          issues,
	})
	req, err := c.newReq(ctx, http.MethodPost, "/api/v1/sync/folders/"+folderID+"/status", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) newReq(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Config.ServerURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Config.DeviceToken)
	req.Header.Set("X-App-Version", c.AppVersion)
	return req, nil
}

func scanLocal(root, ignorePatterns string, base map[string]*syncengine.FileState) (map[string]*syncengine.FileState, error) {
	matcher := syncengine.NewIgnoreMatcher(ignorePatterns)
	out := map[string]*syncengine.FileState{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		relOS, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel, err := syncengine.CleanRelPath(filepath.ToSlash(relOS))
		if err != nil {
			return nil
		}
		if matcher.Match(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size := info.Size()
		mtimeNs := info.ModTime().UnixNano()
		if prev, ok := base[rel]; ok && prev.Exists() && prev.Size == size && prev.MtimeNs == mtimeNs {
			out[rel] = prev
			return nil
		}
		sha, actualSize, err := syncengine.HashFile(p)
		if err != nil {
			return err
		}
		out[rel] = &syncengine.FileState{
			RelPath: rel,
			Size:    actualSize,
			MtimeNs: mtimeNs,
			SHA256:  sha,
		}
		return nil
	})
	return out, err
}
