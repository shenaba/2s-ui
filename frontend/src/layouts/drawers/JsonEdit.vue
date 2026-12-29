<template>
  <Btn class="mono" :disabled="disabled" @click="edit">JSON</Btn>
  <EditorModal
    :open="open"
    :title="$t('editor') + ' · JSON'"
    :content="editor?.text ?? ''"
    :save-label="$t('actions.applyForm')"
    :error="error"
    :close-on-save="false"
    @close="open = false"
    @save="apply"
  />
</template>

<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import Btn from '@/components/ui/Btn.vue'
import { formJson } from '@/plugins/formJson'
import EditorModal from './EditorModal.vue'

const props = defineProps<{
  source: () => object
  kind: Parameters<typeof formJson>[1]
  disabled?: boolean
}>()
const emit = defineEmits<{ apply: [data: Record<string, unknown>] }>()
const { t } = useI18n()
const open = ref(false)
const error = ref('')
const editor = shallowRef<ReturnType<typeof formJson>>()

function edit() {
  editor.value = formJson(props.source(), props.kind)
  error.value = ''
  open.value = true
}

function apply(text: string) {
  if (!editor.value || props.disabled) return
  const result = editor.value.parse(text)
  if (typeof result === 'string') {
    error.value = t(result)
    return
  }
  emit('apply', result)
  open.value = false
}
</script>
