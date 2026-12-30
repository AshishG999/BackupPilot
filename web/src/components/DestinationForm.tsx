import { useState } from 'react'
import { Cloud, FolderOpen, Plus, PlugZap, Save, Trash2 } from 'lucide-react'
import { post, put } from '../api'
import type { DestConfig, DestType, Destination, TestResult } from '../types'
import { Alert, cx, Field, Spinner, TestResultView, Toggle, useToast } from '../ui'

const S3_CLASSES: [string, string][] = [
  ['STANDARD', 'Standard — frequent access'],
  ['INTELLIGENT_TIERING', 'Intelligent-Tiering — automatic'],
  ['STANDARD_IA', 'Standard-IA — infrequent (30-day min)'],
  ['ONEZONE_IA', 'One Zone-IA — single AZ (30-day min)'],
  ['GLACIER_IR', 'Glacier Instant Retrieval (90-day min)'],
  ['GLACIER', 'Glacier Flexible — needs rehydration (90-day min)'],
  ['DEEP_ARCHIVE', 'Glacier Deep Archive — needs rehydration (180-day min)'],
]
const GCS_CLASSES: [string, string][] = [
  ['STANDARD', 'Standard — frequent access'],
  ['NEARLINE', 'Nearline (30-day min)'],
  ['COLDLINE', 'Coldline (90-day min)'],
  ['ARCHIVE', 'Archive (365-day min)'],
]

const PROVIDERS = [
  { id: 'aws', label: 'AWS S3', endpoint: '', path: false },
  { id: 'r2', label: 'Cloudflare R2', endpoint: 'https://<account-id>.r2.cloudflarestorage.com', path: false },
  { id: 'minio', label: 'MinIO', endpoint: 'http://minio:9000', path: true },
  { id: 'other', label: 'Other S3-compatible', endpoint: 'https://s3.example.com', path: true },
]

const emptyCfg = (t: DestType): DestConfig => ({
  path: t === 'local' ? '/backups/' : undefined,
  prefix: t === 'local' ? undefined : 'backuppilot/',
  region: t === 's3' ? 'us-east-1' : undefined,
  storage_class: t === 'local' ? undefined : 'STANDARD',
  lifecycle: { enabled: false, transitions: [], expire_days: 0 },
})

