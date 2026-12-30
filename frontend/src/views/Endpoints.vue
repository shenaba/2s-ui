<template>
  <EndpointDrawer
    :visible="drawer.visible"
    :id="drawer.id"
    :data="drawer.data"
    :tags="endpointTags"
    :tls-configs="tlsConfigs"
    @close="closeDrawer"
  />
  <EndpointImport
    :open="importOpen"
    :tags="allImportedTags"
    @close="importOpen = false"
    @pick="reviewImportedEndpoint"
  />
  <ApplyOutboundModal
    v-if="applyTarget !== undefined"
    wire-guard
    :policies="wireGuardPolicies"
    :initial-id="applyTarget"
    :nodes="enabledNodes"
    @close="applyTarget = undefined"
  />
  <StatsModal
    :visible="stats.visible"
    :resource="stats.resource"
    :tag="stats.tag"
    @close="stats.visible = false"
  />
  <WgQrModal :visible="qrcode.visible" :data="qrcode.data" @close="qrcode.visible = false" />

  <OvpnProfileModal
    :visible="ovpnProfile.visible"
    :endpoint-id="ovpnProfile.id"
    :endpoint-tag="ovpnProfile.tag"
    :users="ovpnProfile.users"
    @close="closeOvpnProfile"
  />

  <!-- delete confirmation -->
  <DeleteConfirm :open="del.visible" :loading="deleting" @close="del.visible = false" @confirm="confirmDelete" />

  <div class="page-stack fade-up">
    <div class="toolbar" style="justify-content: center;">
      <Btn variant="primary" sm @click="openDrawer(0)">
        <Ico name="plus" :size="15" /> {{ $t('actions.add') }}
      </Btn>
      <Btn sm @click="importOpen = true">
        <Ico name="upload" :size="15" /> {{ $t('ui.import') }}
      </Btn>
      <Btn
        sm
        :loading="testingAll"
        :disabled="testingAll || endpoints.length === 0"
        @click="checkAllEndpoints"
      >
        <Ico name="chart" :size="15" /> {{ $t('actions.testAll') }}
      </Btn>
      <Btn v-if="enabledNodes.length && wireGuardPolicies.length" sm @click="applyTarget = null">
        <Ico name="server" :size="15" /> {{ $t('node.syncWireGuardRoutes') }}
      </Btn>
      <UrlTestTarget />
    </div>

    <div class="entity-grid">
      <EntityCard
        v-for="item in endpoints"
        :key="item.tag"
        :title="item.tag"
        :type="item.type"
        :color="item.type === 'tailscale' ? 'var(--violet)' : 'var(--cyan)'"
        icon="endpoint"
        :rows="cardRows(item)"
      >
        <template #chip>
          <Chip v-if="onlines.includes(item.tag)" color="emerald" dot>{{ $t('online') }}</Chip>
          <Chip v-else>{{ $t('ui.none') }}</Chip>
        </template>
        <template #actions>
          <CardBtn icon="edit" :title="$t('actions.edit')" @click="openDrawer(item.id)" />
          <CardBtn
            v-if="enabledNodes.length && item.type === 'wireguard'"
            icon="server"
            border
            :title="$t('node.syncWireGuardRoutes')"
            :aria-label="$t('node.syncWireGuardRoutes')"
            @click="applyTarget = item.id"
          />
          <CardBtn
            icon="bolt"
            border
            :title="$t('ui.delay')"
            :disabled="checkResults[item.tag]?.loading"
            @click="checkEndpoint(item.tag)"
          />
          <CardBtn icon="trash" border danger :title="$t('actions.del')" @click="askDelete(item.tag)" />
          <CardBtn
            v-if="item.type == 'wireguard' && item.peers?.length > 0"
            icon="qr"
            border
            title="QR"
            @click="showQrCode(item.id)"
          />
          <CardBtn
            v-if="item.type === 'openvpn-server' && item.mode !== 'static_key' && item.users?.length"
            icon="qr"
            border
            :title="$t('types.ovpn.exportTitle')"
            @click="showOvpnProfile(item)"
          />
          <CardBtn
            v-if="dataStore.enableTraffic"
            icon="chart"
            border
            :title="$t('stats.graphTitle')"
            @click="showStats(item.tag)"
          />
        </template>
      </EntityCard>
    </div>
  </div>
</template>

