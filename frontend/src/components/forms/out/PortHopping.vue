<template>
  <Field :label="$t('rule.portRange') + ' ' + $t('commaSeparated')">
    <input class="input mono" dir="ltr" v-model="ranges" />
  </Field>
  <div :class="{ grid2: withMax }">
    <Field :label="$t('types.hy.hopInterval') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="0" step="any" v-model.number="interval" />
    </Field>
    <Field v-if="withMax" :label="$t('types.hy.hopIntervalMax') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="0" step="any" v-model.number="maximum" />
    </Field>
  </div>
  <MHint v-if="error" role="alert" style="margin-bottom: 12px;">{{ $t(error) }}</MHint>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import MHint from '@/components/ui/MHint.vue'
import { checkHopInterval, durationSeconds, type HopOptions } from '@/types/hysteria2'

const props = defineProps<{ data: HopOptions; withMax?: boolean }>()
const error = computed(() => checkHopInterval(props.data))
const ranges = computed({
  get: () => [props.data.server_ports ?? []].flat().join(','),
  set: (value: string) => { props.data.server_ports = value ? value.split(',') : [] },
})

const seconds = (key: 'hop_interval' | 'hop_interval_max') => computed({
  get: () => durationSeconds(props.data[key]) || 0,
  set: (value: number) => {
    if (value > 0) props.data[key] = value + 's'
    else delete props.data[key]
  },
})
const interval = seconds('hop_interval')
const maximum = seconds('hop_interval_max')
</script>
