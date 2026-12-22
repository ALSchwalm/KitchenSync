package api

import (
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ActiveTransfer struct {
	ID               string    `json:"id"`
	DeviceID         string    `json:"device_id"`
	DeviceName       string    `json:"device_name"`
	FolderID         string    `json:"folder_id"`
	RelPath          string    `json:"rel_path"`
	Direction        string    `json:"direction"` // "download" (server->device) or "upload" (device->server)
	BytesTransferred int64     `json:"bytes_transferred"`
	TotalBytes       int64     `json:"total_bytes"`
	BytesPerSec      float64   `json:"bytes_per_sec"`
	StartedAt        time.Time `json:"started_at"`

	lastSampleAt    time.Time
	lastSampleBytes int64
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

func (t *TransferTracker) Start(deviceID, deviceName, folderID, relPath, direction string, totalBytes int64) string {
	id := uuid.NewString()
	now := time.Now()
	t.mu.Lock()
	t.transfers[id] = &ActiveTransfer{
		ID:           id,
		DeviceID:     deviceID,
		DeviceName:   deviceName,
		FolderID:     folderID,
		RelPath:      relPath,
		Direction:    direction,
		TotalBytes:   totalBytes,
		StartedAt:    now,
		lastSampleAt: now,
	}
	snap := t.snapshotLocked()
	t.lastEmit = now
	t.mu.Unlock()
	if t.onUpdate != nil {
		t.onUpdate(snap)
	}
	return id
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
	out := make([]ActiveTransfer, 0, len(t.transfers))
	for _, tr := range t.transfers {
		out = append(out, *tr)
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
