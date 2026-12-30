<template>
  <div class="page-stack fade-up history">
    <div class="card filters">
      <div class="controls">
        <Field :label="$t('objects.user')" :mb="0">
          <Select v-model="filters.user" :aria-label="$t('objects.user')">
            <option value="">{{ $t('all') }}</option>
            <option v-for="user in result?.users" :key="user" :value="user">{{ user }}</option>
          </Select>
        </Field>
        <Field class="target-filter" :label="$t('ui.access.target')" :mb="0">
          <input
            v-model.trim="filters.domain"
            type="search"
            dir="ltr"
            class="input"
            autocomplete="off"
            autocapitalize="none"
            spellcheck="false"
            maxlength="253"
            :placeholder="$t('ui.access.contains')"
            :aria-label="$t('ui.access.target')"
            :aria-invalid="invalidTarget"
            @keydown.enter.prevent="refresh()"
          />
        </Field>
        <Field :label="$t('ui.sessNode')" :mb="0">
          <Select v-model="filters.node" :aria-label="$t('ui.sessNode')">
            <option value="">{{ $t('all') }}</option>
            <option v-for="node in result?.nodes" :key="node" :value="node">{{ node }}</option>
          </Select>
        </Field>
        <Field :label="$t('ui.sessOutbound')" :mb="0">
          <Select v-model="filters.outbound" :aria-label="$t('ui.sessOutbound')">
            <option value="">{{ $t('all') }}</option>
            <option value="@unknown">{{ $t('ui.access.unknown') }}</option>
            <option v-for="tag in result?.outbounds" :key="tag" :value="tag">{{ displayOutbound(tag, labels) }}</option>
          </Select>
        </Field>
        <Field :label="$t('ui.access.range')" :mb="0">
          <Select v-model="filters.range" :aria-label="$t('ui.access.range')">
            <option v-for="key in ranges" :key="key" :value="key">{{ $t('ui.access.' + key) }}</option>
          </Select>
        </Field>
      </div>
      <div v-if="filters.range === 'custom'" class="dates">
        <Field v-for="key in dates" :key="key" :label="$t('ui.access.' + key)" :mb="0">
          <DateTimeInput v-model="filters[key]" :empty-label="$t('ui.selectHint')" role="group" :aria-label="$t('ui.access.' + key)" />
        </Field>
      </div>
      <div class="toolbar">
        <label class="probe-toggle">
          <input v-model="filters.hideHealthChecks" type="checkbox" />
          {{ $t('ui.access.hideHealthChecks') }}
        </label>
        <span class="timezone"><Ico name="globe" :size="14" /> <bdi>{{ zone }}</bdi></span>
        <div class="grow" />
        <Btn variant="subtle" sm @click="filters = defaults()">{{ $t('ui.reset') }}</Btn>
        <Btn variant="primary" sm :disabled="!!problem || loading" @click="refresh()">
          <Ico name="refresh" :class="{ spinning: loading }" :size="15" /> {{ $t('ui.ipRefresh') }}
        </Btn>
      </div>
      <Field v-if="filters.hideHealthChecks" :label="$t('ui.access.probeHost')" :hint="$t('ui.access.probeHint')" :mb="0">
        <input
          v-model.trim="filters.probeHost"
          dir="ltr"
          class="input"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
          :aria-label="$t('ui.access.probeHost')"
          :aria-invalid="!probeParams"
          @keydown.enter.prevent="refresh()"
        />
      </Field>
      <div v-if="problem" class="invalid" role="alert">{{ $t(problem) }}</div>
    </div>

    <div v-if="!problem" ref="records" class="card records" :aria-busy="loading">
      <EmptyState v-if="loading" icon="history" :title="$t('loading')" />
      <EmptyState v-else-if="failed" icon="link" :title="$t('ui.access.failed')">
        <Btn sm @click="refresh()"><Ico name="refresh" :size="15" /> {{ $t('ui.ipRefresh') }}</Btn>
      </EmptyState>
      <EmptyState v-else-if="result?.disabled" icon="history" :title="$t('ui.access.disabled')" :desc="$t('ui.access.enableHint')" />
      <template v-else-if="result">
        <div class="toolbar summary" role="status">
          <strong>{{ $t('ui.access.matches', { n: result.total.toLocaleString(intlLocale()) }) }}</strong>
          <span v-if="filters.hideHealthChecks && result.hiddenHealthChecks != null">
            {{ $t('ui.access.hiddenHealthChecks', { n: result.hiddenHealthChecks.toLocaleString(intlLocale()) }) }}
          </span>
          <span v-if="result.oldest">{{ $t('ui.access.oldest', { time: formatStamp(result.oldest) }) }}</span>
        </div>
        <div v-if="result.truncated || result.unavailable?.length" class="partial" role="status">
          <div>{{ $t('ui.access.partial') }}</div>
          <div v-if="result.unavailable?.length">
            {{ $t('ui.access.unavailable') }}
            <bdi v-for="node in result.unavailable" :key="node"> · {{ node }}</bdi>
          </div>
        </div>
        <EmptyState v-if="!result.items.length" :title="$t('ui.access.empty')" :desc="$t('ui.access.emptyHint')" />
        <template v-else>
          <table class="dtable" :aria-label="$t('ui.title.accessRecords')">
            <thead>
              <tr>
                <th scope="col" aria-sort="descending">{{ $t('ui.time') }} ↓</th>
                <th scope="col">{{ $t('objects.user') }}</th>
                <th scope="col">{{ $t('ui.sessNode') }}</th>
                <th scope="col" class="target">{{ $t('ui.access.target') }}</th>
                <th scope="col">{{ $t('ui.sessInbound') }}</th>
                <th scope="col">{{ $t('ui.sessOutbound') }}</th>
                <th scope="col" class="network">{{ $t('ui.colProtocol') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(item, i) in result.items" :key="i">
                <td class="timestamp">
                  <bdi class="mono">{{ clock.format(item.time * 1000) }}</bdi>
                  <bdi class="secondary">{{ calendar.format(item.time * 1000) }}</bdi>
                </td>
                <td :data-label="$t('objects.user')"><bdi>{{ item.user || '—' }}</bdi></td>
                <td :data-label="$t('ui.sessNode')"><bdi>{{ item.node || $t('ui.sessLocal') }}</bdi></td>
                <td class="target"><bdi class="mono" dir="ltr">{{ isTarget(item.domain) ? item.domain : '—' }}</bdi></td>
                <td :data-label="$t('ui.sessInbound')"><bdi>{{ item.inbound || '—' }}</bdi></td>
                <td :data-label="$t('ui.sessOutbound')">
                  <button
                    v-if="item.source !== 'unpaired' && item.outbound"
                    type="button"
                    class="outbound-label"
                    :title="$t('ui.access.editLabel')"
                    :aria-label="$t('ui.access.editLabel') + ' · ' + displayOutbound(item.outbound, labels)"
                    aria-haspopup="dialog"
                    @click="editLabel(item.outbound)"
                  >
                    <bdi>{{ displayOutbound(item.outbound, labels) }}</bdi>
                    <Ico name="edit" :size="13" aria-hidden="true" />
                  </button>
                  <span v-else class="unknown">{{ $t('ui.access.unknown') }}</span>
                  <span class="secondary">{{ $t('ui.access.' + item.source) }}</span>
                </td>
                <td class="network">
                  <Chip v-if="item.network" :color="item.network === 'udp' ? 'cyan' : 'brand'">{{ item.network.toUpperCase() }}</Chip>
                  <span v-else>—</span>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-if="pages > 1" class="toolbar pager">
            <Btn variant="subtle" sm icon :aria-label="$t('actions.prev')" :disabled="result.page <= 1" @click="load(result.page - 1)">
              <Ico name="chevron" class="prev" :size="16" />
            </Btn>
            <bdi dir="ltr" class="mono">{{ result.page }} / {{ pages }}</bdi>
            <Btn variant="subtle" sm icon :aria-label="$t('actions.next')" :disabled="result.page >= pages" @click="load(result.page + 1)">
              <Ico name="chevron" class="next" :size="16" />
            </Btn>
          </div>
        </template>
      </template>
    </div>
    <Modal :open="!!editingTag" :title="$t('ui.access.editLabel')" :width="420" @close="editingTag = ''">
      <form id="outbound-label" class="label-form" @submit.prevent="saveLabel">
        <Field :label="$t('ui.tag')"><bdi>{{ editingTag }}</bdi></Field>
        <Field :label="$t('ui.access.label')" :hint="$t('ui.access.labelHint')" :mb="0">
          <input
            v-model="draftLabel"
            class="input"
            dir="auto"
            autocomplete="off"
            :aria-label="$t('ui.access.label')"
            :maxlength="maxLabelLength"
          />
        </Field>
        <div v-if="labelFailed" class="invalid" role="alert">{{ $t('ui.access.labelFailed') }}</div>
      </form>
      <template #footer>
        <Btn @click="editingTag = ''">{{ $t('ui.cancel') }}</Btn>
        <Btn variant="primary" type="submit" form="outbound-label">{{ $t('ui.save') }}</Btn>
      </template>
    </Modal>
  </div>
</template>

<script lang="ts" setup>
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { displayOutbound, maxLabelLength, outboundLabelStore } from '@/plugins/outboundLabels'
import { intlLocale } from '@/locales'
import HttpUtils from '@/plugins/httputil'
import { defaultProbeFilters, healthCheckParams, isTarget, pageCount, timeBounds, type AccessPage, type Range } from '@/plugins/accessRecords'
import Btn from '@/components/ui/Btn.vue'
import Chip from '@/components/ui/Chip.vue'
import DateTimeInput from '@/components/ui/DateTimeInput.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import Field from '@/components/ui/Field.vue'
import Ico from '@/components/ui/Ico.vue'
import Modal from '@/components/ui/Modal.vue'
import Select from '@/components/ui/Select.vue'

const ranges: Range[] = ['quarterHour', 'hour', 'day', 'custom']
const dates = ['from', 'to'] as const
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
const calendar = computed(() => new Intl.DateTimeFormat(intlLocale()))
const clock = computed(() => new Intl.DateTimeFormat(intlLocale(), { timeStyle: 'medium', hourCycle: 'h23' }))
const formatStamp = (time: number) => new Date(time * 1000).toLocaleString(intlLocale(), { hourCycle: 'h23' })

const labelStore = outboundLabelStore(useRouter().options.history.base)
const labels = shallowRef(labelStore?.read() ?? new Map<string, string>())
const editingTag = ref('')
const draftLabel = ref('')
const labelFailed = ref(false)

const editLabel = (tag: string) => {
  editingTag.value = tag
  draftLabel.value = labels.value.get(tag) ?? ''
  labelFailed.value = false
}

const saveLabel = () => {
  const next = labelStore?.save(editingTag.value, draftLabel.value)
  if (!next) {
    labelFailed.value = true
    return
  }
  labels.value = next
  editingTag.value = ''
}

const defaults = () => {
  const to = Math.floor(Date.now() / 60000) * 60
  return { user: '', node: '', domain: '', outbound: '', ...defaultProbeFilters, range: 'day' as Range, from: to - 86400, to }
}
const filters = ref(defaults())
const records = ref<HTMLElement>()
const result = shallowRef<AccessPage>()
const pages = computed(() => result.value ? pageCount(result.value) : 1)
const failed = ref(false)
const loading = ref(false)

// Freeze relative time bounds while paging, so new arrivals don't shift rows.
const snapshot = ref(0)
const bounds = computed(() => {
  const { range, from, to } = filters.value
  return timeBounds(range, snapshot.value, from, to)
})
const invalidTarget = computed(() => !!filters.value.domain && !isTarget(filters.value.domain))
const probeParams = computed(() => healthCheckParams(filters.value))
const problem = computed(() => {
  if (invalidTarget.value) return 'ui.access.invalidTarget'
  if (!probeParams.value) return 'ui.access.invalidProbeHost'
  return !bounds.value ? 'ui.access.invalid' : ''
})

let issued = 0
let timer: ReturnType<typeof setTimeout> | undefined
const load = async (page: number): Promise<void> => {
  const id = ++issued
  loading.value = true
  const { user, domain, node, outbound } = filters.value
  const msg = await HttpUtils.get('api/accessRecords', {
    user: user || undefined, domain: domain || undefined, node: node || undefined, outbound: outbound || undefined,
    ...probeParams.value, ...bounds.value, page, limit: 50,
  })
  if (id !== issued) return
  failed.value = !msg.success || !Array.isArray(msg.obj?.items)
  loading.value = false
  if (failed.value) return
  const data: AccessPage = msg.obj
  // A node may have dropped out since the preceding page was read.
  if (page > 1 && page > pageCount(data)) return load(1)
  if (result.value && page !== result.value.page) records.value?.scrollIntoView({ block: 'start' })
  result.value = data
}

const refresh = (debounce = false) => {
  ++issued
  clearTimeout(timer)
  snapshot.value = Math.floor(Date.now() / 1000)
  loading.value = !problem.value
  if (!loading.value) return
  if (debounce) timer = setTimeout(() => load(1), 350)
  else load(1)
}

watch(() => ({ ...filters.value }), (next, prev) => {
  refresh((!!next.domain && next.domain !== prev?.domain) || (next.hideHealthChecks && next.probeHost !== prev?.probeHost))
}, { immediate: true })
onBeforeUnmount(() => {
  ++issued
  clearTimeout(timer)
})
</script>

<style scoped>
.history { container-type: inline-size; font-size: 13px; }
.filters { padding: 16px; display: grid; gap: 14px; }
.controls, .dates { display: grid; gap: 12px; align-items: end; }
.controls { grid-template-columns: 1fr 1.6fr 1fr 1fr 1.15fr; }
.dates { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.filters .field, .dates :deep(.input) { min-width: 0; }
.probe-toggle { display: inline-flex; align-items: center; gap: 8px; cursor: pointer; font-weight: 600; color: var(--text-2); }
.probe-toggle input { accent-color: var(--brand); }
.timezone { display: flex; align-items: center; gap: 6px; font-size: 12px; color: var(--text-2); }
.spinning { animation: spin 1s linear infinite; }
.invalid { color: var(--rose); }
.summary { justify-content: space-between; padding: 16px; }
.summary strong { font-size: 15px; }
.summary span, .secondary { color: var(--text-2); font-size: 12px; }
.partial {
  padding: 10px 16px; border-inline-start: 3px solid var(--amber);
  background: color-mix(in srgb, var(--amber) 10%, transparent);
  line-height: 1.6; overflow-wrap: anywhere;
}
.records { overflow: hidden; }
.dtable { table-layout: fixed; }
.dtable th, .dtable td { padding: 10px 12px; white-space: normal; overflow-wrap: anywhere; }
.dtable th { text-transform: none; }
.dtable td { line-height: 1.5; }
.target { width: 24%; }
td.target { font-size: 12.5px; font-weight: 600; }
.network { width: 10%; }
.secondary { display: block; }
.outbound-label {
  display: inline-flex; align-items: center; gap: 5px; max-width: 100%; min-height: 24px;
  padding: 0; border: 0; background: none; color: inherit; font: inherit; text-align: start; cursor: pointer;
}
.outbound-label svg { flex: none; color: var(--text-3); }
.outbound-label:hover, .outbound-label:focus-visible { color: var(--brand); }
.label-form { padding: 18px; overflow-wrap: anywhere; }
.unknown { color: var(--text-2); }
.pager { justify-content: flex-end; padding: 10px 14px; }
.prev, [dir="rtl"] .next { transform: rotate(180deg); }
[dir="rtl"] .prev { transform: none; }

@container (max-width: 840px) {
  .controls { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .target-filter { grid-row: 1; grid-column: 1 / -1; }
  .dtable, .dtable tbody { display: block; }
  .dtable thead { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
  .dtable tbody tr {
    display: grid; grid-template-columns: repeat(2, minmax(0, 1fr));
    border-top: 1px solid var(--line); border-bottom: 0; padding: 14px 16px; gap: 10px;
  }
  .dtable td { padding: 0; width: auto; }
  td[data-label]::before { content: attr(data-label); display: block; font-size: 11.5px; color: var(--text-2); }
  .dtable .timestamp { grid-column: 1 / -1; grid-row: 1; display: flex; flex-wrap: wrap; gap: 8px; align-items: center; padding-inline-end: 58px; }
  .network { grid-row: 1; grid-column: 2; justify-self: end; }
  .target { grid-column: 1 / -1; grid-row: 2; }
  td.target { font-size: 14px; }
}
@container (max-width: 625px) {
  .dates { grid-template-columns: 1fr; }
  .filters { padding: 12px; }
  .filters .toolbar { gap: 4px; }
  .pager { justify-content: center; }
}
</style>
