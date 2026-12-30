<template>
  <FormOptions title="Hysteria" :data="data" :fields="[
    { key: 'obfs', label: $t('types.hy.obfs') },
    { key: 'auth_str', label: $t('types.hy.auth') },
    { key: 'network', label: $t('network') },
  ]">
    <div class="pop-item"><SwitchLabel v-model="optionMPort" :label="$t('rule.portRange')" /></div>
  </FormOptions>
  <div class="grid2" style="margin-bottom: 15px;">
    <Field :label="$t('stats.upload') + ' (' + $t('stats.Mbps') + ')'" :mb="0">
      <input class="input mono" type="number" min="0" v-model.number="upMbps" />
    </Field>
    <Field :label="$t('stats.download') + ' (' + $t('stats.Mbps') + ')'" :mb="0">
      <input class="input mono" type="number" min="0" v-model.number="downMbps" />
    </Field>
    <Field v-if="'obfs' in data" :label="$t('types.hy.obfs')" :mb="0">
      <input class="input mono" v-model="data.obfs" />
    </Field>
    <Field v-if="'auth_str' in data" :label="$t('types.hy.auth')" :mb="0">
      <input class="input mono" v-model="data.auth_str" />
    </Field>
    <Network v-if="'network' in data" :data="data" />
  </div>
  <!-- recv_window_conn / recv_window / disable_mtu_discovery were hysteria's
       own names for the QUIC options every QUIC protocol now shares. sing-box
       1.14 still reads the old ones, but only as a fallback, so the panel
       writes the new names only. -->
  <QuicFields :data="data" quic />
  <PortHopping v-if="optionMPort" :data="data" />
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import { setPortHopping } from '@/types/hysteria2'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import PortHopping from '../PortHopping.vue'
import Network from '../Network.vue'
import QuicFields from '../QuicFields.vue'

const props = defineProps<{ data: any }>()

const optionMPort = computed({
  get: (): boolean => props.data.server_ports != undefined,
  set: (v: boolean) => setPortHopping(props.data, v),
})
const downMbps = computed({
  get: () => props.data.down_mbps ? props.data.down_mbps : 0,
  set: (v: any) => {
    if (v && String(v).length != 0) {
      props.data.down_mbps = v
      props.data.down = '' + v + ' Mbps'
    } else {
      props.data.down_mbps = 0
      props.data.down = '0 Mbps'
    }
  },
})
const upMbps = computed({
  get: () => props.data.up_mbps ? props.data.up_mbps : 0,
  set: (v: number) => { props.data.up_mbps = v > 0 ? v : 0 },
})
</script>
