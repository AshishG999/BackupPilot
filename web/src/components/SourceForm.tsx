import { useState } from 'react'
import { PlugZap, Save } from 'lucide-react'
import { post, put } from '../api'
import type { Engine, Source, SourceConfig, TestResult } from '../types'
import { Alert, cx, Field, Spinner, TestResultView } from '../ui'
import { ENGINE_LABEL } from '../util'

const DEFAULT_PORT: Record<Engine, number> = { postgres: 5432, mysql: 3306, mariadb: 3306, mongodb: 27017, redis: 6379 }
const URL_EXAMPLE: Record<Engine, string> = {
  postgres: 'postgres://user:password@db-host:5432/mydb?sslmode=prefer',
  mysql: 'mysql://user:password@db-host:3306/mydb',
  mariadb: 'mariadb://user:password@db-host:3306/mydb',
  mongodb: 'mongodb://user:password@db-host:27017/?authSource=admin',
  redis: 'redis://:password@cache-host:6379/0  (rediss:// for TLS)',
}

export default function SourceForm({ initial, onSaved, onCancel }: { initial?: Source; onSaved: (s: Source) => void; onCancel?: () => void }) {
  const [name, setName] = useState(initial?.name ?? '')
  const [engine, setEngine] = useState<Engine>(initial?.engine ?? 'postgres')
  const [cfg, setCfg] = useState<SourceConfig>(initial?.config ?? { mode: 'fields', host: '', port: 5432, username: '', database: '', sslmode: '' })
  const [password, setPassword] = useState('')
  const [url, setUrl] = useState('')
  const [test, setTest] = useState<TestResult | null>(null)
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  const set = (p: Partial<SourceConfig>) => {
    setCfg((c) => ({ ...c, ...p }))
    setTest(null)
  }
  const payload = () => ({ name: name || 'unnamed', engine, config: cfg, secrets: { password, url } })

  const runTest = async () => {
    setTesting(true)
    setTest(null)
    try {
      setTest(await post<TestResult>('/sources/test', { id: initial?.id ?? 0, ...payload() }))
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
      const s = initial ? await put<Source>(`/sources/${initial.id}`, body) : await post<Source>('/sources', body)
      onSaved(s)
    } catch (err: any) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  const sslOptions =
    engine === 'postgres'
      ? [['', 'prefer (default)'], ['disable', 'disable'], ['require', 'require'], ['verify-full', 'verify-full']]
      : engine === 'mongodb' || engine === 'redis'
        ? [['', 'off (default)'], ['require', 'TLS (no cert check)'], ['verify', 'TLS (verify cert)']]
        : [['', 'preferred (default)'], ['disable', 'disable'], ['required', 'required'], ['verify', 'verify cert']]

  return (
    <form onSubmit={save} className="space-y-5">
      {error && <Alert kind="error">{error}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Name" hint="A friendly name, e.g. “Production API DB”">
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} required maxLength={80} placeholder="My database" />
        </Field>
        <Field label="Database engine">
          <select
            className="input"
            value={engine}
            onChange={(e) => {
              const en = e.target.value as Engine
              setEngine(en)
              set({ port: DEFAULT_PORT[en], sslmode: '' })
            }}
          >
            {(['postgres', 'mysql', 'mariadb', 'mongodb', 'redis'] as Engine[]).map((x) => (
              <option key={x} value={x}>
                {ENGINE_LABEL[x]}
              </option>
            ))}
          </select>
        </Field>
      </div>

      <div className="inline-flex rounded-lg border border-slate-200 bg-slate-100 p-0.5 text-sm dark:border-slate-800 dark:bg-slate-800">
        {(['fields', 'url'] as const).map((m) => (
          <button
            type="button"
            key={m}
            onClick={() => set({ mode: m })}
            className={cx('rounded-md px-3 py-1.5 font-medium', cfg.mode === m ? 'bg-white shadow-sm dark:bg-slate-900' : 'text-slate-500')}
          >
            {m === 'fields' ? 'Host & credentials' : 'Connection URL'}
          </button>
        ))}
      </div>

      {cfg.mode === 'url' ? (
        <div className="space-y-4">
          <Field label="Connection URL" hint={initial?.url_redacted ? `Saved: ${initial.url_redacted} — leave empty to keep it` : 'Stored encrypted (AES-256-GCM). Never shown again.'}>
            <input className="input font-mono" value={url} onChange={(e) => (setUrl(e.target.value), setTest(null))} placeholder={URL_EXAMPLE[engine]} required={!initial?.url_redacted} autoComplete="off" spellCheck={false} />
          </Field>
          <Field label="Database (optional)" hint={engine === 'mongodb' ? 'Only dump this database; empty = all databases' : engine === 'redis' ? 'Database number, e.g. 0; overrides the URL. Empty = all databases' : 'Overrides the database in the URL'}>
            <input className="input" value={cfg.database ?? ''} onChange={(e) => set({ database: e.target.value })} />
          </Field>
        </div>
      ) : (
        <div className="grid gap-4 sm:grid-cols-6">
          <Field label="Host" className="sm:col-span-4" hint="Container/service name, hostname or IP — not “localhost”">
            <input className="input" value={cfg.host ?? ''} onChange={(e) => set({ host: e.target.value })} placeholder="postgres" required autoComplete="off" />
          </Field>
          <Field label="Port" className="sm:col-span-2">
            <input className="input" type="number" value={cfg.port ?? ''} onChange={(e) => set({ port: +e.target.value })} min={1} max={65535} />
          </Field>
          <Field label="Username" className="sm:col-span-3" hint={engine === 'redis' ? 'ACL user (optional). Empty = requirepass password only' : 'A read-only user is enough for backups'}>
            <input className="input" value={cfg.username ?? ''} onChange={(e) => set({ username: e.target.value })} autoComplete="off" />
          </Field>
          <Field label="Password" className="sm:col-span-3" hint={initial?.has_password ? 'Saved — leave empty to keep' : 'Stored encrypted'}>
            <input className="input" type="password" value={password} onChange={(e) => (setPassword(e.target.value), setTest(null))} autoComplete="new-password" placeholder={initial?.has_password ? '••••••••' : ''} />
          </Field>
          <Field
            label={engine === 'redis' ? 'Database number' : 'Database name'}
            className="sm:col-span-3"
            hint={engine === 'postgres' ? 'Database to back up' : engine === 'redis' ? 'e.g. 0. Leave empty to back up all databases' : 'Leave empty to back up all databases'}
          >
            <input className="input" value={cfg.database ?? ''} onChange={(e) => set({ database: e.target.value })} required={engine === 'postgres'} inputMode={engine === 'redis' ? 'numeric' : undefined} />
          </Field>
          <Field label="SSL / TLS" className="sm:col-span-3">
            <select className="input" value={cfg.sslmode ?? ''} onChange={(e) => set({ sslmode: e.target.value })}>
              {sslOptions.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          {engine === 'mongodb' && (
            <Field label="Auth database" className="sm:col-span-3">
              <input className="input" value={cfg.auth_source ?? ''} onChange={(e) => set({ auth_source: e.target.value })} placeholder="admin" />
            </Field>
          )}
        </div>
      )}

      <TestResultView r={test} />

      <div className="flex flex-wrap justify-between gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
        <button type="button" className="btn-secondary" onClick={runTest} disabled={testing}>
          {testing ? <Spinner /> : <PlugZap className="h-4 w-4" />} Test connection
        </button>
        <div className="flex gap-2">
          {onCancel && (
            <button type="button" className="btn-ghost" onClick={onCancel}>
              Cancel
            </button>
          )}
          <button className="btn-primary" disabled={saving}>
            {saving ? <Spinner /> : <Save className="h-4 w-4" />} Save database
          </button>
        </div>
      </div>
    </form>
  )
}
