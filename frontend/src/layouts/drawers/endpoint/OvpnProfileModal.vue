<template>
  <Modal :open="visible" :title="$t('types.ovpn.exportTitle')" :width="430" @close="$emit('close')">
    <div class="ovpn-profile">
      <p class="profile-hint">{{ $t('types.ovpn.exportSecret') }}</p>
      <Field :label="$t('login.username')">
        <Select v-model="username" :disabled="loading">
          <option value="">{{ $t('types.ovpn.selectUser') }}</option>
          <option v-for="(name, i) in users" :key="i" :value="name">{{ name }}</option>
        </Select>
      </Field>
      <Btn sm :loading="loading" :disabled="loading || !username" @click="generate">
        {{ $t('types.ovpn.generateProfile') }}
      </Btn>
      <template v-if="profile">
        <p v-for="item in profile.missing" :key="item" class="profile-hint" role="status">
          {{ $t('types.ovpn.exportMissing.' + item) }}
        </p>
        <QrcodeVue
          v-if="showQR"
          :value="profile.text"
          :size="250"
          :margin="4"
          level="L"
          class="profile-qr"
        />
        <p v-else-if="!profile.missing?.length" class="profile-hint">
          {{ $t('types.ovpn.qrTooLong') }}
        </p>
        <Btn sm variant="primary" @click="download">
          <Ico name="download" :size="15" /> {{ $t('ui.download') }} .ovpn
        </Btn>
      </template>
    </div>
  </Modal>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import QrcodeVue from 'qrcode.vue'
import HttpUtils from '@/plugins/httputil'
import Btn from '@/components/ui/Btn.vue'
import Field from '@/components/ui/Field.vue'
import Ico from '@/components/ui/Ico.vue'
import Modal from '@/components/ui/Modal.vue'
import Select from '@/components/ui/Select.vue'

type Profile = { text: string; missing?: string[] }
const props = defineProps<{ visible: boolean; endpointId: number; endpointTag: string; users: string[] }>()
defineEmits<{ close: [] }>()

const username = ref('')
const profile = ref<Profile>()
const loading = ref(false)
let revision = 0
const showQR = computed(() => {
  const result = profile.value
  // Version 40-L, byte-mode limit. A longer profile is still downloadable.
  return !!result && !result.missing?.length && new TextEncoder().encode(result.text).length <= 2953
})

watch(() => [props.visible, props.endpointId], () => {
  username.value = ''
  clearProfile()
}, { flush: 'sync' })
watch(username, clearProfile, { flush: 'sync' })

function clearProfile() {
  revision++
  profile.value = undefined
  loading.value = false
}

async function generate() {
  if (!props.visible || !username.value || loading.value) return
  const rev = ++revision
  profile.value = undefined
  loading.value = true
  const result = await HttpUtils.post('api/exportOpenVPNProfile', { id: props.endpointId, username: username.value })
  // An old response must not restore another user's credential-bearing profile.
  if (revision !== rev || !props.visible) return
  loading.value = false
  if (result.success && typeof result.obj?.text === 'string') profile.value = result.obj
}

function download() {
  if (!props.visible || !profile.value) return
  const safeName = (value: string) => value.replace(/[^a-zA-Z0-9_.-]/g, '_').slice(0, 48).replace(/^\.+/, '') || 'openvpn'
  const href = URL.createObjectURL(new Blob([profile.value.text], { type: 'application/x-openvpn-profile' }))
  const link = document.createElement('a')
  link.href = href
  link.download = safeName(props.endpointTag) + '_' + safeName(username.value) + '.ovpn'
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(href), 1000)
}
</script>

<style scoped>
.ovpn-profile { padding: 18px 20px; display: flex; flex-direction: column; gap: 12px; }
.profile-hint { color: var(--muted); font-size: 13px; margin: 0; }
.profile-qr { align-self: center; max-width: 100%; height: auto; }
</style>
