import { useState } from 'react'
import { LogIn } from 'lucide-react'
import { post } from '../api'
import { Alert, Field, Spinner } from '../ui'

export default function Login({ onLogin }: { onLogin: () => void }) {
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await post('/auth/login', { username, password })
      onLogin()
    } catch (err: any) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-gradient-to-br from-indigo-50 via-slate-50 to-white px-4 dark:from-slate-950 dark:via-slate-950 dark:to-indigo-950/40">
      <div className="w-full max-w-sm">
        <div className="mb-6 flex flex-col items-center text-center">
          <img src="/favicon.svg" alt="" className="mb-3 h-12 w-12" />
          <h1 className="text-xl font-semibold">Sign in to BackupPilot</h1>
          <p className="mt-1 text-sm text-slate-500">Simple, secure database backups</p>
        </div>
        <form onSubmit={submit} className="card space-y-4 p-6">
          {error && <Alert kind="error">{error}</Alert>}
          <Field label="Username">
            <input className="input" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
          </Field>
          <Field label="Password">
            <input className="input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />
          </Field>
          <button className="btn-primary w-full" disabled={busy}>
            {busy ? <Spinner /> : <LogIn className="h-4 w-4" />} Sign in
          </button>
          <p className="text-center text-xs text-slate-500">
            First start? The initial password is printed in the container logs:
            <code className="mt-1 block rounded bg-slate-100 px-2 py-1 dark:bg-slate-800">docker logs backuppilot</code>
          </p>
        </form>
      </div>
    </div>
  )
}
