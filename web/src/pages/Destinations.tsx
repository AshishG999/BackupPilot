import { useState } from 'react'
import { Cloud, FolderOpen, HardDrive, Layers, Pencil, Plus, Trash2 } from 'lucide-react'
import { del, get, post } from '../api'
import type { Destination } from '../types'
import DestinationForm from '../components/DestinationForm'
import { Confirm, Empty, Modal, PageHeader, Spinner, useLoad, useToast } from '../ui'
import { bytes, DEST_LABEL } from '../util'

export default function Destinations() {
  const toast = useToast()
  const { data, reload } = useLoad(() => get<Destination[]>('/destinations'))
  const [editing, setEditing] = useState<Destination | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Destination | null>(null)

  const apply = async (d: Destination) => {
    try {
      const r = await post(`/destinations/${d.id}/lifecycle`)
      toast('success', r.message)
    } catch (e: any) {
      toast('error', e.message)
    }
  }

  return (
    <div>
      <PageHeader
        title="Storage"
        desc="Where backups are kept: local disk, Amazon S3 (and compatible) or Google Cloud Storage."
        actions={
          <button className="btn-primary" onClick={() => setEditing('new')}>
            <Plus className="h-4 w-4" /> Add storage
          </button>
        }
      />
      {!data ? (
        <Spinner />
      ) : data.length === 0 ? (
        <Empty
          icon={<HardDrive className="h-6 w-6" />}
          title="No storage yet"
          desc="Add a local folder or a cloud bucket. Tip: keep at least one copy off-site."
          action={
            <button className="btn-primary" onClick={() => setEditing('new')}>
              <Plus className="h-4 w-4" /> Add storage
            </button>
          }
        />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2">
          {data.map((d) => {
            const Icon = d.type === 'local' ? FolderOpen : Cloud
            return (
              <div key={d.id} className="card p-5">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex min-w-0 items-start gap-3">
                    <div className="rounded-lg bg-indigo-50 p-2 text-indigo-600 dark:bg-indigo-500/10">
                      <Icon className="h-5 w-5" />
                    </div>
                    <div className="min-w-0">
                      <div className="font-semibold">{d.name}</div>
                      <div className="text-xs text-slate-500">{DEST_LABEL[d.type]}</div>
                      <div className="mt-1 truncate font-mono text-xs text-slate-500">
                        {d.type === 'local' ? d.config.path : `${d.type === 's3' ? 's3' : 'gs'}://${d.config.bucket}/${d.config.prefix ?? ''}`}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0">
                    <button className="btn-ghost p-2" onClick={() => setEditing(d)} title="Edit">
                      <Pencil className="h-4 w-4" />
                    </button>
                    <button className="btn-ghost p-2 text-rose-600" onClick={() => setDeleting(d)} title="Delete">
                      <Trash2 className="h-4 w-4" />
                    </button>
                  </div>
                </div>
                <div className="mt-4 flex flex-wrap gap-x-5 gap-y-1 text-xs text-slate-600 dark:text-slate-400">
                  <span>
                    {d.stored_count} backups · {bytes(d.stored_bytes)}
                  </span>
                  <span>used by {d.used_by} plan(s)</span>
                  {d.config.storage_class && <span>class {d.config.storage_class}</span>}
                </div>
                {d.config.lifecycle?.enabled && (
                  <div className="mt-3 flex items-center justify-between gap-2 rounded-md bg-slate-50 px-3 py-2 text-xs dark:bg-slate-800/60">
                    <span className="flex items-center gap-1.5">
                      <Layers className="h-3.5 w-3.5 text-indigo-600" />
                      {d.config.lifecycle.transitions.map((t) => `${t.days}d → ${t.storage_class}`).join(' · ')}
                      {d.config.lifecycle.expire_days > 0 && ` · delete at ${d.config.lifecycle.expire_days}d`}
                    </span>
                    <button className="btn-ghost px-2 py-1 text-xs" onClick={() => apply(d)}>
                      Re-apply rule
                    </button>
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
      <Modal open={!!editing} onClose={() => setEditing(null)} title={editing === 'new' ? 'Add storage' : 'Edit storage'} wide>
        {editing && (
          <DestinationForm
            initial={editing === 'new' ? undefined : editing}
            onCancel={() => setEditing(null)}
            onSaved={() => {
              setEditing(null)
              toast('success', 'Storage saved')
              reload()
            }}
          />
        )}
      </Modal>
      <Confirm
        open={!!deleting}
        title="Delete storage?"
        message={
          <>
            Remove <b>{deleting?.name}</b> from BackupPilot? Files already stored there are <b>not</b> deleted. Plans using it must be changed first.
          </>
        }
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await del(`/destinations/${deleting!.id}`)
            toast('success', 'Deleted')
            reload()
          } catch (e: any) {
            toast('error', e.message)
          }
        }}
      />
    </div>
  )
}
