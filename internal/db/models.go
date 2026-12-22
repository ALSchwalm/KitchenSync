package db

import "time"

const (
	DeviceStatusActive  = "active"
	DeviceStatusRevoked = "revoked"

	ModeSendReceive = "send_receive"
	ModeSendOnly    = "send_only"
	ModeReceiveOnly = "receive_only"
)

func ValidFolderMode(mode string) bool {
	switch mode {
	case ModeSendReceive, ModeSendOnly, ModeReceiveOnly:
		return true
	default:
		return false
	}
}

type Device struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	Status     string     `json:"status"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	LastAddr   string     `json:"last_addr"`
	AppVersion string     `json:"app_version"`
	CreatedAt  time.Time  `json:"created_at"`
}

type PairingToken struct {
	ID        string     `json:"id"`
	TokenHash string     `json:"-"`
	Label     string     `json:"label"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type Folder struct {
	ID             string    `json:"id"`
	Label          string    `json:"label"`
	Path           string    `json:"path"`
	Paused         bool      `json:"paused"`
	IgnorePatterns string    `json:"ignore_patterns"`
	CurrentSeq     int64     `json:"current_seq"`
	CreatedAt      time.Time `json:"created_at"`
}

type DeviceFolder struct {
	DeviceID      string `json:"device_id"`
	FolderID      string `json:"folder_id"`
	Mode          string `json:"mode"`
	Paused        bool   `json:"paused"`
	LastSyncedSeq int64  `json:"last_synced_seq"`
}

type DeviceFolderView struct {
	DeviceFolder
	DeviceName  string `json:"device_name,omitempty"`
	FolderLabel string `json:"folder_label,omitempty"`
	FolderPath  string `json:"folder_path,omitempty"`
	CurrentSeq  int64  `json:"current_seq,omitempty"`
}

type FileEntry struct {
	FolderID        string    `json:"folder_id"`
	RelPath         string    `json:"rel_path"`
	Size            int64     `json:"size"`
	MtimeNs         int64     `json:"mtime_ns"`
	SHA256          string    `json:"sha256"`
	Deleted         bool      `json:"deleted"`
	Seq             int64     `json:"seq"`
	UpdatedByDevice string    `json:"updated_by_device"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type DeviceFileStatus struct {
	DeviceID     string    `json:"device_id"`
	DeviceName   string    `json:"device_name,omitempty"`
	FolderID     string    `json:"folder_id"`
	RelPath      string    `json:"rel_path"`
	State        string    `json:"state"`
	ErrorMessage string    `json:"error_message"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Event struct {
	ID        int64     `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`
	DeviceID  string    `json:"device_id,omitempty"`
	FolderID  string    `json:"folder_id,omitempty"`
	RelPath   string    `json:"rel_path,omitempty"`
	Message   string    `json:"message"`
}

type FolderStats struct {
	FileCount  int64 `json:"file_count"`
	TotalBytes int64 `json:"total_bytes"`
	IssueCount int64 `json:"issue_count"`
}
