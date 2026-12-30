import { useCallback, useEffect, useState } from 'react'
import { NavLink, Navigate, Route, Routes, useNavigate } from 'react-router'
import { CalendarClock, Database, HardDrive, History, LayoutDashboard, LogOut, Menu, Settings as SettingsIcon, X } from 'lucide-react'
import { get, onAuthError, post } from './api'
import { cx, Spinner } from './ui'
import Login from './pages/Login'
import ForcePassword from './pages/ForcePassword'
import Dashboard from './pages/Dashboard'
import Plans from './pages/Plans'
import PlanWizard from './pages/PlanWizard'
import Sources from './pages/Sources'
import Destinations from './pages/Destinations'
import Runs from './pages/Runs'
import Settings from './pages/Settings'

export interface Me {
  username: string
  must_change_password: boolean
  version?: string
}

const NAV = [
  { to: '/', label: 'Dashboard', icon: LayoutDashboard, end: true },
  { to: '/plans', label: 'Backup plans', icon: CalendarClock },
  { to: '/sources', label: 'Databases', icon: Database },
  { to: '/destinations', label: 'Storage', icon: HardDrive },
  { to: '/runs', label: 'History & restore', icon: History },
  { to: '/settings', label: 'Settings', icon: SettingsIcon },
]

export default function App() {
  const [me, setMe] = useState<Me | null | undefined>(undefined)
  const nav = useNavigate()

  const refresh = useCallback(() => {
    get<Me>('/auth/me')
      .then(setMe)
      .catch((e) => {
        if (e.status === 403) setMe((m) => ({ username: m?.username ?? 'admin', must_change_password: true }))
        else setMe(null)
      })
  }, [])

  useEffect(() => {
    onAuthError((status) => {
      if (status === 401) setMe(null)
      else setMe((m) => (m ? { ...m, must_change_password: true } : m))
    })
    refresh()
  }, [refresh])

  if (me === undefined)
    return (
      <div className="flex h-screen items-center justify-center">
        <Spinner className="h-6 w-6 text-indigo-600" />
      </div>
    )
  if (me === null) return <Login onLogin={refresh} />
  if (me.must_change_password) return <ForcePassword username={me.username} onDone={refresh} />

  const logout = async () => {
    await post('/auth/logout').catch(() => {})
    setMe(null)
    nav('/')
  }

  return (
    <Shell me={me} onLogout={logout}>
      <Routes>
        <Route path="/" element={<Dashboard />} />
        <Route path="/plans" element={<Plans />} />
        <Route path="/plans/new" element={<PlanWizard />} />
        <Route path="/plans/:id/edit" element={<PlanWizard />} />
        <Route path="/sources" element={<Sources />} />
        <Route path="/destinations" element={<Destinations />} />
        <Route path="/runs" element={<Runs />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Shell>
  )
}

function Logo() {
  return (
    <div className="flex items-center gap-2.5">
      <img src="/favicon.svg" alt="" className="h-8 w-8" />
      <div className="leading-tight">
        <div className="font-semibold">BackupPilot</div>
        <div className="text-[11px] text-slate-500">database backups, simplified</div>
      </div>
    </div>
  )
}

function Shell({ me, onLogout, children }: { me: Me; onLogout: () => void; children: React.ReactNode }) {
  const [open, setOpen] = useState(false)
  const sidebar = (
    <nav className="flex h-full flex-col gap-1 p-3">
      <div className="mb-4 px-2 pt-2">
        <Logo />
      </div>
      {NAV.map((n) => (
        <NavLink
          key={n.to}
          to={n.to}
          end={n.end}
          onClick={() => setOpen(false)}
          className={({ isActive }) =>
            cx(
              'flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition',
              isActive
                ? 'bg-indigo-50 text-indigo-700 dark:bg-indigo-500/10 dark:text-indigo-300'
                : 'text-slate-600 hover:bg-slate-100 dark:text-slate-400 dark:hover:bg-slate-800',
            )
          }
        >
          <n.icon className="h-4 w-4" />
          {n.label}
        </NavLink>
      ))}
      <div className="mt-auto border-t border-slate-200 pt-3 dark:border-slate-800">
        <div className="flex items-center justify-between px-3 text-sm">
          <div>
            <div className="font-medium">{me.username}</div>
            <div className="text-xs text-slate-500">{me.version && `v${me.version}`}</div>
          </div>
          <button className="btn-ghost p-2" title="Log out" onClick={onLogout}>
            <LogOut className="h-4 w-4" />
          </button>
        </div>
      </div>
    </nav>
  )
  return (
    <div className="min-h-screen lg:flex">
      <aside className="hidden w-64 shrink-0 border-r border-slate-200 bg-white lg:fixed lg:inset-y-0 lg:block dark:border-slate-800 dark:bg-slate-900">{sidebar}</aside>
      <div className="flex items-center justify-between border-b border-slate-200 bg-white px-4 py-3 lg:hidden dark:border-slate-800 dark:bg-slate-900">
        <Logo />
        <button className="btn-ghost p-2" onClick={() => setOpen(true)} aria-label="Open menu">
          <Menu className="h-5 w-5" />
        </button>
      </div>
      {open && (
        <div className="fixed inset-0 z-40 bg-slate-900/50 lg:hidden" onClick={() => setOpen(false)}>
          <aside className="h-full w-64 bg-white dark:bg-slate-900" onClick={(e) => e.stopPropagation()}>
            <button className="btn-ghost absolute top-3 left-52 p-2" onClick={() => setOpen(false)}>
              <X className="h-4 w-4" />
            </button>
            {sidebar}
          </aside>
        </div>
      )}
      <main className="min-w-0 flex-1 lg:pl-64">
        <div className="mx-auto max-w-6xl px-4 py-6 sm:px-6 lg:px-8 lg:py-8">{children}</div>
      </main>
    </div>
  )
}
