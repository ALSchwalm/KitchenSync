import type { FolderMode, InspectResponse, OverviewResponse } from './types'

async function req<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
    ...init,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error((data as { error?: string }).error || `Request failed (${res.status})`)
  }
  return data as T
}

export const api = {
  authStatus: () =>
    req<{ setup_required: boolean; authenticated: boolean; public_url: string }>('/admin/api/auth/status'),
  setup: (password: string) =>
    req<{ ok: boolean }>('/admin/api/auth/setup', { method: 'POST', body: JSON.stringify({ password }) }),
  login: (password: string) =>
    req<{ ok: boolean }>('/admin/api/auth/login', { method: 'POST', body: JSON.stringify({ password }) }),
  logout: () => req<{ ok: boolean }>('/admin/api/auth/logout', { method: 'POST' }),

  overview: () => req<OverviewResponse>('/admin/api/overview'),

  createPairingToken: (label: string, public_url: string) =>
    req<{ id: string; token: string; uri: string; expires_at: string }>('/admin/api/pairing-tokens', {
      method: 'POST',
      body: JSON.stringify({ label, public_url }),
    }),
  renameDevice: (id: string, name: string) =>
    req<{ ok: boolean }>(`/admin/api/devices/${id}`, {
      method: 'PATCH',
      body: JSON.stringify({ name }),
    }),
  revokeDevice: (id: string) => req<{ ok: boolean }>(`/admin/api/devices/${id}/revoke`, { method: 'POST' }),
  deleteDevice: (id: string) => req<{ ok: boolean }>(`/admin/api/devices/${id}`, { method: 'DELETE' }),

  createFolder: (label: string, path: string, ignore_patterns: string) =>
    req('/admin/api/folders', {
      method: 'POST',
      body: JSON.stringify({ label, path, ignore_patterns }),
    }),
  updateFolder: (id: string, label: string, ignore_patterns: string, paused: boolean) =>
    req(`/admin/api/folders/${id}`, {
      method: 'PATCH',
      body: JSON.stringify({ label, ignore_patterns, paused }),
    }),
  deleteFolder: (id: string) => req(`/admin/api/folders/${id}`, { method: 'DELETE' }),
  rescanFolder: (id: string) => req(`/admin/api/folders/${id}/rescan`, { method: 'POST' }),
  inspectFolder: (id: string) => req<InspectResponse>(`/admin/api/folders/${id}/inspect`),

  setDeviceFolder: (folderId: string, deviceId: string, mode: FolderMode, paused = false) =>
    req(`/admin/api/folders/${folderId}/devices/${deviceId}`, {
      method: 'PUT',
      body: JSON.stringify({ mode, paused }),
    }),
  removeDeviceFolder: (folderId: string, deviceId: string) =>
    req(`/admin/api/folders/${folderId}/devices/${deviceId}`, { method: 'DELETE' }),

  completePath: (q: string) =>
    req<{ query: string; exists: boolean; suggestions: string[] }>(
      `/admin/api/fs/complete?q=${encodeURIComponent(q)}`,
    ),
}

export function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  return `${(bytes / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function modeLabel(mode: FolderMode): string {
  switch (mode) {
    case 'send_only':
      return 'Device → Server'
    case 'receive_only':
      return 'Server → Device'
    default:
      return 'Send & Receive'
  }
}

export function modeBadgeClass(mode: FolderMode): string {
  switch (mode) {
    case 'send_only':
      return 'bg-sky-500/15 text-sky-300 border-sky-500/30'
    case 'receive_only':
      return 'bg-violet-500/15 text-violet-300 border-violet-500/30'
    default:
      return 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30'
  }
}
