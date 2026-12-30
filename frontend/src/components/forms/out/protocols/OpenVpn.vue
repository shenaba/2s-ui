<template>
  <div>
    <FormOptions :title="isServer ? 'OpenVPN Server' : 'OpenVPN Client'" :data="data" :fields="[
      { key: 'name', label: $t('types.ovpn.ifName') },
      { key: 'mtu', label: 'MTU' },
      { key: 'system', label: $t('types.ovpn.system'), flag: true },
      { key: 'max_clients', label: $t('types.ovpn.maxClients'), when: isServer },
      { key: 'duplicate_cn', label: $t('types.ovpn.duplicateCn'), flag: true, when: isServer },
      { key: 'key_direction', label: $t('types.ovpn.keyDirection'), when: mode === 'static_key' },
    ]" />

    <div class="grid2">
      <Field :label="$t('types.ovpn.mode')">
        <Select v-model="mode">
          <option v-for="m in modes" :key="m.value" :value="m.value" :disabled="isServer && m.value === 'static_key' && vpnUsers.length > 0">{{ m.title }}</option>
        </Select>
      </Field>
      <Field :label="$t('network')">
        <Select v-model="network">
          <option v-for="n in networks" :key="n.value" :value="n.value">{{ n.title }}</option>
        </Select>
      </Field>
    </div>

    <div v-if="!isServer" class="grid2">
      <Field :label="$t('out.addr')">
        <input class="input mono" v-model="data.server" />
      </Field>
      <Field :label="$t('out.port')">
        <input class="input mono" type="number" min="1" max="65535" v-model.number="data.server_port" />
      </Field>
    </div>

    <!-- In tls mode the server pushes the addresses; in static_key mode there is
         nobody to push them, so they have to be configured. -->
    <Field
      v-if="isServer || mode === 'static_key'"
      :label="$t('types.ovpn.address') + ' ' + $t('commaSeparated')"
    >
      <input class="input mono" v-model="addresses" />
    </Field>

    <div v-if="!isServer" class="grid2">
      <Field :label="$t('login.username')">
        <input class="input mono" autocomplete="off" v-model="username" />
      </Field>
      <Field :label="$t('login.password')">
        <input class="input mono" type="password" autocomplete="new-password" v-model="password" />
      </Field>
    </div>

    <div v-if="isServer" class="grid2">
      <Field v-if="'max_clients' in data" :label="$t('types.ovpn.maxClients')">
        <input class="input mono" type="number" min="0" v-model.number="maxClients" />
      </Field>
    </div>

    <div class="grid2">
      <Field :label="$t('types.ovpn.cipher')">
        <input class="input mono" v-model="cipher" placeholder="AES-256-GCM" />
      </Field>
      <Field :label="$t('types.ovpn.auth')">
        <input class="input mono" v-model="auth" placeholder="SHA256" />
      </Field>
    </div>

    <!-- tls mode negotiates the data cipher out of data_ciphers; static_key
         has no session to negotiate in, and sing-box refuses both there. -->
    <template v-if="mode !== 'static_key'">
      <Field :label="$t('types.ovpn.dataCiphers')" :hint="$t('types.ovpn.dataCiphersHint')">
        <ChipSelect v-model="dataCiphers" :options="DATA_CIPHERS" placeholder="AES-256-GCM, AES-128-GCM, CHACHA20-POLY1305" />
      </Field>
      <Field :label="$t('types.ovpn.fallbackCipher')" :hint="$t('types.ovpn.fallbackCipherHint')">
        <Select v-model="fallbackCipher">
          <option value="">{{ $t('none') }}</option>
          <option v-for="c in DATA_CIPHERS" :key="c.value" :value="c.value">{{ c.title }}</option>
        </Select>
      </Field>
    </template>

    <div v-if="mode === 'static_key'">
      <div style="display: flex; align-items: center; gap: 10px; margin-bottom: 12px;">
        <Segmented
          v-model="useKeyPath"
          :options="[[0, $t('tls.usePath')], [1, $t('tls.useText')]]"
          @update:model-value="switchKeyMode"
        />
        <div style="flex: 1;" />
        <Btn variant="subtle" sm :loading="generating" :title="$t('actions.generate')" @click="genStaticKey">
          <Ico name="key" :size="14" /> {{ $t('actions.generate') }}
        </Btn>
      </div>

      <div class="grid2">
        <Field v-if="useKeyPath == 0" :label="$t('types.ovpn.staticKeyPath')">
          <input class="input mono" v-model="staticKeyPath" />
        </Field>
        <Field v-else :label="$t('types.ovpn.staticKey')">
          <textarea class="input mono" rows="4" spellcheck="false" v-model="staticKeyText"></textarea>
        </Field>
        <Field v-if="'key_direction' in data" :label="$t('types.ovpn.keyDirection')">
          <Select v-model="keyDirection">
            <option value="">{{ $t('none') }}</option>
            <option v-for="k in keyDirections" :key="k.value" :value="k.value">{{ k.title }}</option>
          </Select>
        </Field>
      </div>
    </div>

    <template v-if="isServer && mode !== 'static_key'">
      <SectionLabel>{{ $t('types.ovpn.profileUsers') }}</SectionLabel>
      <div v-for="(user, index) in vpnUsers" :key="index" class="grid2">
        <Field :label="$t('login.username')">
          <input class="input mono" autocomplete="off" v-model="user.username" />
        </Field>
        <Field :label="$t('login.password')">
          <div class="ovpn-user-password">
            <input class="input mono" type="password" autocomplete="new-password" v-model="user.password" />
            <Btn variant="subtle" sm :title="$t('actions.generate')" @click="user.password = RandomUtil.randomSeq(24)">
              <Ico name="key" :size="14" />
            </Btn>
            <Btn variant="subtle" sm :title="$t('actions.del')" @click="removeUser(index)">
              <Ico name="trash" :size="14" />
            </Btn>
          </div>
        </Field>
      </div>
      <Btn variant="subtle" sm @click="addUser">
        <Ico name="plus" :size="14" /> {{ $t('actions.add') }}
      </Btn>

      <SectionLabel style="margin-top: 14px;">{{ $t('types.ovpn.exportSettings') }}</SectionLabel>
      <p class="ovpn-export-hint">{{ $t('types.ovpn.exportSettingsHint') }}</p>
      <div class="grid2">
        <Field :label="$t('types.ovpn.exportHost')">
          <input class="input mono" v-model="exportHost" />
        </Field>
        <Field :label="$t('types.ovpn.exportPort')">
          <input class="input mono" type="number" min="1" max="65535" v-model.number="exportPort" />
        </Field>
        <Field :label="$t('types.ovpn.exportFingerprint')">
          <input class="input mono" spellcheck="false" v-model="exportFingerprint" />
        </Field>
        <Field :label="$t('types.ovpn.exportDNS')">
          <input class="input mono" v-model="exportDNS" />
        </Field>
      </div>
      <SwitchLabel v-model="exportGateway" :label="$t('types.ovpn.exportGateway')" />
    </template>

    <div class="grid2">
      <Field v-if="'name' in data" :label="$t('types.ovpn.ifName')">
        <input class="input mono" v-model="name" />
      </Field>
      <Field v-if="'mtu' in data" label="MTU">
        <input class="input mono" type="number" min="0" v-model.number="mtu" />
      </Field>
    </div>
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import { computed, ref } from 'vue'
import { push } from 'notivue'
import { i18n } from '@/locales'
import HttpUtils from '@/plugins/httputil'
import RandomUtil from '@/plugins/randomUtil'
import Btn from '@/components/ui/Btn.vue'
import ChipSelect from '@/components/ui/ChipSelect.vue'
import Field from '@/components/ui/Field.vue'
import Ico from '@/components/ui/Ico.vue'
import Segmented from '@/components/ui/Segmented.vue'
import Select from '@/components/ui/Select.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'

