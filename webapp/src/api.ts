import type { PluginRegistry } from '@nginxui/plugin-sdk'
import type { CheckResponse, RecordKey, StatusResponse } from './types'

let registry: PluginRegistry | null = null

export function setRegistry(next: PluginRegistry | null) {
  registry = next
}

function http() {
  if (!registry)
    throw new Error('Technitium Sync is not loaded')
  return registry.http
}

/** Returns the readable message of an API or network error. */
export function errorMessage(e: unknown): string {
  const err = e as { response?: { data?: { error?: string }, status?: number }, message?: string }
  return err?.response?.data?.error ?? err?.message ?? String(e)
}

export async function getStatus(): Promise<StatusResponse> {
  return (await http().get<StatusResponse>('/status')).data
}

export async function syncNow(): Promise<StatusResponse> {
  return (await http().post<StatusResponse>('/sync')).data
}

export async function preview(): Promise<StatusResponse> {
  return (await http().post<StatusResponse>('/preview')).data
}

export async function ignore(key: RecordKey): Promise<StatusResponse> {
  return (await http().post<StatusResponse>('/records/ignore', key)).data
}

export async function unignore(key: RecordKey): Promise<StatusResponse> {
  return (await http().delete<StatusResponse>('/records/ignore', { params: key })).data
}

export async function takeover(key: RecordKey): Promise<StatusResponse> {
  return (await http().post<StatusResponse>('/records/takeover', key)).data
}

export async function cancelTakeover(key: RecordKey): Promise<StatusResponse> {
  return (await http().delete<StatusResponse>('/records/takeover', { params: key })).data
}

export async function checkConnection(req: { url: string, token: string, tls_skip_verify: boolean }): Promise<CheckResponse> {
  return (await http().post<CheckResponse>('/technitium/check', req)).data
}
