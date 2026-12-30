import { useState } from 'react'
import { KeyRound } from 'lucide-react'
import { post } from '../api'
import { Alert, Field, Spinner } from '../ui'

export function PasswordForm({ onDone, submitLabel = 'Change password' }: { onDone: () => void; submitLabel?: string }) {
  const [cur, setCur] = useState('')
  const [pw, setPw] = useState('')
  const [pw2, setPw2] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const strong = pw.length >= 14 && /[a-z]/.test(pw) && /[A-Z0-9]/.test(pw)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    if (pw !== pw2) return setError('Passwords do not match')
    setBusy(true)
    try {
      await post('/auth/password', { current_password: cur, new_password: pw })
      setCur('')
      setPw('')
      setPw2('')
      onDone()
    } catch (err: any) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="space-y-4">
      {error && <Alert kind="error">{error}</Alert>}
      <Field label="Current password">
        <input className="input" type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} required />
      </Field>
      <Field label="New password" hint={pw && (strong ? 'Strong password ✓' : 'At least 10 characters; 14+ with mixed characters recommended')}>
        <input className="input" type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)} minLength={10} required />
      </Field>
      <Field label="Repeat new password">
        <input className="input" type="password" autoComplete="new-password" value={pw2} onChange={(e) => setPw2(e.target.value)} required />
      </Field>
      <button className="btn-primary w-full" disabled={busy}>
        {busy ? <Spinner /> : <KeyRound className="h-4 w-4" />} {submitLabel}
      </button>
    </form>
  )
}

export default function ForcePassword({ username, onDone }: { username: string; onDone: () => void }) {
  return (
    <div className="flex min-h-screen items-center justify-center px-4">
      <div className="w-full max-w-sm">
        <div className="mb-6 text-center">
          <h1 className="text-xl font-semibold">Choose a new password</h1>
          <p className="mt-1 text-sm text-slate-500">
            Welcome, <b>{username}</b>. For security, the initial password must be replaced before you continue.
          </p>
        </div>
        <div className="card p-6">
          <PasswordForm onDone={onDone} submitLabel="Save and continue" />
        </div>
      </div>
    </div>
  )
}