const props = defineProps<{ data: any }>()

const modes = [
  { title: 'TLS', value: 'tls' },
  { title: 'Static Key', value: 'static_key' },
]
const keyDirections = [
  { title: 'Server', value: 'server' },
  { title: 'Client', value: 'client' },
]

const isServer = computed((): boolean => props.data.type === 'openvpn-server')

type OpenVPNUser = { username: string; password: string }
const vpnUsers = computed((): OpenVPNUser[] => Array.isArray(props.data.users) ? props.data.users : [])
const addUser = () => {
  props.data.users = [...vpnUsers.value, { username: '', password: RandomUtil.randomSeq(24) }]
}
const removeUser = (index: number) => {
  props.data.users = vpnUsers.value.filter((_, i) => i !== index)
  if (props.data.users.length === 0) delete props.data.users
}

const setExportOption = (key: string, value: string | number | boolean | undefined) => {
  if (value === undefined || value === '') {
    if (props.data.ext) delete props.data.ext[key]
  } else {
    props.data.ext ??= {}
    props.data.ext[key] = value
  }
}
const exportText = (key: string) => computed({
  get: (): string => props.data.ext?.[key] ?? '',
  set: (value: string) => setExportOption(key, value.trim()),
})
const exportHost = exportText('server')
const exportDNS = exportText('dns')
const exportFingerprint = exportText('openvpn_server_fingerprint')
const exportPort = computed({
  get: (): number | string => props.data.ext?.openvpn_export_port ?? '',
  set: (value: number | string) => {
    setExportOption('openvpn_export_port', typeof value === 'number' && Number.isInteger(value) && value > 0 && value <= 65535 ? value : undefined)
  },
})
const exportGateway = computed({
  get: (): boolean => !!props.data.ext?.redirect_gateway,
  set: (value: boolean) => setExportOption('redirect_gateway', value || undefined),
})

