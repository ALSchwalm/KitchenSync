import { useEffect, useState } from 'react'
import { AlertTriangle, FileText, Folder, FolderPlus, Share2, X } from 'lucide-react'
import { api, formatBytes } from '../api'
import type { DeviceView, FolderMode, FolderView, InspectResponse } from '../types'

export function AddFolderModal({ onCreated, onClose }: { onCreated: () => void; onClose: () => void }) {
  const [label, setLabel] = useState('')
  const [path, setPath] = useState('')
  const [ignores, setIgnores] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  const [suggestions, setSuggestions] = useState<string[]>([])
  const [pathExists, setPathExists] = useState<boolean | null>(null)
  const [showDropdown, setShowDropdown] = useState(false)
  const [activeIdx, setActiveIdx] = useState(0)

  useEffect(() => {
    const timer = setTimeout(() => {
      api
        .completePath(path)
        .then((res) => {
          setSuggestions(res.suggestions)
          setPathExists(path.trim() ? res.exists : null)
          setActiveIdx(0)
        })
        .catch(() => {
          setSuggestions([])
          setPathExists(null)
        })
    }, 120)
    return () => clearTimeout(timer)
  }, [path])

  const pickSuggestion = (dir: string) => {
    setPath(dir.endsWith('/') ? dir : `${dir}/`)
    setShowDropdown(true)
  }

  const handlePathKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (!showDropdown || suggestions.length === 0) return
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (i + 1) % suggestions.length)
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (i - 1 + suggestions.length) % suggestions.length)
    } else if (e.key === 'Tab' || (e.key === 'Enter' && suggestions[activeIdx])) {
      e.preventDefault()
      pickSuggestion(suggestions[activeIdx])
    } else if (e.key === 'Escape') {
      setShowDropdown(false)
    }
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    setLoading(true)
    try {
      await api.createFolder(label, path.replace(/\/+$/, '') || '/', ignores)
      onCreated()
      onClose()
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
      <div className="w-full max-w-md rounded-2xl border border-slate-800 bg-slate-900 p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <FolderPlus className="h-5 w-5 text-emerald-400" />
            <h2 className="text-lg font-semibold text-white">Add Shared Folder</h2>
          </div>
          <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-5 w-5" />
          </button>
        </div>
        <form onSubmit={submit} className="space-y-4">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-400">Folder Label</label>
            <input
              required
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder="e.g. Camera Photos"
              className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white outline-none focus:border-emerald-500"
            />
          </div>
          <div className="relative">
            <div className="mb-1 flex items-center justify-between">
              <label className="text-xs font-medium text-slate-400">Server Directory Path</label>
              {pathExists !== null && (
                <span className={`text-[11px] font-medium ${pathExists ? 'text-emerald-400' : 'text-amber-400'}`}>
                  {pathExists ? 'Existing directory' : 'Will be created'}
                </span>
              )}
            </div>
            <input
              required
              autoComplete="off"
              value={path}
              onFocus={() => setShowDropdown(true)}
              onBlur={() => setTimeout(() => setShowDropdown(false), 150)}
              onKeyDown={handlePathKeyDown}
              onChange={(e) => {
                setPath(e.target.value)
                setShowDropdown(true)
              }}
              placeholder="/sync/photos (type to browse server paths)"
              className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-sm text-white outline-none focus:border-emerald-500"
            />
            {showDropdown && suggestions.length > 0 && (
              <ul className="absolute z-20 mt-1 max-h-48 w-full overflow-y-auto rounded-lg border border-slate-700 bg-slate-950 py-1 shadow-xl">
                {suggestions.map((dir, idx) => (
                  <li key={dir}>
                    <button
                      type="button"
                      onMouseDown={(e) => {
                        e.preventDefault()
                        pickSuggestion(dir)
                      }}
                      className={`flex w-full items-center gap-2 px-3 py-1.5 text-left font-mono text-xs ${
                        idx === activeIdx
                          ? 'bg-emerald-500/20 text-emerald-300'
                          : 'text-slate-300 hover:bg-slate-800'
                      }`}
                    >
                      <Folder className="h-3.5 w-3.5 shrink-0 text-slate-500" />
                      <span className="truncate">{dir}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-400">
              Extra Ignore Patterns (one per line, optional)
            </label>
            <textarea
              rows={3}
              value={ignores}
              onChange={(e) => setIgnores(e.target.value)}
              placeholder={'*.tmp\ncache/**'}
              className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-white outline-none focus:border-emerald-500"
            />
          </div>
          {error && <p className="text-xs text-rose-400">{error}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg border border-slate-700 px-4 py-2 text-sm text-slate-300 hover:bg-slate-800"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={loading}
              className="rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
            >
              {loading ? 'Adding...' : 'Add Folder'}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}

export function ShareFolderModal({
  folder,
  devices,
  onUpdated,
  onClose,
}: {
  folder: FolderView
  devices: DeviceView[]
  onUpdated: () => void
  onClose: () => void
}) {
  const activeDevices = devices.filter((d) => d.status === 'active')
  const linkMap = new Map(folder.devices.map((l) => [l.device_id, l]))

  const toggleShare = async (deviceId: string, shared: boolean, mode: FolderMode) => {
    if (shared) {
      await api.setDeviceFolder(folder.id, deviceId, mode, false)
    } else {
      await api.removeDeviceFolder(folder.id, deviceId)
    }
    onUpdated()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
      <div className="w-full max-w-lg rounded-2xl border border-slate-800 bg-slate-900 p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Share2 className="h-5 w-5 text-emerald-400" />
            <h2 className="text-lg font-semibold text-white">Share &ldquo;{folder.label}&rdquo;</h2>
          </div>
          <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-5 w-5" />
          </button>
        </div>
        {activeDevices.length === 0 ? (
          <p className="py-6 text-center text-sm text-slate-400">No active devices paired yet.</p>
        ) : (
          <div className="space-y-2.5">
            {activeDevices.map((d) => {
              const link = linkMap.get(d.id)
              const shared = Boolean(link)
              return (
                <div
                  key={d.id}
                  className="flex items-center justify-between rounded-xl border border-slate-800 bg-slate-950/70 px-4 py-3"
                >
                  <label className="flex cursor-pointer items-center gap-3">
                    <input
                      type="checkbox"
                      checked={shared}
                      onChange={(e) => toggleShare(d.id, e.target.checked, link?.mode ?? 'send_receive')}
                      className="h-4 w-4 accent-emerald-500"
                    />
                    <div>
                      <div className="text-sm font-medium text-white">{d.name}</div>
                      <div className="text-xs text-slate-400">{d.online ? 'Online' : 'Offline'}</div>
                    </div>
                  </label>
                  {shared && (
                    <select
                      value={link!.mode}
                      onChange={(e) => toggleShare(d.id, true, e.target.value as FolderMode)}
                      className="rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-1.5 text-xs text-white outline-none focus:border-emerald-500"
                    >
                      <option value="send_receive">Send &amp; Receive (Bidirectional)</option>
                      <option value="receive_only">Server → Device (Distribute from Server)</option>
                      <option value="send_only">Device → Server (Backup from Device)</option>
                    </select>
                  )}
                </div>
              )
            })}
          </div>
        )}
        <div className="mt-5 flex justify-end">
          <button onClick={onClose} className="rounded-lg bg-slate-800 px-4 py-2 text-sm text-white hover:bg-slate-700">
            Done
          </button>
        </div>
      </div>
    </div>
  )
}

export function InspectFolderModal({ folder, onClose }: { folder: FolderView; onClose: () => void }) {
  const [data, setData] = useState<InspectResponse | null>(null)
  const [tab, setTab] = useState<'issues' | 'files'>('issues')

  useEffect(() => {
    api.inspectFolder(folder.id).then((res) => {
      setData(res)
      if (res.issues.length === 0) setTab('files')
    })
  }, [folder.id])

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
      <div className="flex max-h-[85vh] w-full max-w-3xl flex-col rounded-2xl border border-slate-800 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-6 py-4">
          <div>
            <h2 className="text-lg font-semibold text-white">Inspect: {folder.label}</h2>
            <p className="font-mono text-xs text-slate-400">{folder.path}</p>
          </div>
          <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-5 w-5" />
          </button>
        </div>

        <div className="flex gap-2 border-b border-slate-800 px-6 py-2">
          <button
            onClick={() => setTab('issues')}
            className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              tab === 'issues' ? 'bg-amber-500/20 text-amber-300' : 'text-slate-400 hover:text-white'
            }`}
          >
            <AlertTriangle className="h-3.5 w-3.5" />
            Sync Issues ({data?.issues.length ?? 0})
          </button>
          <button
            onClick={() => setTab('files')}
            className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              tab === 'files' ? 'bg-emerald-500/20 text-emerald-300' : 'text-slate-400 hover:text-white'
            }`}
          >
            <FileText className="h-3.5 w-3.5" />
            Indexed Files ({data?.files.length ?? 0})
          </button>
        </div>

        <div className="flex-1 overflow-y-auto p-6">
          {!data ? (
            <p className="text-sm text-slate-400">Loading...</p>
          ) : tab === 'issues' ? (
            data.issues.length === 0 ? (
              <div className="rounded-xl border border-emerald-500/20 bg-emerald-500/10 p-6 text-center text-sm text-emerald-300">
                No out-of-sync files, conflicts, or errors reported by any device.
              </div>
            ) : (
              <div className="space-y-2">
                {data.issues.map((iss, idx) => (
                  <div
                    key={`${iss.device_id}-${iss.rel_path}-${idx}`}
                    className="rounded-xl border border-amber-500/30 bg-amber-500/5 p-3"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-xs font-medium text-white">{iss.rel_path}</span>
                      <span className="rounded-full bg-amber-500/20 px-2 py-0.5 text-[11px] font-medium text-amber-300">
                        {iss.state} · {iss.device_name || iss.device_id}
                      </span>
                    </div>
                    <p className="mt-1 text-xs text-slate-300">{iss.error_message}</p>
                  </div>
                ))}
              </div>
            )
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 text-slate-400">
                  <tr>
                    <th className="pb-2 font-medium">Path</th>
                    <th className="pb-2 font-medium">Size</th>
                    <th className="pb-2 font-medium">Seq</th>
                    <th className="pb-2 font-medium">SHA-256</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/60">
                  {data.files.map((f) => (
                    <tr key={f.rel_path} className="hover:bg-slate-800/40">
                      <td className="py-2 font-mono text-slate-200">{f.rel_path}</td>
                      <td className="py-2 text-slate-400">{formatBytes(f.size)}</td>
                      <td className="py-2 text-slate-400">#{f.seq}</td>
                      <td className="py-2 font-mono text-slate-500">{f.sha256.slice(0, 12)}…</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
