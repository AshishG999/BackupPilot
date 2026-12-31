import { useState } from 'react'
import { RotateCcw } from 'lucide-react'
import { get, post } from '../api'
import type { Run } from '../types'
import { Alert, Modal, Spinner, useLoad, useToast } from '../ui'
import { dateTime } from '../util'

interface QuickRestorePlan {
  run_id: number
  artifact_id: number
  destination_name: string
  storage_class: string
  source_id: number
  source_name: string
  engine: string
  database: string
  encrypted: boolean
  warnings: string[]
}

/** True when a run can be restored with one click into its plan's own database. */
export const canQuickRestore = (r: Run) => r.kind === 'backup' && (r.status === 'success' || r.status === 'partial') && r.plan_id != null

/** One-click restore: the server picks the fastest stored copy and the plan's database; the user only confirms. */
export function QuickRestoreButton({ run, onStarted, className = 'btn-secondary px-2.5 py-1 text-xs' }: { run: Run; onStarted?: (runId: number) => void; className?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        className={className}
        title="Restore this backup into the plan's database"
        onClick={(e) => {
          e.stopPropagation()
          setOpen(true)
        }}
      >
        <RotateCcw className="h-3.5 w-3.5" /> Restore
      </button>
      {open && <QuickRestoreDialog run={run} onClose={() => setOpen(false)} onStarted={onStarted} />}
    </>
  )
}

function QuickRestoreDialog({ run, onClose, onStarted }: { run: Run; onClose: () => void; onStarted?: (runId: number) => void }) {
  const toast = useToast()
  const { data: plan, error: loadError } = useLoad(() => get<QuickRestorePlan>(`/runs/${run.id}/quick-restore`))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const go = async () => {
    if (!plan) return
    setBusy(true)
    setError('')
    try {
      const r = await post(`/runs/${run.id}/quick-restore`, { source_id: plan.source_id })
      toast('success', `Restore started (run #${r.run_id})`)
      onClose()
      onStarted?.(r.run_id)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="text-left font-normal" onClick={(e) => e.stopPropagation()}>
      <Modal open onClose={onClose} title="Restore backup">
        {loadError ? (
          <div className="space-y-4">
            <Alert kind="error">{String(loadError)}</Alert>
            <div className="flex justify-end">
              <button className="btn-ghost" onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        ) : !plan ? (
          <Spinner />
        ) : (
          <div className="space-y-4">
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
              <dt className="text-slate-500">Backup</dt>
              <dd>
                {run.plan_name} · {dateTime(run.started_at)}
              </dd>
              <dt className="text-slate-500">Restore into</dt>
              <dd className="font-medium">
                {plan.source_name} <span className="font-normal text-slate-500">({plan.database || 'all databases in the backup'})</span>
              </dd>
              <dt className="text-slate-500">Read from</dt>
              <dd>
                {plan.destination_name}
                {plan.storage_class && <span className="text-slate-500"> · {plan.storage_class}</span>}
                {plan.encrypted && <span className="text-slate-500"> · decrypted with the plan's passphrase</span>}
              </dd>
            </dl>
            <Alert kind="warn" title="This overwrites data">
              {plan.engine === 'redis' ? (
                <>Keys in the backup replace keys with the same name in <b>{plan.source_name}</b>; other keys are kept.</>
              ) : (
                <>Tables and collections in the backup are dropped and recreated in <b>{plan.source_name}</b>.</>
              )}{' '}
              To restore somewhere else, open the run and use Restore on a stored copy.
            </Alert>
            {plan.warnings.map((w) => (
              <Alert key={w} kind="warn">
                {w}
              </Alert>
            ))}
            {error && <Alert kind="error">{error}</Alert>}
            <div className="flex justify-end gap-2">
              <button className="btn-ghost" onClick={onClose}>
                Cancel
              </button>
              <button className="btn-danger" disabled={busy} onClick={go} autoFocus>
                {busy ? <Spinner /> : <RotateCcw className="h-4 w-4" />} Restore now
              </button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  )
}
