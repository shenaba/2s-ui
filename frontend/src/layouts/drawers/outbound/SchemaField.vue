<template>
  <div class="schema-field">
    <template v-if="options.length">
      <Field :label="label || 'Variant'" hint="Changing format replaces incompatible values.">
        <Select :model-value="selected" @update:model-value="changeVariant">
          <option v-for="(variant, i) in options" :key="i" :value="i">{{ variantLabel(root, variant) }}</option>
        </Select>
      </Field>
      <SchemaField v-if="options[selected]" :key="selected" :root="root" :node="options[selected]!" :model-value="modelValue"
        :references="references" :hidden="hidden" :primary="primary" :name="name" @update:model-value="update" />
    </template>
    <template v-else-if="n.type === 'object' && (modelValue === undefined || objectValue(modelValue))">
      <div v-if="label" class="section-title">{{ label }}</div>
      <div :class="{ 'nested-fields': !!label }">
        <template v-for="k in shown" :key="k">
          <div class="schema-row">
            <div class="schema-value">
              <Btn v-if="!own(obj, k) && complex(property(k))" sm @click="set(k, initial(root, property(k)))">+ {{ k }}</Btn>
              <SchemaField v-else :root="root" :node="property(k)" :model-value="obj[k]" :label="k + (required.has(k) ? ' *' : '')"
                :name="k" :references="references" @update:model-value="set(k, $event)" />
            </div>
            <Btn v-if="own(obj, k) && !required.has(k)" sm :title="$t('actions.del')" @click="set(k, undefined)">×</Btn>
          </div>
        </template>
        <Field v-if="available.length" label="Add parameter">
          <Select model-value="" @update:model-value="add">
            <option value="">—</option>
            <option v-for="k in available" :key="k" :value="k">{{ k }}</option>
          </Select>
        </Field>
        <Field v-if="mapSchema" label="Add entry">
          <div class="schema-row">
            <input v-model="newKey" class="input mono schema-value" placeholder="Name" @keydown.enter.prevent="addKey" />
            <Btn sm :disabled="!newKey.trim() || own(obj, newKey.trim())" @click="addKey">+</Btn>
          </div>
        </Field>
      </div>
    </template>
    <template v-else-if="n.type === 'array' && (modelValue === undefined || Array.isArray(modelValue)) && n.items">
      <Field :label="label" :mb="4" />
      <div class="nested-fields">
        <div v-for="(item, i) in list" :key="i" class="schema-row">
          <div class="schema-value">
            <SchemaField :root="root" :node="n.items" :model-value="item" :references="references" :name="name" @update:model-value="setItem(i, $event)" />
          </div>
          <Btn sm :title="$t('actions.del')" @click="setItem(i, undefined)">×</Btn>
        </div>
        <Btn sm @click="update([...list, initial(root, n.items!)])">+ {{ $t('actions.add') }}</Btn>
      </div>
    </template>
    <Field v-else :label="label" :hint="hint">
      <input v-if="own(n, 'const')" class="input mono" readonly :value="String(n.const)" />
      <Select v-else-if="n.enum || n.type === 'boolean'" :model-value="choiceIndex" @update:model-value="setChoice">
        <option :value="-1">—</option>
        <option v-for="(choice, i) in choices" :key="i" :value="i">{{ String(choice) || 'Empty string' }}</option>
      </Select>
      <template v-else-if="n.type === 'string'">
        <Select v-if="referenceTags.length" :model-value="referenceIndex" @update:model-value="setReference">
          <option :value="-1">—</option>
          <option v-for="(tag, i) in referenceTags" :key="i" :value="i">{{ tag }}</option>
        </Select>
        <textarea v-else-if="multiline" class="input mono" rows="3" spellcheck="false" :value="modelValue ?? ''" @input="textInput" />
        <input v-else class="input mono" :type="secret ? 'password' : 'text'" :value="modelValue ?? ''" :placeholder="n.examples?.join(' / ')" @input="textInput" />
      </template>
      <input v-else-if="n.type === 'integer' || n.type === 'number'" class="input mono" type="number" :step="n.type === 'integer' ? 1 : 'any'"
        :min="n.minimum" :max="n.maximum" :value="modelValue ?? ''" @input="numberInput" />
      <textarea v-else class="input mono" rows="3" readonly :value="JSON.stringify(modelValue, null, 2)" />
    </Field>
  </div>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import Field from '@/components/ui/Field.vue'
