package syncengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"kitchensync/internal/db"
)

func TestScanFolderReportsPermissionErrors(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses chmod 000 permission checks")
	}

	ctx := context.Background()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	dir := t.TempDir()
	okFile := filepath.Join(dir, "ok.txt")
	badFile := filepath.Join(dir, "secret.txt")
	badSubdir := filepath.Join(dir, "locked_dir")

	if err := os.WriteFile(okFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badFile, []byte("secret"), 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(badSubdir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(badFile, 0o644)
		_ = os.Chmod(badSubdir, 0o755)
	})

	folder, err := store.CreateFolder(ctx, "PermTest", dir, "")
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(store, nil)
	res, err := mgr.ScanFolder(ctx, folder.ID)
	if err != nil {
		t.Fatalf("ScanFolder: %v", err)
	}
	if res.AddedOrUpdated != 1 {
		t.Fatalf("expected 1 readable file indexed, got %d", res.AddedOrUpdated)
	}

	issues, err := store.ListDeviceFileStatuses(ctx, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 {
		t.Fatalf("expected 2 server permission issues (secret.txt + locked_dir), got %+v", issues)
	}
	stats, err := store.GetFolderStats(ctx, folder.ID)
	if err != nil || stats.IssueCount != 2 {
		t.Fatalf("expected stats.IssueCount == 2, got %+v (err=%v)", stats, err)
	}

	// Once permissions are fixed and rescanned, issues must clear automatically.
	_ = os.Chmod(badFile, 0o644)
	_ = os.Chmod(badSubdir, 0o755)
	if _, err := mgr.ScanFolder(ctx, folder.ID); err != nil {
		t.Fatal(err)
	}
	issues, _ = store.ListDeviceFileStatuses(ctx, folder.ID)
	if len(issues) != 0 {
		t.Fatalf("expected 0 issues after fixing permissions, got %+v", issues)
	}
}
