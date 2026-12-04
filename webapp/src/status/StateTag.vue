<script setup lang="ts">
import type { RowState } from '../types'
import { Tag as ATag, Tooltip as ATooltip } from 'antdv-next'
import { computed } from 'vue'
import { $gettext } from '../gettext'

const props = defineProps<{
  state: RowState
  message?: string
}>()

const look: Record<RowState, { color: string, label: () => string }> = {
  in_sync: { color: 'success', label: () => $gettext('In sync') },
  pending: { color: 'processing', label: () => $gettext('Pending') },
  created: { color: 'success', label: () => $gettext('Created') },
  updated: { color: 'success', label: () => $gettext('Updated') },
  deleted: { color: 'default', label: () => $gettext('Deleted') },
  taken_over: { color: 'success', label: () => $gettext('Taken over') },
  conflict: { color: 'warning', label: () => $gettext('Conflict') },
  ignored: { color: 'default', label: () => $gettext('Ignored') },
  out_of_scope: { color: 'default', label: () => $gettext('Not managed') },
  kept: { color: 'gold', label: () => $gettext('Kept') },
  error: { color: 'error', label: () => $gettext('Error') },
}

const current = computed(() => look[props.state] ?? { color: 'default', label: () => props.state })
</script>

<template>
  <ATooltip v-if="message" :title="message">
    <ATag :color="current.color" :style="{ marginInlineEnd: 0 }">
      {{ current.label() }}
    </ATag>
  </ATooltip>
  <ATag v-else :color="current.color" :style="{ marginInlineEnd: 0 }">
    {{ current.label() }}
  </ATag>
</template>

