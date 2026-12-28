<template>
  <NodeDrawer
    :visible="drawer.visible"
    :id="drawer.id"
    :data="drawer.data"
    @close="drawer.visible = false"
  />
  <NodeImportModal
    :visible="importModal.visible"
    :node-id="importModal.nodeId"
    :node-name="importModal.nodeName"
    @close="importModal.visible = false"
  />

  <!-- delete confirmation -->
  <DeleteConfirm :open="del.visible" :loading="deleting" @close="del.visible = false" @confirm="confirmDelete" />

  <div class="page-stack fade-up">
    <div class="toolbar" style="justify-content: center;">
      <Btn variant="primary" sm @click="openDrawer(0)">
        <Ico name="plus" :size="15" /> {{ $t('actions.add') }}
      </Btn>
    </div>

    <EmptyState v-if="rows.length === 0" icon="server" :title="$t('node.emptyTitle')" :desc="$t('node.emptyDesc')" />

    <div v-else class="entity-grid">
      <EntityCard
        v-for="row in rows"
        :key="row.node.id"
        :title="row.node.name"
        :type="displayUrl(row.node)"
        :color="row.color ? `var(--${row.color})` : 'var(--text-3)'"
        icon="server"
        :rows="cardRows(row)"
      >
        <template #chip>
          <Chip v-if="row.node.dirty" color="amber" :title="$t('node.syncDirty')">{{ $t('node.syncDirty') }}</Chip>
          <Chip :color="row.color" :dot="row.state === 'online'">{{ row.label }}</Chip>
        </template>
        <template #actions>
          <CardBtn icon="edit" :title="$t('actions.edit')" @click="openDrawer(row.node.id)" />
          <CardBtn icon="download" border :title="$t('node.import')" @click="openImport(row.node)" />
          <CardBtn
            icon="refresh"
            border
            :title="$t('node.reconcile')"
            :disabled="reconciling === row.node.id"
            @click="reconcile(row.node)"
          />
          <CardBtn icon="trash" border danger :title="$t('actions.del')" @click="askDelete(row.node.id)" />
        </template>
      </EntityCard>
    </div>
  </div>
</template>

<script lang="ts" setup>
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Data from '@/store/modules/data'
import { useNodeStatus } from './useNodeStatus'
import type { Node } from '@/types/node'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Chip from '@/components/ui/Chip.vue'
import DeleteConfirm from '@/components/ui/DeleteConfirm.vue'
import CardBtn from '@/components/ui/CardBtn.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import EntityCard, { EntityRow } from '@/components/ui/EntityCard.vue'
import NodeDrawer from '@/layouts/drawers/node/NodeDrawer.vue'
import NodeImportModal from '@/layouts/drawers/node/NodeImportModal.vue'
import HttpUtils from '@/plugins/httputil'

const { t } = useI18n({ useScope: 'global' })
const dataStore = Data()

const { rows, relTime } = useNodeStatus()
const displayUrl = (n: Node): string => n.baseUrl.replace(/^https?:\/\//, '')

// ---------------- card rows ----------------
const cardRows = (row: (typeof rows.value)[number]): EntityRow[] => {
  const { node: n, status: st, state } = row
  const checked: EntityRow = {
    k: t('ui.nodeChecked'), v: row.checked, color: state === 'stale' ? 'var(--amber)' : undefined,
  }
  // 待同步的节点把"上次同步"标黄,与卡片顶部的 dirty 徽章呼应
  const lastSync: EntityRow = n.dirty
    ? { k: t('node.lastSync'), v: relTime(n.lastSync ?? 0), color: 'var(--amber)' }
    : { k: t('node.lastSync'), v: relTime(n.lastSync ?? 0) }
  if (st && (state === 'online' || state === 'core-stopped')) {
    return [
      checked,
      { k: t('node.latency'), v: row.latency, mono: true },
      { k: t('ui.cpu') + ' / ' + t('ui.memory'), v: row.cpu + ' / ' + row.memory, mono: true },
      { k: t('node.panelVersion'), v: st.appVersion || t('ui.none'), mono: !!st.appVersion },
      state === 'online'
        ? { k: t('node.coreVersion'), v: st.coreVersion || t('ui.none'), mono: !!st.coreVersion }
        : { k: t('node.coreVersion'), v: t('node.status.coreStopped'), color: 'var(--amber)' },
      lastSync,
    ]
  }
  if (state === 'offline') {
    return [
      checked,
      { k: t('node.lastSeen'), v: relTime(st?.lastOnline || n.lastSeen) },
      { k: t('node.error'), v: st?.error ?? t('ui.none'), color: 'var(--rose)' },
      { k: t('node.panelVersion'), v: t('ui.none') },
      { k: t('node.coreVersion'), v: t('ui.none') },
      lastSync,
    ]
  }
  // pending / disabled / stale
  return [
    checked,
    { k: t('node.latency'), v: t('ui.none') },
    { k: t('ui.cpu') + ' / ' + t('ui.memory'), v: t('ui.none') },
    { k: t('node.lastSeen'), v: relTime(st?.lastOnline || n.lastSeen) },
    { k: t('node.coreVersion'), v: t('ui.none') },
    lastSync,
  ]
}

// ---------------- drawer ----------------
const drawer = ref({ visible: false, id: 0, data: '' })
const openDrawer = (id: number) => {
  drawer.value.id = id
  drawer.value.data = id == 0 ? '{}' : JSON.stringify(dataStore.nodes.findLast((n: Node) => n.id == id))
  drawer.value.visible = true
}

// ---------------- import inbounds ----------------
const importModal = ref({ visible: false, nodeId: 0, nodeName: '' })
const openImport = (n: Node) => {
  importModal.value = { visible: true, nodeId: n.id, nodeName: n.name }
}

// ---------------- reconcile ----------------
const reconciling = ref(0)
const reconcile = async (n: Node) => {
  reconciling.value = n.id
  const msg = await HttpUtils.post('api/reconcileNode', { id: n.id })
  reconciling.value = 0
  if (msg.success) {
    dataStore.loadData()
  }
}

// ---------------- delete (with confirm) ----------------
const del = ref({ visible: false, id: 0 })
const deleting = ref(false)
const askDelete = (id: number) => {
  del.value.id = id
  del.value.visible = true
}
const confirmDelete = async () => {
  deleting.value = true
  const success = await dataStore.save('nodes', 'del', del.value.id)
  deleting.value = false
  if (success) del.value.visible = false
}
</script>
