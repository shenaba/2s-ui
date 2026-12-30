<template>
  <FormOptions :data="data" :fields="[
    { key: 'network', label: $t('network') },
    { key: 'udp_over_tcp', initial: () => ({ enabled: true, version: 2 }), label: 'UDP over TCP' },
  ]" />
  <div class="grid2" style="margin-bottom: 15px;">
    <Field :label="$t('types.un')" :mb="0">
      <input class="input mono" v-model="username" />
    </Field>
    <Field :label="$t('types.pw')" :mb="0">
      <input class="input mono" type="password" v-model="password" />
    </Field>
    <Field :label="$t('version')" :mb="0">
      <Select v-model="data.version">
        <option value="4">4</option>
        <option value="4a">4a</option>
        <option value="5">5</option>
      </Select>
    </Field>
    <Network v-if="'network' in data" :data="data" />
    <UoT v-if="'udp_over_tcp' in data" :data="data" />
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import Network from '../Network.vue'
import UoT from '../UoT.vue'

const props = defineProps<{ data: any }>()

const username = computed({
  get: (): string => props.data.username?.length > 0 ? props.data.username : '',
  set: (v: string) => { props.data.username = v.length > 0 ? v : undefined },
})
const password = computed({
  get: (): string => props.data.password?.length > 0 ? props.data.password : '',
  set: (v: string) => { props.data.password = v.length > 0 ? v : undefined },
})
</script>
