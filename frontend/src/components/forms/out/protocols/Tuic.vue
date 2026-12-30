<template>
  <FormOptions :data="data" :fields="[
    { key: 'network', label: $t('network') },
    { key: 'udp_relay_mode', label: 'UDP Relay Mode' },
    { key: 'congestion_control', label: $t('types.tuic.congControl'), initial: 'cubic' },
    { key: 'heartbeat', label: $t('types.tuic.hb') },
    { key: 'udp_over_stream', label: 'UDP Over Stream', flag: true },
    { key: 'zero_rtt_handshake', label: 'Zero-RTT Handshake', flag: true },
  ]" />
  <Field :label="$t('ui.uuid')">
    <KeyInput v-model="data.uuid" @regenerate="data.uuid = RandomUtil.randomUUID()" />
  </Field>
  <div class="grid2" style="margin-bottom: 15px;">
    <Field :label="$t('types.pw')" :mb="0">
      <input class="input mono" type="password" v-model="data.password" />
    </Field>
    <Network v-if="'network' in data" :data="data" />
    <Field v-if="'udp_relay_mode' in data" label="UDP Relay Mode" :mb="0">
      <Select v-model="udpRelayMode">
        <option value="">{{ $t('none') }}</option>
        <option value="native">native</option>
        <option value="quic">quic</option>
      </Select>
    </Field>
    <Field v-if="'congestion_control' in data" :label="$t('types.tuic.congControl')" :mb="0">
      <Select v-model="data.congestion_control">
        <option v-for="c in congestionControls" :key="c" :value="c">{{ c }}</option>
      </Select>
    </Field>
    <Field v-if="'heartbeat' in data" :label="$t('types.tuic.hb') + ' (' + $t('date.s') + ')'" :mb="0">
      <input class="input mono" type="number" min="1" v-model.number="heartbeat" />
    </Field>
  </div>
  <QuicFields :data="data" quic />
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import QuicFields from '../QuicFields.vue'
import RandomUtil from '@/plugins/randomUtil'
import Field from '@/components/ui/Field.vue'
import KeyInput from '@/components/ui/KeyInput.vue'
import Network from '../Network.vue'

const props = defineProps<{ data: any }>()

const congestionControls = ['cubic', 'new_reno', 'bbr']

const udpRelayMode = computed({
  get: () => props.data.udp_relay_mode ?? '',
  set: (v: string) => {
    props.data.udp_relay_mode = v || undefined
  },
})
const heartbeat = computed({
  get: () => props.data.heartbeat ? parseInt(props.data.heartbeat.replace('s', '')) : '',
  set: (v: number) => { props.data.heartbeat = v ? v + 's' : undefined },
})
</script>
