<template>
  <MHint v-if="fields.length">
    <div class="conflict" role="alert">
      <span>{{ $t('error.configConflict', { fields: fields.join(', ') }) }}</span>
      <Btn sm @click="$emit('resolve', 'server')">{{ $t('actions.useServer') }}</Btn>
      <Btn sm @click="$emit('resolve', 'local')">{{ $t('actions.keepDraft') }}</Btn>
    </div>
  </MHint>
</template>

<script setup lang="ts">
import Btn from '@/components/ui/Btn.vue'
import MHint from '@/components/ui/MHint.vue'

defineProps<{ fields: string[] }>()
defineEmits<{ resolve: [choice: 'local' | 'server'] }>()
</script>

<style scoped>
.conflict {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  color: var(--text-2);
  overflow-wrap: anywhere;
}
</style>
