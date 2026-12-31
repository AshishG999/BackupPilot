export type Engine = 'postgres' | 'mysql' | 'mariadb' | 'mongodb' | 'redis'
export type DestType = 'local' | 's3' | 'gcs'

export interface SourceConfig {
  mode: 'url' | 'fields'
  host?: string
  port?: number
  username?: string
  database?: string
  sslmode?: string
  auth_source?: string
}

export interface Source {
  id: number
  name: string
  engine: Engine
  config: SourceConfig
  server_version: string
  has_password: boolean
  url_redacted?: string
  used_by: number
}

export interface Transition {
  days: number
  storage_class: string
}

export interface DestConfig {
  path?: string
  bucket?: string
  region?: string
  endpoint?: string
  force_path_style?: boolean
  prefix?: string
  storage_class?: string
  lifecycle: { enabled: boolean; transitions: Transition[]; expire_days: number }
}

export interface Destination {
  id: number
  name: string
  type: DestType
  config: DestConfig
  has_access_key: boolean
  has_service_account: boolean
  access_key_hint?: string
  used_by: number
  stored_bytes: number
  stored_count: number
}

export interface Retention {
  keep_last: number
  keep_days: number
  keep_daily: number
  keep_weekly: number
  keep_monthly: number
  keep_yearly: number
}

export interface Run {
  id: number
  plan_id: number | null
  plan_name: string
  kind: 'backup' | 'restore'
  trigger: string
  status: 'running' | 'success' | 'partial' | 'failed'
  engine: string
  server_version: string
  client_tool: string
  filename: string
  size_bytes: number
  sha256: string
  encrypted: boolean
  compression: string
  error: string
  log?: string
  started_at: string
  finished_at: string | null
  duration_ms: number
  artifacts?: Artifact[]
}

export interface Artifact {
  id: number
  run_id: number
  plan_id: number | null
  destination_id: number | null
  destination_name: string
  object_key: string
  size_bytes: number
  storage_class: string
  status: 'uploading' | 'stored' | 'failed' | 'deleted'
  error: string
  created_at: string
}

export interface Plan {
  id: number
  name: string
  source_id: number
  destination_ids: number[]
  enabled: boolean
  schedule_preset: string
  cron_expr: string
  compression: 'zstd' | 'gzip' | 'none'
  encrypt: boolean
  retention: Retention
  timeout_minutes: number
  source_name: string
  engine: Engine
  next_run: string | null
  last_run: Run | null
  running: boolean
  has_passphrase: boolean
  warnings: string[]
}

export interface TestResult {
  ok: boolean
  error?: string
  hints?: string[]
  server_version?: string
  client_tool?: string
  latency_ms?: number
  message?: string
  free_bytes?: number
  warnings?: string[]
}
