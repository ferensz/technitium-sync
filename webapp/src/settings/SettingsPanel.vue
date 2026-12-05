<script setup lang="ts">
import type { CheckResponse, PluginSettings } from '../types'
import { ApiOutlined } from '@antdv-next/icons'
import {
  Alert as AAlert,
  Button as AButton,
  Divider as ADivider,
  Form as AForm,
  FormItem as AFormItem,
  Input as AInput,
  InputNumber as AInputNumber,
  InputPassword as AInputPassword,
  Radio as ARadio,
  RadioGroup as ARadioGroup,
  Select as ASelect,
  Space as ASpace,
  Switch as ASwitch,
  Tag as ATag,
} from 'antdv-next'
import { computed, reactive, ref, watch } from 'vue'
import * as api from '../api'
import { $gettext } from '../gettext'

const props = defineProps<{
  settings: Record<string, unknown>
  save: (next?: Record<string, unknown>) => Promise<void>
}>()

/** What nginx-ui sends in place of a stored secret; echoing it keeps the secret. */
const REDACTED = '__NGINX_UI_REDACTED__'

interface Form {
  technitium_url: string
  tls_skip_verify: boolean
  zones: string[]
  target_ipv4: string
  target_ipv6: string
  ttl: number
  conflict_policy: 'skip' | 'takeover'
  owner_id: string
  dry_run: boolean
}

function readForm(): Form {
  const s = props.settings as PluginSettings
  return {
    technitium_url: s.technitium_url ?? '',
    tls_skip_verify: s.tls_skip_verify ?? false,
    zones: Array.isArray(s.zones) ? [...s.zones] : [],
    target_ipv4: s.target_ipv4 ?? '',
    target_ipv6: s.target_ipv6 ?? '',
    ttl: typeof s.ttl === 'number' ? s.ttl : 300,
    conflict_policy: s.conflict_policy === 'takeover' ? 'takeover' : 'skip',
    owner_id: s.owner_id ?? '',
    dry_run: s.dry_run ?? false,
  }
}

const form = reactive<Form>(readForm())
/** A new token typed by the user; empty keeps the saved one. */
const token = ref('')
const tokenSaved = computed(() => typeof props.settings.api_token === 'string' && props.settings.api_token !== '')
const connectionChanged = computed(() => {
  const saved = readForm()
  const endpoint = (url: string) => url.trim().replace(/\/+$/, '')
  return endpoint(form.technitium_url) !== endpoint(saved.technitium_url) || form.tls_skip_verify !== saved.tls_skip_verify
})
const canReuseToken = computed(() => tokenSaved.value && !connectionChanged.value)

// The host reloads the values after a save, so the form follows them.
watch(() => props.settings, () => {
  Object.assign(form, readForm())
  token.value = ''
}, { deep: true })

const dirty = computed(() => token.value !== '' || JSON.stringify(form) !== JSON.stringify(readForm()))

// Validation
const ipv4Re = /^(25[0-5]|2[0-4]\d|1\d{2}|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d{2}|[1-9]?\d)){3}$/
function isIPv6(v: string) {
  if (!v.includes(':') || v.includes('%'))
    return false
  try {
    return new URL(`http://[${v}]/`).hostname.length > 2
  }
  catch {
    return false
  }
}
const zoneRe = /^(?=.{1,253}$)([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9-]{0,61}[a-z0-9])?$/i

const errors = computed(() => {
  const e: Partial<Record<keyof Form | 'token', string>> = {}
  const url = form.technitium_url.trim()
  if (!url)
    e.technitium_url = $gettext('The Technitium URL is required')
  else if (!/^https?:\/\/[^/\s]+/i.test(url))
    e.technitium_url = $gettext('Use a URL like http://dns.lan:5380')
  if (!token.value.trim() && !canReuseToken.value)
    e.token = tokenSaved.value
      ? $gettext('Enter a new API token when changing the URL or TLS verification.')
      : $gettext('The API token is required')
  if (!form.zones.length)
    e.zones = $gettext('Pick at least one zone')
  else if (form.zones.some(z => !zoneRe.test(z.replace(/\.$/, ''))))
    e.zones = $gettext('%{zone} is not a valid zone name', { zone: form.zones.find(z => !zoneRe.test(z.replace(/\.$/, ''))) ?? '' })
  if (!form.target_ipv4.trim())
    e.target_ipv4 = $gettext('The target IPv4 address is required')
  else if (!ipv4Re.test(form.target_ipv4.trim()))
    e.target_ipv4 = $gettext('Not a valid IPv4 address')
  if (form.target_ipv6.trim() && !isIPv6(form.target_ipv6.trim()))
    e.target_ipv6 = $gettext('Not a valid IPv6 address')
  if (!Number.isInteger(form.ttl) || form.ttl < 1 || form.ttl > 604800)
    e.ttl = $gettext('Between 1 and 604800 seconds')
  if (form.owner_id && (/[;=\s{}]/.test(form.owner_id) || form.owner_id.length > 64))
    e.owner_id = $gettext('At most 64 characters, without spaces, ";", "=" or braces')
  return e
})
const valid = computed(() => Object.keys(errors.value).length === 0)
const touched = ref(false)
const show = (key: keyof Form | 'token') => (touched.value || key === 'target_ipv4' || key === 'target_ipv6') && errors.value[key]
  ? { validateStatus: 'error' as const, help: errors.value[key] }
  : {}

