<template>
  <div class="card rule-table">
    <table v-if="rows.length">
      <thead>
        <tr>
          <th>#</th>
          <th>{{ $t('rule.conditions') }}</th>
          <th>{{ $t('rule.action') }}</th>
          <th>{{ $t('actions.action') }}</th>
        </tr>
      </thead>
      <tbody ref="body">
        <tr
          v-for="({ row, conditions, target }, index) in entries"
          :key="row.id"
          :class="{ off: !row.enable, moving: source === index, above: over === index && source > index, below: over === index && source < index }"
        >
          <td class="order">
            <button
              class="handle mono" type="button" :disabled="busy || rows.length < 2"
              :aria-label="$t('rule.drag') + ' ' + (index + 1)" :title="$t('rule.drag')"
              @pointerdown="grab($event, index)" @pointermove="drag" @pointerup="drop"
              @lostpointercapture="cancel" @pointercancel="cancel"
              @keydown.up.prevent="move(index, -1)" @keydown.down.prevent="move(index, 1)"
            >
              <svg width="12" height="18" viewBox="0 0 12 18" fill="currentColor" aria-hidden="true">
                <circle v-for="i in 6" :key="i" :cx="i % 2 ? 3 : 9" :cy="3 + Math.floor((i - 1) / 2) * 6" r="1.5" />
              </svg>
              {{ index + 1 }}
            </button>
          </td>
          <td class="conditions">
            <strong v-if="row.name">{{ row.name }}</strong>
            <div v-if="row.rule.invert" class="invert">{{ $t('rule.invert') }}</div>
            <div v-for="(condition, i) in conditions" :key="i" dir="ltr" class="mono condition">
              <span v-if="condition.key">{{ condition.key }}</span> {{ condition.text }}
            </div>
            <div v-if="!conditions.length" class="condition">{{ $t('rule.any') }}</div>
          </td>
          <td class="effect">
            <span class="action mono">{{ row.rule.action || 'route' }}</span>
            <bdi v-if="target" class="mono">{{ target }}</bdi>
          </td>
          <td class="controls">
            <div>
              <Toggle :model-value="row.enable" :disabled="busy" :aria-label="(row.enable ? $t('disable') : $t('enable')) + ' ' + (row.name || index + 1)" @update:model-value="$emit('toggle', row)" />
              <IconBtn name="edit" :disabled="busy" :title="$t('actions.edit')" @click="$emit('edit', index)" />
              <IconBtn name="chevronDown" class="up" :title="$t('rule.up')" :disabled="busy || index === 0" @click="move(index, -1)" />
              <IconBtn name="chevronDown" :title="$t('rule.down')" :disabled="busy || index === rows.length - 1" @click="move(index, 1)" />
              <IconBtn name="trash" danger :disabled="busy" :title="$t('actions.del')" @click="$emit('remove', row)" />
            </div>
          </td>
        </tr>
      </tbody>
    </table>
    <div v-else class="empty">{{ $t('rule.empty') }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import IconBtn from '@/components/ui/IconBtn.vue'
import Toggle from '@/components/ui/Toggle.vue'
import { actionKeys } from '@/types/rules'
import { actionDnsRuleKeys } from '@/types/dns'
import type { RuleRow } from '@/plugins/useRoutingRows'
import { useReorder } from '@/plugins/useReorder'
import { ruleConditions } from '@/plugins/ruleSummary'

const props = defineProps<{ rows: RuleRow[], dns?: boolean, busy: boolean }>()
const emit = defineEmits<{
  edit: [index: number]
  remove: [row: RuleRow]
  toggle: [row: RuleRow]
  sort: [order: { ids: number[], from: number[] }]
}>()

const entries = computed(() => props.rows.map(row => ({
  row,
  conditions: ruleConditions(row.rule, props.dns ? actionDnsRuleKeys : actionKeys),
  target: row.rule.outbound || row.rule.server || row.rule.method || row.rule.rcode,
})))

const body = ref<HTMLTableSectionElement>()
const source = ref(-1)
const over = ref(-1)
const order = useReorder(() => props.rows)
function move(index: number, direction: number) {
  const next = order.move(index, index + direction)
  if (!props.busy && next) emit('sort', next)
}
function grab(e: PointerEvent, index: number) {
  if (props.busy || e.button !== 0 || !e.isPrimary) return
  const handle = e.currentTarget as HTMLElement
  handle.setPointerCapture(e.pointerId)
  source.value = over.value = index
  order.onDragStart(index)
}
function drag(e: PointerEvent) {
  if (source.value < 0 || !body.value || !e.isPrimary) return
  const rows = body.value.rows
  if (e.clientY < 48 || e.clientY > window.innerHeight - 48) {
    window.scrollBy(0, e.clientY < 48 ? -16 : 16)
  }
  for (const row of Array.from(rows)) {
    const box = row.getBoundingClientRect()
    if (e.clientY >= box.top && e.clientY < box.bottom) {
      over.value = row.sectionRowIndex
      break
    }
  }
}
function cancel() {
  order.onDragEnd()
  source.value = over.value = -1
}
function drop(e: PointerEvent) {
  if (source.value < 0 || !e.isPrimary) return
  drag(e)
  const next = order.onDrop(over.value)
  cancel()
  if (next && !props.busy) emit('sort', next)
}
watch(() => props.rows, cancel)
</script>

<style scoped>
.rule-table { margin-top: 10px; overflow: hidden; container-type: inline-size; }
table { width: 100%; border-collapse: collapse; table-layout: fixed; text-align: start; }
th, td { text-align: start; padding: 13px 14px; vertical-align: middle; font-size: 13px; }
th { color: var(--text-3); background: var(--surface-3); font-size: 12px; }
th:first-child { width: 74px; text-align: center; }
th:nth-child(3) { width: 23%; }
th:last-child { width: 212px; text-align: end; }
tr + tr, tbody { border-top: 1px solid var(--line); }
td { overflow-wrap: anywhere; transition: background .15s; }
tbody tr:hover td { background: color-mix(in srgb, var(--brand) 4%, transparent); }
tr.off .conditions, tr.off .effect { opacity: .55; }
tr.moving td { background: color-mix(in srgb, var(--brand) 9%, transparent); }
tr.above td { box-shadow: inset 0 2px var(--brand); }
tr.below td { box-shadow: inset 0 -2px var(--brand); }
.handle { display: inline-flex; align-items: center; gap: 8px; min-height: 36px; color: var(--text-3); background: none; border: 0; cursor: grab; touch-action: none; user-select: none; }
.handle:active { cursor: grabbing; }
.handle:hover { color: var(--brand); }
.condition { font-size: 12px; color: var(--text-2); margin-block: 4px; line-height: 1.5; }
.condition span { color: var(--text-3); margin-inline-end: 5px; }
.invert { color: var(--amber); font-size: 12px; }
.action { display: inline-block; padding: 4px 8px; border-radius: 6px; color: var(--brand); background: color-mix(in srgb, var(--brand) 10%, transparent); font-size: 12px; }
.effect bdi { display: block; margin-top: 6px; font-size: 12px; }
.controls > div { display: flex; justify-content: flex-end; gap: 2px; align-items: center; }
.controls :deep(.toggle) { margin-inline-end: 6px; }
.controls .up { transform: rotate(180deg); }
button:disabled { opacity: .35; cursor: default; }
.empty { padding: 24px; text-align: center; color: var(--text-3); font-size: 13px; }
@container (max-width: 720px) {
  table, tbody { display: block; }
  thead { display: none; }
  tr { display: grid; grid-template-columns: auto 1fr; align-items: center; padding: 10px 6px; }
  td { padding: 4px 8px; min-width: 0; }
  .conditions { grid-column: 1 / -1; grid-row: 2; }
  .effect { text-align: end; }
  .effect bdi { display: inline; margin-inline-start: 6px; }
  .controls { grid-column: 1 / -1; }
  .controls > div { justify-content: space-between; }
  tr.above td, tr.below td { box-shadow: none; }
  tr.above { box-shadow: inset 0 2px var(--brand); }
  tr.below { box-shadow: inset 0 -2px var(--brand); }
}
</style>
