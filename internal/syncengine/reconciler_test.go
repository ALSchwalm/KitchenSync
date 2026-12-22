package syncengine

import (
	"testing"
	"time"

	"kitchensync/internal/db"
)

func f(path, sha string, size int64) *FileState {
	return &FileState{RelPath: path, SHA256: sha, Size: size}
}

func del(path string) *FileState {
	return &FileState{RelPath: path, Deleted: true}
}

func TestIgnoreMatcher(t *testing.T) {
	m := NewIgnoreMatcher("*.tmp\nbuild/**\ncache/secret.txt\n# comment")
	cases := []struct {
		path string
		want bool
	}{
		{".kitchensync-tmp-abc123", true},
		{".stfolder", true},
		{".stversions/foo.txt", true},
		{"docs/.DS_Store", true},
		{"notes.tmp", true},
		{"sub/notes.tmp", true},
		{"build/out/app.apk", true},
		{"cache/secret.txt", true},
		{"docs/readme.md", false},
	}
	for _, tc := range cases {
		if got := m.Match(tc.path); got != tc.want {
			t.Errorf("Match(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestReconcileMatrix(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)

	t.Run("migration identical files require zero transfer", func(t *testing.T) {
		base := map[string]*FileState{}
		local := map[string]*FileState{"photo.jpg": f("photo.jpg", "aaa", 100)}
		remote := map[string]*FileState{"photo.jpg": f("photo.jpg", "aaa", 100)}

		acts := Reconcile(base, local, remote, db.ModeSendReceive, "Pixel", now)
		if len(acts) != 1 || acts[0].Type != ActionNoopUpdateBase {
			t.Fatalf("expected ActionNoopUpdateBase, got %+v", acts)
		}
	})

	t.Run("send_receive download, upload, deletions, and conflict", func(t *testing.T) {
		base := map[string]*FileState{
			"same.txt":        f("same.txt", "h1", 10),
			"srv_edit.txt":    f("srv_edit.txt", "h1", 10),
			"loc_edit.txt":    f("loc_edit.txt", "h1", 10),
			"srv_del.txt":     f("srv_del.txt", "h1", 10),
			"loc_del.txt":     f("loc_del.txt", "h1", 10),
			"both_edit.txt":   f("both_edit.txt", "h1", 10),
		}
		local := map[string]*FileState{
			"same.txt":      f("same.txt", "h1", 10),
			"srv_edit.txt":  f("srv_edit.txt", "h1", 10),
			"loc_edit.txt":  f("loc_edit.txt", "h2-loc", 12),
			"srv_del.txt":   f("srv_del.txt", "h1", 10),
			"both_edit.txt": f("both_edit.txt", "h2-loc", 12),
			"new_loc.txt":   f("new_loc.txt", "h-new", 5),
		}
		remote := map[string]*FileState{
			"same.txt":      f("same.txt", "h1", 10),
			"srv_edit.txt":  f("srv_edit.txt", "h2-srv", 15),
			"loc_edit.txt":  f("loc_edit.txt", "h1", 10),
			"srv_del.txt":   del("srv_del.txt"),
			"loc_del.txt":   f("loc_del.txt", "h1", 10),
			"both_edit.txt": f("both_edit.txt", "h2-srv", 15),
			"new_srv.txt":   f("new_srv.txt", "h-srv", 7),
		}

		acts := Reconcile(base, local, remote, db.ModeSendReceive, "Pixel 9", now)
		byPath := map[string]Action{}
		for _, a := range acts {
			byPath[a.RelPath] = a
		}

		want := map[string]ActionType{
			"srv_edit.txt":  ActionDownload,
			"loc_edit.txt":  ActionUpload,
			"srv_del.txt":   ActionDeleteLocal,
			"loc_del.txt":   ActionDeleteRemote,
			"both_edit.txt": ActionConflict,
			"new_loc.txt":   ActionUpload,
			"new_srv.txt":   ActionDownload,
		}
		if len(byPath) != len(want) {
			t.Fatalf("got %d actions (%+v), want %d", len(byPath), byPath, len(want))
		}
		for p, wt := range want {
			if byPath[p].Type != wt {
				t.Errorf("%s: got %s, want %s", p, byPath[p].Type, wt)
			}
		}
		if byPath["both_edit.txt"].ConflictName != "both_edit.sync-conflict-20261221-200000-pixel-9.txt" {
			t.Errorf("unexpected conflict name: %q", byPath["both_edit.txt"].ConflictName)
		}
	})

	t.Run("receive_only blocks local edits and extra files", func(t *testing.T) {
		base := map[string]*FileState{
			"book.epub": f("book.epub", "h1", 100),
		}
		local := map[string]*FileState{
			"book.epub": f("book.epub", "h-modified", 101),
			"extra.txt": f("extra.txt", "h-extra", 5),
		}
		remote := map[string]*FileState{
			"book.epub": f("book.epub", "h1", 100),
			"new.epub":  f("new.epub", "h2", 200),
		}
		acts := Reconcile(base, local, remote, db.ModeReceiveOnly, "Pixel", now)
		byPath := map[string]ActionType{}
		for _, a := range acts {
			byPath[a.RelPath] = a.Type
		}
		if byPath["book.epub"] != ActionLocalChangeBlocked ||
			byPath["extra.txt"] != ActionLocalOnlyFile ||
			byPath["new.epub"] != ActionDownload {
			t.Fatalf("unexpected receive_only actions: %+v", byPath)
		}
	})

	t.Run("send_only ignores server additions and overrides server conflicts", func(t *testing.T) {
		base := map[string]*FileState{
			"cam.jpg": f("cam.jpg", "h1", 100),
		}
		local := map[string]*FileState{
			"cam.jpg":  f("cam.jpg", "h2-loc", 110),
			"cam2.jpg": f("cam2.jpg", "h3", 120),
		}
		remote := map[string]*FileState{
			"cam.jpg":     f("cam.jpg", "h2-srv", 105),
			"srv_only.md": f("srv_only.md", "h4", 50),
		}
		acts := Reconcile(base, local, remote, db.ModeSendOnly, "Pixel", now)
		byPath := map[string]ActionType{}
		for _, a := range acts {
			byPath[a.RelPath] = a.Type
		}
		if byPath["cam.jpg"] != ActionUpload ||
			byPath["cam2.jpg"] != ActionUpload ||
			byPath["srv_only.md"] != ActionRemoteDivergedIgnor {
			t.Fatalf("unexpected send_only actions: %+v", byPath)
		}
	})
}
