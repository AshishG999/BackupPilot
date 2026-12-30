import { useEffect, useState } from 'react'
import { Bell, Database, Download, FileJson, KeyRound, Send, ServerCog, Upload } from 'lucide-react'
import { get, post, postDownload, put } from '../api'
import { Alert, Field, PageHeader, Spinner, Toggle, useLoad, useToast } from '../ui'
import { PasswordForm } from './ForcePassword'
import { bytes } from '../util'

function Section({ icon, title, desc, children }: { icon: React.ReactNode; title: string; desc?: string; children: React.ReactNode }) {
  return (
    <section className="card p-5 sm:p-6">
      <div className="mb-4 flex items-start gap-3">
        <div className="rounded-lg bg-indigo-50 p-2 text-indigo-600 dark:bg-indigo-500/10">{icon}</div>
        <div>
          <h2 className="font-semibold">{title}</h2>
          {desc && <p className="text-sm text-slate-500">{desc}</p>}
        </div>
      </div>
      {children}
    </section>
  )
}

export default function Settings() {
  const toast = useToast()
  return (
    <div className="space-y-6">
      <PageHeader title="Settings" />
      <div className="grid gap-6 lg:grid-cols-2">
        <Section icon={<KeyRound className="h-5 w-5" />} title="Change password" desc="Other sessions are signed out after a change.">
          <PasswordForm onDone={() => toast('success', 'Password changed')} />
        </Section>
        <Notifications />
      </div>
      <ConfigTransfer />
      <SystemInfo />
    </div>
  )
}

function Notifications() {
  const toast = useToast()
  const [s, setS] = useState<{ webhook_url: string; kind: string; on_success: boolean; on_failure: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    get('/settings/notifications').then((r) => setS(r.settings))
  }, [])
  if (!s) return <Spinner />
  const save = async () => {
    setBusy(true)
    try {
      await put('/settings/notifications', s)
      toast('success', 'Notification settings saved')
    } catch (e: any) {
      toast('error', e.message)
    } finally {
      setBusy(false)
    }
  }
  const test = async () => {
    try {
      await post('/settings/notifications/test')
      toast('success', 'Test notification sent')
    } catch (e: any) {
      toast('error', e.message)
    }
  }
  return (
    <Section icon={<Bell className="h-5 w-5" />} title="Notifications" desc="Get alerted when a backup fails — no more silent failures.">
      <div className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Type">
            <select className="input" value={s.kind} onChange={(e) => setS({ ...s, kind: e.target.value })}>
              <option value="generic">Webhook (JSON)</option>
              <option value="slack">Slack</option>
              <option value="discord">Discord</option>
            </select>
          </Field>
          <Field label="Webhook URL" className="sm:col-span-2" hint="Stored encrypted">
            <input className="input font-mono text-xs" value={s.webhook_url} onChange={(e) => setS({ ...s, webhook_url: e.target.value })} placeholder="https://hooks.slack.com/services/…" />
          </Field>
        </div>
        <Toggle checked={s.on_failure} onChange={(v) => setS({ ...s, on_failure: v })} label="Notify on failure" />
        <Toggle checked={s.on_success} onChange={(v) => setS({ ...s, on_success: v })} label="Notify on success" />
        <div className="flex gap-2">
          <button className="btn-primary" onClick={save} disabled={busy}>
            Save
          </button>
          <button className="btn-secondary" onClick={test}>
            <Send className="h-4 w-4" /> Send test
          </button>
        </div>
      </div>
    </Section>
  )
}

