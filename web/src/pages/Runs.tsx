import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Ban, Download, History, Lock, RotateCcw } from 'lucide-react'
import { get, post } from '../api'
import type { Artifact, Plan, Run, Source } from '../types'
import { Alert, Badge, Empty, Field, Modal, PageHeader, Spinner, useLoad, useToast } from '../ui'
import { bytes, dateTime, duration, ago } from '../util'
import { QuickRestoreButton, canQuickRestore } from '../components/QuickRestore'

export default function Runs() {
  const [params, setParams] = useSearchParams()
  const planId = params.get('plan') ?? ''
  const status = params.get('status') ?? ''
  const [page, setPage] = useState(0)
  const { data: plans } = useLoad(() => get<Plan[]>('/plans'))
  const { data, reload } = useLoad(
    () => get<{ runs: Run[]; total: number }>(`/runs?limit=25&offset=${page * 25}${planId ? `&plan_id=${planId}` : ''}${status ? `&status=${status}` : ''}`),
    [planId, status, page],
    4000,
  )
  const [openRun, setOpenRun] = useState<number | null>(null)

  const setFilter = (k: string, v: string) => {
    const p = new URLSearchParams(params)
    if (v) p.set(k, v)
    else p.delete(k)
    setParams(p)
    setPage(0)
  }

  return (
    <div>
      <PageHeader title="History & restore" desc="Every backup and restore run, with logs. Click Restore to put a backup back into its database, or open a run for more options." />
      <div className="mb-4 flex flex-wrap gap-2">
        <select className="input w-auto" value={planId} onChange={(e) => setFilter('plan', e.target.value)}>
          <option value="">All plans</option>
          {plans?.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>
        <select className="input w-auto" value={status} onChange={(e) => setFilter('status', e.target.value)}>
          <option value="">Any status</option>
          {['success', 'partial', 'failed', 'running'].map((s) => (
            <option key={s}>{s}</option>
          ))}
        </select>
      </div>
      {!data ? (
        <Spinner />
      ) : data.runs.length === 0 ? (
        <Empty icon={<History className="h-6 w-6" />} title="No runs yet" desc="Runs appear here as soon as a plan executes." />
      ) : (
        <>
          <div className="card overflow-x-auto">
            <table className="w-full">
              <thead className="border-b border-slate-200 dark:border-slate-800">
                <tr>
                  <th className="th">Status</th>
                  <th className="th">Plan</th>
                  <th className="th">Started</th>
                  <th className="th">Duration</th>
                  <th className="th">Size</th>
                  <th className="th">Type</th>
                  <th className="th"><span className="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {data.runs.map((r) => (
                  <tr key={r.id} className="cursor-pointer hover:bg-slate-50 dark:hover:bg-slate-800/50" onClick={() => setOpenRun(r.id)}>
                    <td className="td">
                      <Badge status={r.status} />
                    </td>
                    <td className="td font-medium">
                      {r.plan_name}
                      {r.encrypted && <Lock className="ml-1 inline h-3 w-3 text-emerald-600" />}
                      {r.error && <div className="max-w-sm truncate text-xs font-normal text-rose-600">{r.error}</div>}
                    </td>
                    <td className="td whitespace-nowrap text-slate-500" title={dateTime(r.started_at)}>
                      {ago(r.started_at)}
                    </td>
                    <td className="td">{duration(r.duration_ms)}</td>
                    <td className="td">{r.kind === 'backup' ? bytes(r.size_bytes) : '—'}</td>
                    <td className="td text-xs text-slate-500">
                      {r.kind} · {r.trigger}
                    </td>
                    <td className="td text-right">{canQuickRestore(r) && <QuickRestoreButton run={r} onStarted={(id) => (reload(), setOpenRun(id))} />}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="mt-3 flex items-center justify-between text-sm text-slate-500">
            <span>{data.total} runs</span>
            <div className="flex gap-2">
              <button className="btn-secondary" disabled={page === 0} onClick={() => setPage(page - 1)}>
                Previous
              </button>
              <button className="btn-secondary" disabled={(page + 1) * 25 >= data.total} onClick={() => setPage(page + 1)}>
                Next
              </button>
            </div>
          </div>
        </>
      )}
      <RunDetail id={openRun} onClose={() => (setOpenRun(null), reload())} onOpen={setOpenRun} />
    </div>
  )
}

function RunDetail({ id, onClose, onOpen }: { id: number | null; onClose: () => void; onOpen: (id: number) => void }) {
  const toast = useToast()
  const [run, setRun] = useState<Run | null>(null)
  const [restoring, setRestoring] = useState<Artifact | null>(null)

  useEffect(() => {
    setRun(null)
    if (!id) return
    let alive = true
    const load = () =>
      get<Run>(`/runs/${id}`)
        .then((r) => {
          if (!alive) return
          setRun(r)
          if (r.status === 'running') setTimeout(load, 2000)
        })
        .catch(() => {})
    load()
    return () => {
      alive = false
    }
  }, [id])

  const cancel = async () => {
    try {
      await post(`/runs/${id}/cancel`)
      toast('info', 'Cancelling…')
    } catch (e: any) {
      toast('error', e.message)
    }
  }

  return (
    <Modal open={!!id} onClose={onClose} title={run ? `Run #${run.id} — ${run.plan_name}` : 'Run'} wide>
      {!run ? (
        <Spinner />
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <Badge status={run.status} />
            <span className="text-sm text-slate-500">
              {run.kind} · {run.trigger} · {dateTime(run.started_at)} · {duration(run.duration_ms)}
            </span>
            {canQuickRestore(run) && (
              <div className="ml-auto">
                <QuickRestoreButton run={run} onStarted={onOpen} />
              </div>
            )}
            {run.status === 'running' && (
              <button className="btn-secondary ml-auto px-2.5 py-1 text-xs" onClick={cancel}>
                <Ban className="h-3.5 w-3.5" /> Cancel
              </button>
            )}
          </div>
          {run.error && <Alert kind={run.status === 'partial' ? 'warn' : 'error'}>{run.error}</Alert>}
          <dl className="grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-2">
            {run.server_version && <Item k="Server" v={run.server_version} />}
            {run.client_tool && <Item k="Client tool" v={run.client_tool} />}
            {run.kind === 'backup' && <Item k="Size" v={`${bytes(run.size_bytes)} (${run.compression || 'zstd'}${run.encrypted ? ', encrypted' : ''})`} />}
            {run.sha256 && <Item k="SHA-256" v={<span className="font-mono text-xs break-all">{run.sha256}</span>} />}
            {run.filename && <Item k="File" v={<span className="font-mono text-xs break-all">{run.filename}</span>} />}
          </dl>

          {run.kind === 'backup' && run.artifacts && run.artifacts.length > 0 && (
            <div>
              <h3 className="mb-2 text-sm font-semibold">Stored copies</h3>
              <p className="mb-2 text-xs text-slate-500">Use Restore on a copy to choose a different target database or copy.</p>
              <div className="divide-y divide-slate-100 rounded-lg border border-slate-200 dark:divide-slate-800 dark:border-slate-800">
                {run.artifacts.map((a) => (
                  <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 text-sm">
                    <div className="min-w-0">
                      <div className="font-medium">
                        {a.destination_name} <Badge status={a.status} />
                      </div>
                      <div className="text-xs text-slate-500">
                        {bytes(a.size_bytes)}
                        {a.storage_class && ` · ${a.storage_class}`}
                        {a.error && <span className="text-rose-600"> · {a.error}</span>}
                      </div>
                    </div>
                    {a.status === 'stored' && (
                      <div className="flex gap-2">
                        <a className="btn-secondary px-2.5 py-1 text-xs" href={`/api/artifacts/${a.id}/download`}>
                          <Download className="h-3.5 w-3.5" /> Download
                        </a>
                        <button className="btn-secondary px-2.5 py-1 text-xs" onClick={() => setRestoring(a)}>
                          <RotateCcw className="h-3.5 w-3.5" /> Restore
                        </button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          <div>
            <h3 className="mb-2 text-sm font-semibold">Log</h3>
            <pre className="max-h-80 overflow-auto rounded-lg bg-slate-950 p-3 text-xs leading-relaxed whitespace-pre-wrap text-slate-200">{run.log || '(no output yet)'}</pre>
          </div>
        </div>
      )}
      {restoring && run && <RestoreDialog artifact={restoring} run={run} onClose={() => setRestoring(null)} />}
    </Modal>
  )
}

function Item({ k, v }: { k: string; v: React.ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-slate-500">{k}</dt>
      <dd>{v}</dd>
    </div>
  )
}

function RestoreDialog({ artifact, run, onClose }: { artifact: Artifact; run: Run; onClose: () => void }) {
  const toast = useToast()
  const { data: sources } = useLoad(() => get<Source[]>('/sources'))
  const compatible = sources?.filter((s) => s.engine === run.engine || (['mysql', 'mariadb'].includes(s.engine) && ['mysql', 'mariadb'].includes(run.engine)))
  const [target, setTarget] = useState(0)
  const [db, setDb] = useState('')
  const [pass, setPass] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const tgt = sources?.find((s) => s.id === target)

  const go = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await post(`/artifacts/${artifact.id}/restore`, { target_source_id: target, target_database: db, passphrase: pass, confirm })
      toast('success', `Restore started (run #${r.run_id})`)
      onClose()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal open onClose={onClose} title="Restore backup">
      <div className="space-y-4">
        <Alert kind="warn" title="This overwrites data">
          {run.engine === 'redis'
            ? 'Keys in the backup replace keys with the same name in the target; other keys are kept. Consider restoring into an empty database number first.'
            : 'Tables/collections contained in the backup are dropped and recreated in the target database. Consider restoring into a new, empty database first.'}
        </Alert>
        <Field label="Restore into">
          <select className="input" value={target} onChange={(e) => setTarget(+e.target.value)}>
            <option value={0}>Select database…</option>
            {compatible?.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name} ({s.config.database || 'all'})
              </option>
            ))}
          </select>
        </Field>
        <Field label="Target database name (optional)" hint={run.engine === 'redis' ? 'Put every key into this database number instead of the original ones, e.g. 1.' : 'Override the database configured on the source, e.g. restore into “myapp_restore”. The database must already exist.'}>
          <input className="input" value={db} onChange={(e) => setDb(e.target.value)} placeholder={tgt?.config.database || ''} />
        </Field>
        {run.encrypted && (
          <Field label="Encryption passphrase (optional)" hint="Leave empty to use the passphrase saved on the plan">
            <input className="input" type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="off" />
          </Field>
        )}
        {tgt && (
          <Field label={`Type “${tgt.name}” to confirm`}>
            <input className="input" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" />
          </Field>
        )}
        {error && <Alert kind="error">{error}</Alert>}
        <div className="flex justify-end gap-2">
          <button className="btn-ghost" onClick={onClose}>
            Cancel
          </button>
          <button className="btn-danger" disabled={!tgt || confirm !== tgt.name || busy} onClick={go}>
            {busy ? <Spinner /> : <RotateCcw className="h-4 w-4" />} Restore now
          </button>
        </div>
      </div>
    </Modal>
  )
}
