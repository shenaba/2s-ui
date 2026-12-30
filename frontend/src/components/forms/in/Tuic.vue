<template>
  <div>
    <FormOptions title="TUIC" :data="data" :fields="[
      { key: 'auth_timeout', initial: '3s', label: $t('types.tuic.authTimeout'), when: direction === 'in' },
      { key: 'congestion_control', label: $t('types.tuic.congControl'), initial: 'cubic' },
      { key: 'heartbeat', label: $t('types.tuic.hb') },
      { key: 'zero_rtt_handshake', label: 'Zero-RTT Handshake', flag: true },
    ]" />
    <div class="grid2">
      <Field v-if="'congestion_control' in data" :label="$t('types.tuic.congControl')">
        <Select v-model="data.congestion_control">
          <option v-for="c in congestion_controls" :key="c" :value="c">{{ c }}</option>
        </Select>
      </Field>
      <Field v-if="direction === 'in' && 'auth_timeout' in data" :label="$t('types.tuic.authTimeout') + ' (' + $t('date.s') + ')'">
        <input class="input mono" type="number" min="1" v-model.number="auth_timeout" />
      </Field>
    </div>
    <Field v-if="'heartbeat' in data" :label="$t('types.tuic.hb') + ' (' + $t('date.s') + ')'">
      <input class="input mono" type="number" min="1" v-model.number="heartbeat" />
    </Field>
  </div>
  <QuicFields :data="data" quic />
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import QuicFields from '@/components/forms/out/QuicFields.vue'
import Field from '@/components/ui/Field.vue'

const props = defineProps<{ data: any; direction?: string }>()

const congestion_controls = ['cubic', 'new_reno', 'bbr']

const auth_timeout = computed({
  get: (): any => (props.data.auth_timeout ? parseInt(props.data.auth_timeout.replace('s', '')) : ''),
  set: (v: number) => { props.data.auth_timeout = v ? v + 's' : undefined },
})

const heartbeat = computed({
  get: (): any => (props.data.heartbeat ? parseInt(props.data.heartbeat.replace('s', '')) : ''),
  set: (v: number) => { props.data.heartbeat = v ? v + 's' : undefined },
})
</script>
