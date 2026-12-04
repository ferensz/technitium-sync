<script setup lang="ts">
import type { Issue, RecordKey, Result, Row, RowState, StatusResponse } from '../types'
import { EyeOutlined, ReloadOutlined, SyncOutlined } from '@antdv-next/icons'
import {
  Alert as AAlert,
  Button as AButton,
  Card as ACard,
  Empty as AEmpty,
  Input as AInput,
  message,
  Popconfirm as APopconfirm,
  Select as ASelect,
  Space as ASpace,
  Spin as ASpin,
  Table as ATable,
  Tag as ATag,
  Tooltip as ATooltip,
} from 'antdv-next'
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import * as api from '../api'
import { $gettext } from '../gettext'
import PreviewModal from './PreviewModal.vue'
import StateTag from './StateTag.vue'

const loading = ref(true)
const busy = ref<string | null>(null)
const loadError = ref('')
const result = ref<Result | null>(null)
const ignored = ref<RecordKey[]>([])

const previewOpen = ref(false)
const previewResult = ref<Result | null>(null)

const search = ref('')
const stateFilter = ref<RowState[]>([])
const zoneFilter = ref<string | undefined>()
const siteFilter = ref<string | undefined>()

function apply(resp: StatusResponse) {
  result.value = resp.result
  ignored.value = resp.ignored
}

async function load(quiet = false) {
  if (!quiet)
    loading.value = true
  try {
    apply(await api.getStatus())
    loadError.value = ''
  }
  catch (e) {
    loadError.value = api.errorMessage(e)
  }
  finally {
    loading.value = false
  }
}

async function act(name: string, fn: () => Promise<StatusResponse>, success?: string) {
  busy.value = name
  try {
    const resp = await fn()
    apply(resp)
    const failed = resp.result.changes.filter(c => c.status === 'failed').length
    const errors = resp.result.issues.filter(i => i.severity === 'error')
    if (failed)
      message.warning($gettext('%{count} change(s) failed, see the errors below.', { count: failed }))
    else if (errors.length)
      message.warning(errors[0]!.message)
    else if (success)
      message.success(success)
  }
  catch (e) {
    message.error(api.errorMessage(e))
  }
  finally {
    busy.value = null
  }
}

const syncNow = () => act('sync', api.syncNow, $gettext('Sync finished'))

async function openPreview() {
  busy.value = 'preview'
  try {
    const resp = await api.preview()
    previewResult.value = resp.result
    previewOpen.value = true
  }
  catch (e) {
    message.error(api.errorMessage(e))
  }
  finally {
    busy.value = null
  }
}

async function applyPreview() {
  await act('sync', api.syncNow, $gettext('Sync finished'))
  previewOpen.value = false
}

const keyOf = (r: Row): RecordKey => ({ name: r.name, type: r.type ?? 'A' })
const rowId = (r: Row) => `${r.name}|${r.type ?? ''}|${r.zone ?? ''}|${r.state}`

const takeover = (r: Row) => act(`takeover:${rowId(r)}`, () => api.takeover(keyOf(r)), result.value?.settings?.dry_run
  ? $gettext('Takeover queued, it will be applied when dry-run is off')
  : $gettext('Record taken over'))
const cancelTakeover = (r: Row) => act(`canceltakeover:${rowId(r)}`, () => api.cancelTakeover(keyOf(r)), $gettext('Takeover of %{name} cancelled', { name: r.name }))
// The unmanaged record already points at the target: a takeover only tags it.
const adopts = (r: Row) => !!r.desired && r.actual?.length === 1 && r.actual.includes(`${r.desired} (unmanaged)`)
const ignore = (r: Row) => act(`ignore:${rowId(r)}`, () => api.ignore(keyOf(r)), $gettext('The plugin now leaves %{name} alone', { name: r.name }))
const unignore = (r: Row) => act(`unignore:${rowId(r)}`, () => api.unignore(keyOf(r)), $gettext('%{name} is managed again', { name: r.name }))

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void load()
  timer = setInterval(() => {
    if (!busy.value && !document.hidden)
      void load(true)
  }, 30_000)
})
onBeforeUnmount(() => clearInterval(timer))

