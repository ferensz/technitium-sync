// Mirrors the JSON of internal/reconcile and internal/httpapi.

export interface RecordKey {
  name: string
  type: string
}

export type RowState =
  | 'in_sync'
  | 'pending'
  | 'created'
  | 'updated'
  | 'deleted'
  | 'taken_over'
  | 'conflict'
  | 'ignored'
  | 'out_of_scope'
  | 'kept'
  | 'error'

export interface Row {
  name: string
  type?: string
  zone?: string
  site?: string
  desired?: string
  actual?: string[]
  state: RowState
  message?: string
  takeover_requested?: boolean
  takeover_blocked?: boolean
}

export interface Change {
  kind: 'add' | 'update' | 'delete'
  zone: string
  name: string
  type: string
  old_value?: string
  value?: string
  ttl?: number
  site?: string
  reason: string
  status: 'planned' | 'applied' | 'failed' | 'skipped'
  error?: string
}

export interface Issue {
  kind: string
  severity: 'warning' | 'error'
  message: string
  site?: string
  name?: string
}

export interface ZoneCheck {
  zone: string
  status: 'ok' | 'missing' | 'not_writable' | 'unreadable'
  type?: string
  disabled?: boolean
  message?: string
}

export interface SettingsSummary {
  url: string
  zones: string[]
  target_ipv4: string
  target_ipv6?: string
  ttl: number
  conflict_policy: 'skip' | 'takeover'
  owner_id: string
  dry_run: boolean
}

export interface Result {
  ran_at: string
  duration_ms: number
  trigger: string
  dry_run: boolean
  preview: boolean
  settings?: SettingsSummary
  zone_checks: ZoneCheck[]
  rows: Row[]
  changes: Change[]
  issues: Issue[]
  counts: Record<string, number>
}

export interface StatusResponse {
  result: Result
  ignored: RecordKey[]
}

export interface CheckZone {
  name: string
  type: string
  writable: boolean
  disabled: boolean
}

export interface CheckResponse {
  ok: boolean
  error?: string
  username?: string
  display_name?: string
  version?: string
  zones: CheckZone[]
}

/** Settings keys, as declared in plugin.json settings_schema. */
export interface PluginSettings {
  technitium_url?: string
  api_token?: string
  tls_skip_verify?: boolean
  zones?: string[]
  target_ipv4?: string
  target_ipv6?: string
  ttl?: number
  conflict_policy?: 'skip' | 'takeover'
  owner_id?: string
  dry_run?: boolean
}