<script lang="ts" setup>
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Data from '@/store/modules/data'
import { useDelayCheck } from '@/plugins/useDelayCheck'
import { Endpoint } from '@/types/endpoints'
import type { Node } from '@/types/node'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Chip from '@/components/ui/Chip.vue'
import DeleteConfirm from '@/components/ui/DeleteConfirm.vue'
import CardBtn from '@/components/ui/CardBtn.vue'
import EntityCard, { EntityRow } from '@/components/ui/EntityCard.vue'
import UrlTestTarget from '@/components/UrlTestTarget.vue'
import EndpointDrawer from '@/layouts/drawers/endpoint/EndpointDrawer.vue'
import EndpointImport from '@/layouts/drawers/endpoint/EndpointImport.vue'
import WgQrModal from '@/layouts/drawers/endpoint/WgQrModal.vue'
import OvpnProfileModal from '@/layouts/drawers/endpoint/OvpnProfileModal.vue'
import ApplyOutboundModal from '@/layouts/drawers/outbound/ApplyOutboundModal.vue'
import StatsModal from '@/layouts/drawers/StatsModal.vue'

const { t } = useI18n({ useScope: 'global' })
const dataStore = Data()

// ---------------- store data ----------------
const endpoints = computed((): Endpoint[] => <Endpoint[]>dataStore.endpoints)

const endpointTags = computed((): string[] => endpoints.value?.map((o: Endpoint) => o.tag))
// The OpenConnect/OpenVPN endpoints reference a panel TLS config by id.
const tlsConfigs = computed((): any[] => dataStore.tlsConfigs)

const onlines = computed(() => [
  ...dataStore.onlines.inbound ?? [],
  ...dataStore.onlines.outbound ?? [],
])

// ---------------- delay check ----------------
// Endpoints register as outbounds in the core, so the same api/checkOutbound
// latency probe used on the Outbounds page works here unchanged.
const {
  checkResults,
  testingAll,
  check: checkEndpoint,
  checkAll: checkAllEndpoints,
  delayRow,
} = useDelayCheck(() => endpoints.value)

// ---------------- card rows ----------------
const cardRows = (item: any): EntityRow[] => [
  {
    k: t('in.addr'),
    v: item.address?.length > 0 ? item.address[0] : t('ui.none'),
    mono: item.address?.length > 0,
  },
  {
    k: t('in.port'),
    v: item.listen_port > 0 ? item.listen_port : t('ui.none'),
    mono: item.listen_port > 0,
  },
  { k: t('types.wg.peers'), v: item.peers?.length ?? t('ui.none') },
  delayRow(item.tag),
]

// ---------------- drawers / modals ----------------
const drawer = ref({ visible: false, id: 0, data: '' })
const openDrawer = (id: number) => {
  drawer.value.id = id
  drawer.value.data = id == 0 ? '' : JSON.stringify(endpoints.value.findLast((o) => o.id == id))
  drawer.value.visible = true
}

const closeDrawer = () => { drawer.value = { visible: false, id: 0, data: '' } }
const importOpen = ref(false)
const allImportedTags = computed(() =>
  [...dataStore.endpoints, ...dataStore.inbounds, ...dataStore.outbounds].map(e => String(e.tag)))
const reviewImportedEndpoint = (endpoint: Record<string, unknown>) => {
  importOpen.value = false
  // id=0 always uses the standard create-endpoint save path. The parser also
  // removed any persisted ID in the source data.
  drawer.value = { visible: true, id: 0, data: JSON.stringify(endpoint) }
}

// undefined closes the dialog, null opens the batch picker.
const applyTarget = ref<number | null>()
const wireGuardPolicies = computed(() => endpoints.value.filter(e => e.type === 'wireguard')
  .map(({ id, type, tag }) => ({ id, type, tag })))
const enabledNodes = computed<Node[]>(() => dataStore.nodes.filter(node => node.enable))

const stats = ref({ visible: false, resource: 'endpoint', tag: '' })
const showStats = (tag: string) => {
  stats.value.tag = tag
  stats.value.visible = true
}

const qrcode = ref({ visible: false, data: <any>{} })
const showQrCode = (id: number) => {
  qrcode.value.data = endpoints.value.findLast((o) => o.id == id)
  qrcode.value.visible = true
}

const ovpnProfile = ref<{ visible: boolean; id: number; tag: string; users: string[] }>({
  visible: false, id: 0, tag: '', users: [],
})
const showOvpnProfile = (item: Endpoint) => {
  // The modal needs only usernames. Each requested profile is generated from
  // the latest committed endpoint through the panel-only API.
  const users = Array.isArray(item.users)
    ? item.users.flatMap((row: { username?: unknown }) => typeof row?.username === 'string' && row.username ? [row.username] : [])
    : []
  ovpnProfile.value = { visible: true, id: item.id, tag: item.tag, users }
}
const closeOvpnProfile = () => { ovpnProfile.value = { visible: false, id: 0, tag: '', users: [] } }

// ---------------- delete (with confirm) ----------------
const del = ref({ visible: false, tag: '' })
const deleting = ref(false)
const askDelete = (tag: string) => {
  del.value = { visible: true, tag }
}
const confirmDelete = async () => {
  if (del.value.tag.length === 0) return
  deleting.value = true
  const success = await Data().save('endpoints', 'del', del.value.tag)
  if (success) del.value.visible = false
  deleting.value = false
}
</script>