// Summary
const counts = computed(() => result.value?.counts ?? {})
const tiles = computed(() => {
  const c = counts.value
  const done = (c.created ?? 0) + (c.updated ?? 0) + (c.taken_over ?? 0) + (c.deleted ?? 0)
  return [
    { key: 'in_sync', label: $gettext('In sync'), value: c.in_sync ?? 0, tone: 'ok' },
    { key: 'changed', label: $gettext('Changed in last run'), value: done, tone: 'ok' },
    { key: 'pending', label: $gettext('Pending'), value: c.pending ?? 0, tone: (c.pending ?? 0) ? 'info' : '' },
    { key: 'conflict', label: $gettext('Conflicts'), value: c.conflict ?? 0, tone: (c.conflict ?? 0) ? 'warn' : '' },
    { key: 'error', label: $gettext('Errors'), value: c.error ?? 0, tone: (c.error ?? 0) ? 'err' : '' },
    { key: 'out_of_scope', label: $gettext('Not managed'), value: c.out_of_scope ?? 0, tone: '' },
  ]
})

const ranAt = computed(() => {
  if (!result.value)
    return ''
  return new Date(result.value.ran_at).toLocaleString()
})

const blockingIssues = computed<Issue[]>(() => (result.value?.issues ?? []).filter(i => ['config', 'api', 'host'].includes(i.kind)))
const otherIssues = computed<Issue[]>(() => (result.value?.issues ?? []).filter(i => !['config', 'api', 'host'].includes(i.kind)))

// Table
const rows = computed(() => result.value?.rows ?? [])
const zones = computed(() => [...new Set(rows.value.map(r => r.zone).filter(Boolean) as string[])].sort())
const sites = computed(() => [...new Set(rows.value.map(r => r.site).filter(Boolean) as string[])].sort())

const stateOptions = computed(() => ([
  ['in_sync', $gettext('In sync')],
  ['pending', $gettext('Pending')],
  ['created', $gettext('Created')],
  ['updated', $gettext('Updated')],
  ['deleted', $gettext('Deleted')],
  ['taken_over', $gettext('Taken over')],
  ['conflict', $gettext('Conflict')],
  ['ignored', $gettext('Ignored')],
  ['kept', $gettext('Kept')],
  ['error', $gettext('Error')],
  ['out_of_scope', $gettext('Not managed')],
] as const).map(([value, label]) => ({ value, label })))

const stateOrder: Record<string, number> = { error: 0, conflict: 1, pending: 2, kept: 3, taken_over: 4, created: 5, updated: 6, deleted: 7, ignored: 8, in_sync: 9, out_of_scope: 10 }

const filtered = computed(() => {
  const q = search.value.trim().toLowerCase()
  return rows.value
    .filter(r => !q || r.name.includes(q) || (r.site ?? '').toLowerCase().includes(q))
    .filter(r => !stateFilter.value.length || stateFilter.value.includes(r.state))
    .filter(r => !zoneFilter.value || r.zone === zoneFilter.value)
    .filter(r => !siteFilter.value || r.site === siteFilter.value)
    .slice()
    .sort((a, b) => (stateOrder[a.state] ?? 99) - (stateOrder[b.state] ?? 99) || a.name.localeCompare(b.name) || (a.type ?? '').localeCompare(b.type ?? ''))
})

