<script setup lang="ts">
import type { Change, Result } from '../types'
import {
  Alert as AAlert,
  Button as AButton,
  Empty as AEmpty,
  Modal as AModal,
  Table as ATable,
  Tag as ATag,
} from 'antdv-next'
import { computed } from 'vue'
import { $gettext } from '../gettext'

const props = defineProps<{
  open: boolean
  result: Result | null
  applying: boolean
}>()

const emit = defineEmits<{
  (e: 'update:open', open: boolean): void
  (e: 'apply'): void
}>()

const changes = computed(() => props.result?.changes ?? [])
const blockingIssues = computed(() => (props.result?.issues ?? []).filter(i => i.kind === 'config' || i.kind === 'api' || i.kind === 'host'))

const kindLook: Record<Change['kind'], { color: string, label: () => string }> = {
  add: { color: 'green', label: () => $gettext('Add') },
  update: { color: 'blue', label: () => $gettext('Update') },
  delete: { color: 'red', label: () => $gettext('Delete') },
}

const columns = computed(() => [
  { title: $gettext('Action'), key: 'kind', width: 100 },
  { title: $gettext('Type'), dataIndex: 'type', key: 'type', width: 80 },
  { title: $gettext('Name'), dataIndex: 'name', key: 'name' },
  { title: $gettext('Zone'), dataIndex: 'zone', key: 'zone' },
  { title: $gettext('Value'), key: 'value' },
  { title: $gettext('Reason'), dataIndex: 'reason', key: 'reason' },
])

function rowKey(c: Change) {
  return `${c.kind}:${c.type}:${c.name}:${c.old_value ?? ''}:${c.value ?? ''}`
}
</script>

<template>
  <AModal
    :open="open"
    :title="$gettext('Planned changes')"
    width="960px"
    @update:open="emit('update:open', $event)"
    @cancel="emit('update:open', false)"
  >
    <AAlert
      v-for="issue in blockingIssues"
      :key="issue.message"
      type="error"
      show-icon
      class="ts-mb"
      :title="issue.message"
    />
    <AEmpty
      v-if="!changes.length && !blockingIssues.length"
      :description="$gettext('Technitium is already in sync, nothing would change.')"
    />
    <ATable
      v-else-if="changes.length"
      :columns="columns"
      :data-source="changes"
      :row-key="rowKey"
      :pagination="changes.length > 20 ? { pageSize: 20 } : false"
      size="small"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'kind'">
          <ATag :color="kindLook[(record as Change).kind].color">
            {{ kindLook[(record as Change).kind].label() }}
          </ATag>
        </template>
        <template v-else-if="column.key === 'value'">
          <span v-if="(record as Change).kind === 'update' && (record as Change).old_value !== (record as Change).value">
            <code>{{ (record as Change).old_value }}</code> → <code>{{ (record as Change).value }}</code>
          </span>
          <code v-else>{{ (record as Change).value || (record as Change).old_value }}</code>
        </template>
      </template>
    </ATable>
    <p v-if="result?.settings?.dry_run" class="ts-note">
      {{ $gettext('Dry run is on in the settings, so a sync only plans changes.') }}
    </p>
    <p v-else-if="changes.length" class="ts-note">
      {{ $gettext('A fresh sync rechecks sites, settings, and DNS. Its changes may differ from this preview.') }}
    </p>

    <template #footer>
      <AButton @click="emit('update:open', false)">
        {{ $gettext('Close') }}
      </AButton>
      <AButton
        type="primary"
        :disabled="!changes.length || result?.settings?.dry_run"
        :loading="applying"
        @click="emit('apply')"
      >
        {{ $gettext('Run a fresh sync') }}
      </AButton>
    </template>
  </AModal>
</template>

<style scoped>
.ts-mb {
  margin-bottom: 12px;
}
.ts-note {
  margin: 12px 0 0;
  color: var(--ant-color-text-secondary, #8c8c8c);
}
code {
  font-size: 12px;
}
</style>
