package syncengine

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

type folderWatcher struct {
	cancel context.CancelFunc
}

// StartWatching starts an fsnotify watcher (with zero idle disk I/O) and an optional periodic rescan if configured.
func (m *Manager) StartWatching(ctx context.Context, folderID string) error {
	folder, err := m.store.GetFolder(ctx, folderID)
	if err != nil {
		return err
	}

	m.StopWatching(folderID)

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	matcher := NewIgnoreMatcher(folder.IgnorePatterns)
	addDirs := func(root string) {
		watchErrLogged := false
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if p != root {
				if rel, err := filepath.Rel(root, p); err == nil {
					if matcher.Match(filepath.ToSlash(rel)) {
						return filepath.SkipDir
					}
				}
			}
			if werr := watcher.Add(p); werr != nil && !watchErrLogged {
				watchErrLogged = true
				msg := fmt.Sprintf("Filesystem watcher failed on %s (check fs.inotify.max_user_watches or permissions): %v", p, werr)
				log.Print(msg)
				_, _ = m.store.AddEvent(ctx, "error", "", folderID, "", msg)
			}
			return nil
		})
	}
	addDirs(folder.Path)

	wCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.watchers[folderID] = &folderWatcher{cancel: cancel}
	m.mu.Unlock()

	go func() {
		defer watcher.Close()
		var debounce *time.Timer
		var debounceCh <-chan time.Time

		var periodicCh <-chan time.Time
		if m.rescanInterval > 0 {
			periodic := time.NewTicker(m.rescanInterval)
			defer periodic.Stop()
			periodicCh = periodic.C
		}

		scheduleScan := func() {
			if debounce == nil {
				debounce = time.NewTimer(500 * time.Millisecond)
				debounceCh = debounce.C
			} else {
				debounce.Reset(500 * time.Millisecond)
			}
		}

		triggerScan := func() {
			if _, err := m.ScanFolder(wCtx, folderID); err != nil && wCtx.Err() == nil {
				log.Printf("scan folder %s: %v", folderID, err)
			}
		}

		for {
			select {
			case <-wCtx.Done():
				if debounce != nil {
					debounce.Stop()
				}
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if ev.Op&fsnotify.Create != 0 {
					addDirs(ev.Name)
				}
				scheduleScan()
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				msg := fmt.Sprintf("Filesystem watcher error (scheduling safety rescan): %v", err)
				log.Printf("fsnotify error (%s): %v", folderID, err)
				_, _ = m.store.AddEvent(wCtx, "warn", "", folderID, "", msg)
				scheduleScan()
			case <-debounceCh:
				debounce = nil
				debounceCh = nil
				triggerScan()
			case <-periodicCh:
				triggerScan()
			}
		}
	}()

	return nil
}

func (m *Manager) StopWatching(folderID string) {
	m.mu.Lock()
	w, ok := m.watchers[folderID]
	if ok {
		delete(m.watchers, folderID)
	}
	m.mu.Unlock()
	if ok {
		w.cancel()
	}
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, w := range m.watchers {
		w.cancel()
		delete(m.watchers, id)
	}
}
