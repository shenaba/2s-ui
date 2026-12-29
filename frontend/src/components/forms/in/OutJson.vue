<template>
  <div>
    <SectionLabel style="margin-bottom: 12px;">{{ $t('pages.basics') }}</SectionLabel>
    <div class="grid2">
      <Field v-if="type == inTypes.SOCKS" :label="$t('version')">
        <Select v-model="inData.out_json.version">
          <option v-for="v in ['4', '4a', '5']" :key="v" :value="v">{{ v }}</option>
        </Select>
      </Field>
      <Network v-if="needNetwork" :data="inData.out_json" :mb="15" />
      <UoT v-if="needUot" :data="inData.out_json" :mb="15" />
      <Field v-if="type == inTypes.HTTP" :label="$t('transport.path')">
        <input class="input mono" v-model="inData.out_json.path" />
      </Field>
      <Field v-if="type == inTypes.VMess || type == inTypes.VLESS" :label="$t('types.vless.udpEnc')">
        <Select v-model="packet_encoding">
          <option v-for="e in ['none', 'packetaddr', 'xudp']" :key="e" :value="e">{{ e }}</option>
        </Select>
      </Field>
      <Field v-if="type == inTypes.VMess" :label="$t('types.vmess.security')">
        <Select v-model="inData.out_json.security">
          <option v-for="s in vmessSecurities" :key="s" :value="s">{{ s }}</option>
        </Select>
      </Field>
      <Field v-if="type == inTypes.TUIC" label="UDP Relay Mode">
        <Select v-model="udpRelayMode">
          <option value="">{{ $t('none') }}</option>
          <option v-for="m in ['native', 'quic']" :key="m" :value="m">{{ m }}</option>
        </Select>
      </Field>
    </div>
    <div v-if="type == inTypes.VMess" style="display: flex; gap: 24px; flex-wrap: wrap; margin-bottom: 15px;">
      <SwitchLabel v-model="globalPadding" :label="$t('types.vmess.globalPadding')" />
      <SwitchLabel v-model="authenticatedLength" :label="$t('types.vmess.authLen')" />
    </div>
    <div v-if="type == inTypes.TUIC" style="display: flex; gap: 24px; flex-wrap: wrap; margin-bottom: 15px;">
      <SwitchLabel v-model="udpOverStream" label="UDP Over Stream" />
    </div>
    <template v-if="type == inTypes.Hysteria2">
      <Field :label="$t('types.hy.bbrProfile')">
        <Select v-model="bbrProfile">
          <option value="">{{ $t('ui.none') }}</option>
          <option v-for="profile in bbrProfiles" :key="profile" :value="profile">{{ profile }}</option>
        </Select>
      </Field>
      <div style="margin-bottom: 15px;">
        <SwitchLabel v-model="disableChromeParrot" :label="$t('types.hy.disableChromeParrot')" />
      </div>
    </template>
    <template v-if="type == inTypes.Hysteria || (type == inTypes.Hysteria2 && !inData.realm)">
      <div style="margin-bottom: 15px;">
        <SwitchLabel v-model="portHopping" :label="$t('rule.portRange')" />
      </div>
      <PortHopping v-if="portHopping" :data="inData.out_json" :with-max="type == inTypes.Hysteria2" />
    </template>
    <template v-if="type == inTypes.Shadowsocks">
      <Field label="Plugin">
        <input class="input mono" v-model="plugin" />
      </Field>
      <Field v-if="inData.out_json.plugin" label="Plugin Options">
        <input class="input mono" v-model="pluginOpts" />
      </Field>
    </template>
    <!-- The client's own QUIC transport tuning. These replaced hysteria's
         recv_window_* options, and they are the client's to set: the listener's
         values describe what the server receives, not what this config asks
         for. -->
    <QuicFields v-if="hasQuic" :data="inData.out_json" quic />
    <MHint v-if="snellWithoutClient">{{ $t('types.snell.noClientConfig') }}</MHint>
    <Headers v-if="type == inTypes.HTTP" :data="inData.out_json" />
    <AnyTls v-if="type == inTypes.AnyTls" :data="inData.out_json" direction="out_json" />
    <Mieru v-if="type == inTypes.Mieru" :data="inData.out_json" direction="out_json" />
    <Naive v-if="type == inTypes.Naive" :data="inData.out_json" direction="out_json" />
  </div>
</template>

