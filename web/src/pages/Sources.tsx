import { useState } from 'react'
import { Database, Pencil, Plus, Trash2 } from 'lucide-react'
import { del, get } from '../api'
import type { Source } from '../types'
import SourceForm from '../components/SourceForm'
import { Confirm, Empty, Modal, PageHeader, Spinner, useLoad, useToast } from '../ui'
import { ENGINE_LABEL } from '../util'

export default function Sources() {
  const toast = useToast()
  const { data, reload } = useLoad(() => get<Source[]>('/sources'))
  const [editing, setEditing] = useState<Source | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Source | null>(null)

  return (
    <div>
      <PageHeader
        title="Databases"
        desc="Connections to the databases you back up. Credentials are encrypted at rest."
        actions={
          <button className="btn-primary" onClick={() => setEditing('new')}>
            <Plus className="h-4 w-4" /> Add database
          </button>
        }
      />
      {!data ? (
        <Spinner />
      ) : data.length === 0 ? (
        <Empty
          icon={<Database className="h-6 w-6" />}
          title="No databases yet"
          desc="Add a PostgreSQL, MySQL, MariaDB or MongoDB connection with a URL or host & credentials."
          action={
            <button className="btn-primary" onClick={() => setEditing('new')}>
              <Plus className="h-4 w-4" /> Add database
            </button>
          }
        />
      ) : (
        <div className="card overflow-x-auto">
          <table className="w-full">
            <thead className="border-b border-slate-200 dark:border-slate-800">
              <tr>
                <th className="th">Name</th>
                <th className="th">Engine</th>
                <th className="th">Connection</th>
                <th className="th">Server version</th>
                <th className="th">Plans</th>
                <th className="th" />
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
              {data.map((s) => (
                <tr key={s.id}>
                  <td className="td font-medium">{s.name}</td>
                  <td className="td">{ENGINE_LABEL[s.engine]}</td>
                  <td className="td max-w-xs truncate font-mono text-xs text-slate-500">
                    {s.config.mode === 'url' ? s.url_redacted : `${s.config.username}@${s.config.host}:${s.config.port}/${s.config.database || '*'}`}
                  </td>
                  <td className="td text-xs text-slate-500">{s.server_version || 'not tested'}</td>
                  <td className="td">{s.used_by}</td>
                  <td className="td whitespace-nowrap text-right">
                    <button className="btn-ghost p-2" onClick={() => setEditing(s)} title="Edit">
                      <Pencil className="h-4 w-4" />
                    </button>
                    <button className="btn-ghost p-2 text-rose-600" onClick={() => setDeleting(s)} title="Delete">
                      <Trash2 className="h-4 w-4" />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Modal open={!!editing} onClose={() => setEditing(null)} title={editing === 'new' ? 'Add database' : 'Edit database'} wide>
        {editing && (
          <SourceForm
            initial={editing === 'new' ? undefined : editing}
            onCancel={() => setEditing(null)}
            onSaved={() => {
              setEditing(null)
              toast('success', 'Database saved')
              reload()
            }}
          />
        )}
      </Modal>
      <Confirm
        open={!!deleting}
        title="Delete database?"
        message={
          <>
            Remove the connection <b>{deleting?.name}</b>? Plans using it must be deleted first.
          </>
        }
        onClose={() => setDeleting(null)}
        onConfirm={async () => {
          try {
            await del(`/sources/${deleting!.id}`)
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
