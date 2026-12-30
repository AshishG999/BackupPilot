import { Link } from 'react-router'
import { AlertTriangle, ArrowRight, CalendarClock, CheckCircle2, Database, HardDrive, Plus, XCircle } from 'lucide-react'
import { get } from '../api'
import type { Run } from '../types'
import { Alert, Badge, Spinner, useLoad } from '../ui'
import { ago, bytes, duration } from '../util'

interface Dash {
  stats: { total_24h: number; success_24h: number; failed_24h: number; running: number; stored_bytes: number; stored_count: number }
  plans: number
  sources: number
  destinations: number
  upcoming: { plan_id: number; name: string; next_run: string }[] | null
  recent_runs: Run[]
  failing_plans: string[]
}

function Stat({ label, value, sub, icon, tone = 'indigo' }: { label: string; value: React.ReactNode; sub?: string; icon: React.ReactNode; tone?: string }) {
  const tones: Record<string, string> = {
    indigo: 'bg-indigo-50 text-indigo-600 dark:bg-indigo-500/10',
    green: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10',
    red: 'bg-rose-50 text-rose-600 dark:bg-rose-500/10',
    slate: 'bg-slate-100 text-slate-600 dark:bg-slate-800',
  }
  return (
    <div className="card flex items-center gap-4 p-5">
      <div className={`rounded-lg p-2.5 ${tones[tone]}`}>{icon}</div>
      <div>
        <div className="text-xs text-slate-500">{label}</div>
        <div className="text-2xl font-semibold tabular-nums">{value}</div>
        {sub && <div className="text-xs text-slate-500">{sub}</div>}
      </div>
    </div>
  )
}

export default function Dashboard() {
  const { data } = useLoad(() => get<Dash>('/dashboard'), [], 5000)
  if (!data) return <Spinner />

  if (data.plans === 0)
    return (
      <div className="mx-auto max-w-2xl py-10">
        <h1 className="text-2xl font-semibold">Welcome to BackupPilot 👋</h1>
        <p className="mt-2 text-slate-500">Set up your first automatic backup in about a minute:</p>
        <ol className="mt-6 space-y-3">
          {[
            [Database, 'Connect a database', 'PostgreSQL, MySQL, MariaDB or MongoDB — by URL or host & credentials.'],
            [HardDrive, 'Choose where to store backups', 'A local folder, Amazon S3 (or R2, MinIO…), or Google Cloud Storage.'],
            [CalendarClock, 'Pick a schedule & retention', 'Twice daily, daily, weekly, monthly, yearly or custom — and how many to keep.'],
          ].map(([Icon, t, d]: any, i) => (
            <li key={i} className="card flex items-start gap-4 p-4">
              <div className="rounded-lg bg-indigo-50 p-2 text-indigo-600 dark:bg-indigo-500/10">
                <Icon className="h-5 w-5" />
              </div>
              <div>
                <div className="font-medium">
                  {i + 1}. {t}
                </div>
                <div className="text-sm text-slate-500">{d}</div>
              </div>
            </li>
          ))}
        </ol>
        <Link to="/plans/new" className="btn-primary mt-6">
          <Plus className="h-4 w-4" /> Create my first backup plan
        </Link>
      </div>
    )

  const s = data.stats
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">Dashboard</h1>
        <Link to="/plans/new" className="btn-primary">
          <Plus className="h-4 w-4" /> New plan
        </Link>
      </div>

      {data.failing_plans.length > 0 && (
        <Alert kind="error" title="Attention needed">
          The last run failed for: <b>{data.failing_plans.join(', ')}</b>.{' '}
          <Link to="/runs?status=failed" className="underline">
            View failures
          </Link>
        </Alert>
      )}

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <Stat label="Backup plans" value={data.plans} sub={`${data.sources} databases · ${data.destinations} storages`} icon={<CalendarClock className="h-5 w-5" />} />
        <Stat label="Successful (24h)" value={s.success_24h} sub={s.running ? `${s.running} running now` : undefined} icon={<CheckCircle2 className="h-5 w-5" />} tone="green" />
        <Stat label="Failed (24h)" value={s.failed_24h} icon={s.failed_24h ? <XCircle className="h-5 w-5" /> : <AlertTriangle className="h-5 w-5" />} tone={s.failed_24h ? 'red' : 'slate'} />
        <Stat label="Stored backups" value={bytes(s.stored_bytes)} sub={`${s.stored_count} files across all storages`} icon={<HardDrive className="h-5 w-5" />} tone="slate" />
      </div>

      <div className="grid gap-6 lg:grid-cols-3">
        <div className="card lg:col-span-2">
          <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3 dark:border-slate-800">
            <h2 className="font-semibold">Recent activity</h2>
            <Link to="/runs" className="flex items-center gap-1 text-sm text-indigo-600">
              All runs <ArrowRight className="h-3.5 w-3.5" />
            </Link>
          </div>
          <ul className="divide-y divide-slate-100 dark:divide-slate-800">
            {data.recent_runs.length === 0 && <li className="px-5 py-6 text-sm text-slate-500">No runs yet.</li>}
            {data.recent_runs.map((r) => (
              <li key={r.id} className="flex items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0">
                  <div className="truncate text-sm font-medium">
                    {r.plan_name} {r.kind === 'restore' && <span className="text-xs text-slate-500">(restore)</span>}
                  </div>
                  <div className="text-xs text-slate-500">
                    {ago(r.started_at)} · {duration(r.duration_ms)}
                    {r.kind === 'backup' && r.size_bytes > 0 && ` · ${bytes(r.size_bytes)}`}
                  </div>
                </div>
                <Badge status={r.status} />
              </li>
            ))}
          </ul>
        </div>
        <div className="card">
          <div className="border-b border-slate-200 px-5 py-3 dark:border-slate-800">
            <h2 className="font-semibold">Upcoming</h2>
          </div>
          <ul className="divide-y divide-slate-100 dark:divide-slate-800">
            {(data.upcoming ?? []).length === 0 && <li className="px-5 py-6 text-sm text-slate-500">No scheduled runs.</li>}
            {(data.upcoming ?? [])
              .sort((a, b) => a.next_run.localeCompare(b.next_run))
              .slice(0, 8)
              .map((u) => (
                <li key={u.plan_id} className="flex items-center justify-between px-5 py-3 text-sm">
                  <span className="truncate font-medium">{u.name}</span>
                  <span className="shrink-0 text-xs text-slate-500">{ago(u.next_run)}</span>
                </li>
              ))}
          </ul>
        </div>
      </div>
    </div>
  )
}