// Every column has a width and the table is as wide as their sum, so a narrow
// window scrolls the table sideways instead of squeezing the names; the name,
// the state and the actions stay in view while it scrolls.
const columns = computed(() => [
  { title: $gettext('Name'), dataIndex: 'name', key: 'name', width: 210, fixed: 'left' as const },
  { title: $gettext('Type'), dataIndex: 'type', key: 'type', width: 70 },
  { title: $gettext('Zone'), dataIndex: 'zone', key: 'zone', ellipsis: true, width: 130 },
  { title: $gettext('Site'), dataIndex: 'site', key: 'site', ellipsis: true, width: 110 },
  { title: $gettext('Target'), dataIndex: 'desired', key: 'desired', width: 140 },
  { title: $gettext('Current'), key: 'actual', width: 170 },
  { title: $gettext('State'), key: 'state', width: 120, fixed: 'right' as const },
  { title: $gettext('Actions'), key: 'actions', width: 180, fixed: 'right' as const },
])
const tableWidth = computed(() => columns.value.reduce((sum, c) => sum + c.width, 0))

function zoneColor(status: string, disabled?: boolean) {
  if (status !== 'ok')
    return 'error'
  return disabled ? 'warning' : 'success'
}

const settingsHint = () => h('span', [
  $gettext('Open System › Plugins › Technitium DNS Sync › Settings to fix this.'),
])
</script>

