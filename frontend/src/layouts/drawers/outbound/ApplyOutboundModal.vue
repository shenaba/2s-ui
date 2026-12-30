<template>
  <Modal :open="true" :title="$t(wireGuard ? 'node.syncWireGuardRoutes' : batch ? 'node.syncOutbounds' : 'node.applyOutbound')" :width="620" @close="close">
    <div class="apply-body">
      <template v-if="!started">
        <p v-if="wireGuard">{{ $t('node.wireGuardRoutesHint') }}</p>
        <p v-else>{{ batch ? $t('node.syncOutboundsHint') : $t('node.applyOutboundHint', { tag: single?.tag }) }}</p>
        <ul>
          <li v-if="wireGuard">{{ $t('node.wireGuardRoutesLocalHint') }}</li>
          <template v-else>
            <li>{{ $t('node.outboundCredentialsHint') }}</li>
            <li>{{ $t('node.outboundLocalHint') }}</li>
          </template>
          <li>{{ $t('node.outboundVersionHint') }}</li>
        </ul>
        <fieldset>
          <legend>{{ $t(wireGuard ? 'pages.endpoints' : 'pages.outbounds') }}</legend>
          <label v-if="batch" class="choice">
            <input v-model="allPolicies" type="checkbox" />
            {{ $t('all') }}
          </label>
          <div v-for="policy in choices" :key="policy.id" class="item">
            <label v-if="batch" class="choice">
              <input v-model="selected" type="checkbox" :value="policy.id" />
              <bdi>{{ policy.tag }}</bdi> · {{ policy.type.toUpperCase() }}
            </label>
            <bdi v-else-if="wireGuard">{{ policy.tag }}</bdi>
            <label v-if="!wireGuard && selected.includes(policy.id)" class="choice" :class="{ nested: batch }">
              <input v-model="withRules" type="checkbox" :value="policy.id" />
              {{ $t('node.includeOutboundRules') }}
            </label>
          </div>
        </fieldset>
        <fieldset>
          <legend>{{ $t('pages.nodes') }}</legend>
          <label v-if="eligible.length > 1" class="choice">
            <input v-model="allNodes" type="checkbox" />
            {{ $t('all') }}
          </label>
          <div v-for="node in nodes" :key="node.id" class="item">
            <label class="choice">
              <input v-model="targets" type="checkbox" :value="node.id" :disabled="!canApply(node)" />
              <bdi>{{ node.name }}</bdi>
              <span v-if="!canApply(node)">{{ $t(node.tokenSet === false ? 'node.syncStale' : 'node.verifiedHttpsRequired') }}</span>
            </label>
          </div>
        </fieldset>
        <p v-if="batch" role="status">
          {{ $t(wireGuard ? 'node.wireGuardRoutesPlan' : 'node.syncPlan', { items: picked.length, nodes: destinations.length, total: picked.length * destinations.length }) }}
        </p>
        <p class="restart-warning">{{ $t(batch ? 'node.syncSequential' : 'node.outboundRestartWarning') }}</p>
      </template>
      <div v-else role="status">
        <div v-for="task in tasks" :key="task.node.id + '-' + task.policy.id" class="item">
          <bdi>{{ task.node.name }}</bdi> · <bdi>{{ task.policy.tag }}</bdi>
          <p :class="{ failed: task.state === 'failed' || task.state === 'stale' }">{{ message(task) }}</p>
        </div>
      </div>
    </div>
    <template #footer>
      <Btn v-if="busy" :disabled="stopping" @click="stopping = true">{{ $t('node.syncStop') }}</Btn>
      <template v-else>
        <Btn @click="close">{{ $t('actions.close') }}</Btn>
        <Btn v-if="!started || tasks.some(unfinished)" variant="primary" :disabled="!started && (!picked.length || !destinations.length)" @click="apply">
          {{ $t(started ? 'node.syncRetry' : batch || wireGuard ? 'node.syncAction' : 'node.applyOutbound') }}
        </Btn>
      </template>
    </template>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HttpUtils from '@/plugins/httputil'
