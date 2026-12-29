<template>
  <LogsModal :visible="logsOpen" @close="logsOpen = false" />
  <BackupModal :visible="backupOpen" @close="backupOpen = false" />
  <UsageStatsModal :visible="usageOpen" @close="usageOpen = false" />

  <div class="page-stack-lg fade-up">
    <!-- toolbar -->
    <div class="toolbar">
      <Btn sm @click="backupOpen = true"><Ico name="copy" :size="15" /> {{ $t('main.backup.title') }}</Btn>
      <Btn sm @click="logsOpen = true"><Ico name="list" :size="15" /> {{ $t('basic.log.title') }}</Btn>
      <Btn sm @click="$router.push('/access-records')"><Ico name="history" :size="15" /> {{ $t('ui.nav.accessRecords') }}</Btn>
      <Btn sm @click="usageOpen = true"><Ico name="chart" :size="15" /> {{ $t('main.stats.title') }}</Btn>
      <div class="grow" />
      <TilesMenu :show="tiles" @toggle="toggleTile" @reset="resetTiles" />
    </div>

    <!-- managed nodes (hidden entirely until at least one node exists) -->
    <DPanel v-if="tiles.nodes && data.nodes.length" :title="$t('ui.nodesTile')" :sub="$t('ui.nodesTileSub')" :pad="0">
      <template #right>
        <Btn variant="subtle" sm @click="$router.push('/nodes')">{{ $t('ui.viewAll') }} <Ico name="chevron" :size="14" /></Btn>
      </template>
      <div class="node-list">
        <div v-for="row in nodeRows" :key="row.node.id" class="node-row">
          <div class="node-identity">
            <div class="node-heading">
              <strong :title="row.node.name">{{ row.node.name }}</strong>
              <Chip :color="row.color" :dot="row.state === 'online'">{{ row.label }}</Chip>
            </div>
            <div v-if="row.node.dirty" class="node-sync">{{ $t('node.syncDirty') }}</div>
            <div class="node-address" dir="ltr">{{ row.node.baseUrl.replace(/^https?:\/\//, '') }}</div>
          </div>
          <div>
            <div class="srv-k">{{ $t('ui.cpu') }}</div>
            <strong class="mono" dir="ltr">{{ row.cpu }}</strong>
          </div>
          <div>
            <div class="srv-k">{{ $t('ui.memory') }}</div>
            <strong class="mono" dir="ltr">{{ row.memory }}</strong>
            <span v-if="row.usage" class="node-usage mono" dir="ltr">{{ row.usage }}</span>
          </div>
          <div>
            <div class="srv-k">{{ $t('node.latency') }}</div>
            <strong class="mono">{{ row.latency }}</strong>
          </div>
          <div>
            <div class="srv-k">{{ $t('ui.nodeChecked') }}</div>
            <strong :style="{ color: row.state === 'stale' ? 'var(--amber)' : undefined }">{{ row.checked }}</strong>
          </div>
        </div>
      </div>
    </DPanel>

    <!-- top overview: resources / server / key metrics -->
    <div v-if="topCount > 0" class="top-grid" :style="{ '--top-cols': topCount }">
      <DPanel v-if="tiles.resources" :title="$t('ui.systemResources')" :sub="data.nodes.length ? sys.hostName : undefined">
        <div class="res-grid">
          <Gauge :label="$t('ui.cpu')" :value="gCpu.pct" color="var(--brand)" :size="76" />
          <Gauge :label="$t('ui.memory')" :value="gMem.pct" color="var(--cyan)" :sub="gMem.sub" :size="76" />
          <Gauge :label="$t('ui.disk')" :value="gDsk.pct" color="var(--violet)" :sub="gDsk.sub" :size="76" />
          <Gauge :label="$t('ui.swap')" :value="gSwp.pct" color="var(--emerald)" :sub="gSwp.sub" :size="76" />
        </div>
      </DPanel>

      <DPanel v-if="tiles.server" :title="$t('ui.server')" :sub="sys.hostName ?? ''" :pad="0">
        <div class="srv-grid">
          <!-- The public address, as outside services see it (#345); with
               none found, the interfaces' best guess. The interfaces' own
               addresses are one hover away. <bdi dir="ltr">: under RTL an IPv6
               literal's "::" would otherwise reorder its groups. -->
          <div><div class="srv-k">IPv4</div><div class="srv-v mono" :title="addrTitle(sys.ipv4)"><bdi dir="ltr">{{ ip4 }}</bdi></div></div>
          <div><div class="srv-k">{{ $t('ui.cpu') }}</div><div class="srv-v" :title="sys.cpuType">{{ (sys.cpuCount ?? '—') + ' cores' }}</div></div>
          <!-- A whole row, under IPv4: half of one cuts most IPv6 addresses
               short, and a full-length one (SLAAC) still does not fit a narrow
               card, so it may wrap, after a colon. Only on a host that has one. -->
          <div v-if="ip6" class="srv-wide">
            <div class="srv-k">IPv6</div>
            <div class="srv-v srv-wrap mono" :title="addrTitle(sys.ipv6)"><bdi dir="ltr"><template v-for="(g, i) in v6Groups" :key="i">{{ g }}<template v-if="i < v6Groups.length - 1">:<wbr></template></template></bdi></div>
          </div>
          <div><div class="srv-k">{{ $t('ui.processMem') }}</div><div class="srv-v mono">{{ HumanReadable.sizeFormat(sbd.stats?.Alloc ?? 0) }}</div></div>
          <div><div class="srv-k">{{ $t('ui.uptime') }}</div><div class="srv-v mono">{{ uptime }}</div></div>
          <div><div class="srv-k">{{ $t('ui.panelLbl') }}</div><div class="srv-v mono" style="color: var(--brand);">{{ 'v' + (sys.appVersion ?? '—') }}</div></div>
          <div><div class="srv-k">{{ $t('ui.kernel') }}</div><div class="srv-v mono" :title="sbVersion">{{ sbVersion }}</div></div>
        </div>
        <div class="srv-status">
          <Chip v-if="sbd.running" color="emerald" dot>{{ $t('ui.singboxRunning') }}</Chip>
          <!-- Stopped on purpose and crashed are both running:false, and only
               one of them is something to go and fix. -->
          <Chip v-else-if="sbd.maintenance" color="amber" dot>{{ $t('ui.maintenance') }}</Chip>
          <Chip v-else color="rose" dot>sing-box · {{ $t('main.info.running') }}: {{ $t('no') }}</Chip>
          <Btn v-if="sbd.maintenance" variant="subtle" sm style="margin-inline-start: auto;" :loading="switching" @click="setMaintenance(false)">
            <Ico name="bolt" :size="14" /> {{ $t('ui.maintenanceEnd') }}
          </Btn>
          <template v-else>
            <Btn variant="subtle" sm style="margin-inline-start: auto;" :loading="switching" @click="setMaintenance(true)">
              <Ico name="pause" :size="14" /> {{ $t('ui.maintenanceStart') }}
            </Btn>
            <!-- No restart while out of service: the backend refuses it, so the
                 button could only turn red. -->
            <Btn variant="subtle" sm :loading="restarting" @click="restartSb">
              <Ico name="refresh" :size="14" /> {{ $t('ui.restart') }}
            </Btn>
          </template>
        </div>
      </DPanel>

      <DPanel v-if="tiles.keymetrics" :title="$t('ui.keymetrics')">
        <template #right>
          <Chip color="emerald" dot>{{ $t('ui.live') }}</Chip>
        </template>
        <div class="km-grid">
          <MetricItem
            icon="clients"
            :label="$t('ui.onlineClients')"
            :value="String(onlineUsers)"
            accent="var(--emerald)"
            :sub="`${data.clients.length} ${$t('objects.client')}`"
          />
          <MetricItem
            icon="download"
            :label="$t('stats.download')"
            :value="HumanReadable.sizeFormat(totalDown)"
            accent="var(--cyan)"
            :sub="`↓ ${HumanReadable.sizeFormat(netInNow)}/s`"
          />
          <MetricItem
            icon="upload"
            :label="$t('stats.upload')"
            :value="HumanReadable.sizeFormat(totalUp)"
            accent="var(--violet)"
            :sub="`↑ ${HumanReadable.sizeFormat(netOutNow)}/s`"
          />
          <MetricItem
            icon="inbound"
            :label="$t('ui.activeInbounds')"
            :value="`${onlineInbounds}/${data.inbounds.length}`"
            accent="var(--brand)"
            :sub="`${data.inbounds.length} ${$t('objects.inbound')}`"
          />
        </div>
      </DPanel>
    </div>

    <!-- traffic + protocol + network throughput (one row) -->
    <div v-if="mainCount > 0" class="main-grid" :style="{ '--main-cols': mainCount }">
      <DPanel v-if="tiles.traffic" :title="$t('ui.traffic')" :sub="$t('ui.trafficSub')">
        <template #right>
          <Chip color="emerald" dot>{{ $t('ui.live') }}</Chip>
        </template>
        <div style="display: flex; gap: 22px; margin-bottom: 12px; flex-wrap: wrap;">
          <Legend color="var(--brand)" :label="$t('stats.download')" :value="HumanReadable.sizeFormat(netInNow) + '/s'" />
          <Legend color="var(--emerald)" :label="$t('stats.upload')" :value="HumanReadable.sizeFormat(netOutNow) + '/s'" dashed />
        </div>
        <AreaChart :data="buf.netIn" :data2="buf.netOut" :height="180" :labels="trafficLabels" :value-formatter="netFmt" />
        <div class="mono" style="display: flex; justify-content: space-between; margin-top: 8px; font-size: 10.5px; color: var(--text-3);">
          <span v-for="l in trafficAxis" :key="l">{{ l }}</span>
        </div>
      </DPanel>

      <DPanel v-if="tiles.protocol" :title="$t('ui.protocolMix')" :sub="$t('ui.protocolSub')">
        <div v-if="protoMix.length === 0" style="font-size: 12.5px; color: var(--text-3);">{{ $t('noData') }}</div>
        <div v-else style="display: flex; align-items: center; gap: 18px; flex-wrap: wrap;">
          <div style="position: relative; flex: none;">
            <Donut :data="protoMix" :size="146" :thickness="17" />
            <div style="position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center;">
              <div class="mono" style="font-size: 22px; font-weight: 700; line-height: 1;">{{ onlineUsers }}</div>
              <div style="font-size: 10.5px; color: var(--text-3);">{{ $t('ui.sessions') }}</div>
            </div>
          </div>
          <div style="flex: 1; display: flex; flex-direction: column; gap: 9px; min-width: 120px;">
            <div v-for="p in protoMix" :key="p.name" style="display: flex; align-items: center; gap: 8px; font-size: 12.5px;">
              <span :style="{ width: '8px', height: '8px', borderRadius: '3px', background: p.color, flex: 'none' }" />
              <span style="flex: 1; color: var(--text-2); font-weight: 600;">{{ p.name }}</span>
              <span class="mono" style="color: var(--text-3);">{{ p.pct }}%</span>
            </div>
          </div>
        </div>
      </DPanel>

      <DPanel v-if="tiles.network" :title="$t('ui.networkThroughput')" :sub="`↓ ${HumanReadable.sizeFormat(netInNow)}/s · ↑ ${HumanReadable.sizeFormat(netOutNow)}/s`">
        <div class="net-grid">
          <div>
            <div style="display: flex; align-items: center; gap: 8px; font-size: 12px; color: var(--text-3); margin-bottom: 4px;">
              <span style="width: 8px; height: 8px; border-radius: 3px; background: var(--cyan);" />{{ $t('ui.inboundLbl') }}
            </div>
            <AreaChart :data="buf.netIn" color="var(--cyan)" :height="96" :labels="trafficLabels" :value-formatter="netFmt" />
          </div>
          <div>
            <div style="display: flex; align-items: center; gap: 8px; font-size: 12px; color: var(--text-3); margin-bottom: 4px;">
              <span style="width: 8px; height: 8px; border-radius: 3px; background: var(--violet);" />{{ $t('ui.outboundLbl') }}
            </div>
            <AreaChart :data="buf.netOut" color="var(--violet)" :height="96" :labels="trafficLabels" :value-formatter="netFmt" />
          </div>
        </div>
      </DPanel>
    </div>

    <!-- target sites traffic (global) -->
    <DPanel v-if="tiles.targetStats" :title="$t('ui.targetStats')" :sub="$t('ui.targetSitesSub')">
      <template #right>
        <div id="target-stats-header-actions" />
      </template>
      <TargetStatsTable toolbar-teleport="#target-stats-header-actions" />
    </DPanel>

    <!-- activity -->
    <DPanel v-if="tiles.activity" :title="$t('ui.activity')" :sub="$t('ui.activitySub')" :pad="0">
      <template #right>
        <Btn variant="subtle" sm @click="logsOpen = true">{{ $t('ui.viewLog') }} <Ico name="chevron" :size="14" /></Btn>
      </template>
      <div>
        <div v-if="changes.length === 0" style="padding: 16px 20px; font-size: 12.5px; color: var(--text-3);">{{ $t('noData') }}</div>
        <div
          v-for="(e, i) in changes"
          :key="e.id"
          :style="{ display: 'flex', alignItems: 'center', gap: '13px', padding: '12px 20px', borderTop: i ? '1px solid var(--line)' : 'none', flexWrap: 'wrap' }"
        >
          <span :style="{ width: '8px', height: '8px', borderRadius: '50%', background: actColor(e.action), flex: 'none', boxShadow: `0 0 0 4px color-mix(in srgb, ${actColor(e.action)} 18%, transparent)` }" />
          <span style="font-weight: 700; font-size: 13px;">{{ e.actor }}</span>
          <span style="font-size: 13px; color: var(--text-2); min-width: 0;">{{ actionLabel(e.action) }}</span>
          <Chip v-if="e.key" style="height: 22px;">{{ objectLabel(e.key) }}</Chip>
          <span class="mono" dir="ltr" style="margin-inline-start: auto; font-size: 11.5px; color: var(--text-3);">{{ e.time }}</span>
        </div>
      </div>
    </DPanel>

    <EmptyState
      v-if="allHidden"
      icon="settings"
      :title="$t('ui.tilesTitle')"
      :desc="$t('ui.customize')"
    />
  </div>
</template>

<script lang="ts" setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HttpUtils from '@/plugins/httputil'
import { liveSubscribe, type LiveSub } from '@/plugins/ws'
import { HumanReadable } from '@/plugins/utils'
import Data from '@/store/modules/data'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Chip from '@/components/ui/Chip.vue'
import DPanel from '@/components/ui/DPanel.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import AreaChart from '@/components/charts/AreaChart.vue'
import { requestChartRelayout } from '@/components/charts/useChart'
import Donut from '@/components/charts/Donut.vue'
import TilesMenu from './dashboard/TilesMenu.vue'
import Legend from './dashboard/Legend.vue'
import Gauge from '@/components/charts/Gauge.vue'
import MetricItem from './dashboard/MetricItem.vue'
import LogsModal from '@/layouts/drawers/LogsModal.vue'
import BackupModal from '@/layouts/drawers/BackupModal.vue'
import UsageStatsModal from '@/layouts/drawers/UsageStatsModal.vue'
import TargetStatsTable from '@/components/stats/TargetStatsTable.vue'
import { useNodeStatus } from './useNodeStatus'
import { loadTiles, saveTiles, defaultTiles } from './dashboard/tiles'

const { t, te, locale } = useI18n({ useScope: 'global' })
const data = Data()

/* ---------- tiles visibility ---------- */
const tiles = reactive(loadTiles())
const toggleTile = (id: string) => { tiles[id] = !tiles[id]; saveTiles(tiles) }
const resetTiles = () => { Object.assign(tiles, defaultTiles()); saveTiles(tiles) }
const topCount = computed(() => ['resources', 'server', 'keymetrics'].filter((i) => tiles[i]).length)
const mainCount = computed(() => ['traffic', 'protocol', 'network'].filter((i) => tiles[i]).length)
const allHidden = computed(() => Object.values(tiles).every((v) => !v))

// Toggling card visibility changes grid column width in the same row (e.g. hiding "Traffic" expands "Network Throughput", and showing it narrows it).
// ECharts does not automatically reflow with parent grid changes. After layout changes and DOM update, broadcast a resize event so all charts recalculate against new column widths,
// otherwise SVG charts won't follow and will overflow the card boundaries (issue #15).
watch([topCount, mainCount], () => { nextTick(requestChartRelayout) })

/* ---------- nodes tile ---------- */
const { rows: nodeRows } = useNodeStatus()

/* ---------- modals ---------- */
const logsOpen = ref(false)
const backupOpen = ref(false)
const usageOpen = ref(false)

/* ---------- live status via websocket push (server samples every 2s) ---------- */
const status = ref<any>({})
const sys = ref<any>({})
const sbd = computed(() => status.value.sbd ?? {})
const sbVersion = computed(() => sbd.value.version || '—')
// The public addresses ("pubip"): asked for apart from "sys" because the
// backend may wait on the internet the first time it is asked.
const pubip = ref<{ ipv4?: string; ipv6?: string }>({})
// Interface addresses come as "addr/len"; the prefix length is only noise on
// the card, so it shows the bare address and keeps the full list in the title.
const firstAddr = (list?: string[]) => list?.[0]?.split('/')[0] ?? ''
const addrTitle = (list?: string[]) => (list?.length ? list.join('\n') : undefined)
const ip4 = computed(() => pubip.value.ipv4 || firstAddr(sys.value.ipv4) || '—')
// The interfaces' IPv6 is only a stand-in when it is one the internet can
// reach: the backend lists global ones first, so a ULA first (fc00::/7: a
// sing-box TUN's fdfe:dcba:9876::1, a Docker network) means there is none, and
// the row stays away rather than offer an address nobody can use.
const isULA = (a: string) => /^f[cd][0-9a-f]{0,2}:/i.test(a)
const ip6 = computed(() => {
  if (pubip.value.ipv6) return pubip.value.ipv6
  const a = firstAddr(sys.value.ipv6)
  return isULA(a) ? '' : a
})
const v6Groups = computed(() => ip6.value.split(':'))

// Server status topic sampling period. Only used for rate calculation on the first tick (before timestamp baseline exists),
// subsequently calculated using actual interval from server timestamp t, not a polling period.
const FALLBACK_SAMPLE_SEC = 2
const BUF = 40
const buf = reactive({
  netIn: [] as number[],
  netOut: [] as number[],
  users: [] as number[],
  inbounds: [] as number[],
  // Timestamp (ms) for each rate point. Push cadence can vary (reconnections, dropouts); hardcoding 2s would cause
  // x-axis and tooltip labels to drift from real time, so label with actual timestamps.
  netAt: [] as number[],
})
let lastNet: { recv: number; sent: number } | null = null
let lastT: number | null = null

const push = (arr: number[], v: number) => { arr.push(v); if (arr.length > BUF) arr.shift() }

const onSample = (obj: any) => {
  if (!obj) return
  status.value = { ...status.value, ...obj }
  // Push includes server timestamp t (ms); convert rate using actual interval to prevent spikes during reconnection gaps
  const dtSec = Number.isFinite(obj.t) && lastT ? Math.max(0.5, (obj.t - lastT) / 1000) : FALLBACK_SAMPLE_SEC
  if (Number.isFinite(obj.t)) lastT = obj.t
  const net = obj.net
  // net.recv/sent may be missing (backend returns empty object when IO counters are unavailable)
  if (net && Number.isFinite(net.recv) && Number.isFinite(net.sent)) {
    // Only calculate rate with a baseline; first valid tick after recovery only rebuilds baseline to avoid counting accumulated gap deltas as single-tick rates
    if (lastNet) {
      push(buf.netIn, Math.max(0, (net.recv - lastNet.recv) / dtSec))
      push(buf.netOut, Math.max(0, (net.sent - lastNet.sent) / dtSec))
      push(buf.netAt, Number.isFinite(obj.t) ? obj.t : Date.now())
    }
    lastNet = { recv: net.recv, sent: net.sent }
  } else {
    // Counter interruption: invalidate baseline so the next tick enters the "rebuild baseline" branch, preventing NaN and rate spikes
    lastNet = null
  }
  push(buf.users, data.onlines.user?.length ?? 0)
  push(buf.inbounds, data.onlines.inbound?.length ?? 0)
}

const statusResources = () => {
  const r = ['net', 'sbd']
  if (tiles.resources) r.push('cpu', 'mem', 'dsk', 'swp')
  return r
}

const loadSys = async () => {
  const msg = await HttpUtils.get('api/status', { r: 'sys' })
  if (msg.success && msg.obj?.sys) sys.value = msg.obj.sys
}
// Only for the Server tile: asking makes the backend look itself up on the
// internet, which an operator who hid the tile has no use for.
const loadPubip = async () => {
  if (!tiles.server) return
  const msg = await HttpUtils.get('api/status', { r: 'pubip' })
  if (msg.success && msg.obj?.pubip) pubip.value = msg.obj.pubip
}
watch(() => tiles.server, on => { if (on) loadPubip() })

let live: LiveSub | null = null
onMounted(() => {
  loadSys()
  loadPubip()
  loadChanges()
  live = liveSubscribe({ topic: 'status', params: () => ({ r: statusResources() }), onData: onSample })
})
// Resource card toggle changes the metrics to collect; resubscribe to apply with new parameters
watch(() => tiles.resources, () => live?.resubscribe())
onBeforeUnmount(() => { live?.stop(); live = null })

/* ---------- derived live values ---------- */
const netInNow = computed(() => buf.netIn[buf.netIn.length - 1] ?? 0)
const netOutNow = computed(() => buf.netOut[buf.netOut.length - 1] ?? 0)
const onlineUsers = computed(() => data.onlines.user?.length ?? 0)
const onlineInbounds = computed(() => data.onlines.inbound?.length ?? 0)
const totalDown = computed(() => data.clients.reduce((a: number, c: any) => a + (c.down ?? 0), 0))
const totalUp = computed(() => data.clients.reduce((a: number, c: any) => a + (c.up ?? 0), 0))
const trafficAxis = computed(() => {
  // Label based on actual span between start and end timestamps, rather than "points * 2s"
  const at = buf.netAt
  if (at.length < 2) return []
  const span = Math.round((at[at.length - 1] - at[0]) / 1000)
  if (span <= 0) return []
  return [`-${span}s`, `-${Math.round(span * 0.75)}s`, `-${Math.round(span * 0.5)}s`, `-${Math.round(span * 0.25)}s`, 'now']
})

// Real-time chart tooltip: rate with units, labels use relative time (last point is now)
const netFmt = (v: number) => HumanReadable.sizeFormat(v) + '/s'
const trafficLabels = computed(() =>
  buf.netIn.map((_, i, a) => {
    if (i === a.length - 1) return 'now'
    const at = buf.netAt
    // Also based on actual time difference, so reconnection point won't be labeled as 2s ago
    if (at.length === a.length && at[at.length - 1] != null && at[i] != null) {
      return `-${Math.round((at[at.length - 1] - at[i]) / 1000)}s`
    }
    return `-${(a.length - 1 - i) * FALLBACK_SAMPLE_SEC}s`
  }),
)

const pctOf = (d: any) => (d && d.total ? Math.min(100, Math.ceil((d.current * 100) / d.total)) : 0)
const subOf = (d: any) => (d && d.total ? `${HumanReadable.sizeFormat(d.current, 0)} / ${HumanReadable.sizeFormat(d.total, 0)}` : '')
const gCpu = computed(() => ({ pct: Math.ceil(status.value.cpu ?? 0) }))
const gMem = computed(() => ({ pct: pctOf(status.value.mem), sub: subOf(status.value.mem) }))
const gDsk = computed(() => ({ pct: pctOf(status.value.dsk), sub: subOf(status.value.dsk) }))
const gSwp = computed(() => ({ pct: pctOf(status.value.swp), sub: subOf(status.value.swp) }))

const uptime = computed(() =>
  sys.value.bootTime ? HumanReadable.formatSecond(Date.now() / 1000 - sys.value.bootTime) : '—'
)

/* ---------- protocol mix (clients per inbound protocol) ---------- */
const PALETTE = ['var(--brand)', 'var(--cyan)', 'var(--violet)', 'var(--emerald)', 'var(--amber)', 'var(--text-3)']
const protoMix = computed(() => {
  const typeById = new Map<number, string>(data.inbounds.map((i: any) => [i.id, i.type]))
  const byType: Record<string, number> = {}
  for (const c of data.clients) {
    if (!c.enable) continue
    const types = new Set((c.inbounds ?? []).map((id: number) => typeById.get(id)).filter(Boolean))
    for (const tp of types) byType[tp as string] = (byType[tp as string] ?? 0) + 1
  }
  const entries = Object.entries(byType).sort((a, b) => b[1] - a[1])
  const top = entries.slice(0, 5)
  const rest = entries.slice(5).reduce((a, e) => a + e[1], 0)
  if (rest > 0) top.push([t('ui.none'), rest] as any)
  const total = top.reduce((a, e) => a + e[1], 0) || 1
  return top.map(([name, value], i) => ({
    name,
    value,
    pct: Math.round((value / total) * 100),
    color: PALETTE[i % PALETTE.length],
  }))
})

/* ---------- activity (changes log) ---------- */
const changes = ref<any[]>([])
const loadChanges = async () => {
  const msg = await HttpUtils.get('api/changes', { a: '', k: '', c: 6 })
  if (msg.success && Array.isArray(msg.obj)) {
    const l = String(locale.value) == 'fa' ? 'fa-IR' : 'en-US'
    changes.value = msg.obj.map((c: any) => ({
      id: c.id,
      actor: c.Actor,
      action: c.action,
      key: c.key,
      time: new Date(Number(c.dateTime) * 1000).toLocaleTimeString(l, { hour: '2-digit', minute: '2-digit' }),
    }))
  }
}

const ACT_COLORS: Record<string, string> = {
  add: 'var(--emerald)', new: 'var(--emerald)',
  del: 'var(--rose)', delete: 'var(--rose)',
  edit: 'var(--brand)', set: 'var(--brand)', update: 'var(--brand)',
  restart: 'var(--amber)', reset: 'var(--amber)',
}
const actColor = (a: string) => ACT_COLORS[a] ?? 'var(--brand)'
const actionLabel = (a: string) => (te('actions.' + a) ? t('actions.' + a) : a)
const objectLabel = (k: string) => (te('objects.' + k) ? t('objects.' + k) : k)

/* ---------- restart sing-box ---------- */
const restarting = ref(false)
const restartSb = async () => {
  restarting.value = true
  await HttpUtils.post('api/restartSb', {})
  restarting.value = false
}

/* ---------- maintenance ---------- */
// No local copy of the flag: the panel already samples status every 2s, so
// the chip follows the server. An optimistic one would disagree with it
// whenever another session or a panel restart moved the switch.
const switching = ref(false)
const setMaintenance = async (enable: boolean) => {
  switching.value = true
  await HttpUtils.post('api/maintenance', { enable })
  switching.value = false
}
</script>

<style scoped>
.top-grid { display: grid; grid-template-columns: repeat(var(--top-cols, 3), minmax(0, 1fr)); gap: 14px; }
.res-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px 18px; height: 100%; align-content: center; }
.km-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; height: 100%; }
.srv-grid { display: grid; flex: 1; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 13px 14px; padding: 16px 20px; }
.srv-wide { grid-column: 1 / -1; }
.srv-v.srv-wrap { white-space: normal; }
.srv-k { font-size: 10.5px; color: var(--text-3); margin-bottom: 3px; }
.srv-v { font-size: 14px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.srv-status { display: flex; align-items: center; gap: 10px; padding: 13px 20px; border-top: 1px solid var(--line); }
.node-sync { color: var(--amber); font-size: 12px; margin-top: 3px; }
.node-list { container-type: inline-size; }
.node-row {
  display: grid; grid-template-columns: minmax(0, 2fr) 0.6fr 2fr 0.9fr 1fr;
  align-items: center; gap: 12px; padding: 13px 20px; font-size: 12.5px;
}
.node-row + .node-row { border-top: 1px solid var(--line); }
.node-row > div { min-width: 0; overflow-wrap: anywhere; }
.node-heading { display: flex; align-items: center; gap: 8px; font-size: 13px; }
.node-heading strong, .node-address { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.node-address, .node-usage { color: var(--text-3); font-size: 11.5px; }
.node-address { margin-top: 3px; }
.node-usage { display: inline-block; margin-inline-start: 6px; }
@container (max-width: 720px) {
  .node-row { grid-template-columns: 1fr 1.6fr; padding: 14px 16px; }
  .node-identity { grid-column: 1 / -1; }
  .node-heading { justify-content: space-between; }
  .node-usage { display: block; margin: 3px 0 0; }
}
.main-grid { display: grid; grid-template-columns: repeat(var(--main-cols, 3), minmax(0, 1fr)); gap: 18px; }
/* minmax(0, 1fr): bare 1fr min is auto; fixed width of ECharts SVG would expand columns and prevent shrinking (#15) */
.net-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 14px; }
@media (max-width: 1180px) {
  .top-grid { grid-template-columns: 1fr 1fr !important; }
  .main-grid { grid-template-columns: repeat(2, minmax(0, 1fr)) !important; }
}
@media (max-width: 820px) {
  .top-grid { grid-template-columns: 1fr !important; }
  .main-grid { grid-template-columns: minmax(0, 1fr) !important; }
}
</style>