<template>
  <div class="ts-page">
    <ACard :bordered="false">
      <div class="ts-header">
        <div>
          <h2 class="ts-title">
            {{ $gettext('Technitium DNS Sync') }}
          </h2>
          <div v-if="result" class="ts-sub">
            <template v-if="result.preview">
              {{ $gettext('No sync has run since the plugin started; showing what the next sync would do.') }}
            </template>
            <template v-else>
              {{ $gettext('Last sync %{time} (%{trigger}), took %{ms} ms', { time: ranAt, trigger: result.trigger, ms: result.duration_ms }) }}
            </template>
          </div>
        </div>
        <ASpace wrap>
          <ATooltip :title="$gettext('Reload the status')">
            <AButton :loading="loading && !!result" @click="load()">
              <template #icon>
                <ReloadOutlined />
              </template>
            </AButton>
          </ATooltip>
          <AButton :loading="busy === 'preview'" :disabled="!!busy && busy !== 'preview'" @click="openPreview">
            <template #icon>
              <EyeOutlined />
            </template>
            {{ $gettext('Preview') }}
          </AButton>
          <AButton type="primary" :loading="busy === 'sync'" :disabled="!!busy && busy !== 'sync'" @click="syncNow">
            <template #icon>
              <SyncOutlined />
            </template>
            {{ $gettext('Sync now') }}
          </AButton>
        </ASpace>
      </div>

      <AAlert v-if="loadError" type="error" show-icon class="ts-mb" :title="loadError" />

      <ASpin :spinning="loading && !result">
        <template v-if="result">
          <AAlert
            v-if="result.settings?.dry_run"
            type="info"
            show-icon
            class="ts-mb"
            :title="$gettext('Dry run is on: changes are planned and shown here, but nothing is written to Technitium.')"
          />
          <AAlert
            v-for="issue in blockingIssues"
            :key="issue.message"
            type="error"
            show-icon
            class="ts-mb"
            :title="issue.message"
            :description="issue.kind === 'config' ? settingsHint() : undefined"
          />

          <div class="ts-tiles">
            <div v-for="tile in tiles" :key="tile.key" class="ts-tile" :class="tile.tone && `ts-tone-${tile.tone}`">
              <div class="ts-tile-value">
                {{ tile.value }}
              </div>
              <div class="ts-tile-label">
                {{ tile.label }}
              </div>
            </div>
          </div>

          <div v-if="result.settings" class="ts-meta">
            <span>
              {{ $gettext('Target') }}:
              <code>{{ result.settings.target_ipv4 }}</code>
              <code v-if="result.settings.target_ipv6">{{ result.settings.target_ipv6 }}</code>
            </span>
            <span>{{ $gettext('TTL') }}: {{ result.settings.ttl }}s</span>
            <span>
              {{ $gettext('Existing records') }}:
              {{ result.settings.conflict_policy === 'takeover' ? $gettext('taken over') : $gettext('left alone') }}
            </span>
            <span>{{ $gettext('Owner') }}: <code>{{ result.settings.owner_id }}</code></span>
          </div>

          <div v-if="result.zone_checks.length" class="ts-zones">
            <span class="ts-zones-label">{{ $gettext('Zones') }}:</span>
            <ATooltip v-for="z in result.zone_checks" :key="z.zone" :title="z.message || z.type">
              <ATag :color="zoneColor(z.status, z.disabled)">
                {{ z.zone }}
              </ATag>
            </ATooltip>
          </div>
        </template>
      </ASpin>
    </ACard>

    <ACard :bordered="false" class="ts-card">
      <div class="ts-filters">
        <AInput
          v-model:value="search"
          allow-clear
          :placeholder="$gettext('Search name or site')"
          class="ts-search"
        />
        <ASelect
          v-model:value="stateFilter"
          mode="multiple"
          allow-clear
          :options="stateOptions"
          :placeholder="$gettext('State')"
          :style="{ width: '220px' }"
          :max-tag-count="2"
        />
        <ASelect
          v-model:value="zoneFilter"
          allow-clear
          :options="zones.map(z => ({ value: z, label: z }))"
          :placeholder="$gettext('Zone')"
          :style="{ width: '170px' }"
        />
        <ASelect
          v-model:value="siteFilter"
          allow-clear
          show-search
          :options="sites.map(s => ({ value: s, label: s }))"
          :placeholder="$gettext('Site')"
          :style="{ width: '170px' }"
        />
      </div>

      <ATable
        :columns="columns"
        :data-source="filtered"
        :row-key="rowId"
        :loading="loading && !!result"
        :pagination="{ pageSize: 50, hideOnSinglePage: true, showSizeChanger: false }"
        size="middle"
        :scroll="{ x: tableWidth }"
      >
        <template #emptyText>
          <AEmpty :description="rows.length ? $gettext('No record matches the filters') : $gettext('No enabled site has a server name in the managed zones yet')" />
        </template>
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <!-- A long name wraps before a dot, not inside a label. -->
            <code><template v-for="(label, i) in (record as Row).name.split('.')" :key="i"><wbr v-if="i">{{ i ? '.' : '' }}{{ label }}</template></code>
          </template>
          <template v-else-if="column.key === 'desired'">
            <code v-if="(record as Row).desired">{{ (record as Row).desired }}</code>
            <span v-else class="ts-muted">—</span>
          </template>
          <template v-else-if="column.key === 'actual'">
            <template v-if="(record as Row).actual?.length">
              <div v-for="v in (record as Row).actual" :key="v">
                <code>{{ v }}</code>
              </div>
            </template>
            <span v-else class="ts-muted">—</span>
          </template>
          <template v-else-if="column.key === 'state'">
            <StateTag :state="(record as Row).state" :message="(record as Row).message" />
          </template>
          <template v-else-if="column.key === 'actions'">
            <ASpace v-if="(record as Row).state === 'conflict'" size="small">
              <APopconfirm
                v-if="!(record as Row).takeover_blocked"
                :title="$gettext('Take over %{name}?', { name: (record as Row).name })"
                :description="adopts(record as Row)
                  ? $gettext('Adopts the existing %{type} record for %{target} by adding the ownership tag; the address does not change.', { type: (record as Row).type ?? 'A', target: (record as Row).desired ?? '' })
                  : $gettext('Replaces %{current} with a managed %{type} record pointing at %{target}.', { current: ((record as Row).actual ?? []).join(', '), type: (record as Row).type ?? 'A', target: (record as Row).desired ?? '' })"
                :ok-text="$gettext('Take over')"
                :cancel-text="$gettext('Cancel')"
                @confirm="takeover(record as Row)"
              >
                <AButton size="small" type="primary" ghost :loading="busy === `takeover:${rowId(record as Row)}`" :disabled="!!busy">
                  {{ $gettext('Take over') }}
                </AButton>
              </APopconfirm>
              <AButton size="small" :loading="busy === `ignore:${rowId(record as Row)}`" :disabled="!!busy" @click="ignore(record as Row)">
                {{ $gettext('Ignore') }}
              </AButton>
            </ASpace>
            <AButton
              v-else-if="(record as Row).state === 'ignored'"
              size="small"
              :loading="busy === `unignore:${rowId(record as Row)}`"
              :disabled="!!busy"
              @click="unignore(record as Row)"
            >
              {{ $gettext('Stop ignoring') }}
            </AButton>
            <AButton
              v-else-if="(record as Row).takeover_requested && ['pending', 'error'].includes((record as Row).state)"
              size="small"
              :loading="busy === `canceltakeover:${rowId(record as Row)}`"
              :disabled="!!busy"
              @click="cancelTakeover(record as Row)"
            >
              {{ $gettext('Cancel takeover') }}
            </AButton>
          </template>
        </template>
      </ATable>
    </ACard>

    <ACard v-if="otherIssues.length" :bordered="false" class="ts-card" :title="$gettext('Warnings and errors')">
      <ul class="ts-issues">
        <li v-for="(issue, i) in otherIssues" :key="i">
          <ATag :color="issue.severity === 'error' ? 'error' : 'warning'">
            {{ issue.kind }}
          </ATag>
          <span>{{ issue.message }}</span>
        </li>
      </ul>
    </ACard>

    <PreviewModal
      v-model:open="previewOpen"
      :result="previewResult"
      :applying="busy === 'sync'"
      @apply="applyPreview"
    />
  </div>
