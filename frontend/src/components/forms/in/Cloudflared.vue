<template>
  <div>
    <FormOptions title="Cloudflared" :data="data" :fields="[
      { key: 'protocol', initial: 'auto', label: $t('types.cloudflared.protocol') },
      { key: 'ha_connections', label: $t('types.cloudflared.haConnections') },
      { key: 'edge_ip_version', label: $t('types.cloudflared.edgeIpVersion') },
      { key: 'datagram_version', label: $t('types.cloudflared.datagramVersion') },
      { key: 'region', label: $t('types.cloudflared.region') },
      { key: 'grace_period', label: $t('types.cloudflared.gracePeriod') },
      { key: 'post_quantum', label: $t('types.cloudflared.postQuantum'), flag: true },
    ]" />
    <Field :label="$t('types.cloudflared.token')">
      <input class="input mono" style="font-size: 12px;" v-model="data.token" />
    </Field>
    <div class="grid2">
      <Field v-if="'protocol' in data" :label="$t('types.cloudflared.protocol')">
        <Select v-model="protocol">
          <option v-for="p in protocols" :key="p.value" :value="p.value">{{ p.title }}</option>
        </Select>
      </Field>
      <Field v-if="'ha_connections' in data" :label="$t('types.cloudflared.haConnections')">
        <input class="input mono" type="number" min="0" v-model.number="haConnections" />
      </Field>
      <Field v-if="'edge_ip_version' in data" :label="$t('types.cloudflared.edgeIpVersion')">
        <Select v-model="edgeIpVersion">
          <option v-for="e in edgeIpVersions" :key="e.value" :value="e.value">{{ e.title }}</option>
        </Select>
      </Field>
      <Field v-if="'datagram_version' in data" :label="$t('types.cloudflared.datagramVersion')">
        <Select v-model="datagramVersion">
          <option value="">{{ $t('none') }}</option>
          <option v-for="d in datagramVersions" :key="d.value" :value="d.value">{{ d.title }}</option>
        </Select>
      </Field>
      <Field v-if="'region' in data" :label="$t('types.cloudflared.region')">
        <input class="input mono" v-model="region" />
      </Field>
      <Field v-if="'grace_period' in data" :label="$t('types.cloudflared.gracePeriod')">
        <input class="input mono" v-model="gracePeriod" placeholder="30s" />
      </Field>
    </div>
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import Select from '@/components/ui/Select.vue'

const props = defineProps<{ data: any }>()

const protocols = [
  { title: 'Auto', value: 'auto' },
  { title: 'QUIC', value: 'quic' },
  { title: 'HTTP/2', value: 'http2' },
  { title: 'h2mux', value: 'h2mux' },
]
const edgeIpVersions = [
  { title: 'Auto', value: 0 },
  { title: 'IPv4', value: 4 },
  { title: 'IPv6', value: 6 },
]
const datagramVersions = [
  { title: 'v2', value: 'v2' },
  { title: 'v3', value: 'v3' },
]

// Every optional field is dropped rather than stored empty, so an untouched
// form leaves sing-box on its own defaults.
const protocol = computed({
  get: () => props.data.protocol ?? 'auto',
  set: (v: string) => { props.data.protocol = v },
})
const haConnections = computed({
  get: (): number => props.data.ha_connections ?? 0,
  set: (v: number) => { props.data.ha_connections = v > 0 ? v : undefined },
})
const edgeIpVersion = computed({
  get: (): number => props.data.edge_ip_version ?? 0,
  set: (v: number) => { props.data.edge_ip_version = v > 0 ? v : undefined },
})
const datagramVersion = computed({
  get: () => props.data.datagram_version ?? '',
  set: (v: string) => { props.data.datagram_version = v.length > 0 ? v : undefined },
})
const region = computed({
  get: () => props.data.region ?? '',
  set: (v: string) => { props.data.region = v.length > 0 ? v : undefined },
})
const gracePeriod = computed({
  get: () => props.data.grace_period ?? '',
  set: (v: string) => { props.data.grace_period = v.trim().length > 0 ? v.trim() : undefined },
})
</script>
