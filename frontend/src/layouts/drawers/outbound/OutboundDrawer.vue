<template>
  <MDrawer
    :open="visible" icon="outbound" :color="outColor(outbound.type)"
    :title="isNew ? $t('ui.outNew') : outbound.tag" :sub="isNew ? $t('ui.outSub') : outbound.type"
    :save-label="isNew ? $t('ui.create') : $t('actions.save')"
    :width="500" :loading="loading" @close="$emit('close')" @save="saveChanges"
  >
    <Tabs v-model="tab" :tabs="tabs" />
    <div v-if="tab === 'basics'">
      <div class="grid2">
        <Field :label="$t('type')">
          <Select v-model="outboundType" :disabled="!schemaReady || loading">
            <option v-for="type in types" :key="type" :value="type">{{ type }}</option>
          </Select>
        </Field>
        <Field :label="$t('objects.tag')"><input class="input mono" v-model="outbound.tag" /></Field>
      </div>
      <p v-if="!schemaReady" style="color: var(--text-3)">{{ loading ? 'Loading core schema…' : 'Core schema unavailable; saving disabled.' }}</p>
      <p v-else-if="!active" style="color: var(--rose)">This outbound type is not available in the embedded core. Stored values have not been changed.</p>
      <SchemaField v-else-if="schema" :key="revision" :root="schema" :node="active" v-model="outbound"
        :hidden="['type', 'tag', 'id']" :primary="primary" :references="references" />
    </div>
    <div v-else>
      <Field :label="$t('client.external')"><input class="input mono" dir="ltr" v-model="link" /></Field>
      <div style="display: flex; justify-content: center; margin-bottom: 15px;">
        <Btn variant="primary" :loading="loading" @click="linkConvert">{{ $t('submit') }}</Btn>
      </div>
    </div>
  </MDrawer>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { push } from 'notivue'
import Data from '@/store/modules/data'
import HttpUtils from '@/plugins/httputil'
import RandomUtil from '@/plugins/randomUtil'
import { outColor } from '@/plugins/colors'
import MDrawer from '@/components/ui/MDrawer.vue'
import Tabs from '@/components/ui/Tabs.vue'
import Field from '@/components/ui/Field.vue'
import Select from '@/components/ui/Select.vue'
import Btn from '@/components/ui/Btn.vue'
import SchemaField from './SchemaField.vue'
import { type Schema, catalog, initial, issue } from './schema'
const props = defineProps<{ visible: boolean; id: number; data: string; tags: string[] }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n({ useScope: 'global' })
const outbound = ref<Record<string, any>>({ type: 'direct', tag: '' })
const schema = ref<Schema>()
const tab = ref('basics'), link = ref(''), loading = ref(false), revision = ref(0)
const isNew = computed(() => props.id === 0)
const tabs = computed((): [string, string][] => [['basics', t('client.basics')], ['external', t('client.external')]])
const variants = computed<Record<string, Schema[]>>(() => schema.value ? catalog(schema.value) : {})
const schemaReady = computed(() => Object.keys(variants.value).length > 0)
const types = computed(() => [...new Set([...Object.keys(variants.value), outbound.value.type])].filter(Boolean).sort())
const active = computed<Schema | undefined>(() => {
  const options = variants.value[outbound.value.type]
  return options?.length === 1 ? options[0] : options?.length ? { oneOf: options } : undefined
})
// Only layout hints: fields are shown iff they actually exist in the core schema.
const primary = ['server', 'server_port', 'username', 'user', 'password', 'uuid', 'method', 'security', 'version', 'psk', 'flow', 'outbounds', 'tls', 'transport', 'obfs', 'realm', 'multiplex', 'udp_over_tcp']
const tagsOf = (items: any): string[] => Array.isArray(items) ? items.map(o => o?.tag).filter((tag): tag is string => typeof tag === 'string' && tag !== '') : []
const references = computed(() => ({
  outbound: props.tags.filter(tag => tag !== outbound.value.tag),
  dns_server: tagsOf(Data().config?.dns?.servers),
  http_client: tagsOf(Data().config?.http_clients),
  network_namespace: tagsOf(Data().config?.network_namespaces),
}))
function resetForm(data: Record<string, any>) {
  // The DB id is panel metadata, not part of the schema. Attach it only on save.
  const { id: _id, ...raw } = data
  // Older forms used an empty transport object as an off switch. It has no
  // transport parameters and is not a valid sing-box transport variant.
  if (raw.transport && typeof raw.transport === 'object' && !Array.isArray(raw.transport) && Object.keys(raw.transport).length === 0) delete raw.transport
  outbound.value = raw; revision.value++
}
const outboundType = computed({ get: () => outbound.value.type, set: (type: string) => {
  if (!schema.value || type === outbound.value.type) return
  const options = variants.value[type]; if (!options?.length) return
  resetForm({ ...initial(schema.value, options[0]!), type, tag: props.id ? outbound.value.tag : type + '-' + RandomUtil.randomSeq(3) })
}})
let session = 0
async function saveChanges() {
  if (!props.visible || loading.value) return
  if (!schema.value || !active.value) { push.error({ message: 'Core schema unavailable for this outbound' }); return }
  if (typeof outbound.value.tag !== 'string' || !outbound.value.tag.trim()) { push.error({ message: t('objects.tag') + ': required' }); return }
  const problem = issue(schema.value, active.value, outbound.value)
  if (problem) { push.error({ message: problem }); return }
  if (Data().checkTag('outbound', props.id, outbound.value.tag)) return
  const current = session
  loading.value = true
  try {
    const ok = await Data().save('outbounds', props.id ? 'edit' : 'new', { ...outbound.value, ...(props.id ? { id: props.id } : {}) })
    if (ok && current === session) emit('close')
  } finally { if (current === session) loading.value = false }
}
async function linkConvert() {
  if (!link.value || loading.value) return
  const current = session
  loading.value = true
  try {
    const msg = await HttpUtils.post('api/linkConvert', { link: link.value })
    if (current === session && msg.success && msg.obj) { resetForm(msg.obj); tab.value = 'basics'; link.value = '' }
  } finally { if (current === session) loading.value = false }
}
watch(() => props.visible, async visible => {
  const current = ++session
  if (!visible) { loading.value = false; return }
  resetForm(props.id ? JSON.parse(props.data) : { type: 'direct', tag: 'direct-' + RandomUtil.randomSeq(3) })
  tab.value = 'basics'; link.value = ''; schema.value = undefined; loading.value = true
  try {
    const msg = await HttpUtils.get('api/outboundSchema')
    if (current === session && msg.success && msg.obj) schema.value = msg.obj
  } finally { if (current === session) loading.value = false }
}, { immediate: true })
</script>
