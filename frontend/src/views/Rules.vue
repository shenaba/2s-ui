<template>
  <RuleDrawer
    :open="ruleDrawer.open"
    :name="ruleDrawer.name"
    :busy="busy"
    :index="ruleDrawer.index"
    :data="ruleDrawer.data"
    :clients="clients"
    :in-tags="inboundTags"
    :out-tags="outboundTags"
    :rs-tags="rulesetTags"
    @close="ruleDrawer.open = false"
    @save="saveRuleDrawer"
  />
  <RulesetDrawer
    :open="rulesetDrawer.open"
    :index="rulesetDrawer.index"
    :data="rulesetDrawer.data"
    :out-tags="outboundTags"
    @close="rulesetDrawer.open = false"
    @save="saveRulesetDrawer"
  />
  <RuleImportModal
    :open="importModal.open"
    :busy="busy"
    :mode="importModal.mode"
    :existing-rules-count="rules.length"
    :existing-rulesets-count="rulesets.length"
    :existing-ruleset-tags="rulesetTags"
    :out-tags="outboundTags"
    :rs-tags="rulesetTags"
    @close="importModal.open = false"
    @save-rules="saveImportRules"
    @save-rulesets="saveImportRulesets"
  />

  <!-- delete confirmation -->
  <DeleteConfirm :open="!!deletion" :loading="busy" @close="!busy && (deletion = undefined)" @confirm="confirmRemove" />
  <DeleteConfirm :open="del.open" @close="del.open = false" @confirm="confirmDelete" />

  <div class="page-stack-lg fade-up">
    <!-- ===================== toolbar ===================== -->
    <div v-if="ready" :inert="busy || loading" class="toolbar" style="justify-content: center;">
      <Btn variant="primary" sm @click="showRuleDrawer(-1)">
        <Ico name="plus" :size="15" /> {{ $t('ui.addRule') }}
      </Btn>
      <Btn variant="primary" sm @click="showRulesetDrawer(-1)">
        <Ico name="plus" :size="15" /> {{ $t('ui.addRuleset') }}
      </Btn>
      <Pop :min-width="280">
        <template #trigger="{ toggle }">
          <Btn variant="subtle" sm icon :title="$t('ui.import')" @click="toggle">
            <Ico name="copy" :size="15" />
          </Btn>
        </template>
        <template #default="{ close }">
          <button type="button" class="pop-item" @click="openImport('rules'); close()">
            <Ico name="download" :size="15" /> {{ $t('rule.import.rulesTitle') }}
          </button>
          <button type="button" class="pop-item" @click="openImport('rulesets'); close()">
            <Ico name="download" :size="15" /> {{ $t('rule.import.title') }}
          </button>
        </template>
      </Pop>
      <Btn :variant="unchanged ? 'ghost' : 'primary'" sm :loading="loading" :disabled="unchanged || conflicts.length > 0" @click="saveConfig">
        <Ico name="check" :size="15" /> {{ $t('actions.save') }}
      </Btn>
    </div>

    <ConfigConflict :fields="conflicts" @resolve="resolveConflict" />

    <!-- No config arrived: say why instead of leaving a blank page under a
         spinning save button. -->
    <div v-if="failed" style="padding: 24px 0;">
      <EmptyState icon="link" :title="$t('ws.offlineTitle')" :desc="$t('ws.offlineDesc')" />
    </div>

    <template v-if="ready">
      <!-- ===================== routing base config ===================== -->
      <div>
        <SectionLabel>{{ $t('ui.routing') }}</SectionLabel>
        <div class="card" style="padding: 18px; margin-top: 10px;">
          <div class="field-grid">
            <Field :label="$t('basic.routing.defaultOut')" :mb="0">
              <Select v-model="routeFinal">
                <option value="">{{ $t('ui.none') }}</option>
                <option v-for="tag in outboundTags" :key="tag" :value="tag">{{ tag }}</option>
              </Select>
            </Field>
            <Field :label="$t('basic.routing.defaultIf')" :mb="0">
              <input class="input mono" v-model="defaultInterface" placeholder="eth0" />
            </Field>
            <Field :label="$t('basic.routing.defaultRm')" :mb="0">
              <input class="input mono" type="number" min="0" v-model.number="routeMark" />
            </Field>
            <Field :label="$t('basic.routing.dhcpLeaseFiles') + ' ' + $t('commaSeparated')" :mb="0">
              <input class="input mono" v-model="dhcpLeaseFiles" placeholder="/var/lib/misc/dnsmasq.leases" />
            </Field>
            <div style="display: flex; align-items: flex-end; padding-bottom: 6px; gap: 24px; flex-wrap: wrap;">
              <SwitchLabel v-model="autoDetect" :label="$t('basic.routing.autoBind')" />
              <SwitchLabel v-model="findNeighbor" :label="$t('basic.routing.findNeighbor')" />
            </div>
          </div>
        </div>
      </div>

      <!-- ===================== rule sets ===================== -->
      <div>
        <SectionLabel>{{ $t('ui.ruleset') }}</SectionLabel>
        <div class="entity-grid" style="margin-top: 10px;" :inert="busy || loading">
          <EntityCard
            v-for="(item, index) in rulesets"
            :key="item.tag"
            :title="item.tag"
            :type="$t('ruleset.' + item.type)"
            :color="item.type === 'remote' ? 'var(--violet)' : 'var(--cyan)'"
            icon="rules"
            :rows="[
              { k: $t('ruleset.format'), v: item.format, mono: true },
              { k: $t('ruleset.download'), ...downloadRow(item) },
              { k: $t('actions.update'), v: item.update_interval ?? $t('ui.none'), mono: !!item.update_interval },
            ]"
          >
            <template #actions>
              <CardBtn icon="edit" :title="$t('actions.edit')" @click="showRulesetDrawer(index)" />
              <CardBtn icon="trash" border danger :title="$t('actions.del')" @click="askDelete(index)" />
            </template>
          </EntityCard>
        </div>
      </div>

      <!-- ===================== rules ===================== -->
      <div>
        <SectionLabel>{{ $t('ui.rules') }}</SectionLabel>
        <RuleTable
          :rows="rules" :busy="busy || loading"
          @edit="showRuleDrawer" @remove="remove" @sort="sort" @toggle="toggleRule"
        />
      </div>
    </template>
  </div>
