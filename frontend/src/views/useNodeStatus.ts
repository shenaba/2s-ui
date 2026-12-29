import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { intlLocale } from '@/locales'
import { HumanReadable } from '@/plugins/utils'
import Data from '@/store/modules/data'
import type { Node } from '@/types/node'
import { nodeSnapshot } from './nodeStatus'

const labels = {
  online: 'node.status.online', offline: 'node.status.offline', 'core-stopped': 'node.status.coreStopped',
  disabled: 'disable', pending: 'node.status.pending', stale: 'ui.nodeStale',
}
const colors = {
  online: 'emerald', offline: 'rose', 'core-stopped': 'amber',
  disabled: undefined, pending: undefined, stale: 'amber',
}

export function useNodeStatus() {
  const { t } = useI18n({ useScope: 'global' })
  const data = Data()
  const now = ref(Math.floor(Date.now() / 1000))
  // Keep aging snapshots even when the websocket stops delivering updates.
  watch(() => data.nodes.length > 0, (hasNodes, _, cleanup) => {
    if (!hasNodes) return
    const tick = () => { now.value = Math.floor(Date.now() / 1000) }
    tick()
    const timer = window.setInterval(tick, 1000)
    cleanup(() => window.clearInterval(timer))
  }, { immediate: true })

  const rtf = computed(() => new Intl.RelativeTimeFormat(intlLocale(), { numeric: 'auto' }))
  const relTime = (unix?: number) => {
    if (!unix || !Number.isFinite(unix)) return t('ui.none')
    const diff = unix - now.value
    const abs = Math.abs(diff)
    if (abs < 60) return rtf.value.format(Math.trunc(diff), 'second')
    if (abs < 3600) return rtf.value.format(Math.trunc(diff / 60), 'minute')
    if (abs < 86400) return rtf.value.format(Math.trunc(diff / 3600), 'hour')
    return rtf.value.format(Math.trunc(diff / 86400), 'day')
  }

  const rows = computed(() => (data.nodes as Node[]).map(node => {
    const { status, state, cpu, memory, mem, latency } = nodeSnapshot(node.enable, data.nodesStatus[node.id], now.value)
    return {
      node, status, state, cpu, memory, label: t(labels[state]), color: colors[state],
      checked: relTime(status?.checkedAt),
      latency: latency !== undefined ? latency + ' ' + t('date.ms') : '—',
      usage: mem ? (mem.current ? HumanReadable.sizeFormat(mem.current, 1) : '0 ' + t('stats.B')) +
        ' / ' + HumanReadable.sizeFormat(mem.total, 1) : '',
    }
  }))
  return { rows, relTime }
}
