<template>
  <Drawer :open="true" :width="520" @close="close">
    <template #title>
      <Ico name="clients" :size="20" />
      <strong class="group-nodes-title">{{ $t('groupNodes.title') }}</strong>
    </template>
    <MHint v-if="!groups.length && !review">{{ $t('groupNodes.empty') }}</MHint>
    <template v-else>
      <Field :label="$t('ui.colGroup')">
        <Select v-model="group" :disabled="!!review" @change="reset">
          <option v-if="!group" disabled value="">{{ $t('ui.selectHint') }}</option>
          <option v-for="g in groups" :key="g" :value="g">{{ g }}</option>
        </Select>
      </Field>
      <template v-if="review">
        <p class="summary">{{ $t('groupNodes.impact', review) }}</p>
        <div v-for="item in review.changes" :key="item.id" class="item">
          <span class="detail">
            <strong>{{ item.tag }}</strong>
            <small>{{ item.meta }} <b v-if="item.off"> · {{ $t('ui.off') }}</b></small>
          </span>
          <b :class="item.checked ? 'grant' : 'revoke'">{{ changeLabel(item) }}</b>
        </div>
        <p v-if="review.empty" class="revoke">{{ $t('groupNodes.warning', { n: review.empty }) }}</p>
        <MHint>{{ $t('groupNodes.sync') }}</MHint>
      </template>
      <template v-else-if="group && members.length">
        <p class="summary">{{ $t('groupNodes.scope', { n: members.length }) }}</p>
        <MSwitchRow v-if="hasMixed" v-model="unify" :label="$t('groupNodes.unify')" :desc="$t('groupNodes.mixed')" />
        <div class="tools">
          <input v-model="query" class="input" :placeholder="$t('ui.search')" />
          <Btn sm variant="subtle" @click="reset">{{ $t('reset') }}</Btn>
        </div>
        <label v-for="row in filtered" :key="row.id" class="item" :class="{ selected: row.checked }">
          <input type="checkbox" :checked="row.checked" :indeterminate="row.partial"
            @change="toggle($event, row)" />
          <span class="detail">
            <strong>{{ row.tag }}</strong>
            <small>{{ row.meta }} <b v-if="row.off" :title="$t('in.offHint')"> · {{ $t('ui.off') }}</b></small>
          </span>
          <b v-if="row.changed" :class="row.checked ? 'grant' : 'revoke'">{{ changeLabel(row) }}</b>
          <span v-else class="mono">{{ row.count }} / {{ members.length }}</span>
        </label>
        <MHint v-if="!filtered.length">{{ $t('noData') }}</MHint>
      </template>
    </template>
    <template #footer>
      <Btn style="flex: 1" :disabled="saving" @click="review ? review = null : close()">
        {{ review ? $t('actions.edit') : $t('ui.cancel') }}
      </Btn>
      <Btn v-if="review" style="flex: 2" variant="primary" :loading="saving" @click="push">{{ $t('groupNodes.push') }}</Btn>
      <Btn v-else style="flex: 2" variant="primary" :disabled="!plan.affected" @click="review = plan">
        {{ $t('groupNodes.preview', { n: plan.affected }) }}
      </Btn>
    </template>
  </Drawer>
</template>

