package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type uploadSession struct {
	ID                 string
	DeviceID           string
	FolderID           string
	RelPath            string
	ExpectedSize       int64
	ExpectedSHA256     string
	ExpectedBaseSHA256 string
	MtimeNs            int64
	TempPath           string
	Offset             int64
	UpdatedAt          time.Time
}

type uploadManager struct {
	tempDir  string
	mu       sync.Mutex
	sessions map[string]*uploadSession
}

func newUploadManager(tempDir string) *uploadManager {
	_ = os.MkdirAll(tempDir, 0o755)
	return &uploadManager{
		tempDir:  tempDir,
		sessions: make(map[string]*uploadSession),
	}
}

func (u *uploadManager) Create(deviceID, folderID, relPath string, expectedSize, mtimeNs int64, expectedSHA, expectedBaseSHA string) (*uploadSession, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	// Clean up stale sessions older than 6 hours.
	cutoff := time.Now().Add(-6 * time.Hour)
	for id, s := range u.sessions {
		if s.UpdatedAt.Before(cutoff) {
			_ = os.Remove(s.TempPath)
			delete(u.sessions, id)
		}
	}

	id := uuid.NewString()
	tmpPath := filepath.Join(u.tempDir, "upload-"+id)
	f, err := os.Create(tmpPath)
	if err != nil {
		return nil, err
	}
	_ = f.Close()

	sess := &uploadSession{
		ID:                 id,
		DeviceID:           deviceID,
		FolderID:           folderID,
		RelPath:            relPath,
		ExpectedSize:       expectedSize,
		ExpectedSHA256:     expectedSHA,
		ExpectedBaseSHA256: expectedBaseSHA,
		MtimeNs:            mtimeNs,
		TempPath:           tmpPath,
		Offset:             0,
		UpdatedAt:          time.Now(),
	}
	u.sessions[id] = sess
	return sess, nil
}

func (u *uploadManager) Append(deviceID, folderID, uploadID string, offset int64, r io.Reader) (int64, error) {
	u.mu.Lock()
	sess, ok := u.sessions[uploadID]
	if !ok || sess.DeviceID != deviceID || sess.FolderID != folderID {
		u.mu.Unlock()
		return 0, errors.New("upload session not found")
	}
	if offset != sess.Offset {
		cur := sess.Offset
		u.mu.Unlock()
		return cur, fmt.Errorf("offset mismatch: expected %d, got %d", cur, offset)
	}
	tmpPath := sess.TempPath
	u.mu.Unlock()

	f, err := os.OpenFile(tmpPath, os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if err != nil {
		return 0, err
	}

	u.mu.Lock()
	sess.Offset += n
	sess.UpdatedAt = time.Now()
	newOffset := sess.Offset
	u.mu.Unlock()
	return newOffset, nil
}

func (u *uploadManager) Take(deviceID, folderID, uploadID string) (*uploadSession, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	sess, ok := u.sessions[uploadID]
	if !ok || sess.DeviceID != deviceID || sess.FolderID != folderID {
		return nil, errors.New("upload session not found")
	}
	delete(u.sessions, uploadID)
	return sess, nil
}

func verifyAndHashTempFile(tmpPath, expectedSHA string) (string, int64, error) {
	f, err := os.Open(tmpPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && !strings.EqualFold(got, expectedSHA) {
		return "", 0, fmt.Errorf("sha256 mismatch: expected %s, got %s", expectedSHA, got)
	}
	return got, n, nil
}
