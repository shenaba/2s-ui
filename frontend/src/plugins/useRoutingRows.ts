import type Data from '@/store/modules/data'
import { computed, ref } from 'vue'

export interface RuleRow {
  id: number
  stamp: string
  name: string
  enable: boolean
  rule: Record<string, any>
}

type Destination = 'rules' | 'dnsrules' | 'dnsservers'
type Identity = Pick<RuleRow, 'id' | 'stamp'>
type RoutingStore = Pick<ReturnType<typeof Data>, 'rules' | 'dnsrules' | 'save'>

// Capture identity on open. A websocket update may replace the table or
// reorder it while the editor or delete confirmation is still on screen.
export function useRoutingRows(object: 'rules' | 'dnsrules', store: RoutingStore) {
  const rows = computed(() => store[object])
  const busy = ref(false)
  const ruleDrawer = ref({ open: false, index: -1, name: '', data: '', id: 0, stamp: '' })
  const deletion = ref<{ object: Destination, id: number, stamp: string }>()
  async function write(target: Destination | 'config', action: string, data: unknown) {
    if (busy.value) return false
    busy.value = true
    try { return await store.save(target, action, data) }
    finally { busy.value = false }
  }
  function showRuleDrawer(index: number) {
    if (busy.value) return
    const row = rows.value[index]
    ruleDrawer.value = {
      open: true, index, name: row?.name ?? '', data: row ? JSON.stringify(row.rule) : '',
      id: row?.id ?? 0, stamp: row?.stamp ?? '',
    }
  }
  async function saveRuleDrawer(rule: object, name: string) {
    const { id, stamp } = ruleDrawer.value
    const data = id ? { id, stamp, rule, name } : { rule, name }
    if (await write(object, id ? 'edit' : 'new', data)) ruleDrawer.value.open = false
  }
  function remove(row: Identity, target: Destination = object) {
    if (!busy.value) deletion.value = { object: target, id: row.id, stamp: row.stamp }
  }
  async function confirmRemove() {
    if (!deletion.value) return
    const { object, id, stamp } = deletion.value
    if (await write(object, 'del', { id, stamp })) deletion.value = undefined
  }
  function toggle(row: RuleRow) {
    return write(object, 'edit', { ...row, enable: !row.enable })
  }
  function sort(order: { ids: number[], from: number[] }) {
    return write(object, 'sort', order)
  }
  return { rows, busy, write, ruleDrawer, showRuleDrawer, saveRuleDrawer, deletion, remove, confirmRemove, toggle, sort }
}
