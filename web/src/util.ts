export function bytes(n: number | undefined | null): string {
  if (n == null || n < 0) return '—'
  if (n < 1024) return `${n} B`
  const u = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let i = -1
  let v = n
  do {
    v /= 1024
    i++
  } while (v >= 1024 && i < u.length - 1)
  return `${v.toFixed(v < 10 ? 1 : 0)} ${u[i]}`
}

export function duration(ms: number): string {
  if (ms == null || ms < 0) return '—'
  if (ms < 1000) return '<1s'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

export function ago(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = (Date.now() - new Date(iso).getTime()) / 1000
  const abs = Math.abs(d)
  const f = (v: number, u: string) => `${Math.round(v)} ${u}${Math.round(v) === 1 ? '' : 's'}`
  let s: string
  if (abs < 60) s = 'a few seconds'
  else if (abs < 3600) s = f(abs / 60, 'minute')
  else if (abs < 86400) s = f(abs / 3600, 'hour')
  else s = f(abs / 86400, 'day')
  return d >= 0 ? `${s} ago` : `in ${s}`
}

export function dateTime(iso: string | null | undefined, timeZone?: string): string {
  if (!iso) return '—'
  try {
    return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone })
  } catch {
    return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
  }
}

// ---------------- schedule presets <-> cron ----------------

export type Preset = 'hourly' | 'twice_daily' | 'daily' | 'weekly' | 'monthly' | 'yearly' | 'custom'

export interface ScheduleState {
  preset: Preset
  hour: number
  minute: number
  weekday: number // 0 = Sunday
  monthday: number // 1-28
  month: number // 1-12
  cron: string
}

export const PRESETS: { id: Preset; label: string; desc: string }[] = [
  { id: 'hourly', label: 'Hourly', desc: 'Every hour' },
  { id: 'twice_daily', label: 'Twice a day', desc: 'Every 12 hours' },
  { id: 'daily', label: 'Daily', desc: 'Once a day' },
  { id: 'weekly', label: 'Weekly', desc: 'Once a week' },
  { id: 'monthly', label: 'Monthly', desc: 'Once a month' },
  { id: 'yearly', label: 'Yearly', desc: 'Once a year' },
  { id: 'custom', label: 'Custom', desc: 'Cron expression' },
]

export const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
export const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

export function toCron(s: ScheduleState): string {
  const { minute: m, hour: h } = s
  switch (s.preset) {
    case 'hourly':
      return `${m} * * * *`
    case 'twice_daily':
      return `${m} ${h % 12},${(h % 12) + 12} * * *`
    case 'daily':
      return `${m} ${h} * * *`
    case 'weekly':
      return `${m} ${h} * * ${s.weekday}`
    case 'monthly':
      return `${m} ${h} ${s.monthday} * *`
    case 'yearly':
      return `${m} ${h} ${s.monthday} ${s.month} *`
    default:
      return s.cron
  }
}

export function fromCron(preset: string, cron: string): ScheduleState {
  const base: ScheduleState = { preset: 'daily', hour: 2, minute: 0, weekday: 0, monthday: 1, month: 1, cron }
  const f = cron.trim().split(/\s+/)
  const n = (x: string) => (/^\d+$/.test(x) ? parseInt(x, 10) : NaN)
  if (f.length === 5) {
    const [mi, ho, dom, mon, dow] = f
    const m = n(mi)
    if (!isNaN(m)) {
      if (ho === '*' && dom === '*' && mon === '*' && dow === '*') return { ...base, preset: 'hourly', minute: m }
      const tw = /^(\d+),(\d+)$/.exec(ho)
      if (tw && +tw[2] === +tw[1] + 12 && dom === '*' && mon === '*' && dow === '*')
        return { ...base, preset: 'twice_daily', minute: m, hour: +tw[1] }
      const h = n(ho)
      if (!isNaN(h)) {
        if (dom === '*' && mon === '*' && dow === '*') return { ...base, preset: 'daily', minute: m, hour: h }
        if (dom === '*' && mon === '*' && !isNaN(n(dow))) return { ...base, preset: 'weekly', minute: m, hour: h, weekday: n(dow) }
        if (!isNaN(n(dom)) && mon === '*' && dow === '*') return { ...base, preset: 'monthly', minute: m, hour: h, monthday: n(dom) }
        if (!isNaN(n(dom)) && !isNaN(n(mon)) && dow === '*')
          return { ...base, preset: 'yearly', minute: m, hour: h, monthday: n(dom), month: n(mon) }
      }
    }
  }
  return { ...base, preset: preset === 'custom' || !cron ? (cron ? 'custom' : 'daily') : 'custom' }
}

export function describeSchedule(preset: string, cron: string): string {
  const s = fromCron(preset, cron)
  const t = `${String(s.hour).padStart(2, '0')}:${String(s.minute).padStart(2, '0')}`
  switch (s.preset) {
    case 'hourly':
      return `Hourly at :${String(s.minute).padStart(2, '0')}`
    case 'twice_daily':
      return `Twice daily at ${t} & ${String(s.hour + 12).padStart(2, '0')}:${String(s.minute).padStart(2, '0')}`
    case 'daily':
      return `Daily at ${t}`
    case 'weekly':
      return `Weekly on ${WEEKDAYS[s.weekday] ?? '?'} at ${t}`
    case 'monthly':
      return `Monthly on day ${s.monthday} at ${t}`
    case 'yearly':
      return `Yearly on ${MONTHS[s.month - 1]} ${s.monthday} at ${t}`
    default:
      return `Cron: ${cron}`
  }
}

export function describeRetention(r: {
  keep_last: number
  keep_days: number
  keep_daily: number
  keep_weekly: number
  keep_monthly: number
  keep_yearly: number
}): string {
  const p: string[] = []
  if (r.keep_last) p.push(`last ${r.keep_last}`)
  if (r.keep_days) p.push(`${r.keep_days} days`)
  if (r.keep_daily) p.push(`${r.keep_daily} daily`)
  if (r.keep_weekly) p.push(`${r.keep_weekly} weekly`)
  if (r.keep_monthly) p.push(`${r.keep_monthly} monthly`)
  if (r.keep_yearly) p.push(`${r.keep_yearly} yearly`)
  return p.length ? 'Keep ' + p.join(', ') : 'Keep forever'
}

export const ENGINE_LABEL: Record<string, string> = {
  postgres: 'PostgreSQL',
  mysql: 'MySQL',
  mariadb: 'MariaDB',
  mongodb: 'MongoDB',
  redis: 'Redis / Valkey',
}

export const DEST_LABEL: Record<string, string> = { local: 'Local disk', s3: 'Amazon S3 / compatible', gcs: 'Google Cloud Storage' }
