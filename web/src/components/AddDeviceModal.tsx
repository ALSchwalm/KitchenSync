import { useEffect, useState } from 'react'
import { QRCodeSVG } from 'qrcode.react'
import { Check, Copy, QrCode, X } from 'lucide-react'
import { api } from '../api'

interface Props {
  defaultPublicUrl: string
  onClose: () => void
}

export function AddDeviceModal({ defaultPublicUrl, onClose }: Props) {
  const [label, setLabel] = useState('')
  const [publicUrl, setPublicUrl] = useState(defaultPublicUrl || window.location.origin)
  const [pairing, setPairing] = useState<{ uri: string; expires_at: string } | null>(null)
  const [remaining, setRemaining] = useState(0)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    if (!pairing) return
    const tick = () => {
      const ms = new Date(pairing.expires_at).getTime() - Date.now()
      setRemaining(Math.max(0, Math.floor(ms / 1000)))
    }
    tick()
    const id = setInterval(tick, 1000)
    return () => clearInterval(id)
  }, [pairing])

  const generate = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    setLoading(true)
    try {
      const res = await api.createPairingToken(label, publicUrl)
      setPairing({ uri: res.uri, expires_at: res.expires_at })
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }

  const copyUri = async () => {
    if (!pairing) return
    await navigator.clipboard.writeText(pairing.uri)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm">
      <div className="w-full max-w-md rounded-2xl border border-slate-800 bg-slate-900 p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <QrCode className="h-5 w-5 text-emerald-400" />
            <h2 className="text-lg font-semibold text-white">Pair New Device</h2>
          </div>
          <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-5 w-5" />
          </button>
        </div>

        {!pairing ? (
          <form onSubmit={generate} className="space-y-4">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-400">Device Name (optional)</label>
              <input
                type="text"
                value={label}
                onChange={(e) => setLabel(e.target.value)}
                placeholder="e.g. Pixel 9"
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white outline-none focus:border-emerald-500"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-400">
                Server Public URL (reachable by phone)
              </label>
              <input
                type="url"
                required
                value={publicUrl}
                onChange={(e) => setPublicUrl(e.target.value)}
                placeholder="https://sync.example.com"
                className="w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-white outline-none focus:border-emerald-500"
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
                {loading ? 'Generating...' : 'Generate Pairing QR'}
              </button>
            </div>
          </form>
        ) : (
          <div className="flex flex-col items-center space-y-4">
            <p className="text-center text-xs text-slate-400">
              Scan this single-use QR code in the KitchenSync Android app.
            </p>
            <div className="rounded-xl bg-white p-4">
              <QRCodeSVG value={pairing.uri} size={220} />
            </div>
            <div className="text-xs font-medium text-amber-400">
              {remaining > 0
                ? `Expires in ${Math.floor(remaining / 60)}:${String(remaining % 60).padStart(2, '0')}`
                : 'Token expired — generate a new one'}
            </div>
            <div className="flex w-full items-center gap-2">
              <input
                readOnly
                value={pairing.uri}
                className="flex-1 truncate rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-slate-300"
              />
              <button
                onClick={copyUri}
                className="flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-3 py-2 text-xs font-medium text-white hover:bg-slate-700"
              >
                {copied ? <Check className="h-4 w-4 text-emerald-400" /> : <Copy className="h-4 w-4" />}
                {copied ? 'Copied' : 'Copy'}
              </button>
            </div>
            <button
              onClick={onClose}
              className="w-full rounded-lg bg-slate-800 py-2 text-sm font-medium text-white hover:bg-slate-700"
            >
              Done
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