<script lang="ts" setup>
import { computed, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import Data from '@/store/modules/data'
import Drawer from '@/components/ui/Drawer.vue'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Select from '@/components/ui/Select.vue'
import Field from '@/components/ui/Field.vue'
import MHint from '@/components/ui/MHint.vue'
import MSwitchRow from '@/components/ui/MSwitchRow.vue'

const props = defineProps<{ groups: string[]; initialGroup: string | number }>()
const emit = defineEmits<{ close: [] }>()
const store = Data()
const { t } = useI18n({ useScope: 'global' })
const initial = props.initialGroup === 0 && props.groups.length === 1 ? props.groups[0] : props.initialGroup
const group = ref(typeof initial === 'string' && props.groups.includes(initial) ? initial : '')
const query = ref('')
const unify = ref(false)
const saving = ref(false)
const edits = ref<Record<number, boolean>>({})
const reset = () => {
  edits.value = {}
  unify.value = false
  query.value = ''
}
const close = () => { if (!saving.value) emit('close') }

type Member = { id: number; group: string; inbounds: number[] }
type Inbound = { id: number; tag: string; type: string; enable: boolean; users?: string[]; node_id?: number; listen_port?: number }
const members = computed(() => (store.clients as Member[]).filter(c => group.value && c.group === group.value))
const counts = computed(() => {
  const result = new Map<number, number>()
  for (const c of members.value) {
    for (const id of new Set(c.inbounds)) result.set(id, (result.get(id) ?? 0) + 1)
  }
  return result
})
const rows = computed(() => (store.inbounds as Inbound[]).filter(i => i.tag && i.users).map(i => {
  const count = counts.value.get(i.id) ?? 0
  const mixed = count > 0 && count < members.value.length
  const partial = mixed && !unify.value && edits.value[i.id] === undefined
  const checked = edits.value[i.id] ?? (count === members.value.length)
  const delta = checked ? members.value.length - count : count
  const node = store.nodes?.find((n: { id: number }) => n.id === i.node_id)?.name
  const meta = [node, i.type, i.listen_port].filter(Boolean).join(' · ')
  return { id: i.id, tag: i.tag, meta, off: i.enable === false, count, mixed, checked, partial,
    changed: !partial && delta > 0, delta }
}))
const hasMixed = computed(() => rows.value.some(r => r.mixed))
const filtered = computed(() => rows.value.filter(r =>
  (r.tag + ' ' + r.meta).toLowerCase().includes(query.value.trim().toLowerCase())))
const toggle = (event: Event, { id, checked, mixed }: typeof rows.value[number]) => {
  // Partial → everyone → nobody → original exceptions.
  if (mixed && !unify.value && edits.value[id] === false) {
    // Both nobody and partial bind checked=false, so Vue skips this DOM write.
    const input = event.target as HTMLInputElement
    input.checked = false
    delete edits.value[id]
  } else edits.value[id] = !checked
}
const changeLabel = (r: { checked: boolean; delta: number }) =>
  t(r.checked ? 'groupNodes.grant' : 'groupNodes.revoke', { n: r.delta })

const plan = computed(() => {
  const changes = rows.value.filter(r => r.changed)
  const add = changes.filter(r => r.checked).map(r => r.id)
  const remove = changes.filter(r => !r.checked).map(r => r.id)
  const before: Record<number, number[]> = {}
  let affected = 0
  let empty = 0
  for (const c of members.value) {
    const ids = [...(c.inbounds ?? [])]
    before[c.id] = ids
    if (add.some(id => !ids.includes(id)) || remove.some(id => ids.includes(id))) affected++
    if (!add.length && ids.length && ids.every(id => remove.includes(id))) empty++
  }
  return { changes, affected, empty, total: members.value.length, data: { group: group.value, before, add, remove } }
})
// Freeze what is being confirmed even when websocket updates replace the list.
const review = shallowRef<typeof plan.value | null>(null)
const push = async () => {
  if (!review.value || saving.value) return
  saving.value = true
  try {
    if (await store.save('clients', 'groupinbounds', review.value.data)) emit('close')
    else {
      review.value = null
      await store.loadData(true)
    }
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
/* Keep the confirmation controls above the bottom notification on phones. */
@media (max-width: 820px) {
  :global(.drawer-panel:has(.group-nodes-title)) {
    top: calc(50% - 36px);
    max-height: calc(100dvh - 100px);
  }
}
.summary { font-size: 13px; line-height: 1.6; color: var(--text-2); margin: 0 0 14px; }
.tools, .item { display: flex; align-items: center; gap: 12px; margin-bottom: 9px; }
.tools .input { min-width: 0; }
.item { padding: 12px; border: 1px solid var(--line); border-radius: 11px; font-size: 13px; }
label.item { cursor: pointer; }
label.item:hover, .selected { border-color: var(--brand); background: var(--brand-soft); }
.item input { width: 17px; height: 17px; accent-color: var(--brand); flex: none; }
.detail { flex: 1; min-width: 0; overflow-wrap: anywhere; }
small { display: block; margin-top: 4px; }
small, .mono { color: var(--text-3); font-size: 12px; }
.grant { color: var(--emerald); }
.revoke { color: var(--rose); }
</style>
