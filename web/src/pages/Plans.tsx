import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { AlertTriangle, CalendarClock, Lock, Pencil, Play, Plus, Trash2 } from 'lucide-react'
import { del, get, post } from '../api'
import type { Destination, Plan } from '../types'
import { Badge, Confirm, Empty, PageHeader, Spinner, useLoad, useToast } from '../ui'
import { ago, bytes, describeRetention, describeSchedule, ENGINE_LABEL } from '../util'

export default function Plans() {
  const toast = useToast()
  const nav = useNavigate()
  const { data: plans, reload } = useLoad(() => get<Plan[]>('/plans'), [], 5000)
  const { data: dests } = useLoad(() => get<Destination[]>('/destinations'))
  const [deleting, setDeleting] = useState<Plan | null>(null)
  const destName = (id: number) => dests?.find((d) => d.id === id)?.name ?? `#${id}`

  const run = async (p: Plan) => {
    try {
      await post(`/plans/${p.id}/run`)
      toast('success', `Backup of “${p.name}” started`)
      reload()
    } catch (e: any) {
      toast('error', e.message)
    }
  }

  return (
    <div>
      <PageHeader
        title="Backup plans"
        desc="Each plan backs up one database to one or more storages on a schedule."
        actions={
          <Link to="/plans/new" className="btn-primary">
            <Plus className="h-4 w-4" /> New plan
          </Link>
        }
      />
      {!plans ? (
        <Spinner />
      ) : plans.length === 0 ? (
        <Empty
          icon={<CalendarClock className="h-6 w-6" />}
          title="No backup plans yet"
          desc="Create your first plan in three steps: pick a database, pick a storage, pick a schedule."
          action={
            <Link to="/plans/new" className="btn-primary">
              <Plus className="h-4 w-4" /> Create backup plan
            </Link>
          }
        />
      ) : (
        <div className="grid gap-4">
          {plans.map((p) => (
            <div key={p.id} className="card p-5">
              <div className="flex flex-wrap items-start justify-between gap-4">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-base font-semibold">{p.name}</h3>
                    {!p.enabled && <Badge status="disabled">paused</Badge>}
                    {p.encrypt && (
                      <span title="Encrypted backups" className="text-emerald-600">
                        <Lock className="h-3.5 w-3.5" />
                      </span>
                    )}
                    {p.running ? <Badge status="running">running</Badge> : p.last_run && <Badge status={p.last_run.status} />}
                  </div>
                  <div className="mt-1 text-sm text-slate-500">
                    {ENGINE_LABEL[p.engine]} · <b className="font-medium text-slate-700 dark:text-slate-300">{p.source_name}</b> → {p.destination_ids.map(destName).join(', ')}
                  </div>
                </div>
                <div className="flex gap-1">
                  <button className="btn-secondary" disabled={p.running} onClick={() => run(p)}>
                    <Play className="h-4 w-4" /> Run now
                  </button>
                  <button className="btn-ghost p-2" title="Edit" onClick={() => nav(`/plans/${p.id}/edit`)}>
                    <Pencil className="h-4 w-4" />
                  </button>
                  <button className="btn-ghost p-2 text-rose-600" title="Delete" onClick={() => setDeleting(p)}>
                    <Trash2 className="h-4 w-4" />
                  </button>
                </div>
              </div>
              <dl className="mt-4 grid grid-cols-2 gap-3 text-sm sm:grid-cols-4">
                <div>
                  <dt className="text-xs text-slate-500">Schedule</dt>
                  <dd>{describeSchedule(p.schedule_preset, p.cron_expr)}</dd>
                </div>
                <div>
                  <dt className="text-xs text-slate-500">Retention</dt>
                  <dd>{describeRetention(p.retention)}</dd>
                </div>
                <div>
                  <dt className="text-xs text-slate-500">Last backup</dt>
                  <dd>{p.last_run ? `${ago(p.last_run.started_at)} · ${bytes(p.last_run.size_bytes)}` : 'never'}</dd>
                </div>
                <div>
                  <dt className="text-xs text-slate-500">Next run</dt>
                  <dd>{p.enabled && p.next_run ? ago(p.next_run) : '—'}</dd>
                </div>
              </dl>
              {p.last_run?.error && (p.last_run.status === 'failed' || p.last_run.status === 'partial') && (
                <div className="mt-3 truncate rounded-md bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:bg-rose-950/40 dark:text-rose-300" title={p.last_run.error}>
                  {p.last_run.error}
                </div>
              )}
              {p.warnings.length > 0 && (
                <details className="mt-3 text-xs text-amber-700 dark:text-amber-300">
                  <summary className="flex cursor-pointer items-center gap-1">
                    <AlertTriangle className="h-3.5 w-3.5" /> {p.warnings.length} cost/safety warning{p.warnings.length > 1 && 's'}
                  </summary>
                  <ul className="mt-2 list-disc space-y-1 pl-5">
                    {p.warnings.map((w) => (
                      <li key={w}>{w}</li>
                    ))}
                  </ul>
                </details>
              )}
            </div>
          ))}
        </div>
      )}
      <Confirm
        open={!!deleting}
        title="Delete backup plan?"
        message={
          <>
            The plan <b>{deleting?.name}</b> and its schedule will be removed. Existing backup files are <b>not</b> deleted and stay listed in History.
          </>
        }
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await del(`/plans/${deleting!.id}`)
            toast('success', 'Plan deleted')
            reload()
          } catch (e: any) {
            toast('error', e.message)
          }
        }}
      />
    </div>
  )
}
