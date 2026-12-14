<template>
  <Modal :open="true" :title="$t('node.applyOutbound')" :width="540" @close="close">
    <div class="apply-body">
      <p>{{ $t('node.applyOutboundHint', { tag: outbound.tag }) }}</p>
      <ul>
        <li>{{ $t('node.outboundCredentialsHint') }}</li>
        <li>{{ $t('node.outboundLocalHint') }}</li>
        <li>{{ $t('node.outboundVersionHint') }}</li>
      </ul>
      <p class="restart-warning">{{ $t('node.outboundRestartWarning') }}</p>
      <label class="choice">
        <input v-model="includeRules" type="checkbox" :disabled="started" />
        {{ $t('node.includeOutboundRules') }}
      </label>
      <fieldset>
        <legend>{{ $t('pages.nodes') }}</legend>
        <div v-for="node in nodes" :key="node.id" class="node-row">
          <label class="choice">
            <input v-model="selected" type="checkbox" :value="node.id" :disabled="started || !canApply(node)" />
            <bdi>{{ node.name }}</bdi>
          </label>
          <span v-if="!canApply(node)">{{ $t('node.verifiedHttpsRequired') }}</span>
          <span v-else-if="results[node.id]" role="status" :class="{ failed: results[node.id].failed }">
            {{ results[node.id].message }}
          </span>
        </div>
      </fieldset>
    </div>
    <template #footer>
      <Btn :disabled="busy" @click="close">{{ $t('actions.close') }}</Btn>
      <Btn
        v-if="!started || busy || pending.length"
        variant="primary"
        :loading="busy"
        :disabled="!pending.length"
        @click="apply"
      >
        {{ $t(started ? 'node.retryFailed' : 'node.applyOutbound') }}
      </Btn>
    </template>
  </Modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HttpUtils from '@/plugins/httputil'
import type { Node } from '@/types/node'
import type { Outbound } from '@/types/outbounds'
import Modal from '@/components/ui/Modal.vue'
import Btn from '@/components/ui/Btn.vue'

const props = defineProps<{
  outbound: Pick<Outbound, 'id' | 'tag'>
  nodes: Node[]
}>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n({ useScope: 'global' })
const includeRules = ref(false)
const selected = ref<number[]>([])
const started = ref(false)
const busy = ref(false)
const results = ref<Record<number, { message: string; failed?: boolean }>>({})
const canApply = (node: Node) =>
  node.baseUrl.toLowerCase().startsWith('https://') && (!node.insecure || !!node.certPin?.trim())
const pending = computed(() => props.nodes.filter(node =>
  canApply(node) && selected.value.includes(node.id) && (!started.value || results.value[node.id]?.failed)))

const staggerSeconds = 3
let unmounted = false
onBeforeUnmount(() => { unmounted = true })

const close = () => {
  if (!busy.value) emit('close')
}

const apply = async () => {
  if (busy.value || !pending.value.length) return
  const targets = pending.value
  busy.value = true
  started.value = true
  try {
    for (const [index, { id }] of targets.entries()) {
      if (index > 0) {
        // A node can acknowledge its save before its core finishes restarting.
        results.value[id] = { message: t('node.waitingToApply', { seconds: staggerSeconds }) }
        await new Promise(resolve => setTimeout(resolve, staggerSeconds * 1000))
        if (unmounted) break
      }
      results.value[id] = { message: t('node.applyingOutbound') }
      const msg = await HttpUtils.post('api/applyOutboundToNode', {
        nodeId: id, outboundId: props.outbound.id, includeRules: String(includeRules.value),
      }, { timeout: 30000 })
      if (unmounted) break
      if (msg.success && typeof msg.obj?.changed === 'boolean') {
        results.value[id] = { message: t(msg.obj.changed ? 'node.appliedOutbound' : 'node.outboundUpToDate') }
      } else {
        results.value[id] = { failed: true, message: msg.msg || t('failed') }
      }
    }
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
.apply-body legend { font-weight: 600; padding: 0; }
.choice { display: flex; align-items: baseline; gap: 9px; }
.choice input { accent-color: var(--brand); margin: 0; }
.node-row { padding: 10px 0; border-bottom: 1px solid var(--line); }
.node-row span { display: block; margin-inline-start: 22px; color: var(--text-2); }
.node-row .failed { color: var(--rose); }
</style>
