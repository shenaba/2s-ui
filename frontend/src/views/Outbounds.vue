<template>
  <OutboundDrawer
    :visible="drawer.visible"
    :id="drawer.id"
    :data="drawer.data"
    :tags="outboundTags"
    @close="drawer.visible = false"
  />
  <BulkDrawer
    :visible="bulkVisible"
    :outbound-tags="outboundTags"
    @close="bulkVisible = false"
  />
  <ApplyOutboundModal
    v-if="applyTarget !== undefined"
    :outbounds="policies"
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

  <!-- delete confirmation -->
  <DeleteConfirm :open="del.visible" :loading="deleting" @close="del.visible = false" @confirm="confirmDelete" />

  <div class="page-stack fade-up">
    <div class="toolbar" style="justify-content: center;">
      <Btn variant="primary" sm @click="openDrawer(0)">
        <Ico name="plus" :size="15" /> {{ $t('actions.add') }}
      </Btn>
      <Btn variant="primary" sm @click="bulkVisible = true">
        <Ico name="upload" :size="15" /> {{ $t('actions.addbulk') }}
      </Btn>
      <Btn
        sm
        :loading="testingAll"
        :disabled="testingAll || outbounds.length === 0"
        @click="checkAllOutbounds"
      >
        <Ico name="chart" :size="15" /> {{ $t('actions.testAll') }}
      </Btn>
      <Btn v-if="enabledNodes.length && policies.length" sm @click="applyTarget = null">
        <Ico name="server" :size="15" /> {{ $t('node.syncOutbounds') }}
      </Btn>
      <UrlTestTarget />
    </div>

    <div class="entity-grid">
      <EntityCard
        v-for="item in outbounds"
        :key="item.tag"
        :title="item.tag"
        :type="item.type"
        :color="outColor(item.type)"
        icon="outbound"
        :rows="cardRows(item)"
      >
        <template #chip>
          <Chip v-if="onlines.includes(item.tag)" color="emerald" dot>{{ $t('online') }}</Chip>
          <Chip v-else-if="item.server == undefined">{{ $t('ui.coreLbl') }}</Chip>
          <Chip v-else>{{ $t('ui.none') }}</Chip>
        </template>
        <template #actions>
          <CardBtn icon="edit" :title="$t('actions.edit')" @click="openDrawer(item.id)" />
          <CardBtn
            v-if="enabledNodes.length && (item.type === 'http' || item.type === 'socks')"
            icon="server"
            border
            :title="$t('node.applyOutbound')"
            :aria-label="$t('node.applyOutbound')"
            @click="applyTarget = item.id"
          />
          <CardBtn
            icon="bolt"
            border
            :title="$t('ui.delay')"
            :disabled="checkResults[item.tag]?.loading"
            @click="checkOutbound(item.tag)"
          />
          <CardBtn icon="trash" border danger :title="$t('actions.del')" @click="askDelete(item.tag)" />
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
import { outColor } from '@/plugins/colors'
import { useDelayCheck } from '@/plugins/useDelayCheck'
import { Outbound } from '@/types/outbounds'
import type { Node } from '@/types/node'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Chip from '@/components/ui/Chip.vue'
import DeleteConfirm from '@/components/ui/DeleteConfirm.vue'
import CardBtn from '@/components/ui/CardBtn.vue'
import EntityCard, { EntityRow } from '@/components/ui/EntityCard.vue'
import UrlTestTarget from '@/components/UrlTestTarget.vue'
import OutboundDrawer from '@/layouts/drawers/outbound/OutboundDrawer.vue'
import BulkDrawer from '@/layouts/drawers/outbound/BulkDrawer.vue'
import ApplyOutboundModal from '@/layouts/drawers/outbound/ApplyOutboundModal.vue'
import StatsModal from '@/layouts/drawers/StatsModal.vue'

const { t } = useI18n({ useScope: 'global' })
const dataStore = Data()

// ---------------- store data ----------------
const outbounds = computed((): Outbound[] => <Outbound[]>dataStore.outbounds)

const outboundTags = computed((): string[] => dataStore.outboundTags)

const onlines = computed(() => dataStore.onlines.outbound ?? [])

// ---------------- delay check ----------------
const {
  checkResults,
  testingAll,
  check: checkOutbound,
  checkAll: checkAllOutbounds,
  delayRow,
} = useDelayCheck(() => outbounds.value)

// ---------------- card rows ----------------
const cardRows = (item: any): EntityRow[] => [
  { k: t('in.addr'), v: item.server ?? t('ui.none'), mono: !!item.server },
  { k: t('in.port'), v: item.server_port ?? t('ui.none'), mono: !!item.server_port },
  {
    k: t('objects.tls'),
    v: Object.hasOwn(item, 'tls') ? t(item.tls?.enabled ? 'enable' : 'disable') : t('ui.none'),
    color: item.tls?.enabled ? 'var(--emerald)' : undefined,
  },
  delayRow(item.tag),
]

// ---------------- drawers / modals ----------------
const drawer = ref({ visible: false, id: 0, data: '' })
const openDrawer = (id: number) => {
  drawer.value.id = id
  drawer.value.data = id == 0 ? '' : JSON.stringify(outbounds.value.findLast((o) => o.id == id))
  drawer.value.visible = true
}

const bulkVisible = ref(false)
// undefined closes the dialog, null opens the batch picker.
const applyTarget = ref<number | null>()
const policies = computed(() => outbounds.value.filter(o => o.type === 'http' || o.type === 'socks')
  .map(({ id, type, tag }) => ({ id, type, tag })))
const enabledNodes = computed<Node[]>(() => dataStore.nodes.filter(node => node.enable))

const stats = ref({ visible: false, resource: 'outbound', tag: '' })
const showStats = (tag: string) => {
  stats.value.tag = tag
  stats.value.visible = true
}

// ---------------- delete (with confirm) ----------------
const del = ref({ visible: false, tag: '' })
const deleting = ref(false)
const askDelete = (tag: string) => {
  del.value = { visible: true, tag }
}
const confirmDelete = async () => {
  if (del.value.tag.length === 0) return
  deleting.value = true
  const success = await Data().save('outbounds', 'del', del.value.tag)
  if (success) del.value.visible = false
  deleting.value = false
}
</script>