import Select from '@/components/ui/Select.vue'
import Btn from '@/components/ui/Btn.vue'
import { type Schema, resolve, alternatives, choose, initial, switchVariant, variantLabel, matches, objectValue, own } from './schema'
const props = defineProps<{ root: Schema; node: Schema; modelValue?: any; label?: string; name?: string; hidden?: string[]; primary?: string[]; references: Record<string, string[]> }>()
const emit = defineEmits<{ 'update:modelValue': [value: any] }>()
const update = (v: any) => emit('update:modelValue', v)
const n = computed(() => resolve(props.root, props.node))
const options = computed(() => alternatives(props.root, n.value))
const chosen = ref<number>()
const selected = computed(() => chosen.value !== undefined && options.value[chosen.value] && matches(props.root, options.value[chosen.value]!, props.modelValue)
  ? chosen.value : choose(props.root, options.value, props.modelValue))
watch(() => props.node, () => { chosen.value = undefined })
function changeVariant(i: number) {
  const option = options.value[i]; if (!option || (i === selected.value && matches(props.root, option, props.modelValue))) return
  chosen.value = i; update(switchVariant(props.root, option, props.modelValue))
}
const obj = computed<Record<string, any>>(() => objectValue(props.modelValue) ? props.modelValue : {})
const list = computed<any[]>(() => Array.isArray(props.modelValue) ? props.modelValue : [])
const required = computed(() => new Set(n.value.required ?? []))
const mapSchema = computed(() => typeof n.value.additionalProperties === 'object' ? n.value.additionalProperties : undefined)
const property = (k: string): Schema => own(n.value.properties ?? {}, k) ? n.value.properties![k]! : mapSchema.value ?? {}
const complex = (p: Schema) => { const r = resolve(props.root, p); return r.type === 'object' || r.type === 'array' || alternatives(props.root, r).length > 0 }
const visible = (k: string) => !props.hidden?.includes(k) && !own(property(k), 'const')
const nestedPrimary = ['enabled', 'server_name', 'password', 'public_key', 'short_id', 'fingerprint', 'path', 'service_name', 'headers', 'version', 'protocol', 'server']
const shown = computed(() => [...new Set([...(props.primary ?? nestedPrimary).filter(k => own(n.value.properties ?? {}, k)), ...required.value, ...Object.keys(obj.value)])].filter(visible))
const available = computed(() => Object.keys(n.value.properties ?? {}).filter(k => visible(k) && !shown.value.includes(k)))
function set(k: string, value: any) { const next = { ...obj.value }; if (value === undefined) delete next[k]; else Object.defineProperty(next, k, { value, enumerable: true, configurable: true, writable: true }); update(next) }
function add(k: string) { if (available.value.includes(k)) set(k, initial(props.root, property(k))) }
const newKey = ref('')
function addKey() { const k = newKey.value.trim(); if (k && !own(obj.value, k) && mapSchema.value) { set(k, initial(props.root, mapSchema.value)); newKey.value = '' } }
function setItem(i: number, v: any) { const next = [...list.value]; if (v === undefined) next.splice(i, 1); else next[i] = v; update(next) }
const choices = computed(() => { const items = n.value.enum ?? [true, false]; return props.modelValue !== undefined && !items.includes(props.modelValue) ? [...items, props.modelValue] : items })
const choiceIndex = computed(() => choices.value.findIndex(v => v === props.modelValue))
function setChoice(i: number) { update(i < 0 ? undefined : choices.value[i]) }
const referenceTags = computed(() => {
  const ref = n.value['x-tag-reference']; if (!ref || !props.references[ref]) return []
  return [...new Set([...props.references[ref]!, ...(typeof props.modelValue === 'string' && props.modelValue !== '' ? [props.modelValue] : [])])]
})
const referenceIndex = computed(() => referenceTags.value.indexOf(props.modelValue))
function setReference(i: number) { update(i < 0 ? undefined : referenceTags.value[i]) }
const secret = computed(() => /password|passphrase|psk|token|userkey|client_key$/.test(props.name ?? ''))
const multiline = computed(() => /^(private_key|certificate|client_certificate|client_key|config)$/.test(props.name ?? ''))
const hint = computed(() => n.value.deprecated ? 'Deprecated' : n.value.pattern ? 'Format: ' + n.value.pattern : !n.value.type && !own(n.value, 'const') && !n.value.enum ? 'Stored option not described by this schema; preserved' : undefined)
function textInput(e: Event) { update((e.target as HTMLInputElement).value) }
function numberInput(e: Event) { const el = e.target as HTMLInputElement; update(el.validity.badInput ? null : el.value === '' ? undefined : el.valueAsNumber) }
</script>

<style scoped>
.schema-row { display: flex; align-items: flex-start; gap: 8px; margin-bottom: 5px; }
.schema-value { flex: 1; min-width: 0; }
.nested-fields { border-left: 1px solid var(--line-2); padding-left: 10px; margin-bottom: 12px; }
.section-title { font-weight: 600; margin-bottom: 8px; overflow-wrap: anywhere; }
</style>