// The server accepts tcp/udp only; the client also takes the v4/v6 forms.
const networks = computed(() => {
  const base = [
    { title: 'UDP', value: 'udp' },
    { title: 'TCP', value: 'tcp' },
  ]
  if (isServer.value) return base
  return base.concat([
    { title: 'UDPv4', value: 'udp4' },
    { title: 'UDPv6', value: 'udp6' },
    { title: 'TCPv4', value: 'tcp4' },
    { title: 'TCPv6', value: 'tcp6' },
  ])
})

const mode = computed({
  get: (): string => props.data.mode,
  // static_key mode requires a cipher, and it must be a CBC one: GCM relies on
  // the TLS key exchange for IV uniqueness, so sing-box rejects it here.
  set: (v: string) => {
    props.data.mode = v
    if (v === 'static_key') {
      if (!props.data.cipher || props.data.cipher.includes('GCM')) {
        props.data.cipher = 'AES-256-CBC'
      }
      delete props.data.data_ciphers
      delete props.data.data_ciphers_fallback
    } else {
      delete props.data.key_direction
      delete props.data.static_key
      delete props.data.static_key_path
    }
  },
})

// The canonical names sing-openvpn accepts, AEAD first. The legacy CBC ones are
// there for old servers, which is also what the fallback is for.
const DATA_CIPHERS = [
  'AES-256-GCM', 'AES-128-GCM', 'CHACHA20-POLY1305', 'AES-192-GCM',
  'AES-256-CBC', 'AES-192-CBC', 'AES-128-CBC',
  'CAMELLIA-256-CBC', 'CAMELLIA-128-CBC', 'ARIA-256-CBC', 'ARIA-128-CBC',
  'SM4-CBC', 'SEED-CBC', 'BF-CBC', 'DES-EDE3-CBC',
].map((c) => ({ title: c, value: c }))

// Order is preference: the chips keep the order they were picked in.
const dataCiphers = computed({
  get: (): string[] => props.data?.data_ciphers ?? [],
  set: (v: string[]) => {
    if (v.length > 0) props.data.data_ciphers = v
    else delete props.data.data_ciphers
  },
})

const str = (key: string) => computed({
  get: () => props.data?.[key] ?? '',
  set: (v: string) => {
    const trimmed = (v ?? '').trim()
    props.data[key] = trimmed || undefined
  },
})

const network = computed({
  get: () => props.data.network ?? 'udp',
  set: (v: string) => { props.data.network = v },
})
const addresses = computed({
  get: () => props.data.address?.join(',') ?? '',
  set: (v: string) => {
    if (v.endsWith(',')) return
    props.data.address = v.length > 0 ? v.split(',') : undefined
  },
})
const username = str('username')
const password = str('password')
const cipher = str('cipher')
const auth = str('auth')
const fallbackCipher = str('data_ciphers_fallback')
const staticKeyPath = str('static_key_path')

// static_key and static_key_path are alternatives, so the two are switched
// between rather than shown together -- the same shape the ECH key uses.
const useKeyPath = ref<string | number>(props.data?.static_key ? 1 : 0)
const generating = ref(false)

const switchKeyMode = (v: string | number) => {
  if (v == 0) delete props.data.static_key
  else delete props.data.static_key_path
}

// sing-box takes the key as the file's lines; the textarea is those joined.
const staticKeyText = computed({
  get: (): string => (props.data?.static_key ? props.data.static_key.join('\n') : ''),
  set: (v: string) => {
    if (v.length > 0) props.data.static_key = v.split('\n')
    else delete props.data.static_key
  },
})

// What `openvpn --genkey secret` writes. Both ends of the tunnel have to
// carry the same one, so this fills in the text and leaves the path alone.
const genStaticKey = async () => {
  generating.value = true
  const msg = await HttpUtils.get('api/keypairs', { k: 'openvpn' })
  generating.value = false
  if (!msg.success || !Array.isArray(msg.obj) || msg.obj.length === 0) return
  props.data.static_key = msg.obj
  delete props.data.static_key_path
  useKeyPath.value = 1
  push.success({ message: i18n.global.t('types.ovpn.staticKeyGenerated') })
}
const keyDirection = str('key_direction')
const name = str('name')
const mtu = computed({
  get: (): number => props.data?.mtu ?? 0,
  set: (v: number) => { props.data.mtu = v > 0 ? v : undefined },
})
const maxClients = computed({
  get: (): number => props.data?.max_clients ?? 0,
  set: (v: number) => { props.data.max_clients = v > 0 ? v : undefined },
})
</script>

<style scoped>
.ovpn-user-password { display: flex; align-items: center; gap: 4px; }
.ovpn-user-password input { min-width: 0; flex: 1; }
.ovpn-export-hint { color: var(--muted); font-size: 13px; margin: 6px 0 12px; }
</style>
