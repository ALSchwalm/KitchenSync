package syncengine

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"kitchensync/internal/db"
)

// FileState represents a file's state in Base, Local, or Remote snapshots.
// A nil *FileState or Deleted==true means the file does not exist in that snapshot.
type FileState struct {
	RelPath string
	Size    int64
	MtimeNs int64
	SHA256  string
	Deleted bool
}

func (f *FileState) Exists() bool {
	return f != nil && !f.Deleted
}

func statesEqual(a, b *FileState) bool {
	aExists := a.Exists()
	bExists := b.Exists()
	if !aExists && !bExists {
		return true
	}
	if aExists != bExists {
		return false
	}
	return a.SHA256 == b.SHA256 && a.Size == b.Size
}

type ActionType string

const (
	ActionNoopUpdateBase      ActionType = "update_base"
	ActionDownload            ActionType = "download"
	ActionDeleteLocal         ActionType = "delete_local"
	ActionUpload              ActionType = "upload"
	ActionDeleteRemote        ActionType = "delete_remote"
	ActionConflict            ActionType = "conflict"
	ActionLocalChangeBlocked  ActionType = "local_change_blocked"
	ActionLocalOnlyFile       ActionType = "local_only_file"
	ActionRemoteDivergedIgnor ActionType = "remote_diverged_ignored"
)

type Action struct {
	RelPath      string
	Type         ActionType
	Reason       string
	Base         *FileState
	Local        *FileState
	Remote       *FileState
	ConflictName string
}

// Reconcile computes the deterministic set of sync actions for a folder given
// Base (last synced snapshot), Local (current disk), and Remote (server manifest).
func Reconcile(base, local, remote map[string]*FileState, mode, deviceLabel string, now time.Time) []Action {
	pathsSet := make(map[string]struct{}, len(base)+len(local)+len(remote))
	for p := range base {
		pathsSet[p] = struct{}{}
	}
	for p := range local {
		pathsSet[p] = struct{}{}
	}
	for p := range remote {
		pathsSet[p] = struct{}{}
	}

	paths := make([]string, 0, len(pathsSet))
	for p := range pathsSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var actions []Action
	for _, p := range paths {
		b := base[p]
		l := local[p]
		r := remote[p]

		// 1. Local and Remote already match (covers both already-synced and initial migration of identical files).
		if statesEqual(l, r) {
			if !statesEqual(b, l) {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionNoopUpdateBase,
					Reason:  "local and remote already match; recording base snapshot",
					Base:    b, Local: l, Remote: r,
				})
			}
			continue
		}

		localUnchanged := statesEqual(l, b)
		remoteUnchanged := statesEqual(r, b)

		// 2. Only Remote changed (or exists only on server on initial sync).
		if localUnchanged && !remoteUnchanged {
			if mode == db.ModeSendOnly {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionRemoteDivergedIgnor,
					Reason:  "server changed, but folder is Send Only on this device",
					Base:    b, Local: l, Remote: r,
				})
				continue
			}
			if r.Exists() {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionDownload,
					Reason:  "updated on server",
					Base:    b, Local: l, Remote: r,
				})
			} else {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionDeleteLocal,
					Reason:  "deleted on server",
					Base:    b, Local: l, Remote: r,
				})
			}
			continue
		}

		// 3. Only Local changed (or exists only locally on initial sync).
		if remoteUnchanged && !localUnchanged {
			if mode == db.ModeReceiveOnly {
				if !r.Exists() && l.Exists() {
					actions = append(actions, Action{
						RelPath: p,
						Type:    ActionLocalOnlyFile,
						Reason:  "local-only file in Server → Device folder (not uploaded)",
						Base:    b, Local: l, Remote: r,
					})
					continue
				}
				reason := "local file modified in Receive Only folder"
				if !l.Exists() {
					reason = "local file deleted in Receive Only folder"
				}
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionLocalChangeBlocked,
					Reason:  reason,
					Base:    b, Local: l, Remote: r,
				})
				continue
			}
			if l.Exists() {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionUpload,
					Reason:  "modified locally",
					Base:    b, Local: l, Remote: r,
				})
			} else {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionDeleteRemote,
					Reason:  "deleted locally",
					Base:    b, Local: l, Remote: r,
				})
			}
			continue
		}

		// 4. Both Local and Remote changed independently and differ from each other.
		switch mode {
		case db.ModeReceiveOnly:
			actions = append(actions, Action{
				RelPath: p,
				Type:    ActionLocalChangeBlocked,
				Reason:  "both local and server changed in Receive Only folder; revert local changes to accept server version",
				Base:    b, Local: l, Remote: r,
			})
		case db.ModeSendOnly:
			if l.Exists() {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionUpload,
					Reason:  "local version overrides server in Send Only folder",
					Base:    b, Local: l, Remote: r,
				})
			} else {
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionDeleteRemote,
					Reason:  "local deletion overrides server in Send Only folder",
					Base:    b, Local: l, Remote: r,
				})
			}
		default: // send_receive
			if l.Exists() && r.Exists() {
				actions = append(actions, Action{
					RelPath:      p,
					Type:         ActionConflict,
					Reason:       "modified on both device and server since last sync",
					Base:         b, Local: l, Remote: r,
					ConflictName: BuildConflictPath(p, deviceLabel, now),
				})
			} else if l.Exists() && !r.Exists() {
				// Edited locally while deleted on server -> preserve the edited file by uploading it.
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionUpload,
					Reason:  "modified locally while deleted on server; preserving local edit",
					Base:    b, Local: l, Remote: r,
				})
			} else if !l.Exists() && r.Exists() {
				// Deleted locally while edited on server -> preserve the edited server file by downloading it.
				actions = append(actions, Action{
					RelPath: p,
					Type:    ActionDownload,
					Reason:  "deleted locally while modified on server; preserving server edit",
					Base:    b, Local: l, Remote: r,
				})
			}
		}
	}

	return actions
}

// BuildConflictPath produces a readable conflict filename like "dir/notes.sync-conflict-20261221-204500-pixel.txt".
func BuildConflictPath(relPath, deviceLabel string, now time.Time) string {
	dir := path.Dir(relPath)
	base := path.Base(relPath)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	safeDev := sanitizeLabel(deviceLabel)
	if safeDev == "" {
		safeDev = "device"
	}
	stamp := now.UTC().Format("20060102-150405")
	name := fmt.Sprintf("%s.sync-conflict-%s-%s%s", stem, stamp, safeDev, ext)
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

func sanitizeLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' || r == '_' {
			b.WriteRune('-')
		}
		if b.Len() >= 16 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
