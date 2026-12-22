package syncengine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// CleanRelPath validates and normalizes a relative file path (UTF-8, forward slashes, no traversal).
func CleanRelPath(rel string) (string, error) {
	if rel == "" {
		return "", errors.New("empty relative path")
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if strings.HasPrefix(rel, "/") {
		return "", errors.New("absolute paths are not allowed")
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("invalid relative path %q", rel)
	}
	return cleaned, nil
}

// SafeJoin joins root and a validated relPath, ensuring the resulting path stays inside root.
func SafeJoin(root, relPath string) (string, error) {
	cleaned, err := CleanRelPath(relPath)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(absRoot, filepath.FromSlash(cleaned))
	relCheck, err := filepath.Rel(absRoot, full)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes folder root: %q", relPath)
	}
	return full, nil
}

// HashFile computes the hex SHA-256 digest of a file on disk.
func HashFile(fullPath string) (string, int64, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// AtomicWrite streams r into a hidden temp file next to destPath, verifies expectedSHA256 (if non-empty),
// sets mtime (if non-zero), and atomically renames it into place.
func AtomicWrite(destPath string, r io.Reader, expectedSHA256 string, mtimeNs int64) (shaHex string, size int64, err error) {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create parent dir: %w", err)
	}

	var randBuf [8]byte
	_, _ = rand.Read(randBuf[:])
	tmpPath := filepath.Join(dir, ".kitchensync-tmp-"+hex.EncodeToString(randBuf[:]))

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return "", 0, fmt.Errorf("create temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if err != nil {
		f.Close()
		return "", 0, fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", 0, fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", 0, fmt.Errorf("close temp file: %w", err)
	}

	gotSHA := hex.EncodeToString(h.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(gotSHA, expectedSHA256) {
		return "", 0, fmt.Errorf("sha256 mismatch: expected %s, got %s", expectedSHA256, gotSHA)
	}

	if mtimeNs > 0 {
		mt := time.Unix(0, mtimeNs)
		_ = os.Chtimes(tmpPath, mt, mt)
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", 0, fmt.Errorf("atomic rename: %w", err)
	}
	cleanup = false
	return gotSHA, n, nil
}