export default function DestinationForm({ initial, onSaved, onCancel }: { initial?: Destination; onSaved: (d: Destination) => void; onCancel?: () => void }) {
  const toast = useToast()
  const [type, setType] = useState<DestType>(initial?.type ?? 'local')
  const [name, setName] = useState(initial?.name ?? '')
  const [cfg, setCfg] = useState<DestConfig>(() => {
    const c = initial?.config ?? emptyCfg('local')
    return { ...c, lifecycle: c.lifecycle ?? { enabled: false, transitions: [], expire_days: 0 } }
  })
  const [ak, setAk] = useState('')
  const [sk, setSk] = useState('')
  const [sa, setSa] = useState('')
  const [test, setTest] = useState<TestResult | null>(null)
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  const set = (p: Partial<DestConfig>) => {
    setCfg((c) => ({ ...c, ...p }))
    setTest(null)
  }
  const lc = cfg.lifecycle
  const setLc = (p: Partial<DestConfig['lifecycle']>) => set({ lifecycle: { ...lc, ...p } })
  const classes = type === 's3' ? S3_CLASSES : GCS_CLASSES

  const payload = () => ({
    name: name || 'unnamed',
    type,
    config: cfg,
    secrets: type === 's3' ? { access_key_id: ak, secret_access_key: sk } : type === 'gcs' ? { service_account_json: sa } : {},
  })

  const runTest = async () => {
    setTesting(true)
    setTest(null)
    try {
      setTest(await post<TestResult>('/destinations/test', { id: initial?.id ?? 0, ...payload() }))
    } catch (e: any) {
      setTest({ ok: false, error: e.message })
    } finally {
      setTesting(false)
    }
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    setError('')
    try {
      const body = { ...payload(), name }
      const r = initial ? await put(`/destinations/${initial.id}`, body) : await post('/destinations', body)
      if (r.lifecycle_error) toast('error', `Saved, but lifecycle rule failed: ${r.lifecycle_error}`)
      else if (r.lifecycle_message) toast('success', r.lifecycle_message)
      onSaved(r.destination)
    } catch (err: any) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  const readFile = (f: File | undefined) => {
    if (!f) return
    f.text().then((t) => (setSa(t), setTest(null)))
  }

  return (
    <form onSubmit={save} className="space-y-5">
      {error && <Alert kind="error">{error}</Alert>}
      {!initial && (
        <div className="grid gap-2 sm:grid-cols-3">
          {(
            [
              ['local', 'Local disk', 'A folder on the mounted /backups volume', FolderOpen],
              ['s3', 'Amazon S3', 'AWS, Cloudflare R2, MinIO, Wasabi, B2…', Cloud],
              ['gcs', 'Google Cloud Storage', 'GCS bucket with a service account', Cloud],
            ] as const
          ).map(([t, label, desc, Icon]) => (
            <button
              type="button"
              key={t}
              onClick={() => {
                setType(t)
                setCfg(emptyCfg(t))
                setTest(null)
              }}
              className={cx(
                'rounded-lg border p-3 text-left transition',
                type === t ? 'border-indigo-500 bg-indigo-50 ring-2 ring-indigo-500/20 dark:bg-indigo-500/10' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
              )}
            >
              <Icon className="mb-1.5 h-5 w-5 text-indigo-600" />
              <div className="text-sm font-medium">{label}</div>
              <div className="text-xs text-slate-500">{desc}</div>
            </button>
          ))}
        </div>
      )}

      <Field label="Name">
        <input className="input" value={name} onChange={(e) => setName(e.target.value)} required maxLength={80} placeholder={type === 'local' ? 'Local backups' : 'Offsite bucket'} />
      </Field>

      {type === 'local' && (
        <Field label="Folder" hint="Must be inside /backups (map it to a host folder with a Docker volume, e.g. -v /srv/backups:/backups)">
          <input className="input font-mono" value={cfg.path ?? ''} onChange={(e) => set({ path: e.target.value })} required placeholder="/backups/my-app" />
        </Field>
      )}

      {type === 's3' && (
        <>
          <div className="flex flex-wrap gap-2">
            {PROVIDERS.map((p) => (
              <button
                type="button"
                key={p.id}
                className="btn-secondary px-2.5 py-1 text-xs"
                onClick={() => set({ endpoint: p.endpoint.includes('<') ? '' : p.endpoint, force_path_style: p.path, region: p.id === 'r2' ? 'auto' : cfg.region })}
              >
                {p.label}
              </button>
            ))}
          </div>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Bucket">
              <input className="input" value={cfg.bucket ?? ''} onChange={(e) => set({ bucket: e.target.value })} required />
            </Field>
            <Field label="Region">
              <input className="input" value={cfg.region ?? ''} onChange={(e) => set({ region: e.target.value })} placeholder="us-east-1" />
            </Field>
            <Field label="Endpoint (S3-compatible only)" hint="Leave empty for AWS">
              <input className="input font-mono" value={cfg.endpoint ?? ''} onChange={(e) => set({ endpoint: e.target.value })} placeholder="https://…" />
            </Field>
            <Field label="Folder prefix">
              <input className="input font-mono" value={cfg.prefix ?? ''} onChange={(e) => set({ prefix: e.target.value })} placeholder="backuppilot/" />
            </Field>
            <Field label="Access key ID" hint={initial?.has_access_key ? `Saved (${initial.access_key_hint}) — leave empty to keep` : 'Leave both empty to use an IAM role'}>
              <input className="input font-mono" value={ak} onChange={(e) => (setAk(e.target.value), setTest(null))} autoComplete="off" />
            </Field>
            <Field label="Secret access key" hint="Stored encrypted (AES-256-GCM)">
              <input className="input font-mono" type="password" value={sk} onChange={(e) => (setSk(e.target.value), setTest(null))} autoComplete="new-password" placeholder={initial?.has_access_key ? '••••••••' : ''} />
            </Field>
          </div>
          <Toggle checked={!!cfg.force_path_style} onChange={(v) => set({ force_path_style: v })} label="Path-style URLs" desc="Required for MinIO and some S3-compatible services" />
        </>
      )}

      {type === 'gcs' && (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Bucket">
            <input className="input" value={cfg.bucket ?? ''} onChange={(e) => set({ bucket: e.target.value })} required />
          </Field>
          <Field label="Folder prefix">
            <input className="input font-mono" value={cfg.prefix ?? ''} onChange={(e) => set({ prefix: e.target.value })} placeholder="backuppilot/" />
          </Field>
          <Field
            label="Service account key (JSON)"
            className="sm:col-span-2"
            hint={initial?.has_service_account ? 'Saved — leave empty to keep. ' : 'Upload or paste the key file. Needs “Storage Object Admin” on the bucket (and “Storage Admin” for lifecycle rules).'}
          >
            <textarea className="input h-28 font-mono text-xs" value={sa} onChange={(e) => (setSa(e.target.value), setTest(null))} placeholder='{"type": "service_account", …}' spellCheck={false} />
            <input type="file" accept=".json,application/json" className="mt-2 text-xs" onChange={(e) => readFile(e.target.files?.[0])} />
          </Field>
        </div>
      )}

      {type !== 'local' && (
        <div className="space-y-4 rounded-lg border border-slate-200 p-4 dark:border-slate-800">
          <div>
            <div className="text-sm font-semibold">Storage efficiency</div>
            <p className="text-xs text-slate-500">Cut cloud costs: upload to a cheaper class and/or let the bucket move older backups to colder tiers automatically.</p>
          </div>
          <Field label="Upload storage class">
            <select className="input" value={cfg.storage_class ?? 'STANDARD'} onChange={(e) => set({ storage_class: e.target.value })}>
              {classes.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          <Toggle
            checked={lc.enabled}
            onChange={(v) =>
              setLc({
                enabled: v,
                transitions: v && lc.transitions.length === 0 ? [{ days: 30, storage_class: type === 's3' ? 'STANDARD_IA' : 'NEARLINE' }] : lc.transitions,
              })
            }
            label="Automatic tiering (bucket lifecycle rule)"
            desc="BackupPilot manages one rule scoped to this prefix; your other bucket rules are preserved."
          />
          {lc.enabled && (
            <div className="space-y-2 pl-12">
              {lc.transitions.map((t, i) => (
                <div key={i} className="flex flex-wrap items-center gap-2 text-sm">
                  <span>After</span>
                  <input
                    type="number"
                    min={1}
                    className="input w-20"
                    value={t.days}
                    onChange={(e) => setLc({ transitions: lc.transitions.map((x, j) => (j === i ? { ...x, days: +e.target.value } : x)) })}
                  />
                  <span>days move to</span>
                  <select
                    className="input w-auto"
                    value={t.storage_class}
                    onChange={(e) => setLc({ transitions: lc.transitions.map((x, j) => (j === i ? { ...x, storage_class: e.target.value } : x)) })}
                  >
                    {classes
                      .filter(([v]) => v !== 'STANDARD')
                      .map(([v]) => (
                        <option key={v} value={v}>
                          {v}
                        </option>
                      ))}
                  </select>
                  <button type="button" className="btn-ghost p-1.5" onClick={() => setLc({ transitions: lc.transitions.filter((_, j) => j !== i) })}>
                    <Trash2 className="h-4 w-4" />
                  </button>
                </div>
              ))}
              <button
                type="button"
                className="btn-ghost px-2 py-1 text-xs"
                onClick={() => {
                  const last = lc.transitions[lc.transitions.length - 1]
                  setLc({ transitions: [...lc.transitions, { days: (last?.days ?? 0) + 60, storage_class: type === 's3' ? 'GLACIER_IR' : 'COLDLINE' }] })
                }}
              >
                <Plus className="h-3.5 w-3.5" /> Add tier
              </button>
              <div className="flex flex-wrap items-center gap-2 text-sm">
                <span>Delete after</span>
                <input type="number" min={0} className="input w-24" value={lc.expire_days} onChange={(e) => setLc({ expire_days: +e.target.value })} />
                <span className="text-slate-500">days (0 = never; plan retention also deletes old backups)</span>
              </div>
            </div>
          )}
        </div>
      )}

      <TestResultView r={test} />

      <div className="flex flex-wrap justify-between gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
        <button type="button" className="btn-secondary" onClick={runTest} disabled={testing}>
          {testing ? <Spinner /> : <PlugZap className="h-4 w-4" />} Test access
        </button>
        <div className="flex gap-2">
          {onCancel && (
            <button type="button" className="btn-ghost" onClick={onCancel}>
              Cancel
            </button>
          )}
          <button className="btn-primary" disabled={saving}>
            {saving ? <Spinner /> : <Save className="h-4 w-4" />} Save storage
          </button>
        </div>
      </div>
    </form>
  )
}
