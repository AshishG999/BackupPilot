import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useParams } from 'react-router'
import { Check, ChevronLeft, ChevronRight, Cloud, Database, FolderOpen, Lock, Plus, Save } from 'lucide-react'
import { get, post, put } from '../api'
import type { Destination, Plan, Retention, Source } from '../types'
import SourceForm from '../components/SourceForm'
import DestinationForm from '../components/DestinationForm'
import { Alert, cx, Field, PageHeader, Spinner, Toggle, useToast } from '../ui'
import { DEST_LABEL, ENGINE_LABEL, MONTHS, PRESETS, WEEKDAYS, dateTime, describeRetention, fromCron, toCron, type ScheduleState } from '../util'

const STEPS = ['Database', 'Storage', 'Schedule & retention']

const RETENTION_PRESETS: { label: string; desc: string; r: Retention }[] = [
  { label: 'Last 7', desc: 'Keep the 7 newest backups', r: { keep_last: 7, keep_days: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 } },
  { label: 'Last 30', desc: 'Keep the 30 newest backups', r: { keep_last: 30, keep_days: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 } },
  { label: 'Smart (GFS)', desc: '7 daily · 4 weekly · 12 monthly', r: { keep_last: 0, keep_days: 0, keep_daily: 7, keep_weekly: 4, keep_monthly: 12, keep_yearly: 0 } },
  { label: 'Long-term', desc: '14 daily · 8 weekly · 12 monthly · 5 yearly', r: { keep_last: 0, keep_days: 0, keep_daily: 14, keep_weekly: 8, keep_monthly: 12, keep_yearly: 5 } },
]

const ZERO_RET: Retention = { keep_last: 0, keep_days: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 }