<script lang="ts" setup>
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import PortHopping from '../out/PortHopping.vue'
import { bbrProfiles, setPortHopping } from '@/types/hysteria2'
import { InTypes } from '@/types/inbounds'
import Field from '@/components/ui/Field.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import MHint from '@/components/ui/MHint.vue'
import Network from '../out/Network.vue'
import UoT from '../out/UoT.vue'
import Headers from '../out/Headers.vue'
import QuicFields from '../out/QuicFields.vue'
import AnyTls from './AnyTls.vue'
import Mieru from './Mieru.vue'
import Naive from './Naive.vue'

const props = defineProps<{ inData: any; type: string }>()

const inTypes = InTypes

// The protocols whose client config carries the shared QUIC options.
const haveQuic = [InTypes.Hysteria, InTypes.Hysteria2, InTypes.TUIC]
const hasQuic = computed((): boolean => haveQuic.includes(props.type))

// snell's outbound speaks versions 4 and 6, its inbound 5 and 6, so a v5
// listener has no client config the panel can generate at all.
const snellWithoutClient = computed(
  (): boolean => props.type == InTypes.Snell && props.inData.version != 6,
)

const vmessSecurities = [
  'auto',
  'none',
  'zero',
  'aes-128-gcm',
  'aes-128-ctr',
  'chacha20-poly1305',
]

const haveNetwork = [
  InTypes.SOCKS,
  InTypes.Shadowsocks,
  InTypes.VMess,
  InTypes.Trojan,
  InTypes.Hysteria,
  InTypes.VLESS,
  InTypes.TUIC,
  InTypes.Hysteria2,
]

const havUoT = [InTypes.SOCKS, InTypes.Shadowsocks]

const needNetwork = computed((): boolean => haveNetwork.includes(props.type))
const needUot = computed((): boolean => havUoT.includes(props.type))

const packet_encoding = computed({
  get: (): string =>
    props.inData.out_json.packet_encoding != undefined ? props.inData.out_json.packet_encoding : 'none',
  set: (v: string) => { props.inData.out_json.packet_encoding = v != 'none' ? v : undefined },
})

const globalPadding = computed({
  get: (): boolean => props.inData.out_json.global_padding ?? false,
  set: (v: boolean) => { props.inData.out_json.global_padding = v },
})

const authenticatedLength = computed({
  get: (): boolean => props.inData.out_json.authenticated_length ?? false,
  set: (v: boolean) => { props.inData.out_json.authenticated_length = v },
})

const udpOverStream = computed({
  get: (): boolean => props.inData.out_json.udp_over_stream ?? false,
  set: (v: boolean) => { props.inData.out_json.udp_over_stream = v },
})

const udpRelayMode = computed({
  get: (): string => props.inData.out_json.udp_relay_mode ?? '',
  set: (v: string) => {
    if (v === '') delete props.inData.out_json.udp_relay_mode
    else props.inData.out_json.udp_relay_mode = v
  },
})

const portHopping = computed({
  get: () => ['server_ports', 'hop_interval', 'hop_interval_max'].some(key => props.inData.out_json[key] != null),
  set: (enabled: boolean) => setPortHopping(props.inData.out_json, enabled),
})
const bbrProfile = computed({
  get: () => props.inData.out_json.bbr_profile ?? '',
  set: (value: string) => {
    if (value) props.inData.out_json.bbr_profile = value
    else delete props.inData.out_json.bbr_profile
  },
})
const disableChromeParrot = computed({
  get: () => props.inData.out_json.disable_chrome_parrot === true,
  set: (value: boolean) => {
    if (value) props.inData.out_json.disable_chrome_parrot = true
    else delete props.inData.out_json.disable_chrome_parrot
  },
})

// These two ride in out_json rather than the inbound itself: sing-box has no
// server-side plugin option, but the client needs `?plugin=` in its ss:// link.
const plugin = computed({
  get: (): string => props.inData.out_json.plugin ?? '',
  set: (v: string) => {
    props.inData.out_json.plugin = v.length > 0 ? v : undefined
    if (!props.inData.out_json.plugin) props.inData.out_json.plugin_opts = undefined
  },
})

const pluginOpts = computed({
  get: (): string => props.inData.out_json.plugin_opts ?? '',
  set: (v: string) => { props.inData.out_json.plugin_opts = v.length > 0 ? v : undefined },
})
</script>
