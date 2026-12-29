import { computed, ref } from 'vue'
import type Data from '@/store/modules/data'
import type { ruleset } from '@/types/rules'
import type { useRoutingRows } from './useRoutingRows'
import { sameConfig } from './mergeEdits.ts'

// Rules save immediately and can only reference persisted sets. Submit the
// list on top of the latest store snapshot, keeping the page draft separate.
export function useRuleSets(
  store: Pick<ReturnType<typeof Data>, 'config'>,
  write: ReturnType<typeof useRoutingRows>['write'],
  onChanged: () => void,
) {
  const rulesets = computed((): ruleset[] => store.config.route?.rule_set ?? [])
  const rulesetTags = computed(() => rulesets.value.map(item => item.tag))
  const rulesetDrawer = ref({ open: false, index: -1, data: '' })
  const pendingDelete = ref('')

  function showRulesetDrawer(index: number) {
    rulesetDrawer.value = { open: true, index, data: index < 0 ? '' : JSON.stringify(rulesets.value[index]) }
  }
  function askDelete(index: number) {
    pendingDelete.value = JSON.stringify(rulesets.value[index])
  }

  async function save(original: string, replacement?: ruleset) {
    const config = store.config
    const list = [...rulesets.value]
    if (original) {
      // A push may reorder the list or change this entry while it is open.
      const before = JSON.parse(original)
      const index = list.findIndex(item => item.tag === before.tag)
      if (index < 0 || !sameConfig(before, list[index])) {
        onChanged()
        return false
      }
      if (replacement) list[index] = replacement
      else list.splice(index, 1)
    } else if (replacement) {
      list.push(replacement)
    }
    return write('config', 'set', { ...config, route: { ...config.route, rule_set: list } })
  }
  async function saveRulesetDrawer(data: ruleset) {
    if (await save(rulesetDrawer.value.data, data)) rulesetDrawer.value.open = false
  }
  async function confirmDelete() {
    if (pendingDelete.value && await save(pendingDelete.value)) pendingDelete.value = ''
  }
  return { rulesets, rulesetTags, rulesetDrawer, showRulesetDrawer, saveRulesetDrawer, pendingDelete, askDelete, confirmDelete }
}
