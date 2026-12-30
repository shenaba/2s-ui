<template>
  <div>
    <FormOptions :title="direction === 'in' ? 'Naive' : undefined" :data="data" :fields="[
      { key: 'network', label: $t('network'), when: direction === 'in' },
      { key: 'quic_congestion_control', label: $t('types.naive.quicCongestion'), when: direction === 'in' },
      { key: 'insecure_concurrency', label: $t('types.naive.insecureConcurrency'), initial: 0, when: direction === 'out_json' },
    ]">
      <SwitchLabel v-if="direction === 'out_json'" class="pop-item" v-model="udpOverTcp" :label="$t('types.naive.udpOverTcp')" />
    </FormOptions>
    <!-- Inbound -->
    <template v-if="direction === 'in'">
      <div class="grid2">
        <Network v-if="'network' in data" :data="data" :mb="15" />
        <Field v-if="'quic_congestion_control' in data" :label="$t('types.naive.quicCongestion')">
          <Select v-model="quicCongestion">
            <option value="">{{ $t('none') }}</option>
            <option v-for="c in inbCngs" :key="c.value" :value="c.value">{{ c.title }}</option>
          </Select>
        </Field>
      </div>
    </template>
    <!-- Client side (out_json) -->
    <template v-if="direction === 'out_json'">
      <Field v-if="'insecure_concurrency' in data" :label="$t('types.naive.insecureConcurrency')">
        <input class="input mono" type="number" min="0" v-model.number="insecure_concurrency" />
      </Field>
      <Headers :data="extra_headers" />
    </template>
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import Network from '../out/Network.vue'
import Headers from '../out/Headers.vue'

const props = defineProps<{ data: any; direction?: string }>()

const inbCngs = [
  { title: 'BBR', value: 'bbr' },
  { title: 'BBR Standard', value: 'bbr_standard' },
  { title: 'BBRv2', value: 'bbr2' },
  { title: 'BBRv2 variant', value: 'bbr2_variant' },
  { title: 'Cubic', value: 'cubic' },
  { title: 'New Reno', value: 'reno' },
]

const quicCongestion = computed({
  get: (): string => props.data.quic_congestion_control ?? '',
  set: (v: string) => {
    props.data.quic_congestion_control = v || undefined
  },
})

const udpOverTcp = computed({
  get: (): boolean => {
    const d = props.data
    return d?.udp_over_tcp === true || (d?.udp_over_tcp && (d.udp_over_tcp as any)?.enabled)
  },
  set: (v: boolean) => {
    if (v) {
      props.data.udp_over_tcp = { enabled: true }
    } else {
      delete props.data.udp_over_tcp
    }
  },
})

const insecure_concurrency = computed({
  get: (): number => props.data?.insecure_concurrency ?? 0,
  set: (v: number) => {
    props.data.insecure_concurrency = v > 0 ? v : undefined
  },
})

const extra_headers = computed((): any => {
  const d = props.data
  return new Proxy({}, {
    get(_, prop) {
      if (prop === 'headers') return d?.extra_headers ?? {}
      return undefined
    },
    set(_, prop, value) {
      if (prop === 'headers') {
        d.extra_headers = value
        return true
      }
      return false
    },
  })
})
</script>
