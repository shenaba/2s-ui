<template>
  <FormOptions :data="data" :fields="[
    { key: 'alter_id', initial: 0, label: 'Alter ID' },
    { key: 'network', label: $t('network') },
    { key: 'packet_encoding', label: $t('types.vless.udpEnc') },
    { key: 'global_padding', label: $t('types.vmess.globalPadding'), flag: true },
    { key: 'authenticated_length', label: $t('types.vmess.authLen'), flag: true },
  ]" />
  <Field :label="$t('ui.uuid')">
    <KeyInput v-model="data.uuid" @regenerate="data.uuid = RandomUtil.randomUUID()" />
  </Field>
  <div class="grid2" style="margin-bottom: 15px;">
    <Field v-if="'alter_id' in data" label="Alter ID" :mb="0">
      <input class="input mono" type="number" min="0" v-model.number="data.alter_id" />
    </Field>
    <Field :label="$t('types.vmess.security')" :mb="0">
      <Select v-model="data.security">
        <option v-for="s in securities" :key="s" :value="s">{{ s }}</option>
      </Select>
    </Field>
    <Field v-if="'packet_encoding' in data" :label="$t('types.vless.udpEnc')" :mb="0">
      <Select v-model="packetEncoding">
        <option value="none">none</option>
        <option value="packetaddr">packetaddr</option>
        <option value="xudp">xudp</option>
      </Select>
    </Field>
    <Network v-if="'network' in data" :data="data" />
  </div>
</template>

<script lang="ts" setup>
import FormOptions from '@/components/forms/FormOptions.vue'
import Select from '@/components/ui/Select.vue'
import { computed } from 'vue'
import RandomUtil from '@/plugins/randomUtil'
import Field from '@/components/ui/Field.vue'
import KeyInput from '@/components/ui/KeyInput.vue'
import Network from '../Network.vue'

const props = defineProps<{ data: any }>()

const securities = ['auto', 'none', 'zero', 'aes-128-gcm', 'aes-128-ctr', 'chacha20-poly1305']

const packetEncoding = computed({
  get: () => props.data.packet_encoding != undefined ? props.data.packet_encoding : 'none',
  set: (v: string) => { props.data.packet_encoding = v != 'none' ? v : undefined },
})
</script>
