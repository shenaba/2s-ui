<template>
  <div v-if="options.length || title" class="form-options">
    <SectionLabel v-if="title">{{ title }}</SectionLabel>
    <Pop v-if="options.length" :min-width="200">
      <template #trigger="{ toggle, open }">
        <Btn variant="subtle" sm :aria-expanded="open" @click="toggle">
          {{ $t('optionalFields') }}<span v-if="active && !$slots.default"> ({{ active }})</span>
        </Btn>
      </template>
      <div class="options-list">
        <SwitchLabel
          v-for="field in options"
          :key="field.key"
          class="pop-item"
          :label="field.label"
          :model-value="optionEnabled(data, field)"
          @update:model-value="setOption(data, field, $event)"
        />
        <slot />
      </div>
    </Pop>
  </div>
</template>

<script lang="ts" setup>
import { computed } from 'vue'
import Btn from '@/components/ui/Btn.vue'
import Pop from '@/components/ui/Pop.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import { optionEnabled, setOption, type FormOption } from '@/plugins/formOptions'

const props = defineProps<{ data: Record<string, unknown>; fields: FormOption[]; title?: string }>()
const options = computed(() => props.fields.filter(field => field.when !== false))
const active = computed(() => options.value.filter(field => optionEnabled(props.data, field)).length)
</script>

<style scoped>
.form-options {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.form-options > .pop-wrap { margin-inline-start: auto; }
.options-list {
  display: flex;
  flex-direction: column;
  max-height: min(55vh, 360px);
  overflow-y: auto;
  padding: 4px;
}
</style>