</template>

<script lang="ts" setup>
import Select from '@/components/ui/Select.vue'
import { computed, ref } from 'vue'
import Data from '@/store/modules/data'
import RuleDrawer from '@/layouts/drawers/route/RuleDrawer.vue'
import RulesetDrawer from '@/layouts/drawers/route/RulesetDrawer.vue'
import RuleImportModal from '@/layouts/drawers/route/RuleImportModal.vue'
import type { ruleset } from '@/types/rules'
import { useConfigDraft } from '@/plugins/useConfigDraft'
import ConfigConflict from '@/components/ConfigConflict.vue'
import { useRoutingRows } from '@/plugins/useRoutingRows'
import { downloadVia } from '@/plugins/httpClient'
import { useI18n } from 'vue-i18n'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Pop from '@/components/ui/Pop.vue'
import DeleteConfirm from '@/components/ui/DeleteConfirm.vue'
import Field from '@/components/ui/Field.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import SectionLabel from '@/components/ui/SectionLabel.vue'
import EntityCard from '@/components/ui/EntityCard.vue'
import RuleTable from '@/components/RuleTable.vue'
import CardBtn from '@/components/ui/CardBtn.vue'
import EmptyState from '@/components/ui/EmptyState.vue'

const { rows: rules, busy, write, ruleDrawer, showRuleDrawer, saveRuleDrawer, deletion, remove, confirmRemove, toggle: toggleRule, sort } =
  useRoutingRows('rules', Data())

const { appConfig, loading, ready, failed, unchanged, conflicts, resolveConflict, saveConfig } =
  useConfigDraft(Data(), 'route', () => ruleDrawer.value.open || rulesetDrawer.value.open || !!deletion.value || del.value.open || importModal.value.open)

const clients = computed((): string[] => Data().clients.map((c: any) => c.name))
const route = computed((): any => appConfig.value.route ?? {})

const rulesets = computed((): any[] => route.value.rule_set ?? [])

const rulesetTags = computed((): string[] => rulesets.value.map((rs: any) => rs.tag))

const outboundTags = computed((): string[] => Data().outboundTags)

const { t } = useI18n()