</template>

<style scoped>
.ts-page {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.ts-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  margin-bottom: 16px;
}
.ts-title {
  margin: 0;
  font-size: 18px;
  font-weight: 600;
  color: var(--ant-color-text, inherit);
}
.ts-sub {
  margin-top: 4px;
  color: var(--ant-color-text-secondary, #8c8c8c);
}
.ts-mb {
  margin-bottom: 12px;
}
.ts-tiles {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(130px, 1fr));
  gap: 12px;
  margin-bottom: 16px;
}
.ts-tile {
  padding: 12px 14px;
  border-radius: var(--ant-border-radius-lg, 8px);
  background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.02));
  border: 1px solid var(--ant-color-border-secondary, #f0f0f0);
}
.ts-tile-value {
  font-size: 24px;
  font-weight: 600;
  line-height: 1.2;
  color: var(--ant-color-text, inherit);
}
.ts-tile-label {
  color: var(--ant-color-text-secondary, #8c8c8c);
  font-size: 13px;
}
.ts-tone-warn .ts-tile-value {
  color: var(--ant-color-warning, #faad14);
}
.ts-tone-err .ts-tile-value {
  color: var(--ant-color-error, #ff4d4f);
}
.ts-tone-info .ts-tile-value {
  color: var(--ant-color-primary, #1677ff);
}
.ts-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 24px;
  margin-bottom: 12px;
  color: var(--ant-color-text-secondary, #8c8c8c);
}
.ts-meta code + code {
  margin-left: 6px;
}
.ts-zones {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.ts-zones-label {
  color: var(--ant-color-text-secondary, #8c8c8c);
  margin-right: 4px;
}
.ts-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.ts-search {
  width: 240px;
}
.ts-muted {
  color: var(--ant-color-text-quaternary, #bfbfbf);
}
.ts-issues {
  margin: 0;
  padding: 0;
  list-style: none;
}
.ts-issues li {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 6px 0;
  border-bottom: 1px solid var(--ant-color-border-secondary, #f0f0f0);
  color: var(--ant-color-text, inherit);
}
.ts-issues li:last-child {
  border-bottom: none;
}
code {
  font-size: 12px;
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--ant-color-fill-tertiary, rgba(0, 0, 0, 0.04));
}
</style>
