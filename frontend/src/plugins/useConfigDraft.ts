import { computed, onBeforeMount, ref, shallowRef, watch } from 'vue'
import type Data from '@/store/modules/data'
import type { Config } from '@/types/config'
import { mergeEdits, sameConfig } from './mergeEdits.ts'

const copy = (config: Config): Config => JSON.parse(JSON.stringify(config))

// The websocket and the post-save HTTP refresh both replace the Pinia
// snapshot. The form edits its own copy and never changes the store's copy
// under a stamp that identifies different data.
export function useConfigDraft(
  store: Pick<ReturnType<typeof Data>, 'config' | 'waitReady' | 'lastLoad' | 'save'>,
  page: 'basics' | 'dns' | 'route',
  editingRow: () => boolean,
) {
  const appConfig = ref<Config>({} as Config)
  const baseline = shallowRef<Config>({} as Config)
  const ready = ref(false)
  const failed = ref(false)
  const loading = ref(true)
  const conflicts = ref<string[]>([])
  const unchanged = computed(() => sameConfig(appConfig.value, baseline.value))

  function snapshot(): Config {
    const config = copy(store.config)
    if (page === 'dns') {
      config.dns ??= { servers: [], rules: [] }
      config.dns.servers ??= []
      config.dns.rules ??= []
    } else if (page === 'route') {
      config.route ??= {} as Config['route']
      config.route.rules ??= []
      config.route.rule_set ??= []
    } else {
      config.log ??= {}
      config.experimental ??= {}
    }
    return config
  }

  let seen: Config | undefined
  function init() {
    seen = store.config
    baseline.value = snapshot()
    appConfig.value = copy(baseline.value)
    ready.value = true
    failed.value = loading.value = false
  }

  onBeforeMount(async () => {
    if (await store.waitReady()) init()
    else {
      failed.value = true
      loading.value = false
    }
  })
  watch(() => store.lastLoad, lu => { if (lu > 0 && failed.value) init() })

  // Keep indices stable while a drawer or confirmation is open. When it
  // closes, the edited list participates in the same conflict check.
  function sync(choice?: 'local' | 'server') {
    if (!ready.value || loading.value || editingRow() || (store.config === seen && !choice)) return
    const stored = snapshot()
    const result = mergeEdits(baseline.value, appConfig.value, stored, choice === 'server')
    if (result.conflicts.length && (!choice || seen !== store.config)) {
      seen = store.config
      conflicts.value = result.conflicts
      return
    }
    seen = store.config
    conflicts.value = []
    baseline.value = stored
    appConfig.value = copy(result.merged)
  }

  watch([() => store.config, () => ready.value && editingRow()], () => sync())

  async function saveConfig() {
    if (!ready.value || loading.value || editingRow()) return
    sync()
    if (unchanged.value || conflicts.value.length) return
    const sent = copy(appConfig.value)
    loading.value = true
    try {
      if (await store.save('config', 'set', sent)) baseline.value = sent
    } finally {
      loading.value = false
      sync()
    }
  }

  return { appConfig, loading, ready, failed, unchanged, conflicts, resolveConflict: sync, saveConfig }
}
