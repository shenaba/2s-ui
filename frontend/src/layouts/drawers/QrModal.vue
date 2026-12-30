<template>
  <Modal :open="visible" title="QR" :width="400" @close="$emit('close')">
    <div id="qrcode-modal" style="padding: 0 20px 18px;">
      <Tabs v-model="tab" :tabs="[['sub', $t('setting.sub')], ['link', $t('client.links')]]" />
      <div v-if="loading" style="padding: 40px 0; text-align: center; color: var(--text-3); font-size: 13px;">
        {{ $t('loading') }}
      </div>
      <template v-else>
        <div v-if="tab === 'sub'" class="qr-list">
          <div class="qr-item" v-for="q in subQrs" :key="q.label">
            <Chip>{{ q.label }}</Chip>
            <QrcodeVue
              :value="q.value"
              :size="size"
              :margin="1"
              :style="{ borderRadius: '1rem', cursor: q.copy ? 'copy' : 'not-allowed' }"
              @click="q.copy && copy(q.value)"
            />
            <div v-if="q.copy" class="qr-uri mono" dir="ltr" :title="$t('copyToClipboard')" @click="copy(q.value)">{{ q.value }}</div>
          </div>
          <template v-if="ovpnDownloads.length">
            <div class="ovpn-head">OpenVPN</div>
            <a
              v-for="n in ovpnDownloads"
              :key="n.node"
              class="ovpn-dl"
              :href="n.url"
              :download="n.node + '.ovpn'"
            >
              <span class="mono">{{ n.node }}</span>
              <span class="ovpn-ext">.ovpn ↓</span>
            </a>
            <div class="ovpn-hint">{{ $t('client.ovpnDownloadHint') }}</div>
          </template>
        </div>
        <div v-else class="qr-list">
          <div class="qr-item" v-for="l in clientLinks" :key="l.uri">
            <Chip>{{ l.remark ?? $t('client.' + l.type) }}</Chip>
            <QrcodeVue :value="l.uri" :size="size" :margin="1" style="border-radius: .5rem; cursor: copy;" @click="copy(l.uri)" />
          </div>
        </div>
      </template>
    </div>
  </Modal>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import QrcodeVue from 'qrcode.vue'
import { useI18n } from 'vue-i18n'
import Data from '@/store/modules/data'
import { useOpenvpnLinks } from '@/plugins/openvpnLinks'
import { copyToClipboard } from '@/plugins/clipboard'
import Modal from '@/components/ui/Modal.vue'
import Tabs from '@/components/ui/Tabs.vue'
import Chip from '@/components/ui/Chip.vue'

const props = defineProps<{
  visible: boolean
  id: number
}>()
defineEmits<{ close: [] }>()

const { t } = useI18n({ useScope: 'global' })

const tab = ref('sub')
const client = ref<any>({})
const { pritunlSub, ovpnDownloads } = useOpenvpnLinks(client)
const loading = ref(false)

const load = async () => {
  loading.value = true
  client.value = await Data().loadClients(props.id)
  loading.value = false
}

// The name is a path segment and may hold anything but nothing at all, so it
// is encoded: a '#', '?' or space in it used to cut the URL short, and every
// QR below -- the plain one, and Happ's and Ghostlane's, which take the URL
// unencoded after their add/ -- fetched another path. The server decodes it back.
const clientSub = computed(() => Data().subURI + encodeURIComponent(client.value.name ?? ''))
const singbox = computed(() => {
  const url = clientSub.value + '?format=json'
  return 'sing-box://import-remote-profile?url=' + encodeURIComponent(url) + '#' + (client.value.name ?? '')
})
// Happ takes the subscription URL as it is, unencoded, after happ://add/.
// ?format=happ is what Happ's own User-Agent gets on the bare URL; naming it
// keeps the import right from a scanner that sends some other one.
const happ = computed(() => 'happ://add/' + clientSub.value + '?format=happ')
// Ghostlane takes the subscription URL the same way, after ghostlane://add/,
// and reads the plain links: the bare URL already serves those to a client
// it does not name (formatForUserAgent), so no format is appended.
const ghostlane = computed(() => 'ghostlane://add/' + clientSub.value)
const subQrs = computed(() => [
  { label: t('setting.sub'), value: clientSub.value, copy: true },
  ...(pritunlSub.value ? [{ label: 'PRITUNL', value: pritunlSub.value, copy: true }] : []),
  { label: t('setting.pageSub'), value: clientSub.value + '?format=page', copy: true },
  { label: t('setting.jsonSub'), value: clientSub.value + '?format=json', copy: true },
  { label: t('setting.clashSub'), value: clientSub.value + '?format=clash', copy: true },
  { label: 'SING-BOX', value: singbox.value, copy: false },
  { label: 'HAPP', value: happ.value, copy: false },
  { label: 'GHOSTLANE', value: ghostlane.value, copy: false },
])
const clientLinks = computed(() => client.value.links ?? [])

const size = computed(() => {
  if (window.innerWidth > 380) return 280
  if (window.innerWidth > 330) return 260
  return 230
})

const copy = (txt: string) => copyToClipboard(txt, 'qrcode-modal')

watch(() => props.visible, (v) => {
  if (v) {
    tab.value = 'sub'
    load()
  }
})
</script>

<style scoped>
.qr-list { display: flex; flex-direction: column; gap: 18px; }
.qr-item { display: flex; flex-direction: column; align-items: center; gap: 9px; }
.qr-uri {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 11.5px;
  color: var(--text-3);
  cursor: copy;
}
.ovpn-head {
  margin-top: 4px;
  font-size: 12px;
  font-weight: 700;
  color: var(--text-3);
  letter-spacing: .04em;
}
.ovpn-dl {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  border: 1px solid var(--line);
  border-radius: 11px;
  text-decoration: none;
  font-weight: 700;
  font-size: 13px;
  color: var(--text-1);
  transition: all .15s var(--ease);
}
.ovpn-dl:hover { background: var(--brand-soft); border-color: color-mix(in srgb, var(--brand) 30%, transparent); }
.ovpn-ext { color: var(--brand); font-size: 12px; font-weight: 600; }
.ovpn-hint { font-size: 11.5px; color: var(--text-3); text-align: center; }
</style>
