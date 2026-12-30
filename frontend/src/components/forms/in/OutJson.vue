<template>
  <div v-if="inData.out_json">
    <FormOptions :title="$t('pages.basics')" :data="inData.out_json" :fields="[
      { key: 'network', label: $t('network'), when: needNetwork },
      { key: 'udp_over_tcp', label: 'UDP over TCP', initial: () => ({ enabled: true, version: 2 }), when: needUot },
      { key: 'path', label: $t('transport.path'), when: type === inTypes.HTTP },
      { key: 'packet_encoding', label: $t('types.vless.udpEnc'), when: type === inTypes.VMess || type === inTypes.VLESS },
      { key: 'security', label: $t('types.vmess.security'), initial: 'auto', when: type === inTypes.VMess },
      { key: 'global_padding', label: $t('types.vmess.globalPadding'), flag: true, when: type === inTypes.VMess },
      { key: 'authenticated_length', label: $t('types.vmess.authLen'), flag: true, when: type === inTypes.VMess },
      { key: 'udp_relay_mode', label: 'UDP Relay Mode', when: type === inTypes.TUIC },
      { key: 'udp_over_stream', label: 'UDP Over Stream', flag: true, when: type === inTypes.TUIC },
      { key: 'bbr_profile', label: $t('types.hy.bbrProfile'), when: type === inTypes.Hysteria2 },
      { key: 'disable_chrome_parrot', label: $t('types.hy.disableChromeParrot'), flag: true, when: type === inTypes.Hysteria2 },
      { key: 'plugin', label: 'Plugin', clear: ['plugin_opts'], when: type === inTypes.Shadowsocks },
    ]" />
    <div class="grid2">
      <Field v-if="type == inTypes.SOCKS" :label="$t('version')">
        <Select v-model="inData.out_json.version">
          <option v-for="v in ['4', '4a', '5']" :key="v" :value="v">{{ v }}</option>
        </Select>
      </Field>
      <Network v-if="needNetwork && 'network' in inData.out_json" :data="inData.out_json" :mb="15" />
      <UoT v-if="needUot && 'udp_over_tcp' in inData.out_json" :data="inData.out_json" :mb="15" />
      <Field v-if="type == inTypes.HTTP && 'path' in inData.out_json" :label="$t('transport.path')">
        <input class="input mono" v-model="inData.out_json.path" />
      </Field>
      <Field v-if="(type == inTypes.VMess || type == inTypes.VLESS) && 'packet_encoding' in inData.out_json" :label="$t('types.vless.udpEnc')">
        <Select v-model="packet_encoding">
          <option v-for="e in ['none', 'packetaddr', 'xudp']" :key="e" :value="e">{{ e }}</option>
        </Select>
      </Field>
      <Field v-if="type == inTypes.VMess && 'security' in inData.out_json" :label="$t('types.vmess.security')">
        <Select v-model="inData.out_json.security">
          <option v-for="s in vmessSecurities" :key="s" :value="s">{{ s }}</option>
        </Select>
      </Field>
      <Field v-if="type == inTypes.TUIC && 'udp_relay_mode' in inData.out_json" label="UDP Relay Mode">
        <Select v-model="udpRelayMode">
          <option value="">{{ $t('none') }}</option>
          <option v-for="m in ['native', 'quic']" :key="m" :value="m">{{ m }}</option>
        </Select>
      </Field>
    </div>
    <template v-if="type == inTypes.Hysteria2">
      <Field v-if="'bbr_profile' in inData.out_json" :label="$t('types.hy.bbrProfile')">
        <Select v-model="bbrProfile">
          <option value="">{{ $t('ui.none') }}</option>
          <option v-for="profile in bbrProfiles" :key="profile" :value="profile">{{ profile }}</option>
        </Select>
      </Field>
    </template>
    <template v-if="type == inTypes.Hysteria || (type == inTypes.Hysteria2 && !inData.realm)">
      <div style="margin-bottom: 15px;">
        <SwitchLabel v-model="portHopping" :label="$t('rule.portRange')" />
      </div>
      <PortHopping v-if="portHopping" :data="inData.out_json" :with-max="type == inTypes.Hysteria2" />
    </template>
    <template v-if="type == inTypes.Shadowsocks && 'plugin' in inData.out_json">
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
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import PortHopping from '../out/PortHopping.vue'
import { bbrProfiles, setPortHopping } from '@/types/hysteria2'
import { InTypes } from '@/types/inbounds'
import Field from '@/components/ui/Field.vue'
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

const udpRelayMode = computed({
  get: (): string => props.inData.out_json.udp_relay_mode ?? '',
  set: (v: string) => {
    props.inData.out_json.udp_relay_mode = v || undefined
  },
})

const portHopping = computed({
  get: () => ['server_ports', 'hop_interval', 'hop_interval_max'].some(key => props.inData.out_json[key] != null),
  set: (enabled: boolean) => setPortHopping(props.inData.out_json, enabled),
})
const bbrProfile = computed({
  get: () => props.inData.out_json.bbr_profile ?? '',
  set: (value: string) => {
    props.inData.out_json.bbr_profile = value || undefined
  },
})

// These two ride in out_json rather than the inbound itself: sing-box has no
// server-side plugin option, but the client needs `?plugin=` in its ss:// link.
const plugin = computed({
  get: (): string => props.inData.out_json.plugin ?? '',
  set: (v: string) => {
    props.inData.out_json.plugin = v.length > 0 ? v : undefined
    if (!props.inData.out_json.plugin) delete props.inData.out_json.plugin_opts
  },
})

const pluginOpts = computed({
  get: (): string => props.inData.out_json.plugin_opts ?? '',
  set: (v: string) => { props.inData.out_json.plugin_opts = v.length > 0 ? v : undefined },
})
</script>
