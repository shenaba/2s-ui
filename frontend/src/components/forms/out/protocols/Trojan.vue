<template>
  <FormOptions :data="data" :fields="[
    { key: 'network', label: $t('network') },
  ]" />
  <div class="grid2" style="margin-bottom: 15px;">
    <Field :label="$t('types.pw')" :mb="0">
      <input class="input mono" v-model="data.password" />
    </Field>
    <Network v-if="'network' in data" :data="data" />
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Field from '@/components/ui/Field.vue'
import Network from '../Network.vue'

defineProps<{ data: any }>()
</script>
