package syncengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"kitchensync/internal/db"
)

// CheckDirAccess verifies whether dirPath is readable and writable by the current process.
func CheckDirAccess(dirPath string) (readErr error, writeErr error) {
	if _, err := os.ReadDir(dirPath); err != nil {
		return err, err
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	probe := filepath.Join(dirPath, ".kitchensync-tmp-probe-"+hex.EncodeToString(b[:]))
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return nil, nil
}

type ScanResult struct {
	AddedOrUpdated int
	Deleted        int
	CurrentSeq     int64
}

type Manager struct {
	store    *db.Store
	onChange func(folderID string, seq int64)

	mu       sync.Mutex
	scanLock map[string]*sync.Mutex
	watchers map[string]*folderWatcher
}

func NewManager(store *db.Store, onChange func(folderID string, seq int64)) *Manager {
	return &Manager{
		store:    store,
		onChange: onChange,
		scanLock: make(map[string]*sync.Mutex),
		watchers: make(map[string]*folderWatcher),
	}
}

func (m *Manager) folderMu(folderID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.scanLock[folderID]
	if !ok {
		l = &sync.Mutex{}
		m.scanLock[folderID] = l
	}
	return l
}

// ScanFolder walks the folder on disk, computes SHA-256 only for new or changed files,
// records tombstones for removed files, and notifies listeners if the folder sequence advanced.
func (m *Manager) ScanFolder(ctx context.Context, folderID string) (ScanResult, error) {
	l := m.folderMu(folderID)
	l.Lock()
	defer l.Unlock()

	folder, err := m.store.GetFolder(ctx, folderID)
	if err != nil {
		return ScanResult{}, err
	}
	if folder.Paused {
		return ScanResult{CurrentSeq: folder.CurrentSeq}, nil
	}

	var serverIssues []db.DeviceFileStatus

	if err := os.MkdirAll(folder.Path, 0o755); err != nil {
		msg := fmt.Sprintf("Server cannot access/create folder %s: %v", folder.Path, err)
		serverIssues = append(serverIssues, db.DeviceFileStatus{
			RelPath:      "(folder)",
			State:        "permission_error",
			ErrorMessage: msg,
		})
		_ = m.store.ReplaceServerFolderIssues(ctx, folderID, serverIssues)
		_, _ = m.store.AddEvent(ctx, "error", "", folderID, "", msg)
		return ScanResult{}, fmt.Errorf("ensure folder dir %s: %w", folder.Path, err)
	}

	readErr, writeErr := CheckDirAccess(folder.Path)
	if readErr != nil {
		msg := fmt.Sprintf("Server does not have read permission for %s: %v", folder.Path, readErr)
		serverIssues = append(serverIssues, db.DeviceFileStatus{
			RelPath:      "(folder)",
			State:        "permission_error",
			ErrorMessage: msg,
		})
		_ = m.store.ReplaceServerFolderIssues(ctx, folderID, serverIssues)
		_, _ = m.store.AddEvent(ctx, "error", "", folderID, "", msg)
		return ScanResult{CurrentSeq: folder.CurrentSeq}, nil
	}
	if writeErr != nil {
		// Only flag read-only as an issue if any shared device is allowed to upload (send_receive or send_only).
		links, _ := m.store.ListDevicesForFolder(ctx, folderID)
		needsWrite := false
		for _, l := range links {
			if l.Mode != db.ModeReceiveOnly {
				needsWrite = true
				break
			}
		}
		if needsWrite {
			msg := fmt.Sprintf("Server cannot write to %s (uploads from devices will fail): %v", folder.Path, writeErr)
			serverIssues = append(serverIssues, db.DeviceFileStatus{
				RelPath:      "(folder)",
				State:        "permission_error",
				ErrorMessage: msg,
			})
			_, _ = m.store.AddEvent(ctx, "warn", "", folderID, "", msg)
		}
	}

	existingList, currentSeq, err := m.store.ListFileEntries(ctx, folderID, 0)
	if err != nil {
		return ScanResult{}, err
	}
	existing := make(map[string]db.FileEntry, len(existingList))
	for _, e := range existingList {
		existing[e.RelPath] = e
	}

	matcher := NewIgnoreMatcher(folder.IgnorePatterns)
	seen := make(map[string]struct{}, len(existing))
	var res ScanResult
	res.CurrentSeq = currentSeq

	err = filepath.WalkDir(folder.Path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			rel := "(folder)"
			if r, rerr := filepath.Rel(folder.Path, p); rerr == nil && r != "." {
				rel = filepath.ToSlash(r)
			}
			msg := fmt.Sprintf("Server cannot read %s: %v", rel, walkErr)
			serverIssues = append(serverIssues, db.DeviceFileStatus{
				RelPath:      rel,
				State:        "permission_error",
				ErrorMessage: msg,
			})
			_, _ = m.store.AddEvent(ctx, "error", "", folderID, rel, msg)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == folder.Path {
			return nil
		}
		relOS, err := filepath.Rel(folder.Path, p)
		if err != nil {
			return nil
		}
		rel, err := CleanRelPath(filepath.ToSlash(relOS))
		if err != nil {
			return nil
		}
		if matcher.Match(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			msg := fmt.Sprintf("Server cannot stat %s: %v", rel, err)
			serverIssues = append(serverIssues, db.DeviceFileStatus{
				RelPath:      rel,
				State:        "permission_error",
				ErrorMessage: msg,
			})
			_, _ = m.store.AddEvent(ctx, "error", "", folderID, rel, msg)
			return nil
		}
		seen[rel] = struct{}{}

		size := info.Size()
		mtimeNs := info.ModTime().UnixNano()
		if prev, ok := existing[rel]; ok && !prev.Deleted && prev.Size == size && prev.MtimeNs == mtimeNs {
			return nil
		}

		sha, actualSize, err := HashFile(p)
		if err != nil {
			msg := fmt.Sprintf("Server cannot read file %s: %v", rel, err)
			serverIssues = append(serverIssues, db.DeviceFileStatus{
				RelPath:      rel,
				State:        "permission_error",
				ErrorMessage: msg,
			})
			_, _ = m.store.AddEvent(ctx, "error", "", folderID, rel, msg)
			return nil
		}

		// If content hash is identical even though mtime changed, still update mtime metadata only if needed.
		if prev, ok := existing[rel]; ok && !prev.Deleted && prev.SHA256 == sha && prev.Size == actualSize {
			return nil
		}

		seq, err := m.store.UpsertFileEntry(ctx, db.FileEntry{
			FolderID:        folderID,
			RelPath:         rel,
			Size:            actualSize,
			MtimeNs:         mtimeNs,
			SHA256:          sha,
			Deleted:         false,
			UpdatedByDevice: "server",
		})
		if err != nil {
			return err
		}
		res.AddedOrUpdated++
		res.CurrentSeq = seq
		return nil
	})
	if err != nil {
		return res, err
	}

	// Mark any previously non-deleted entries that disappeared from disk as tombstones.
	for rel, prev := range existing {
		if prev.Deleted {
			continue
		}
		if matcher.Match(rel) {
			continue
		}
		if _, ok := seen[rel]; !ok {
			seq, err := m.store.UpsertFileEntry(ctx, db.FileEntry{
				FolderID:        folderID,
				RelPath:         rel,
				Size:            0,
				MtimeNs:         0,
				SHA256:          "",
				Deleted:         true,
				UpdatedByDevice: "server",
			})
			if err != nil {
				return res, err
			}
			res.Deleted++
			res.CurrentSeq = seq
		}
	}

	_ = m.store.ReplaceServerFolderIssues(ctx, folderID, serverIssues)

	if (res.AddedOrUpdated > 0 || res.Deleted > 0) && m.onChange != nil {
		m.onChange(folderID, res.CurrentSeq)
	}
	return res, nil
}
