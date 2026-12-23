package api

import (
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ActiveTransfer struct {
	ID                    string    `json:"id"`
	DeviceID              string    `json:"device_id"`
	DeviceName            string    `json:"device_name"`
	FolderID              string    `json:"folder_id"`
	RelPath               string    `json:"rel_path"`
	Direction             string    `json:"direction"` // "download" (server->device) or "upload" (device->server)
	BytesTransferred      int64     `json:"bytes_transferred"`
	TotalBytes            int64     `json:"total_bytes"`
	BatchCompletedBytes   int64     `json:"batch_completed_bytes,omitempty"`
	BatchTotalBytes       int64     `json:"batch_total_bytes,omitempty"`
	BatchFileIndex        int       `json:"batch_file_index,omitempty"`
	BatchTotalFiles       int       `json:"batch_total_files,omitempty"`
	BytesPerSec           float64   `json:"bytes_per_sec"`
	StartedAt             time.Time `json:"started_at"`

	lastSampleAt    time.Time
	lastSampleBytes int64
	lastActivityAt  time.Time
}

type BatchProgress struct {
	CompletedBytes int64
	TotalBytes     int64
	FileIndex      int
	TotalFiles     int
}

type TransferTracker struct {
	onUpdate func(list []ActiveTransfer)

	mu        sync.Mutex
	transfers map[string]*ActiveTransfer
	lastEmit  time.Time
}

func NewTransferTracker(onUpdate func(list []ActiveTransfer)) *TransferTracker {
	return &TransferTracker{
		onUpdate:  onUpdate,
		transfers: make(map[string]*ActiveTransfer),
	}
}

func (t *TransferTracker) Start(deviceID, deviceName, folderID, relPath, direction string, totalBytes int64, batch BatchProgress) string {
	id := uuid.NewString()
	now := time.Now()
	t.mu.Lock()
	// Remove any stale/duplicate transfer for the same device+folder+file+direction.
	for oldID, old := range t.transfers {
		if old.DeviceID == deviceID && old.FolderID == folderID && old.RelPath == relPath && old.Direction == direction {
			delete(t.transfers, oldID)
		}
	}
	t.transfers[id] = &ActiveTransfer{
		ID:                  id,
		DeviceID:            deviceID,
		DeviceName:          deviceName,
		FolderID:            folderID,
		RelPath:             relPath,
		Direction:           direction,
		TotalBytes:          totalBytes,
		BatchCompletedBytes: batch.CompletedBytes,
		BatchTotalBytes:     batch.TotalBytes,
		BatchFileIndex:      batch.FileIndex,
		BatchTotalFiles:     batch.TotalFiles,
		StartedAt:           now,
		lastSampleAt:        now,
		lastActivityAt:      now,
	}
	snap := t.snapshotLocked()
	t.lastEmit = now
	t.mu.Unlock()
	if t.onUpdate != nil {
		t.onUpdate(snap)
	}
	return id
}

func (t *TransferTracker) SetInitialOffset(id string, offset int64) {
	if offset <= 0 {
		return
	}
	t.mu.Lock()
	if tr, ok := t.transfers[id]; ok {
		tr.BytesTransferred = offset
		tr.lastSampleBytes = offset
	}
	t.mu.Unlock()
}

func (t *TransferTracker) AddBytes(id string, delta int64) {
	if delta <= 0 {
		return
	}
	now := time.Now()
	var snap []ActiveTransfer
	shouldEmit := false

	t.mu.Lock()
	if tr, ok := t.transfers[id]; ok {
		tr.BytesTransferred += delta
		tr.lastActivityAt = now
		dt := now.Sub(tr.lastSampleAt).Seconds()
		if dt >= 0.25 {
			instRate := float64(tr.BytesTransferred-tr.lastSampleBytes) / dt
			if tr.BytesPerSec == 0 {
				tr.BytesPerSec = instRate
			} else {
				// Smooth rate slightly while staying responsive.
				tr.BytesPerSec = 0.6*instRate + 0.4*tr.BytesPerSec
			}
			tr.lastSampleAt = now
			tr.lastSampleBytes = tr.BytesTransferred
		} else if elapsed := now.Sub(tr.StartedAt).Seconds(); elapsed > 0.05 && tr.BytesPerSec == 0 {
			tr.BytesPerSec = float64(tr.BytesTransferred) / elapsed
		}
		if now.Sub(t.lastEmit) >= 300*time.Millisecond {
			snap = t.snapshotLocked()
			t.lastEmit = now
			shouldEmit = true
		}
	}
	t.mu.Unlock()

	if shouldEmit && t.onUpdate != nil {
		t.onUpdate(snap)
	}
}

func (t *TransferTracker) Finish(id string) {
	t.mu.Lock()
	delete(t.transfers, id)
	snap := t.snapshotLocked()
	t.lastEmit = time.Now()
	t.mu.Unlock()
	if t.onUpdate != nil {
		t.onUpdate(snap)
	}
}

func (t *TransferTracker) Snapshot() []ActiveTransfer {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked()
}

func (t *TransferTracker) snapshotLocked() []ActiveTransfer {
	now := time.Now()
	cutoff := now.Add(-30 * time.Second)
	out := make([]ActiveTransfer, 0, len(t.transfers))
	for id, tr := range t.transfers {
		if tr.lastActivityAt.Before(cutoff) {
			delete(t.transfers, id)
			continue
		}
		copyTr := *tr
		// If no bytes moved for >2s, reflect 0 B/s instead of a stale burst rate.
		if now.Sub(tr.lastActivityAt) > 2*time.Second {
			copyTr.BytesPerSec = 0
		}
		out = append(out, copyTr)
	}
	return out
}

type countingResponseWriter struct {
	http.ResponseWriter
	tracker *TransferTracker
	id      string
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 && w.tracker != nil {
		w.tracker.AddBytes(w.id, int64(n))
	}
	return n, err
}

type countingReader struct {
	r       io.Reader
	tracker *TransferTracker
	id      string
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.tracker != nil {
		c.tracker.AddBytes(c.id, int64(n))
	}
	return n, err
}
