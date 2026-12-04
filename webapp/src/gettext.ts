// Bridges to the host gettext instance published on window.NginxUI.shared.
// Keys are English source strings; without a translation the host returns
// the msgid, so the UI stays readable in every language.
import { useShared } from '@nginxui/plugin-sdk'

interface GettextInstance {
  $gettext: (msgid: string, params?: Record<string, string>) => string
}

type Params = Record<string, string | number>

function interpolate(msgid: string, params?: Params): string {
  if (!params)
    return msgid
  return msgid.replace(/%\{(\w+)\}/g, (match, name: string) => (name in params ? String(params[name]) : match))
}

function instance(): GettextInstance | undefined {
  try {
    return useShared().gettext as GettextInstance
  }
  catch {
    return undefined
  }
}

export function $gettext(msgid: string, params?: Params): string {
  const gettext = instance()
  if (!gettext)
    return interpolate(msgid, params)
  const normalized = params
    ? Object.fromEntries(Object.entries(params).map(([key, value]) => [key, String(value)]))
    : undefined
  return interpolate(gettext.$gettext(msgid, normalized), params)
}
