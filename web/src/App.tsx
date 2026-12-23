import { useCallback, useEffect, useState } from 'react'
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  Folder,
  FolderPlus,
  LogOut,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Share2,
  ShieldOff,
  Smartphone,
  Trash2,
} from 'lucide-react'
import { api, formatBytes, modeBadgeClass, modeLabel } from './api'
import type { ActiveTransfer, FolderView, OverviewResponse } from './types'
import { AddDeviceModal } from './components/AddDeviceModal'
import { AddFolderModal, InspectFolderModal, ShareFolderModal } from './components/FolderModals'
import { KitchenSyncLogo } from './components/Logo'

export default function App() {
  const [auth, setAuth] = useState<{ loading: boolean; setupRequired: boolean; authenticated: boolean }>({
    loading: true,
    setupRequired: false,
    authenticated: false,
  })
  const [password, setPassword] = useState('')
  const [authError, setAuthError] = useState('')

  const [overview, setOverview] = useState<OverviewResponse | null>(null)
  const [activeTransfers, setActiveTransfers] = useState<ActiveTransfer[]>([])
  const [tab, setTab] = useState<'dashboard' | 'logs'>('dashboard')
  const [logFilter, setLogFilter] = useState('')

  const [showAddDevice, setShowAddDevice] = useState(false)
  const [showAddFolder, setShowAddFolder] = useState(false)
  const [shareFolder, setShareFolder] = useState<FolderView | null>(null)
  const [inspectFolder, setInspectFolder] = useState<FolderView | null>(null)

  const refresh = useCallback(async () => {
    try {
      const ov = await api.overview()
      setOverview(ov)
      setActiveTransfers(ov.active_transfers ?? [])
      setShareFolder((prev) => (prev ? ov.folders.find((f) => f.id === prev.id) ?? null : null))
    } catch {
      // handled by auth check
    }
  }, [])

  useEffect(() => {
    api.authStatus().then((st) => {
      setAuth({ loading: false, setupRequired: st.setup_required, authenticated: st.authenticated })
    })
  }, [])

  useEffect(() => {
    if (!auth.authenticated) return
    refresh()
    const es = new EventSource('/admin/api/events/stream')
    es.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data) as { type?: string; data?: unknown }
        if (msg.type === 'transfers' && Array.isArray(msg.data)) {
          setActiveTransfers(msg.data as ActiveTransfer[])
          return
        }
      } catch {
        // fallback to full refresh
      }
      refresh()
    }
    return () => es.close()
  }, [auth.authenticated, refresh])

  const submitAuth = async (e: React.FormEvent) => {
    e.preventDefault()
    setAuthError('')
    try {
      if (auth.setupRequired) {
        await api.setup(password)
      } else {
        await api.login(password)
      }
      setPassword('')
      setAuth({ loading: false, setupRequired: false, authenticated: true })
    } catch (err) {
      setAuthError((err as Error).message)
    }
  }

  const handleLogout = async () => {
    await api.logout()
    setAuth({ loading: false, setupRequired: false, authenticated: false })
    setOverview(null)
  }

  if (auth.loading) {
    return <div className="flex min-h-screen items-center justify-center text-slate-400">Loading KitchenSync...</div>
  }

  if (!auth.authenticated) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-slate-950 p-4">
        <form
          onSubmit={submitAuth}
          className="w-full max-w-sm space-y-4 rounded-2xl border border-slate-800 bg-slate-900 p-8 shadow-2xl"
        >
          <div className="flex items-center gap-3">
            <KitchenSyncLogo className="h-11 w-11 shrink-0" />
            <div>
              <h1 className="text-xl font-bold text-white">KitchenSync</h1>
              <p className="text-xs text-slate-400">
                {auth.setupRequired ? 'Create an admin password to get started' : 'Sign in to manage sync'}
              </p>
            </div>
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-400">Admin Password</label>
            <input
              type="password"
              required
              minLength={6}
              autoFocus
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white outline-none focus:border-emerald-500"
            />
          </div>
          {authError && <p className="text-xs text-rose-400">{authError}</p>}
          <button
            type="submit"
            className="w-full rounded-lg bg-emerald-600 py-2.5 text-sm font-semibold text-white hover:bg-emerald-500"
          >
            {auth.setupRequired ? 'Set Password & Continue' : 'Sign In'}
          </button>
        </form>
      </div>
    )
  }

  const devices = overview?.devices ?? []
  const folders = overview?.folders ?? []
  const events = overview?.events ?? []
  const deviceById = new Map(devices.map((d) => [d.id, d]))
  const onlineCount = devices.filter((d) => d.online).length
  const totalIssues = folders.reduce((acc, f) => acc + f.stats.issue_count, 0)
  const isLinkPending = (f: FolderView, lastSyncedSeq: number) =>
    lastSyncedSeq < 0 || lastSyncedSeq < f.current_seq
  const pendingCount = folders.reduce(
    (acc, f) => acc + f.devices.filter((l) => isLinkPending(f, l.last_synced_seq)).length,
    0,
  )

  const filteredEvents = events.filter(
    (ev) =>
      !logFilter ||
      ev.message.toLowerCase().includes(logFilter.toLowerCase()) ||
      (ev.rel_path ?? '').toLowerCase().includes(logFilter.toLowerCase()),
  )

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      {/* Header */}
      <header className="sticky top-0 z-30 border-b border-slate-800/80 bg-slate-950/90 backdrop-blur">
        <div className="mx-auto flex max-w-6xl items-center justify-between px-4 py-3.5">
          <div className="flex items-center gap-6">
            <div className="flex items-center gap-2.5">
              <KitchenSyncLogo className="h-9 w-9 shrink-0" />
              <span className="text-base font-bold tracking-tight text-white">KitchenSync</span>
            </div>
            <nav className="flex gap-1">
              <button
                onClick={() => setTab('dashboard')}
                className={`rounded-lg px-3 py-1.5 text-sm font-medium ${
                  tab === 'dashboard' ? 'bg-slate-800 text-white' : 'text-slate-400 hover:text-white'
                }`}
              >
                Dashboard
              </button>
              <button
                onClick={() => setTab('logs')}
                className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium ${
                  tab === 'logs' ? 'bg-slate-800 text-white' : 'text-slate-400 hover:text-white'
                }`}
              >
                <Activity className="h-4 w-4" />
                Activity Log
              </button>
            </nav>
          </div>
          <div className="flex items-center gap-2">
            <button
              onClick={refresh}
              title="Refresh"
              className="rounded-lg border border-slate-800 p-2 text-slate-400 hover:bg-slate-800 hover:text-white"
            >
              <RefreshCw className="h-4 w-4" />
            </button>
            <button
              onClick={handleLogout}
              className="flex items-center gap-1.5 rounded-lg border border-slate-800 px-3 py-1.5 text-xs font-medium text-slate-300 hover:bg-slate-800"
            >
              <LogOut className="h-3.5 w-3.5" />
              Sign Out
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-6xl px-4 py-6">
        {tab === 'dashboard' ? (
          <div className="space-y-6">
            {/* Summary cards */}
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <div className="rounded-2xl border border-slate-800 bg-slate-900/60 p-4">
                <div className="text-xs font-medium text-slate-400">Connected Devices</div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-2xl font-bold text-white">{onlineCount}</span>
                  <span className="text-xs text-slate-400">of {devices.length} paired</span>
                </div>
              </div>
              <div className="rounded-2xl border border-slate-800 bg-slate-900/60 p-4">
                <div className="text-xs font-medium text-slate-400">Shared Folders</div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-2xl font-bold text-white">{folders.length}</span>
                  <span className="text-xs text-slate-400">
                    {folders.reduce((a, f) => a + f.stats.file_count, 0)} files indexed
                  </span>
                </div>
              </div>
              <div
                onClick={() => {
                  const firstWithIssues = folders.find((f) => f.issues.length > 0 || f.stats.issue_count > 0)
                  if (firstWithIssues) setInspectFolder(firstWithIssues)
                }}
                className={`rounded-2xl border p-4 transition ${
                  totalIssues > 0
                    ? 'cursor-pointer border-amber-500/40 bg-amber-500/5 hover:border-amber-400/70'
                    : 'border-slate-800 bg-slate-900/60'
                }`}
              >
                <div className="flex items-center justify-between text-xs font-medium text-slate-400">
                  <span>Sync Health</span>
                  {totalIssues > 0 && <span className="text-[11px] text-amber-400">Click to inspect →</span>}
                </div>
                <div className="mt-1 flex items-center gap-2">
                  {totalIssues > 0 ? (
                    <>
                      <AlertTriangle className="h-5 w-5 text-amber-400" />
                      <span className="text-lg font-semibold text-amber-300">{totalIssues} Issue(s)</span>
                    </>
                  ) : activeTransfers.length > 0 ? (
                    <>
                      <RefreshCw className="h-5 w-5 animate-spin text-sky-400" />
                      <span className="text-lg font-semibold text-sky-300">
                        Syncing ({activeTransfers.length})
                      </span>
                    </>
                  ) : pendingCount > 0 ? (
                    <>
                      <RefreshCw className="h-5 w-5 text-sky-400" />
                      <span className="text-lg font-semibold text-sky-300">
                        Pending Sync ({pendingCount})
                      </span>
                    </>
                  ) : (
                    <>
                      <CheckCircle2 className="h-5 w-5 text-emerald-400" />
                      <span className="text-lg font-semibold text-emerald-400">All Synced</span>
                    </>
                  )}
                </div>
              </div>
            </div>

            {/* Live Active Transfers */}
            {activeTransfers.length > 0 && (
              <div className="space-y-2 rounded-2xl border border-sky-500/30 bg-sky-500/5 p-4">
                <div className="flex items-center justify-between text-xs font-semibold uppercase tracking-wider text-sky-300">
                  <span>Active Transfers ({activeTransfers.length})</span>
                  <span>
                    {formatBytes(activeTransfers.reduce((a, t) => a + t.bytes_per_sec, 0))}/s total
                  </span>
                </div>
                {activeTransfers.map((tr) => {
                  const pct =
                    tr.total_bytes > 0
                      ? Math.min(100, Math.round((tr.bytes_transferred / tr.total_bytes) * 100))
                      : 0
                  const hasBatch = (tr.batch_total_bytes ?? 0) > 0
                  const batchDone = (tr.batch_completed_bytes ?? 0) + tr.bytes_transferred
                  const batchTotal = tr.batch_total_bytes ?? 0
                  const batchPct =
                    hasBatch ? Math.min(100, Math.round((batchDone / batchTotal) * 100)) : 0
                  return (
                    <div key={tr.id} className="rounded-xl border border-slate-800 bg-slate-900/80 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                        <div className="flex items-center gap-2">
                          <span className="rounded bg-sky-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-sky-300">
                            {tr.direction === 'download' ? 'Server → Device' : 'Device → Server'}
                          </span>
                          <span className="font-mono font-medium text-white">{tr.rel_path}</span>
                          <span className="text-slate-400">· {tr.device_name}</span>
                        </div>
                        <div className="font-mono text-sky-300">
                          {formatBytes(tr.bytes_transferred)}
                          {tr.total_bytes > 0 ? ` / ${formatBytes(tr.total_bytes)} (${pct}%)` : ''} ·{' '}
                          {formatBytes(tr.bytes_per_sec)}/s
                        </div>
                      </div>
                      {tr.total_bytes > 0 && (
                        <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                          <div
                            className="h-full rounded-full bg-sky-400 transition-all duration-200"
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                      )}
                      {hasBatch && (
                        <div className="mt-2 border-t border-slate-800/80 pt-2">
                          <div className="flex items-center justify-between text-[11px] text-slate-400">
                            <span>
                              Overall sync
                              {tr.batch_total_files
                                ? ` (file ${tr.batch_file_index ?? 1} of ${tr.batch_total_files})`
                                : ''}
                            </span>
                            <span className="font-mono text-slate-300">
                              {formatBytes(batchDone)} / {formatBytes(batchTotal)} ({batchPct}%)
                            </span>
                          </div>
                          <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-slate-800">
                            <div
                              className="h-full rounded-full bg-emerald-400 transition-all duration-200"
                              style={{ width: `${batchPct}%` }}
                            />
                          </div>
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            )}

            {/* Two-column Syncthing-style layout: Folders + Devices */}
            <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
              {/* Folders */}
              <section className="space-y-3 lg:col-span-7">
                <div className="flex items-center justify-between">
                  <h2 className="flex items-center gap-2 text-sm font-semibold uppercase tracking-wider text-slate-400">
                    <Folder className="h-4 w-4 text-emerald-400" />
                    Folders
                  </h2>
                  <button
                    onClick={() => setShowAddFolder(true)}
                    className="flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500"
                  >
                    <FolderPlus className="h-3.5 w-3.5" />
                    Add Folder
                  </button>
                </div>

                {folders.length === 0 ? (
                  <div className="rounded-2xl border border-dashed border-slate-800 p-8 text-center text-sm text-slate-500">
                    No folders yet. Add an existing or new directory on your server to start syncing.
                  </div>
                ) : (
                  folders.map((f) => (
                    <div
                      key={f.id}
                      className="rounded-2xl border border-slate-800 bg-slate-900/70 p-4 transition hover:border-slate-700"
                    >
                      <div className="flex items-start justify-between gap-3">
                        <div>
                          <div className="flex items-center gap-2">
                            <h3 className="font-semibold text-white">{f.label}</h3>
                            {f.stats.issue_count > 0 ? (
                              <button
                                onClick={() => setInspectFolder(f)}
                                className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-300 hover:bg-amber-500/25"
                              >
                                {f.stats.issue_count} issue{f.stats.issue_count > 1 ? 's' : ''} — inspect
                              </button>
                            ) : activeTransfers.some((t) => t.folder_id === f.id) ? (
                              <span className="rounded-full bg-sky-500/20 px-2 py-0.5 text-[11px] font-medium text-sky-300">
                                Syncing
                              </span>
                            ) : f.devices.length === 0 ? (
                              <span className="rounded-full bg-slate-800 px-2 py-0.5 text-[11px] font-medium text-slate-400">
                                Unshared
                              </span>
                            ) : f.devices.some((l) => isLinkPending(f, l.last_synced_seq)) ? (
                              <span className="rounded-full bg-sky-500/15 px-2 py-0.5 text-[11px] font-medium text-sky-300">
                                Pending Sync
                              </span>
                            ) : (
                              <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                                Up to Date
                              </span>
                            )}
                          </div>
                          <p className="mt-0.5 font-mono text-xs text-slate-400">{f.path}</p>
                        </div>
                        <div className="flex items-center gap-1">
                          <button
                            onClick={() => api.rescanFolder(f.id).then(refresh)}
                            title="Rescan Folder"
                            className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
                          >
                            <RefreshCw className="h-4 w-4" />
                          </button>
                          <button
                            onClick={() => setShareFolder(f)}
                            title="Share with Devices"
                            className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
                          >
                            <Share2 className="h-4 w-4" />
                          </button>
                          <button
                            onClick={() => setInspectFolder(f)}
                            title="Inspect Files & Sync Issues"
                            className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
                          >
                            <Search className="h-4 w-4" />
                          </button>
                          <button
                            onClick={() => {
                              if (confirm(`Remove "${f.label}" from KitchenSync? (Files on disk will NOT be deleted.)`)) {
                                api.deleteFolder(f.id).then(refresh)
                              }
                            }}
                            title="Remove Folder"
                            className="rounded-lg p-1.5 text-slate-500 hover:bg-rose-500/10 hover:text-rose-400"
                          >
                            <Trash2 className="h-4 w-4" />
                          </button>
                        </div>
                      </div>

                      <div className="mt-3 flex flex-wrap items-center gap-4 text-xs text-slate-400">
                        <span>{f.stats.file_count} files</span>
                        <span>{formatBytes(f.stats.total_bytes)}</span>
                        <span>Seq #{f.current_seq}</span>
                      </div>

                      {/* Inline issues preview so sync problems are never hidden */}
                      {f.issues.length > 0 && (
                        <div className="mt-3 space-y-1.5 rounded-xl border border-amber-500/30 bg-amber-500/5 p-2.5">
                          {f.issues.slice(0, 3).map((iss, idx) => (
                            <div key={`${iss.device_id}-${iss.rel_path}-${idx}`} className="text-xs">
                              <div className="flex items-center justify-between gap-2">
                                <span className="truncate font-mono font-medium text-amber-200">{iss.rel_path}</span>
                                <span className="shrink-0 rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-medium text-amber-300">
                                  {iss.device_name || iss.device_id} · {iss.state}
                                </span>
                              </div>
                              <p className="mt-0.5 text-[11px] text-slate-300">{iss.error_message}</p>
                            </div>
                          ))}
                          {f.issues.length > 3 && (
                            <button
                              onClick={() => setInspectFolder(f)}
                              className="text-[11px] font-medium text-amber-400 hover:underline"
                            >
                              View all {f.issues.length} issues →
                            </button>
                          )}
                        </div>
                      )}

                      {/* Shared devices */}
                      <div className="mt-3 flex flex-wrap gap-1.5 border-t border-slate-800/80 pt-3">
                        {f.devices.length === 0 ? (
                          <span className="text-xs text-slate-500">Not shared with any devices yet</span>
                        ) : (
                          f.devices.map((link) => {
                            const dev = deviceById.get(link.device_id)
                            const pending = isLinkPending(f, link.last_synced_seq)
                            const syncHint =
                              link.last_synced_seq < 0
                                ? dev?.online
                                  ? 'waiting for initial sync'
                                  : 'never synced · offline'
                                : pending
                                  ? dev?.online
                                    ? `syncing (${link.last_synced_seq}/${f.current_seq})`
                                    : `behind (${link.last_synced_seq}/${f.current_seq}) · offline`
                                  : 'synced'
                            return (
                              <span
                                key={link.device_id}
                                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium ${modeBadgeClass(link.mode)}`}
                              >
                                {link.device_name} · {modeLabel(link.mode)}
                                <span className="opacity-75">({syncHint})</span>
                              </span>
                            )
                          })
                        )}
                      </div>
                    </div>
                  ))
                )}
              </section>

              {/* Devices */}
              <section className="space-y-3 lg:col-span-5">
                <div className="flex items-center justify-between">
                  <h2 className="flex items-center gap-2 text-sm font-semibold uppercase tracking-wider text-slate-400">
                    <Smartphone className="h-4 w-4 text-emerald-400" />
                    Devices
                  </h2>
                  <button
                    onClick={() => setShowAddDevice(true)}
                    className="flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    Add Device
                  </button>
                </div>

                {devices.length === 0 ? (
                  <div className="rounded-2xl border border-dashed border-slate-800 p-8 text-center text-sm text-slate-500">
                    No devices paired yet. Click &ldquo;Add Device&rdquo; to generate a pairing QR code.
                  </div>
                ) : (
                  devices.map((d) => {
                    const transferringWithoutWS =
                      !d.online &&
                      d.status === 'active' &&
                      activeTransfers.some((t) => t.device_id === d.id)
                    return (
                    <div
                      key={d.id}
                      className={`rounded-2xl border p-4 ${
                        d.status === 'revoked'
                          ? 'border-rose-900/50 bg-rose-950/10 opacity-70'
                          : transferringWithoutWS
                            ? 'border-amber-500/40 bg-amber-500/5'
                            : 'border-slate-800 bg-slate-900/70'
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex items-center gap-2.5">
                          <span
                            className={`h-2.5 w-2.5 rounded-full ${
                              d.status === 'revoked'
                                ? 'bg-rose-500'
                                : d.online
                                  ? 'bg-emerald-400 shadow-[0_0_8px_rgba(52,211,153,0.7)]'
                                  : transferringWithoutWS
                                    ? 'bg-amber-400'
                                    : 'bg-slate-600'
                            }`}
                          />
                          <div>
                            <div className="font-semibold text-white">{d.name}</div>
                            <div className="text-xs text-slate-400">
                              {d.status === 'revoked'
                                ? 'Revoked'
                                : d.online
                                  ? `Connected (WebSocket) · ${d.last_addr || 'unknown'}`
                                  : transferringWithoutWS
                                    ? `Syncing over HTTP (${d.last_addr || 'unknown'}) · WebSocket not connected`
                                    : d.last_seen_at
                                      ? `Last seen ${new Date(d.last_seen_at).toLocaleString()}`
                                      : 'Never connected'}
                            </div>
                          </div>
                        </div>
                        <div className="flex items-center gap-1">
                          <button
                            onClick={() => {
                              const next = prompt('Rename device:', d.name)
                              if (next && next.trim() && next.trim() !== d.name) {
                                api.renameDevice(d.id, next.trim()).then(refresh)
                              }
                            }}
                            title="Rename Device"
                            className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-white"
                          >
                            <Pencil className="h-4 w-4" />
                          </button>
                          {d.status === 'active' && (
                            <button
                              onClick={() => {
                                if (confirm(`Revoke access for "${d.name}"? It will be disconnected immediately.`)) {
                                  api.revokeDevice(d.id).then(refresh)
                                }
                              }}
                              title="Revoke Access"
                              className="rounded-lg p-1.5 text-slate-400 hover:bg-amber-500/10 hover:text-amber-400"
                            >
                              <ShieldOff className="h-4 w-4" />
                            </button>
                          )}
                          <button
                            onClick={() => {
                              if (confirm(`Delete device "${d.name}"?`)) {
                                api.deleteDevice(d.id).then(refresh)
                              }
                            }}
                            title="Delete Device"
                            className="rounded-lg p-1.5 text-slate-500 hover:bg-rose-500/10 hover:text-rose-400"
                          >
                            <Trash2 className="h-4 w-4" />
                          </button>
                        </div>
                      </div>

                      {transferringWithoutWS && (
                        <p className="mt-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-200">
                          Device is syncing over HTTP without an active WebSocket (normal for background WorkManager sync; if the app is open, check reverse proxy <code className="font-mono">Upgrade</code> / <code className="font-mono">Connection</code> headers).
                        </p>
                      )}

                      {d.folders.length > 0 && (
                        <div className="mt-3 flex flex-wrap gap-1.5 border-t border-slate-800/80 pt-2.5">
                          {d.folders.map((l) => (
                            <span
                              key={l.folder_id}
                              className={`rounded-full border px-2 py-0.5 text-[11px] ${modeBadgeClass(l.mode)}`}
                            >
                              {l.folder_label} ({modeLabel(l.mode)})
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                    )
                  })
                )}
              </section>
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="flex items-center justify-between gap-4">
              <h2 className="text-lg font-semibold text-white">Activity &amp; Diagnostics Log</h2>
              <input
                value={logFilter}
                onChange={(e) => setLogFilter(e.target.value)}
                placeholder="Filter by file path or message..."
                className="w-72 rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-white outline-none focus:border-emerald-500"
              />
            </div>
            <div className="overflow-hidden rounded-2xl border border-slate-800 bg-slate-900/60">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 bg-slate-900 text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Time</th>
                    <th className="px-4 py-2.5 font-medium">Level</th>
                    <th className="px-4 py-2.5 font-medium">Path</th>
                    <th className="px-4 py-2.5 font-medium">Message</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/60">
                  {filteredEvents.map((ev) => (
                    <tr key={ev.id} className="hover:bg-slate-800/30">
                      <td className="whitespace-nowrap px-4 py-2 text-slate-400">
                        {new Date(ev.timestamp).toLocaleTimeString()}
                      </td>
                      <td className="px-4 py-2">
                        <span
                          className={`rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase ${
                            ev.level === 'error'
                              ? 'bg-rose-500/20 text-rose-300'
                              : ev.level === 'warn'
                                ? 'bg-amber-500/20 text-amber-300'
                                : 'bg-slate-800 text-slate-300'
                          }`}
                        >
                          {ev.level}
                        </span>
                      </td>
                      <td className="px-4 py-2 font-mono text-slate-300">{ev.rel_path || '—'}</td>
                      <td className="px-4 py-2 text-slate-200">{ev.message}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </main>

      {showAddDevice && (
        <AddDeviceModal defaultPublicUrl={overview?.public_url || ''} onClose={() => setShowAddDevice(false)} />
      )}
      {showAddFolder && <AddFolderModal onCreated={refresh} onClose={() => setShowAddFolder(false)} />}
      {shareFolder && (
        <ShareFolderModal folder={shareFolder} devices={devices} onUpdated={refresh} onClose={() => setShareFolder(null)} />
      )}
      {inspectFolder && <InspectFolderModal folder={inspectFolder} onClose={() => setInspectFolder(null)} />}
    </div>
  )
}