// Connection test and zone list
const checking = ref(false)
const check = ref<CheckResponse | null>(null)
const checkError = ref('')

function connectionInput() {
  return {
    url: form.technitium_url.trim(),
    token: token.value.trim() || REDACTED,
    tls_skip_verify: form.tls_skip_verify,
  }
}

watch(connectionInput, () => {
  check.value = null
  checkError.value = ''
})

async function testConnection() {
  checking.value = true
  checkError.value = ''
  const input = connectionInput()
  const stillCurrent = () => JSON.stringify(input) === JSON.stringify(connectionInput())
  try {
    const response = await api.checkConnection(input)
    if (stillCurrent()) {
      check.value = response
      if (!response.ok)
        checkError.value = response.error ?? $gettext('The connection failed')
    }
  }
  catch (e) {
    if (stillCurrent()) {
      check.value = null
      checkError.value = api.errorMessage(e)
    }
  }
  finally {
    checking.value = false
  }
}

const zoneOptions = computed(() => {
  const loaded = check.value?.ok ? check.value.zones : []
  const opts = loaded.map(z => ({
    value: z.name,
    label: z.writable ? z.name : `${z.name} (${z.type})`,
    disabled: !z.writable,
  }))
  for (const z of form.zones) {
    if (!opts.some(o => o.value === z))
      opts.push({ value: z, label: z, disabled: false })
  }
  return opts
})

const zoneWarnings = computed(() => {
  if (!check.value?.ok)
    return []
  const byName = new Map(check.value.zones.map(z => [z.name, z]))
  return form.zones.flatMap((z) => {
    const found = byName.get(z.toLowerCase().replace(/\.$/, ''))
    if (!found)
      return [$gettext('%{zone} does not exist on the server', { zone: z })]
    if (!found.writable)
      return [$gettext('%{zone} is a %{type} zone and cannot be written', { zone: z, type: found.type })]
    if (found.disabled)
      return [$gettext('%{zone} is disabled in Technitium', { zone: z })]
    return []
  })
})

// Save
const saving = ref(false)
async function submit() {
  touched.value = true
  if (!valid.value)
    return
  saving.value = true
  try {
    await props.save({
      ...props.settings,
      technitium_url: form.technitium_url.trim(),
      api_token: token.value.trim() || (canReuseToken.value ? REDACTED : ''),
      tls_skip_verify: form.tls_skip_verify,
      zones: form.zones.map(z => z.trim().toLowerCase().replace(/\.$/, '')).filter(Boolean),
      target_ipv4: form.target_ipv4.trim(),
      target_ipv6: form.target_ipv6.trim(),
      ttl: form.ttl,
      conflict_policy: form.conflict_policy,
      owner_id: form.owner_id.trim(),
      dry_run: form.dry_run,
    })
  }
  finally {
    saving.value = false
  }
}

function discard() {
  Object.assign(form, readForm())
  token.value = ''
  touched.value = false
}
</script>