function ConfigTransfer() {
  const toast = useToast()
  const [withSecrets, setWithSecrets] = useState(true)
  const [pass, setPass] = useState('')
  const [file, setFile] = useState<{ name: string; doc: any } | null>(null)
  const [ipass, setIpass] = useState('')
  const [mode, setMode] = useState<'merge' | 'replace'>('merge')
  const [result, setResult] = useState<{ created: number; updated: number; warnings: string[] } | null>(null)
  const [busy, setBusy] = useState(false)

  const doExport = async () => {
    try {
      await postDownload('/config/export', { include_secrets: withSecrets, passphrase: withSecrets ? pass : '' }, 'backuppilot-config.json')
      toast('success', 'Configuration exported')
    } catch (e: any) {
      toast('error', e.message)
    }
  }
  const pick = async (f?: File) => {
    setResult(null)
    if (!f) return setFile(null)
    try {
      setFile({ name: f.name, doc: JSON.parse(await f.text()) })
    } catch {
      toast('error', 'That file is not valid JSON')
    }
  }
  const doImport = async () => {
    if (!file) return
    setBusy(true)
    try {
      const r = await post('/config/import', { document: file.doc, passphrase: ipass, mode })
      setResult(r)
      toast('success', 'Configuration imported')
    } catch (e: any) {
      toast('error', e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Section icon={<FileJson className="h-5 w-5" />} title="Backup & move your configuration" desc="Export all databases, storages, plans and schedules — import them into a fresh BackupPilot to be up and running in seconds.">
      <div className="grid gap-6 lg:grid-cols-2">
        <div className="space-y-3">
          <h3 className="text-sm font-semibold">Export</h3>
          <Toggle checked={withSecrets} onChange={setWithSecrets} label="Include passwords & keys" desc="The file is then encrypted with your passphrase (Argon2id + AES-256-GCM)." />
          {withSecrets && (
            <Field label="Export passphrase" hint="At least 12 characters — needed to import the file">
              <input className="input" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="new-password" />
            </Field>
          )}
          {!withSecrets && <Alert kind="info">Without secrets, you will re-enter passwords and keys after importing.</Alert>}
          <div className="flex flex-wrap gap-2">
            <button className="btn-primary" onClick={doExport} disabled={withSecrets && pass.length < 12}>
              <Download className="h-4 w-4" /> Export JSON
            </button>
            <a className="btn-secondary" href="/api/config/sqlite" title="Raw SQLite snapshot (secrets stay encrypted with this instance's master key)">
              <Database className="h-4 w-4" /> Download SQLite DB
            </a>
          </div>
          <p className="hint">The SQLite file contains run history too; its secrets can only be read with this instance's master key (/data/secret.key or ENCRYPTION_KEY).</p>
        </div>
        <div className="space-y-3">
          <h3 className="text-sm font-semibold">Import</h3>
          <input type="file" accept=".json,application/json" className="block text-sm" onChange={(e) => pick(e.target.files?.[0])} />
          {file && (
            <>
              <div className="text-xs text-slate-500">
                {file.name}: {file.doc?.encrypted ? 'encrypted' : 'plain'}, {file.doc?.secrets_included ? 'with secrets' : 'without secrets'}, exported {file.doc?.exported_at}
              </div>
              {file.doc?.encrypted && (
                <Field label="Passphrase">
                  <input className="input" type="password" value={ipass} onChange={(e) => setIpass(e.target.value)} />
                </Field>
              )}
              <Field label="Mode">
                <select className="input" value={mode} onChange={(e) => setMode(e.target.value as any)}>
                  <option value="merge">Merge — add new items, update items with the same name</option>
                  <option value="replace">Replace — remove current plans, databases & storages first</option>
                </select>
              </Field>
              <button className="btn-primary" onClick={doImport} disabled={busy}>
                {busy ? <Spinner /> : <Upload className="h-4 w-4" />} Import
              </button>
            </>
          )}
          {result && (
            <Alert kind={result.warnings.length ? 'warn' : 'success'} title={`${result.created} created, ${result.updated} updated`}>
              {result.warnings.length > 0 && (
                <ul className="list-disc space-y-1 pl-4">
                  {result.warnings.map((w) => (
                    <li key={w}>{w}</li>
                  ))}
                </ul>
              )}
            </Alert>
          )}
        </div>
      </div>
    </Section>
  )
}

function SystemInfo() {
  const { data } = useLoad(() => get('/system'))
  if (!data) return null
  return (
    <Section icon={<ServerCog className="h-5 w-5" />} title="System">
      <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2 lg:grid-cols-3">
        <div>
          <dt className="text-xs text-slate-500">Version</dt>
          <dd>{data.version}</dd>
        </div>
        <div>
          <dt className="text-xs text-slate-500">Timezone (schedules)</dt>
          <dd>{data.timezone}</dd>
        </div>
        <div>
          <dt className="text-xs text-slate-500">Parallel backups</dt>
          <dd>{data.max_concurrent}</dd>
        </div>
        <div>
          <dt className="text-xs text-slate-500">Local backups volume</dt>
          <dd className="font-mono text-xs">
            {data.backup_root} ({bytes(data.backup_root_free_bytes)} free)
          </dd>
        </div>
        <div>
          <dt className="text-xs text-slate-500">Data directory</dt>
          <dd className="font-mono text-xs">{data.data_dir}</dd>
        </div>
        <div>
          <dt className="text-xs text-slate-500">Master key fingerprint</dt>
          <dd className="font-mono text-xs">{data.key_fingerprint}</dd>
        </div>
      </dl>
      <h3 className="mt-5 mb-2 text-sm font-semibold">Bundled client tools</h3>
      <ul className="grid gap-1 font-mono text-xs text-slate-600 sm:grid-cols-2 dark:text-slate-400">
        {Object.entries(data.tools as Record<string, string>)
          .sort()
          .map(([k, v]) => (
            <li key={k}>
              <b>{k}</b>: {v || '—'}
            </li>
          ))}
      </ul>
    </Section>
  )
}
