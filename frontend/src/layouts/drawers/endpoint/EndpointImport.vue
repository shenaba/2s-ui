<template>
  <Modal :open="open" :title="$t('ui.epImportTitle')" :width="680" @close="emit('close')">
    <div class="endpoint-import">
      <MHint>{{ $t('ui.epImportHint') }}</MHint>
      <Field :label="$t('ui.epImportFile')">
        <input type="file" accept=".ovpn,.conf,.json,.txt" @change="readFile" />
      </Field>
      <Field :label="$t('ui.epImportPaste')">
        <textarea
          v-model="rawText"
          class="input mono"
          rows="6"
          dir="ltr"
          :maxlength="maxImportSize"
          spellcheck="false"
          autocomplete="off"
          @input="clearPreview"
        />
      </Field>
      <p v-if="error" class="endpoint-import-error" role="alert">{{ error }}</p>
      <div v-if="drafts.length">
        <SectionLabel>{{ $t('ui.epImportPreview') }}</SectionLabel>
        <div v-for="(item, i) in drafts" :key="i" class="endpoint-import-item">
          <div>
            <b class="mono">{{ item.endpoint.tag }}</b>
            <span>{{ item.endpoint.type }}</span>
            <ul v-if="item.notes.length">
              <li v-for="note in item.notes" :key="note">{{ note }}</li>
            </ul>
          </div>
          <Btn sm @click="emit('pick', item.endpoint)">{{ $t('ui.epImportReview') }}</Btn>
        </div>
      </div>
    </div>
    <template #footer>
      <Btn variant="subtle" @click="emit('close')">{{ $t('actions.close') }}</Btn>
      <Btn variant="primary" :disabled="!rawText.trim()" @click="preview(rawText, '')">
        {{ $t('ui.epImportPreview') }}
      </Btn>
    </template>
  </Modal>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Btn from '@/components/ui/Btn.vue'
import Field from '@/components/ui/Field.vue'
import MHint from '@/components/ui/MHint.vue'
import Modal from '@/components/ui/Modal.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import { maxImportSize, parseEndpoints, uniqueTag, type ImportedEndpoint } from '@/plugins/endpointImport'

const props = defineProps<{ open: boolean, tags: string[] }>()
const emit = defineEmits<{ close: [], pick: [endpoint: Record<string, unknown>] }>()
const { t } = useI18n()
const rawText = ref('')
const error = ref('')
const drafts = ref<ImportedEndpoint[]>([])
let sequence = 0

function clearPreview() {
  sequence++
  error.value = ''
  drafts.value = []
}

function preview(text: string, fileName: string) {
  clearPreview()
  try {
    const taken = new Set(props.tags)
    drafts.value = parseEndpoints(text).map(item => {
      const fromFile = fileName.replace(/\.(?:ovpn|conf|json|txt)$/i, '')
      const base = typeof item.endpoint.tag === 'string' && item.endpoint.tag.trim()
        ? item.endpoint.tag : fromFile || String(item.endpoint.type)
      item.endpoint.tag = uniqueTag(base, taken)
      return item
    })
  } catch (e) {
    error.value = e instanceof Error ? e.message : t('ui.epImportReadFailed')
  }
}

async function readFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  rawText.value = ''
  clearPreview()
  if (file.size > maxImportSize) {
    error.value = t('ui.epImportTooLarge')
    return
  }
  const request = sequence
  try {
    const text = await file.text()
    if (request === sequence && props.open) preview(text, file.name)
  } catch {
    if (request === sequence && props.open) error.value = t('ui.epImportReadFailed')
  }
}

watch(() => props.open, () => {
  rawText.value = ''
  clearPreview()
})
</script>

<style scoped>
.endpoint-import { padding: 16px; display: grid; gap: 14px; }
.endpoint-import .input { min-width: 0; }
.endpoint-import-error { color: var(--red); }
.endpoint-import-item { display: flex; gap: 12px; align-items: baseline; justify-content: space-between; padding: 10px 0; border-bottom: 1px solid var(--line); }
.endpoint-import-item > div { min-width: 0; overflow-wrap: anywhere; }
.endpoint-import-item span { margin-inline-start: 10px; color: var(--muted); }
.endpoint-import-item ul { margin: 6px 0 0; padding-inline-start: 1.2em; color: var(--amber); }
</style>
