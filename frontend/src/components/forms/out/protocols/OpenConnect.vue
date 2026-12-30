<template>
  <div>
    <FormOptions title="OpenConnect" :data="data" :fields="[
      { key: 'auth_group', label: $t('types.ovpn.authGroup') },
      { key: 'cookie', label: $t('types.ovpn.cookie') },
      { key: 'name', label: $t('types.ovpn.ifName') },
      { key: 'mtu', label: 'MTU' },
      { key: 'udp_timeout', label: $t('types.ovpn.udpTimeout') },
      { key: 'system', label: $t('types.ovpn.system'), flag: true },
      { key: 'no_udp', label: $t('types.ovpn.noUdp'), flag: true },
      { key: 'ipv6_disabled', label: $t('types.ovpn.ipv6Disabled'), flag: true },
      { key: 'allow_insecure_crypto', label: $t('types.ovpn.insecureCrypto'), flag: true },
    ]" />
    <div class="grid2">
      <Field :label="$t('out.addr')">
        <input class="input mono" v-model="data.server" />
      </Field>
      <Field :label="$t('types.ovpn.flavor')">
        <Select v-model="flavor">
          <option v-for="f in flavors" :key="f.value" :value="f.value">{{ f.title }}</option>
        </Select>
      </Field>
    </div>
    <div class="grid2">
      <Field :label="$t('login.username')">
        <input class="input mono" autocomplete="off" v-model="username" />
      </Field>
      <Field :label="$t('login.password')">
        <input class="input mono" type="password" autocomplete="new-password" v-model="password" />
      </Field>
    </div>
    <div class="grid2">
      <Field v-if="'auth_group' in data" :label="$t('types.ovpn.authGroup')">
        <input class="input mono" autocomplete="off" v-model="authGroup" />
      </Field>
      <Field v-if="'cookie' in data" :label="$t('types.ovpn.cookie')">
        <input class="input mono" type="password" autocomplete="new-password" v-model="cookie" />
      </Field>
    </div>
    <div class="grid2">
      <Field v-if="'name' in data" :label="$t('types.ovpn.ifName')">
        <input class="input mono" v-model="name" />
      </Field>
      <Field v-if="'mtu' in data" label="MTU">
        <input class="input mono" type="number" min="0" v-model.number="mtu" />
      </Field>
    </div>
    <Field v-if="'udp_timeout' in data" :label="$t('types.ovpn.udpTimeout')">
      <input class="input mono" v-model="udpTimeout" placeholder="5m" />
    </Field>
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import { computed } from 'vue'
import Field from '@/components/ui/Field.vue'
import Select from '@/components/ui/Select.vue'

const props = defineProps<{ data: any }>()

const flavors = [
  { title: 'Cisco AnyConnect', value: 'anyconnect' },
  { title: 'Palo Alto GlobalProtect', value: 'gp' },
  { title: 'Fortinet', value: 'fortinet' },
  { title: 'F5 BIG-IP', value: 'f5' },
  { title: 'Juniper Pulse', value: 'pulse' },
  { title: 'Junos Network Connect', value: 'nc' },
]

// Optional strings are removed rather than stored empty, so an untouched field
// leaves sing-box on its own default instead of an empty value it rejects.
const str = (key: string) => computed({
  get: () => props.data?.[key] ?? '',
  set: (v: string) => {
    const trimmed = (v ?? '').trim()
    props.data[key] = trimmed || undefined
  },
})

const flavor = computed({
  get: () => props.data.flavor ?? 'anyconnect',
  set: (v: string) => { props.data.flavor = v },
})
const username = str('username')
const password = str('password')
const authGroup = str('auth_group')
const cookie = str('cookie')
const name = str('name')
const udpTimeout = str('udp_timeout')
const mtu = computed({
  get: (): number => props.data?.mtu ?? 0,
  set: (v: number) => { props.data.mtu = v > 0 ? v : undefined },
})
</script>