import type { Node } from '@/types/node'
import { canApply, planSync, runSync, staggerSeconds, stillSelected, unfinished, type Policy, type Task } from '@/plugins/outboundSync'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'

const props = defineProps<{ initialId: number | null; policies: Policy[]; nodes: Node[]; wireGuard?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n({ useScope: 'global' })
const batch = props.initialId === null
const single = props.policies.find(p => p.id === props.initialId)
const choices = computed(() => batch ? props.policies : props.policies.filter(p =>
  single && p.id === single.id && p.tag === single.tag && p.type === single.type))
const selected = ref<number[]>(single ? [single.id] : [])
const targets = ref<number[]>([])
const withRules = ref<number[]>([])
const eligible = computed(() => props.nodes.filter(canApply))
const destinations = computed(() => eligible.value.filter(n => targets.value.includes(n.id)))
const picked = computed(() => choices.value.filter(p => selected.value.includes(p.id)))
const allPolicies = computed({
  get: () => picked.value.length > 0 && picked.value.length === choices.value.length,
  set: value => { selected.value = value ? choices.value.map(p => p.id) : [] },
})
const allNodes = computed({
  get: () => destinations.value.length > 0 && destinations.value.length === eligible.value.length,
  set: value => { targets.value = value ? eligible.value.map(n => n.id) : [] },
})
watch(picked, items => {
  withRules.value = withRules.value.filter(id => items.some(p => p.id === id))
})

const tasks = ref<Task[]>([])
const started = computed(() => tasks.value.length > 0)
const busy = ref(false)
const stopping = ref(false)
onBeforeUnmount(() => { stopping.value = true })

const message = (task: Task) => {
  switch (task.state) {
    case 'failed': return task.error || t('failed')
    case 'skipped': return t('node.syncSkipped')
    case 'stale': return t('node.syncStale')
    case 'changed': return t('node.appliedOutbound')
    case 'unchanged': return t('node.outboundUpToDate')
    case 'applying': return t('node.applyingOutbound')
    case 'waiting': return t('node.waitingToApply', { seconds: staggerSeconds })
    default: return '—'
  }
}

const close = () => {
  if (!busy.value) emit('close')
}

const apply = async () => {
  if (busy.value) return
  if (!started.value) tasks.value = planSync(destinations.value, picked.value, props.wireGuard ? 'wireguard' : withRules.value)
  busy.value = true
  stopping.value = false
  try {
    await runSync(tasks.value, {
      current: task => stillSelected(task, props.nodes, props.policies),
      stopped: () => stopping.value,
      wait: () => new Promise(resolve => setTimeout(resolve, staggerSeconds * 1000)),
      send: data => HttpUtils.post('endpointId' in data ? 'api/applyWireGuardRoutesToNode' : 'api/applyOutboundToNode', data, { timeout: 30000 }),
    })
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.apply-body { display: grid; gap: 12px; padding: 16px 18px; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
.apply-body p, .apply-body ul { margin: 0; color: var(--text-2); }
.apply-body ul { padding-inline-start: 18px; }
.apply-body li + li { margin-top: 4px; }
.apply-body .restart-warning {
  padding: 8px 12px; color: var(--text); border-radius: 8px;
  background: color-mix(in srgb, var(--amber) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--amber) 26%, transparent);
}
.apply-body fieldset { border: 0; padding: 0; margin: 0; min-width: 0; }
.apply-body legend { font-weight: 600; padding: 0; margin-bottom: 6px; }
.choice { display: flex; align-items: baseline; gap: 9px; }
.choice input { accent-color: var(--brand); margin: 0; }
.choice.nested { margin: 6px 0 0 22px; color: var(--text-2); }
.item { padding: 9px 0; border-bottom: 1px solid var(--line); }
.item .failed { color: var(--rose); }
</style>