<template>
  <div class="ts-settings">
    <AForm layout="vertical" @submit.prevent="submit">
      <ADivider title-placement="start" :style="{ margin: '8px 0 16px', fontSize: '14px' }">
        {{ $gettext('Technitium server') }}
      </ADivider>
      <AFormItem :label="$gettext('Technitium URL')" required v-bind="show('technitium_url')">
        <AInput v-model:value="form.technitium_url" placeholder="http://dns.lan:5380" autocomplete="off" />
      </AFormItem>
      <AFormItem
        :label="$gettext('API token')"
        :required="!canReuseToken"
        v-bind="show('token')"
        :extra="canReuseToken ? $gettext('A token is saved. Leave this empty to keep it.') : $gettext('Create a token in Technitium for a user with Zones view access and modify and delete access on the managed zones.')"
      >
        <AInputPassword
          v-model:value="token"
          :placeholder="canReuseToken ? '••••••••••••' : ''"
          autocomplete="new-password"
        />
      </AFormItem>
      <AFormItem>
        <ASpace wrap>
          <ASwitch v-model:checked="form.tls_skip_verify" />
          <span>{{ $gettext('Accept a self-signed certificate') }}</span>
        </ASpace>
      </AFormItem>
      <AFormItem>
        <AButton :loading="checking" :disabled="!form.technitium_url.trim() || (!token.trim() && !canReuseToken)" @click="testConnection">
          <template #icon>
            <ApiOutlined />
          </template>
          {{ $gettext('Test & load zones') }}
        </AButton>
        <AAlert v-if="checkError" type="error" show-icon class="ts-check" :title="checkError" />
        <AAlert
          v-else-if="check?.ok"
          type="success"
          show-icon
          class="ts-check"
          :title="$gettext('Connected as %{user}%{version}, %{count} zones found', {
            user: check.display_name || check.username || '?',
            version: check.version ? ` (Technitium ${check.version})` : '',
            count: check.zones.length,
          })"
        />
      </AFormItem>

      <ADivider title-placement="start" :style="{ margin: '8px 0 16px', fontSize: '14px' }">
        {{ $gettext('Zones') }}
      </ADivider>
      <AFormItem
        :label="$gettext('Managed zones')"
        required
        v-bind="show('zones')"
        :extra="$gettext('Server names inside these zones get records. Pick from the loaded list or type a zone name.')"
      >
        <ASelect
          v-model:value="form.zones"
          mode="tags"
          :options="zoneOptions"
          :token-separators="[',', ' ']"
          :placeholder="$gettext('example.com')"
        />
      </AFormItem>
      <div v-if="zoneWarnings.length" class="ts-zone-warnings">
        <ATag v-for="w in zoneWarnings" :key="w" color="warning">
          {{ w }}
        </ATag>
      </div>

      <ADivider title-placement="start" :style="{ margin: '8px 0 16px', fontSize: '14px' }">
        {{ $gettext('Records') }}
      </ADivider>
      <div class="ts-grid">
        <AFormItem :label="$gettext('Target IPv4 address')" required v-bind="show('target_ipv4')" :extra="$gettext('A records point here.')">
          <AInput v-model:value="form.target_ipv4" placeholder="192.168.1.10" />
        </AFormItem>
        <AFormItem :label="$gettext('Target IPv6 address')" v-bind="show('target_ipv6')" :extra="$gettext('Optional. Adds AAAA records.')">
          <AInput v-model:value="form.target_ipv6" placeholder="2001:db8::10" allow-clear />
        </AFormItem>
        <AFormItem :label="$gettext('TTL (seconds)')" v-bind="show('ttl')">
          <AInputNumber v-model:value="form.ttl" :min="1" :max="604800" :precision="0" :style="{ width: '100%' }" />
        </AFormItem>
      </div>

      <ADivider title-placement="start" :style="{ margin: '8px 0 16px', fontSize: '14px' }">
        {{ $gettext('Behaviour') }}
      </ADivider>
      <AFormItem
        :label="$gettext('When a record the plugin did not create already exists')"
        :extra="$gettext('You can still decide per record on the Technitium Sync page under DNS.')"
      >
        <ARadioGroup v-model:value="form.conflict_policy">
          <ARadio value="skip">
            {{ $gettext('Leave it and report a conflict') }}
          </ARadio>
          <ARadio value="takeover">
            {{ $gettext('Replace it with a managed record') }}
          </ARadio>
        </ARadioGroup>
      </AFormItem>
      <AFormItem
        :label="$gettext('Owner ID')"
        v-bind="show('owner_id')"
        :extra="$gettext('Stored in the comment of each managed record. Leave blank to use the ID generated for this installation. Each instance writing to the same zones needs its own ID.')"
      >
        <AInput v-model:value="form.owner_id" :placeholder="$gettext('Generated for this installation')" />
      </AFormItem>
      <AFormItem :extra="$gettext('Plan and show the changes without writing to Technitium. Useful for the first run.')">
        <ASpace>
          <ASwitch v-model:checked="form.dry_run" />
          <span>{{ $gettext('Dry run') }}</span>
        </ASpace>
      </AFormItem>

      <div class="ts-actions">
        <AButton :disabled="!dirty || saving" @click="discard">
          {{ $gettext('Discard') }}
        </AButton>
        <AButton type="primary" html-type="submit" :loading="saving" :disabled="!dirty">
          {{ $gettext('Save') }}
        </AButton>
      </div>
    </AForm>
  </div>
</template>

<style scoped>
.ts-settings {
  color: var(--ant-color-text, inherit);
}
.ts-check {
  margin-top: 12px;
}
.ts-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  column-gap: 16px;
}
.ts-zone-warnings {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin: -12px 0 16px;
}
.ts-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}
</style>
