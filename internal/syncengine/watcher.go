package syncengine

import (
	"context"
	"io/fs"
	"log"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

type folderWatcher struct {
	cancel context.CancelFunc
}

// StartWatching starts an fsnotify watcher + periodic safety rescan for a folder.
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
			_ = watcher.Add(p)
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
		periodic := time.NewTicker(60 * time.Second)
		defer periodic.Stop()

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
				if debounce == nil {
					debounce = time.NewTimer(500 * time.Millisecond)
					debounceCh = debounce.C
				} else {
					debounce.Reset(500 * time.Millisecond)
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				log.Printf("fsnotify error (%s): %v", folderID, err)
			case <-debounceCh:
				debounce = nil
				debounceCh = nil
				triggerScan()
			case <-periodic.C:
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