export default function PlanWizard() {
  const { id } = useParams()
  const nav = useNavigate()
  const toast = useToast()
  const [step, setStep] = useState(0)
  const [sources, setSources] = useState<Source[] | null>(null)
  const [dests, setDests] = useState<Destination[] | null>(null)
  const [existing, setExisting] = useState<Plan | null>(null)
  const [addingSource, setAddingSource] = useState(false)
  const [addingDest, setAddingDest] = useState(false)

  const [sourceId, setSourceId] = useState(0)
  const [destIds, setDestIds] = useState<number[]>([])
  const [name, setName] = useState('')
  const [sched, setSched] = useState<ScheduleState>(fromCron('daily', '0 2 * * *'))
  const [ret, setRet] = useState<Retention>(RETENTION_PRESETS[2].r)
  const [compression, setCompression] = useState<'zstd' | 'gzip' | 'none'>('zstd')
  const [encrypt, setEncrypt] = useState(false)
  const [passphrase, setPassphrase] = useState('')
  const [enabled, setEnabled] = useState(true)
  const [timeout, setTimeoutMin] = useState(360)
  const [preview, setPreview] = useState<{ next?: string[]; error?: string; timezone?: string } | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [runNow, setRunNow] = useState(true)

  useEffect(() => {
    get<Source[]>('/sources').then(setSources)
    get<Destination[]>('/destinations').then(setDests)
    if (id)
      get<Plan>(`/plans/${id}`).then((p) => {
        setExisting(p)
        setSourceId(p.source_id)
        setDestIds(p.destination_ids)
        setName(p.name)
        setSched(fromCron(p.schedule_preset, p.cron_expr))
        setRet(p.retention)
        setCompression(p.compression)
        setEncrypt(p.encrypt)
        setEnabled(p.enabled)
        setTimeoutMin(p.timeout_minutes)
        setRunNow(false)
      })
  }, [id])

  useEffect(() => {
    if (sources && sources.length === 0 && !id) setAddingSource(true)
  }, [sources, id])
  useEffect(() => {
    if (dests && dests.length === 0 && !id) setAddingDest(true)
  }, [dests, id])

  const cron = toCron(sched)
  useEffect(() => {
    const t = setTimeout(() => {
      post('/plans/preview', { cron_expr: cron }).then(setPreview).catch(() => {})
    }, 250)
    return () => clearTimeout(t)
  }, [cron])

  const source = sources?.find((s) => s.id === sourceId)
  useEffect(() => {
    if (!id && source && !name) setName(`${source.name} backup`)
  }, [source, id, name])

  const canNext = step === 0 ? !!sourceId : step === 1 ? destIds.length > 0 : true
  const retentionMode = useMemo(() => {
    const i = RETENTION_PRESETS.findIndex((p) => JSON.stringify(p.r) === JSON.stringify(ret))
    return i >= 0 ? i : -1
  }, [ret])

  const save = async () => {
    setSaving(true)
    setError('')
    try {
      const body = {
        name,
        source_id: sourceId,
        destination_ids: destIds,
        enabled,
        schedule_preset: sched.preset,
        cron_expr: cron,
        compression,
        encrypt,
        passphrase,
        retention: ret,
        timeout_minutes: timeout,
      }
      const p = existing ? await put<Plan>(`/plans/${existing.id}`, body) : await post<Plan>('/plans', body)
      if (runNow) {
        await post(`/plans/${p.id}/run`)
        toast('success', 'Plan saved — first backup started')
        nav('/runs')
      } else {
        toast('success', 'Backup plan saved')
        nav('/plans')
      }
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSaving(false)
    }
  }

  if (!sources || !dests || (id && !existing))
    return (
      <div className="flex justify-center py-20">
        <Spinner className="h-6 w-6" />
      </div>
    )

  return (
    <div>
      <PageHeader title={existing ? `Edit “${existing.name}”` : 'New backup plan'} desc="Three steps: what to back up, where to keep it, and when." />

      {/* stepper */}
      <ol className="mb-6 grid grid-cols-3 gap-2">
        {STEPS.map((s, i) => (
          <li key={s}>
            <button
              type="button"
              onClick={() => (i < step || (i === 1 && sourceId) || (i === 2 && sourceId && destIds.length)) && setStep(i)}
              className={cx(
                'flex w-full items-center gap-2 rounded-lg border px-3 py-2.5 text-left text-sm transition',
                i === step ? 'border-indigo-500 bg-indigo-50 dark:bg-indigo-500/10' : 'border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900',
              )}
            >
              <span
                className={cx(
                  'flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-xs font-semibold',
                  i < step ? 'bg-emerald-500 text-white' : i === step ? 'bg-indigo-600 text-white' : 'bg-slate-200 text-slate-600 dark:bg-slate-700 dark:text-slate-300',
                )}
              >
                {i < step ? <Check className="h-3.5 w-3.5" /> : i + 1}
              </span>
              <span className="hidden font-medium sm:inline">{s}</span>
            </button>
          </li>
        ))}
      </ol>

      <div className="card p-5 sm:p-6">
        {step === 0 && (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold">1. Which database should be backed up?</h2>
            {addingSource ? (
              <SourceForm
                onSaved={(s) => {
                  setSources((x) => [...(x ?? []), s])
                  setSourceId(s.id)
                  setAddingSource(false)
                  toast('success', `Database “${s.name}” added`)
                }}
                onCancel={sources.length ? () => setAddingSource(false) : undefined}
              />
            ) : (
              <>
                <div className="grid gap-3 sm:grid-cols-2">
                  {sources.map((s) => (
                    <button
                      key={s.id}
                      type="button"
                      onClick={() => setSourceId(s.id)}
                      className={cx(
                        'flex items-start gap-3 rounded-lg border p-4 text-left transition',
                        sourceId === s.id ? 'border-indigo-500 ring-2 ring-indigo-500/20' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
                      )}
                    >
                      <Database className="mt-0.5 h-5 w-5 text-indigo-600" />
                      <div className="min-w-0">
                        <div className="font-medium">{s.name}</div>
                        <div className="truncate text-xs text-slate-500">
                          {ENGINE_LABEL[s.engine]} · {s.config.mode === 'url' ? s.url_redacted : `${s.config.host}:${s.config.port}/${s.config.database || '*'}`}
                        </div>
                        {s.server_version && <div className="text-xs text-slate-400">{s.server_version}</div>}
                      </div>
                    </button>
                  ))}
                </div>
                <button className="btn-secondary" onClick={() => setAddingSource(true)}>
                  <Plus className="h-4 w-4" /> Add a new database
                </button>
              </>
            )}
          </div>
        )}

        {step === 1 && (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold">2. Where should backups be stored?</h2>
            <p className="text-sm text-slate-500">Pick one or more. Backups are streamed to every destination at the same time — no temporary files.</p>
            {addingDest ? (
              <DestinationForm
                onSaved={(d) => {
                  setDests((x) => [...(x ?? []), d])
                  setDestIds((x) => [...x, d.id])
                  setAddingDest(false)
                  toast('success', `Storage “${d.name}” added`)
                }}
                onCancel={dests.length ? () => setAddingDest(false) : undefined}
              />
            ) : (
              <>
                <div className="grid gap-3 sm:grid-cols-2">
                  {dests.map((d) => {
                    const on = destIds.includes(d.id)
                    const Icon = d.type === 'local' ? FolderOpen : Cloud
                    return (
                      <button
                        key={d.id}
                        type="button"
                        onClick={() => setDestIds((x) => (on ? x.filter((i) => i !== d.id) : [...x, d.id]))}
                        className={cx(
                          'flex items-start gap-3 rounded-lg border p-4 text-left transition',
                          on ? 'border-indigo-500 ring-2 ring-indigo-500/20' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
                        )}
                      >
                        <span className={cx('mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded border', on ? 'border-indigo-600 bg-indigo-600 text-white' : 'border-slate-300')}>
                          {on && <Check className="h-3.5 w-3.5" />}
                        </span>
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5 font-medium">
                            <Icon className="h-4 w-4 text-indigo-600" /> {d.name}
                          </div>
                          <div className="truncate text-xs text-slate-500">
                            {DEST_LABEL[d.type]} · {d.type === 'local' ? d.config.path : `${d.config.bucket}/${d.config.prefix ?? ''}`}
                          </div>
                          {d.config.storage_class && (
                            <div className="text-xs text-slate-400">
                              {d.config.storage_class}
                              {d.config.lifecycle?.enabled && ' · auto-tiering on'}
                            </div>
                          )}
                        </div>
                      </button>
                    )
                  })}
                </div>
                <button className="btn-secondary" onClick={() => setAddingDest(true)}>
                  <Plus className="h-4 w-4" /> Add new storage
                </button>
              </>
            )}
          </div>
        )}

        {step === 2 && (
          <div className="space-y-6">
            <h2 className="text-lg font-semibold">3. When and how long?</h2>
            <Field label="Plan name">
              <input className="input" value={name} onChange={(e) => setName(e.target.value)} maxLength={80} required />
            </Field>

            <div>
              <span className="label">How often</span>
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-4 lg:grid-cols-7">
                {PRESETS.map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    onClick={() => setSched((s) => ({ ...s, preset: p.id, cron: p.id === 'custom' ? toCron(s) : s.cron }))}
                    className={cx(
                      'rounded-lg border px-3 py-2 text-left transition',
                      sched.preset === p.id ? 'border-indigo-500 bg-indigo-50 ring-2 ring-indigo-500/20 dark:bg-indigo-500/10' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
                    )}
                  >
                    <div className="text-sm font-medium">{p.label}</div>
                    <div className="text-[11px] text-slate-500">{p.desc}</div>
                  </button>
                ))}
              </div>
              <div className="mt-3 flex flex-wrap items-end gap-3">
                {sched.preset === 'custom' ? (
                  <Field label="Cron expression" hint="minute hour day-of-month month day-of-week — e.g. 30 3 * * 1-5" className="w-full max-w-sm">
                    <input className="input font-mono" value={sched.cron} onChange={(e) => setSched((s) => ({ ...s, cron: e.target.value }))} />
                  </Field>
                ) : (
                  <>
                    {sched.preset === 'yearly' && (
                      <Field label="Month">
                        <select className="input" value={sched.month} onChange={(e) => setSched((s) => ({ ...s, month: +e.target.value }))}>
                          {MONTHS.map((m, i) => (
                            <option key={m} value={i + 1}>
                              {m}
                            </option>
                          ))}
                        </select>
                      </Field>
                    )}
                    {(sched.preset === 'monthly' || sched.preset === 'yearly') && (
                      <Field label="Day">
                        <select className="input" value={sched.monthday} onChange={(e) => setSched((s) => ({ ...s, monthday: +e.target.value }))}>
                          {Array.from({ length: 28 }, (_, i) => (
                            <option key={i} value={i + 1}>
                              {i + 1}
                            </option>
                          ))}
                        </select>
                      </Field>
                    )}
                    {sched.preset === 'weekly' && (
                      <Field label="Weekday">
                        <select className="input" value={sched.weekday} onChange={(e) => setSched((s) => ({ ...s, weekday: +e.target.value }))}>
                          {WEEKDAYS.map((d, i) => (
                            <option key={d} value={i}>
                              {d}
                            </option>
                          ))}
                        </select>
                      </Field>
                    )}
                    {sched.preset !== 'hourly' ? (
                      <Field label={sched.preset === 'twice_daily' ? 'First run at' : 'Time'}>
                        <input
                          className="input"
                          type="time"
                          value={`${String(sched.hour).padStart(2, '0')}:${String(sched.minute).padStart(2, '0')}`}
                          onChange={(e) => {
                            const [h, m] = e.target.value.split(':').map(Number)
                            setSched((s) => ({ ...s, hour: h || 0, minute: m || 0 }))
                          }}
                        />
                      </Field>
                    ) : (
                      <Field label="Minute past the hour">
                        <input className="input w-24" type="number" min={0} max={59} value={sched.minute} onChange={(e) => setSched((s) => ({ ...s, minute: Math.min(59, Math.max(0, +e.target.value)) }))} />
                      </Field>
                    )}
                  </>
                )}
              </div>
              {preview && (
                <div className="mt-3 text-xs text-slate-500">
                  {preview.error ? (
                    <span className="text-rose-600">{preview.error}</span>
                  ) : (
                    <>
                      Next runs ({preview.timezone}): {preview.next?.slice(0, 3).map((t) => dateTime(t, preview.timezone)).join(' · ')}
                      <span className="ml-2 font-mono text-slate-400">{cron}</span>
                    </>
                  )}
                </div>
              )}
            </div>

            <div>
              <span className="label">How many backups to keep</span>
              <div className="grid grid-cols-2 gap-2 lg:grid-cols-5">
                {RETENTION_PRESETS.map((p, i) => (
                  <button
                    key={p.label}
                    type="button"
                    onClick={() => setRet(p.r)}
                    className={cx(
                      'rounded-lg border px-3 py-2 text-left transition',
                      retentionMode === i ? 'border-indigo-500 bg-indigo-50 ring-2 ring-indigo-500/20 dark:bg-indigo-500/10' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
                    )}
                  >
                    <div className="text-sm font-medium">{p.label}</div>
                    <div className="text-[11px] text-slate-500">{p.desc}</div>
                  </button>
                ))}
                <button
                  type="button"
                  onClick={() => retentionMode >= 0 && setRet({ ...ZERO_RET, keep_last: 14 })}
                  className={cx(
                    'rounded-lg border px-3 py-2 text-left transition',
                    retentionMode === -1 ? 'border-indigo-500 bg-indigo-50 ring-2 ring-indigo-500/20 dark:bg-indigo-500/10' : 'border-slate-200 hover:border-slate-300 dark:border-slate-700',
                  )}
                >
                  <div className="text-sm font-medium">Custom</div>
                  <div className="text-[11px] text-slate-500">Set your own numbers</div>
                </button>
              </div>
              {retentionMode === -1 && (
                <div className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
                  {(
                    [
                      ['keep_last', 'Last N'],
                      ['keep_days', 'All within days'],
                      ['keep_daily', 'Daily'],
                      ['keep_weekly', 'Weekly'],
                      ['keep_monthly', 'Monthly'],
                      ['keep_yearly', 'Yearly'],
                    ] as [keyof Retention, string][]
                  ).map(([k, l]) => (
                    <Field key={k} label={l}>
                      <input className="input" type="number" min={0} value={ret[k]} onChange={(e) => setRet((r) => ({ ...r, [k]: Math.max(0, +e.target.value) }))} />
                    </Field>
                  ))}
                </div>
              )}
              <p className="hint">
                {describeRetention(ret)}. Applied per storage after each successful backup. The newest backup is never deleted.
              </p>
            </div>

            <details className="rounded-lg border border-slate-200 p-4 dark:border-slate-800" open={encrypt || compression !== 'zstd'}>
              <summary className="cursor-pointer text-sm font-semibold">Advanced options</summary>
              <div className="mt-4 grid gap-5 sm:grid-cols-2">
                <Field label="Compression" hint="zstd is fast and compresses well">
                  <select className="input" value={compression} onChange={(e) => setCompression(e.target.value as any)}>
                    <option value="zstd">zstd (recommended)</option>
                    <option value="gzip">gzip (maximum compatibility)</option>
                    <option value="none">none</option>
                  </select>
                </Field>
                <Field label="Timeout (minutes)" hint="A run is aborted if it takes longer">
                  <input className="input" type="number" min={1} value={timeout} onChange={(e) => setTimeoutMin(+e.target.value)} />
                </Field>
                <div className="space-y-3 sm:col-span-2">
                  <Toggle checked={encrypt} onChange={setEncrypt} label="Encrypt backup files (AES-256-GCM)" desc="Files are unreadable without the passphrase — even for whoever has access to the bucket." />
                  {encrypt && (
                    <Field
                      label="Encryption passphrase"
                      hint={existing?.has_passphrase ? 'A passphrase is saved — leave empty to keep it.' : 'Minimum 12 characters. Store it in your password manager: without it, backups cannot be restored.'}
                    >
                      <input className="input" type="password" autoComplete="new-password" value={passphrase} onChange={(e) => setPassphrase(e.target.value)} minLength={12} />
                    </Field>
                  )}
                </div>
                <div className="sm:col-span-2">
                  <Toggle checked={enabled} onChange={setEnabled} label="Schedule enabled" desc="Turn off to pause scheduled runs (manual runs still work)." />
                </div>
              </div>
            </details>

            {existing?.warnings && existing.warnings.length > 0 && (
              <Alert kind="warn" title="Cost & safety checks">
                <ul className="list-disc space-y-1 pl-4">
                  {existing.warnings.map((w) => (
                    <li key={w}>{w}</li>
                  ))}
                </ul>
              </Alert>
            )}

            {!existing && <Toggle checked={runNow} onChange={setRunNow} label="Run the first backup right after saving" />}
            {error && <Alert kind="error">{error}</Alert>}
          </div>
        )}

        {!addingSource && !addingDest && (
          <div className="mt-6 flex justify-between border-t border-slate-200 pt-4 dark:border-slate-800">
            <button className="btn-ghost" onClick={() => (step === 0 ? nav('/plans') : setStep(step - 1))}>
              <ChevronLeft className="h-4 w-4" /> {step === 0 ? 'Cancel' : 'Back'}
            </button>
            {step < 2 ? (
              <button className="btn-primary" disabled={!canNext} onClick={() => setStep(step + 1)}>
                Continue <ChevronRight className="h-4 w-4" />
              </button>
            ) : (
              <button className="btn-primary" disabled={saving || !name || (encrypt && !existing?.has_passphrase && passphrase.length < 12)} onClick={save}>
                {saving ? <Spinner /> : encrypt ? <Lock className="h-4 w-4" /> : <Save className="h-4 w-4" />} {existing ? 'Save changes' : 'Create plan'}
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
