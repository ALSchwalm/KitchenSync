export type FolderMode = 'send_receive' | 'send_only' | 'receive_only'

export interface DeviceFolderView {
  device_id: string
  folder_id: string
  mode: FolderMode
  paused: boolean
  last_synced_seq: number
  device_name?: string
  folder_label?: string
  folder_path?: string
  current_seq?: number
}

export interface DeviceView {
  id: string
  name: string
  status: 'active' | 'revoked'
  last_seen_at?: string
  last_addr: string
  app_version: string
  created_at: string
  online: boolean
  folders: DeviceFolderView[]
}

export interface DeviceFileStatus {
  device_id: string
  device_name?: string
  folder_id: string
  rel_path: string
  state: string
  error_message: string
  updated_at: string
}

export interface FolderView {
  id: string
  label: string
  path: string
  paused: boolean
  ignore_patterns: string
  current_seq: number
  created_at: string
  stats: {
    file_count: number
    total_bytes: number
    issue_count: number
  }
  devices: DeviceFolderView[]
  issues: DeviceFileStatus[]
}

export interface SyncEvent {
  id: number
  timestamp: string
  level: 'info' | 'warn' | 'error'
  device_id?: string
  folder_id?: string
  rel_path?: string
  message: string
}

export interface ActiveTransfer {
  id: string
  device_id: string
  device_name: string
  folder_id: string
  rel_path: string
  direction: 'download' | 'upload'
  bytes_transferred: number
  total_bytes: number
  batch_completed_bytes?: number
  batch_total_bytes?: number
  batch_file_index?: number
  batch_total_files?: number
  bytes_per_sec: number
  started_at: string
}

export interface OverviewResponse {
  devices: DeviceView[]
  folders: FolderView[]
  events: SyncEvent[]
  active_transfers: ActiveTransfer[]
  public_url: string
}

export interface FileEntry {
  folder_id: string
  rel_path: string
  size: number
  mtime_ns: number
  sha256: string
  deleted: boolean
  seq: number
  updated_by_device: string
  updated_at: string
}

export interface InspectResponse {
  folder_id: string
  current_seq: number
  files: FileEntry[]
  issues: DeviceFileStatus[]
}
