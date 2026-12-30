<template>
  <FormOptions :data="data" :fields="[
    { key: 'idle_session_check_interval', initial: '30s', label: $t('types.anytls.idleInterval') },
    { key: 'idle_session_timeout', initial: '30s', label: $t('types.anytls.idleTimeout') },
    { key: 'min_idle_session', initial: 0, label: $t('types.anytls.minIdle') },
  ]" />
  <Field :label="$t('types.pw')">
    <input class="input mono" v-model="data.password" />
  </Field>
  <div class="grid2">
    <Field v-if="'idle_session_check_interval' in data" :label="$t('types.anytls.idleInterval') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="0" v-model.number="idleInterval" />
    </Field>
    <Field v-if="'idle_session_timeout' in data" :label="$t('types.anytls.idleTimeout') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="0" v-model.number="idleTimeout" />
    </Field>
    <Field v-if="'min_idle_session' in data" :label="$t('types.anytls.minIdle')">
      <input class="input mono" type="number" min="0" v-model.number="minIdle" />
    </Field>
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'

const props = defineProps<{ data: any }>()

const idleInterval = computed({
  get: () => props.data.idle_session_check_interval?.length > 0 ? parseInt(props.data.idle_session_check_interval.replace('s', '')) : 30,
  set: (v: number) => { props.data.idle_session_check_interval = v && v >= 0 ? `${v}s` : undefined },
})
const idleTimeout = computed({
  get: () => props.data.idle_session_timeout?.length > 0 ? parseInt(props.data.idle_session_timeout.replace('s', '')) : 30,
  set: (v: number) => { props.data.idle_session_timeout = v && v >= 0 ? `${v}s` : undefined },
})
const minIdle = computed({
  get: () => props.data.min_idle_session != undefined ? props.data.min_idle_session : 0,
  set: (v: number) => { props.data.min_idle_session = v > 0 ? v : undefined },
})
</script>
