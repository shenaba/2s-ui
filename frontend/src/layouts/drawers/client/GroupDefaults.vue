<template>
  <Btn v-if="missing.length" sm variant="subtle" @click="selection = [...selection, ...missing]">
    {{ $t('groupNodes.fill', { n: missing.length }) }}
  </Btn>
</template>

<script lang="ts" setup>
import { computed } from 'vue'
import Data from '@/store/modules/data'
import type { Client } from '@/types/clients'
import Btn from '@/components/ui/Btn.vue'

const props = defineProps<{ group: string }>()
const selection = defineModel<number[]>({ required: true })
const store = Data()

// Offer only shared assignments. Copying the union would grant individual exceptions.
const missing = computed(() => {
  if (!props.group?.trim() || props.group === '@cluster') return []
  const members = (store.clients as Client[]).filter(c => c.group === props.group)
  if (!members.length) return []
  return (store.inbounds as { id: number; tag: string; users?: string[] }[])
    .filter(i => i.tag && i.users && !selection.value.includes(i.id) && members.every(c => c.inbounds?.includes(i.id)))
    .map(i => i.id)
})
</script>