// How a rule-set downloads, for its card. Only a remote one downloads at all;
// a tag is shown as it is, a kind of client in words.
const downloadRow = (item: any): { v: string; mono: boolean } => {
  if (item.type !== 'remote') return { v: t('ui.none'), mono: false }
  const via = downloadVia(item.http_client)
  if (via.startsWith('out:')) return { v: via.slice('out:'.length), mono: true }
  if (via.startsWith('client:')) return { v: via.slice('client:'.length), mono: true }
  switch (via) {
    case 'default': return { v: t('ruleset.defaultClient'), mono: false }
    case 'direct': return { v: t('ruleset.direct'), mono: false }
    case 'custom': return { v: t('ruleset.customClient'), mono: false }
  }
  return { v: t('ui.none'), mono: false }
}

const inboundTags = computed((): string[] => Data().inboundTags)

/* ---------------- routing base fields ---------------- */
const routeFinal = computed({
  get: () => route.value.final ?? '',
  set: (v: string) => {
    if (v.length > 0) route.value.final = v
    else delete route.value.final
  },
})

// Neither is needed to make source_mac_address or source_hostname work --
// sing-box turns neighbour resolution on for those by itself. find_neighbor is
// for having the names in the log without such a rule, and dhcp_lease_files is
// for a DHCP server whose leases are not where sing-box looks, which is the one
// way hostname matching silently matches nothing on Linux.
const findNeighbor = computed({
  get: (): boolean => route.value.find_neighbor === true,
  set: (v: boolean) => {
    if (v) route.value.find_neighbor = true
    else delete route.value.find_neighbor
  },
})

const dhcpLeaseFiles = computed({
  // Listable in sing-box, so a single path is legal as a bare string -- and the
  // config need not have been written by this panel. Calling join on it throws
  // during render, which blanks the whole page rather than one field.
  get: (): string => {
    const v = route.value.dhcp_lease_files
    return Array.isArray(v) ? v.join(',') : v ?? ''
  },
  set: (v: string) => {
    const parts = v.split(',').map((s: string) => s.trim()).filter((s: string) => s.length > 0)
    if (parts.length > 0) route.value.dhcp_lease_files = parts
    else delete route.value.dhcp_lease_files
  },
})

const defaultInterface = computed({
  get: () => route.value.default_interface ?? '',
  set: (v: string) => {
    if (v.length > 0) route.value.default_interface = v
    else delete route.value.default_interface
  },
})

const routeMark = computed({
  get() { return route.value.default_mark ?? 0 },
  set(v: number) {
    if (v > 0) route.value.default_mark = v
    else delete route.value.default_mark
  },
})

const autoDetect = computed({
  get: () => route.value.auto_detect_interface ?? false,
  set: (v: boolean) => { route.value.auto_detect_interface = v },
})

/* ---------------- rule / ruleset drawers ---------------- */
const rulesetDrawer = ref({ open: false, index: -1, data: '' })
const showRulesetDrawer = (index: number) => {
  rulesetDrawer.value.index = index
  rulesetDrawer.value.data = index == -1 ? '' : JSON.stringify(rulesets.value[index])
  rulesetDrawer.value.open = true
}
const saveRulesetDrawer = (data: ruleset) => {
  if (rulesetDrawer.value.index == -1) rulesets.value.push(data)
  else rulesets.value[rulesetDrawer.value.index] = data
  rulesetDrawer.value.open = false
}

/* ---------------- delete confirmation ---------------- */
const del = ref({ open: false, index: -1 })
const askDelete = (index: number) => { del.value = { open: true, index } }
const confirmDelete = () => {
  rulesets.value.splice(del.value.index, 1)
  del.value.open = false
}

/* ---------------- import (rules JSON / rulesets URL list) ---------------- */
const importModal = ref({ open: false, mode: 'rules' as 'rules' | 'rulesets', base: '', from: [] as { id: number, stamp: string }[] })
const openImport = (mode: 'rules' | 'rulesets') => {
  importModal.value = { open: true, mode, base: Data().configStamp, from: rules.value.map(({ id, stamp }) => ({ id, stamp })) }
}

async function saveImportRules(block: any, mode: 'merge' | 'replace', applyFinal: boolean) {
  const input = {
    mode,
    base: importModal.value.base,
    rules: (block.rules ?? []).map((rule: object) => ({ name: '', rule })),
    rule_set: block.rule_set ?? [],
    final: applyFinal ? block.final : undefined,
    from: mode === 'replace' ? importModal.value.from : undefined,
  }
  if (await write('rules', 'import', input)) importModal.value.open = false
}

async function saveImportRulesets(items: any[]) {
  await saveImportRules({ rule_set: items }, 'merge', false)
}
</script>
