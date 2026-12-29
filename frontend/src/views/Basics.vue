<template>
  <div class="page-stack fade-up" style="gap: 14px; max-width: 880px;">
    <!-- toolbar -->
    <div v-if="!failed" class="toolbar" style="justify-content: center;">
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
      <!-- ===================== Log ===================== -->
      <div class="card panel">
        <div class="panel-head">{{ $t('basic.log.title') }}</div>
        <div class="panel-body">
          <div class="field-grid">
            <Field :label="$t('basic.log.level')" :mb="0">
              <Select v-model="logLevel">
                <option value="">{{ $t('ui.none') }}</option>
                <option v-for="l in levels" :key="l" :value="l">{{ l }}</option>
              </Select>
            </Field>
            <Field :label="$t('basic.log.output')" :mb="0">
              <input class="input mono" v-model="appConfig.log.output" />
            </Field>
          </div>
          <div class="switch-row">
            <SwitchLabel v-model="logDisabled" :label="$t('disable')" />
            <SwitchLabel v-model="logTimestamp" :label="$t('basic.log.timestamp')" />
          </div>
        </div>
      </div>

      <!-- ===================== NTP ===================== -->
      <div class="card panel">
        <div class="panel-head">{{ $t('ui.ntp') }}</div>
        <div class="panel-body">
          <div style="margin-bottom: 14px;"><SwitchLabel v-model="enableNtp" :label="$t('enable')" /></div>
          <template v-if="appConfig.ntp?.enabled">
            <div class="field-grid">
              <Field :label="$t('out.addr')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.server" />
              </Field>
              <Field :label="$t('out.port')" :mb="0">
                <input class="input mono" type="number" min="1" v-model="ntpPort" />
              </Field>
              <Field :label="$t('ruleset.interval')" :hint="$t('date.m')" :mb="0">
                <input class="input mono" type="number" min="0" v-model.number="ntpInterval" />
              </Field>
            </div>

            <!-- dial options (same field set as the old shared Dial sub-form) -->
            <div class="sub-label">{{ $t('objects.dial') }}</div>
            <div class="field-grid">
              <Field v-if="optDetour" :label="$t('dial.detourText')" :mb="0">
                <Select v-model="appConfig.ntp.detour">
                  <option v-for="tag in outboundTags" :key="tag" :value="tag">{{ tag }}</option>
                </Select>
              </Field>
              <Field v-if="optBind" :label="$t('dial.bindIf')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.bind_interface" />
              </Field>
              <Field v-if="optIPV4" :label="$t('dial.bindIp4')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.inet4_bind_address" />
              </Field>
              <Field v-if="optIPV6" :label="$t('dial.bindIp6')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.inet6_bind_address" />
              </Field>
              <Field v-if="optRM" label="Linux Routing Mark" :mb="0">
                <input class="input mono" type="number" min="0" v-model="routingMark" />
              </Field>
              <Field v-if="optCT" :label="$t('dial.connTimeout')" :hint="$t('date.s')" :mb="0">
                <input class="input mono" type="number" min="1" v-model="connectTimeout" />
              </Field>
              <Field v-if="optTcpKeepAlive" :label="$t('dial.tcpKeepAlive')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.tcp_keep_alive" />
              </Field>
              <Field v-if="optTcpKeepAlive" :label="$t('dial.tcpKeepAliveInterval')" :mb="0">
                <input class="input mono" v-model="appConfig.ntp.tcp_keep_alive_interval" />
              </Field>
              <Field v-if="optDR" :label="$t('dial.domainResolver')" :mb="0">
                <Select v-model="appConfig.ntp.domain_resolver">
                  <option v-for="tag in dialDnsTags" :key="tag" :value="tag">{{ tag }}</option>
                </Select>
              </Field>
            </div>
            <div v-if="optBindNoPort || optRA || optTCP || optUDP || optTcpKeepAlive" class="switch-row">
              <SwitchLabel v-if="optBindNoPort" v-model="bindNoPort" :label="$t('dial.bindNoPort')" />
              <SwitchLabel v-if="optRA" v-model="reuseAddr" :label="$t('dial.reuseAddr')" />
              <SwitchLabel v-if="optTCP" v-model="tcpFastOpen" label="TCP Fast Open" />
              <SwitchLabel v-if="optTCP" v-model="tcpMultiPath" label="TCP Multi Path" />
              <SwitchLabel v-if="optUDP" v-model="udpFragment" label="UDP Fragment" />
              <SwitchLabel v-if="optTcpKeepAlive" v-model="disableTcpKeepAlive" :label="$t('dial.disableTcpKeepAlive')" />
            </div>
            <div style="display: flex; justify-content: flex-end; margin-top: 14px;">
              <Pop :min-width="240" direction="up">
                <template #trigger="{ toggle }">
                  <Btn variant="subtle" sm @click="toggle">{{ $t('dial.options') }} <Ico name="chevronDown" :size="14" /></Btn>
                </template>
                <label class="pop-item" @click.prevent="optDetour = !optDetour"><Toggle :model-value="optDetour" style="pointer-events: none;" /> {{ $t('listen.detour') }}</label>
                <label class="pop-item" @click.prevent="optBind = !optBind"><Toggle :model-value="optBind" style="pointer-events: none;" /> {{ $t('dial.bindIf') }}</label>
                <label class="pop-item" @click.prevent="optIPV4 = !optIPV4"><Toggle :model-value="optIPV4" style="pointer-events: none;" /> {{ $t('dial.bindIp4') }}</label>
                <label class="pop-item" @click.prevent="optIPV6 = !optIPV6"><Toggle :model-value="optIPV6" style="pointer-events: none;" /> {{ $t('dial.bindIp6') }}</label>
                <label class="pop-item" @click.prevent="optBindNoPort = !optBindNoPort"><Toggle :model-value="optBindNoPort" style="pointer-events: none;" /> {{ $t('dial.bindNoPort') }}</label>
                <label class="pop-item" @click.prevent="optRM = !optRM"><Toggle :model-value="optRM" style="pointer-events: none;" /> Routing Mark</label>
                <label class="pop-item" @click.prevent="optRA = !optRA"><Toggle :model-value="optRA" style="pointer-events: none;" /> {{ $t('dial.reuseAddr') }}</label>
                <label class="pop-item" @click.prevent="optTCP = !optTCP"><Toggle :model-value="optTCP" style="pointer-events: none;" /> {{ $t('listen.tcpOptions') }}</label>
                <label class="pop-item" @click.prevent="optUDP = !optUDP"><Toggle :model-value="optUDP" style="pointer-events: none;" /> {{ $t('listen.udpOptions') }}</label>
                <label class="pop-item" @click.prevent="optCT = !optCT"><Toggle :model-value="optCT" style="pointer-events: none;" /> {{ $t('dial.connTimeout') }}</label>
                <label class="pop-item" @click.prevent="optTcpKeepAlive = !optTcpKeepAlive"><Toggle :model-value="optTcpKeepAlive" style="pointer-events: none;" /> {{ $t('dial.tcpKeepAlive') }}</label>
                <label class="pop-item" @click.prevent="optDR = !optDR"><Toggle :model-value="optDR" style="pointer-events: none;" /> {{ $t('dial.domainResolver') }}</label>
              </Pop>
            </div>
          </template>
        </div>
      </div>

      <!-- ===================== Experimental ===================== -->
      <div class="card panel">
        <div class="panel-head">{{ $t('ui.experimental') }}</div>
        <div class="panel-body">
          <!-- Cache file -->
          <div class="sub-label" style="margin-top: 0;">{{ $t('ui.cacheFile') }}</div>
          <div style="margin-bottom: 12px;"><SwitchLabel v-model="enableCacheFile" :label="$t('enable')" /></div>
          <template v-if="appConfig.experimental.cache_file">
            <div class="field-grid">
              <Field :label="$t('transport.path')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.cache_file.path" />
              </Field>
              <Field :label="$t('ui.cacheId')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.cache_file.cache_id" />
              </Field>
            </div>
            <div style="display: flex; flex-wrap: wrap; gap: 16px; margin-top: 12px;">
              <SwitchLabel v-model="storeFakeip" :label="$t('basic.exp.storeFakeIp')" />
              <SwitchLabel v-model="storeDns" :label="$t('basic.exp.storeDns')" />
            </div>
          </template>

          <!-- Clash API -->
          <div class="sub-label">{{ $t('ui.clashApi') }}</div>
          <div style="margin-bottom: 12px;"><SwitchLabel v-model="enableClashApi" :label="$t('enable')" /></div>
          <template v-if="appConfig.experimental.clash_api">
            <div class="field-grid">
              <Field :label="$t('basic.exp.extController')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.clash_api.external_controller" />
              </Field>
              <Field :label="$t('basic.exp.secret')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.clash_api.secret" />
              </Field>
              <Field :label="$t('basic.exp.extUi')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.clash_api.external_ui" />
              </Field>
              <Field :label="$t('basic.exp.extUiDownloadUrl')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.clash_api.external_ui_download_url" />
              </Field>
              <Field :label="$t('basic.exp.extUiDownloadDetour')" :mb="0">
                <Select v-model="extUiDownloadDetour">
                  <option value="">{{ $t('ui.none') }}</option>
                  <option v-for="tag in outboundTags" :key="tag" :value="tag">{{ tag }}</option>
                </Select>
              </Field>
              <Field :label="$t('basic.exp.defaultMode')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.clash_api.default_mode" />
              </Field>
              <Field :label="$t('basic.exp.allowOrigin') + ' ' + $t('commaSeparated')" :mb="0">
                <input class="input mono" v-model="origin" />
              </Field>
            </div>
            <div style="margin-top: 12px;"><SwitchLabel v-model="allowPrivateNetwork" :label="$t('basic.exp.allowPrivate')" /></div>
          </template>

          <!-- V2Ray API -->
          <div class="sub-label">{{ $t('ui.v2rayApi') }}</div>
          <div class="switch-row" style="margin-top: 0; margin-bottom: 12px;">
            <SwitchLabel v-model="enableV2rayApi" :label="$t('enable')" />
            <SwitchLabel v-if="appConfig.experimental.v2ray_api" v-model="appConfig.experimental.v2ray_api.stats.enabled" :label="$t('stats.enable')" />
          </div>
          <template v-if="appConfig.experimental.v2ray_api">
            <div class="field-grid">
              <Field :label="$t('objects.listen')" :mb="0">
                <input class="input mono" v-model="appConfig.experimental.v2ray_api.listen" />
              </Field>
            </div>
            <div v-if="appConfig.experimental.v2ray_api.stats?.enabled" class="field-grid" style="margin-top: 14px;">
              <ChipSelect v-model="appConfig.experimental.v2ray_api.stats.inbounds" :options="inboundOptions" :label="$t('pages.inbounds')" :placeholder="$t('ui.selectHint')" />
              <ChipSelect v-model="appConfig.experimental.v2ray_api.stats.outbounds" :options="outboundOptions" :label="$t('pages.outbounds')" :placeholder="$t('ui.selectHint')" />
              <ChipSelect v-model="appConfig.experimental.v2ray_api.stats.users" :options="clientOptions" :label="$t('pages.clients')" :placeholder="$t('ui.selectHint')" />
            </div>
          </template>

          <!-- Debug -->
          <div class="sub-label">{{ $t('ui.debug') }}</div>
          <div style="margin-bottom: 12px;"><SwitchLabel v-model="enableDebug" :label="$t('enable')" /></div>
          <template v-if="appConfig.experimental.debug">
            <div class="field-grid">
              <Field :label="$t('objects.listen')" :mb="0">
                <input class="input mono" v-model="debugListen" placeholder="127.0.0.1:6060" />
              </Field>
              <Field :label="$t('types.oomKiller.memoryLimit')" :mb="0">
                <input class="input mono" v-model="debugMemoryLimit" placeholder="200mb" />
              </Field>
              <Field :label="$t('basic.exp.gcPercent')" :mb="0">
                <input class="input mono" type="number" step="1" v-model.number="debugGcPercent" placeholder="100" />
              </Field>
            </div>
            <MHint v-if="debugListenPublic" style="margin-top: 12px;">{{ $t('basic.exp.debugPublic') }}</MHint>
          </template>
        </div>
      </div>

      <!-- ================ HTTP clients ================ -->
      <!-- Shared transports for everything sing-box downloads: remote
           rule-sets, the API dashboard, certificate providers. Each is
           referenced by its tag. -->
      <div class="card panel">
        <div class="panel-head">{{ $t('httpClient.title') }} <HttpClientDocs /></div>
        <div class="panel-body">
          <div class="toolbar" style="justify-content: flex-start; margin-bottom: 10px;">
            <Btn variant="primary" sm @click="showHttpClient(-1)">
              <Ico name="plus" :size="15" /> {{ $t('actions.add') }}
            </Btn>
          </div>
          <MHint v-if="httpClients.length == 0">{{ $t('httpClient.none') }}</MHint>
          <div v-for="(client, index) in httpClients" :key="client.tag" class="hc-row">
            <span class="mono" style="flex: 1;">{{ client.tag }}</span>
            <span style="color: var(--text-3); font-size: 12px;">{{ versionName(client.version) }}</span>
            <span style="color: var(--text-3); font-size: 12px;">{{ client.detour ?? '-' }}</span>
            <CardBtn icon="edit" :title="$t('actions.edit')" @click="showHttpClient(index)" />
            <CardBtn icon="trash" border danger :title="$t('actions.del')" @click="delHttpClient(index)" />
          </div>
        </div>
      </div>
    </template>
  </div>

  <HttpClientDrawer
    :open="httpClientDrawer.open"
    :index="httpClientDrawer.index"
    :data="httpClientDrawer.data"
    :tags="httpClientTags"
    @close="httpClientDrawer.open = false"
    @save="saveHttpClient"
  />
</template>

<script lang="ts" setup>
import Select from '@/components/ui/Select.vue'
import { computed, ref } from 'vue'
import Data from '@/store/modules/data'
import { Ntp } from '@/types/config'
import { useConfigDraft } from '@/plugins/useConfigDraft'
import ConfigConflict from '@/components/ConfigConflict.vue'
import { textField } from '@/plugins/formField'
import Btn from '@/components/ui/Btn.vue'
import Ico from '@/components/ui/Ico.vue'
import Field from '@/components/ui/Field.vue'
import Pop from '@/components/ui/Pop.vue'
import Toggle from '@/components/ui/Toggle.vue'
import SwitchLabel from '@/components/ui/SwitchLabel.vue'
import ChipSelect from '@/components/ui/ChipSelect.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import MHint from '@/components/ui/MHint.vue'
import CardBtn from '@/components/ui/CardBtn.vue'
import HttpClientDocs from '@/components/HttpClientDocs.vue'
import HttpClientDrawer from '@/layouts/drawers/basics/HttpClientDrawer.vue'
import { HttpClient } from '@/types/httpClient'

const { appConfig, loading, ready, failed, unchanged, conflicts, resolveConflict, saveConfig } =
  useConfigDraft(Data(), 'basics', () => httpClientDrawer.value.open)

// ---------------- HTTP clients ----------------
// They live at the top level of the config, beside log and dns, and are saved
// with the rest of this page rather than on their own.
// Reading must not write: this computed is evaluated during render, after
// the draft has been initialized, so seeding the key here would leave the two
// differing by one key and light up the Save button on a page nobody edited.
// The list is created only when something is actually added to it.
const httpClients = computed((): HttpClient[] => {
  const list = (<any>appConfig.value).http_clients
  return Array.isArray(list) ? list : []
})

const httpClientList = (): HttpClient[] => {
  const config = <any>appConfig.value
  if (!Array.isArray(config.http_clients)) config.http_clients = []
  return config.http_clients
}

const httpClientTags = computed((): string[] => httpClients.value.map((c) => c.tag))

const versionNames: Record<string, string> = { 0: 'Auto', 1: 'HTTP/1.1', 2: 'HTTP/2', 3: 'HTTP/3' }
const versionName = (version?: number): string => versionNames[version ?? 0] ?? 'Auto'

const httpClientDrawer = ref({ open: false, index: -1, data: '' })

const showHttpClient = (index: number) => {
  httpClientDrawer.value.index = index
  httpClientDrawer.value.data = index == -1 ? '' : JSON.stringify(httpClients.value[index])
  httpClientDrawer.value.open = true
}

const saveHttpClient = (data: HttpClient) => {
  const list = httpClientList()
  if (httpClientDrawer.value.index == -1) list.push(data)
  else list[httpClientDrawer.value.index] = data
  httpClientDrawer.value.open = false
}

const delHttpClient = (index: number) => { httpClientList().splice(index, 1) }

const inboundTags = computed((): string[] => Data().inboundTags)

const clientNames = computed((): string[] => {
  const clients = <any[]>Data().clients
  return clients?.map(c => c.name)
})

const outboundTags = computed((): string[] => Data().outboundTags)

const toOptions = (tags: string[]) => (tags ?? []).map(t => ({ title: t, value: t }))
const inboundOptions = computed(() => toOptions(inboundTags.value))
const outboundOptions = computed(() => toOptions(outboundTags.value))
const clientOptions = computed(() => toOptions(clientNames.value))

const levels = ["trace", "debug", "info", "warn", "error", "fatal", "panic"]

/* ---------------- log ---------------- */
const logLevel = computed({
  get: () => appConfig.value.log?.level ?? '',
  set: (v: string) => { if (v) appConfig.value.log.level = v; else delete appConfig.value.log.level }
})

const logDisabled = computed({
  get: () => appConfig.value.log?.disabled ?? false,
  set: (v: boolean) => { appConfig.value.log.disabled = v }
})

const logTimestamp = computed({
  get: () => appConfig.value.log?.timestamp ?? false,
  set: (v: boolean) => { appConfig.value.log.timestamp = v }
})

/* ---------------- ntp ---------------- */
const enableNtp = computed({
  get() { return appConfig.value.ntp?.enabled ?? false },
  set(v: boolean) {
    if (v) {
      appConfig.value.ntp = <Ntp>{ enabled: true, server: 'time.apple.com', server_port: 123, interval: '30m' }
    } else { appConfig.value.ntp = <Ntp>{} }
  }
})

const ntpPort = computed({
  get: (): any => appConfig.value.ntp?.server_port ?? '',
  set: (v: any) => {
    if (!appConfig.value.ntp) return
    const n = parseInt(v)
    if (!isNaN(n)) appConfig.value.ntp.server_port = n
    else delete appConfig.value.ntp.server_port
  }
})

const ntpInterval = computed({
  get(): any { return appConfig.value.ntp?.interval ? parseInt(appConfig.value.ntp?.interval.replace('m', '')) : null },
  set(v: number) { if (appConfig.value.ntp) v > 0 ? appConfig.value.ntp.interval = v + 'm' : delete appConfig.value.ntp.interval }
})

/* ---------------- ntp dial (mirrors the old shared Dial.vue) ---------------- */
const dialDnsTags = computed((): string[] => Data().config.dns?.servers?.map((d: any) => d.tag) ?? [])

const connectTimeout = computed({
  get: () => appConfig.value.ntp?.connect_timeout ? parseInt(appConfig.value.ntp.connect_timeout.replace('s', '')) : 5,
  set: (v: number) => { if (appConfig.value.ntp) appConfig.value.ntp.connect_timeout = v > 0 ? v + 's' : '5s' }
})

const routingMark = computed({
  get: () => appConfig.value.ntp?.routing_mark ?? 0,
  set: (v: number) => { if (appConfig.value.ntp) appConfig.value.ntp.routing_mark = v > 0 ? v : 0 }
})

const optDetour = computed({
  get: () => appConfig.value.ntp?.detour != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.detour = outboundTags.value[0] ?? '' : delete d.detour }
})

const optBind = computed({
  get: () => appConfig.value.ntp?.bind_interface != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.bind_interface = '' : delete d.bind_interface }
})

const optIPV4 = computed({
  get: () => appConfig.value.ntp?.inet4_bind_address != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.inet4_bind_address = '' : delete d.inet4_bind_address }
})

const optIPV6 = computed({
  get: () => appConfig.value.ntp?.inet6_bind_address != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.inet6_bind_address = '' : delete d.inet6_bind_address }
})

const optBindNoPort = computed({
  get: () => appConfig.value.ntp?.bind_address_no_port != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.bind_address_no_port = true : delete d.bind_address_no_port }
})

const optTcpKeepAlive = computed({
  get: () => {
    const d = appConfig.value.ntp
    return d?.disable_tcp_keep_alive != undefined || d?.tcp_keep_alive != undefined || d?.tcp_keep_alive_interval != undefined
  },
  set: (v: boolean) => {
    const d = appConfig.value.ntp
    if (!d) return
    if (v) {
      d.tcp_keep_alive = '5m'
      d.tcp_keep_alive_interval = '75s'
    } else {
      delete d.disable_tcp_keep_alive
      delete d.tcp_keep_alive
      delete d.tcp_keep_alive_interval
    }
  }
})

const optRM = computed({
  get: () => appConfig.value.ntp?.routing_mark != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.routing_mark = 0 : delete d.routing_mark }
})

const optRA = computed({
  get: () => appConfig.value.ntp?.reuse_addr != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.reuse_addr = true : delete d.reuse_addr }
})

const optTCP = computed({
  get: () => appConfig.value.ntp?.tcp_fast_open != undefined && appConfig.value.ntp?.tcp_multi_path != undefined,
  set: (v: boolean) => {
    const d = appConfig.value.ntp
    if (!d) return
    if (v) {
      d.tcp_fast_open = false
      d.tcp_multi_path = false
    } else {
      delete d.tcp_fast_open
      delete d.tcp_multi_path
    }
  }
})

const optUDP = computed({
  get: () => appConfig.value.ntp?.udp_fragment != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.udp_fragment = true : delete d.udp_fragment }
})

const optCT = computed({
  get: () => appConfig.value.ntp?.connect_timeout != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; v ? d.connect_timeout = '5s' : delete d.connect_timeout }
})

const optDR = computed({
  get: () => appConfig.value.ntp?.domain_resolver != undefined,
  set: (v: boolean) => { const d = appConfig.value.ntp; if (!d) return; d.domain_resolver = v ? dialDnsTags.value[0] ?? '' : undefined }
})

const bindNoPort = computed({
  get: () => appConfig.value.ntp?.bind_address_no_port ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.bind_address_no_port = v }
})

const reuseAddr = computed({
  get: () => appConfig.value.ntp?.reuse_addr ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.reuse_addr = v }
})

const tcpFastOpen = computed({
  get: () => appConfig.value.ntp?.tcp_fast_open ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.tcp_fast_open = v }
})

const tcpMultiPath = computed({
  get: () => appConfig.value.ntp?.tcp_multi_path ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.tcp_multi_path = v }
})

const udpFragment = computed({
  get: () => appConfig.value.ntp?.udp_fragment ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.udp_fragment = v }
})

const disableTcpKeepAlive = computed({
  get: () => appConfig.value.ntp?.disable_tcp_keep_alive ?? false,
  set: (v: boolean) => { if (appConfig.value.ntp) appConfig.value.ntp.disable_tcp_keep_alive = v }
})

/* ---------------- experimental ---------------- */
const enableCacheFile = computed({
  get() { return appConfig.value.experimental.cache_file?.enabled ?? false },
  set(v: boolean) {
    if (v) {
      appConfig.value.experimental.cache_file = { enabled: true }
    } else { delete appConfig.value.experimental.cache_file }
  }
})

const storeDns = computed({
  get: () => appConfig.value.experimental.cache_file?.store_dns ?? false,
  set: (v: boolean) => { if (appConfig.value.experimental.cache_file) appConfig.value.experimental.cache_file.store_dns = v }
})
const storeFakeip = computed({
  get: () => appConfig.value.experimental.cache_file?.store_fakeip ?? false,
  set: (v: boolean) => { if (appConfig.value.experimental.cache_file) appConfig.value.experimental.cache_file.store_fakeip = v }
})

const enableClashApi = computed({
  get() { return appConfig.value.experimental.clash_api != undefined },
  set(v: boolean) { appConfig.value.experimental.clash_api = v ? { external_controller: '127.0.0.1:9090' } : undefined }
})

const extUiDownloadDetour = computed({
  get: () => appConfig.value.experimental.clash_api?.external_ui_download_detour ?? '',
  set: (v: string) => {
    const c = appConfig.value.experimental.clash_api
    if (!c) return
    if (v) c.external_ui_download_detour = v
    else delete c.external_ui_download_detour
  }
})

const allowPrivateNetwork = computed({
  get: () => appConfig.value.experimental.clash_api?.access_control_allow_private_network ?? false,
  set: (v: boolean) => { if (appConfig.value.experimental.clash_api) appConfig.value.experimental.clash_api.access_control_allow_private_network = v }
})

const enableV2rayApi = computed({
  get() { return appConfig.value.experimental.v2ray_api != undefined },
  set(v: boolean) { appConfig.value.experimental.v2ray_api = v ? { listen: '127.0.0.1:8080', stats: { enabled: false, inbounds: [], outbounds: [], users: [] } } : undefined }
})

const enableDebug = computed({
  get() { return appConfig.value.experimental.debug != undefined },
  set(v: boolean) { appConfig.value.experimental.debug = v ? {} : undefined }
})

// The fields render behind v-if on the debug block, so it exists when written.
const debugOwner = () => appConfig.value.experimental.debug
const debugListen = textField(debugOwner, 'listen')
const debugMemoryLimit = textField(debugOwner, 'memory_limit')

// v-model.number hands back "" for an emptied box. A fraction is stored as typed
// and the save refuses it: sing-box takes an integer.
const debugGcPercent = computed({
  get: () => appConfig.value.experimental.debug?.gc_percent ?? '',
  set: (v: number | string) => {
    const debug = appConfig.value.experimental.debug
    if (!debug) return
    if (typeof v == 'number' && !isNaN(v)) debug.gc_percent = v
    else delete debug.gc_percent
  },
})

// The names the stock /etc/hosts of the common distributions maps to loopback.
// Not *.localhost: Go's resolver makes no such promise for those.
const loopbackNames = ['localhost', 'localhost.localdomain', 'ip6-localhost', 'ip6-loopback']

// The debug endpoints carry no authentication, and a heap profile holds every
// client's credentials. Anything but a loopback host -- an empty one, as in
// ":6060", is every interface -- serves them to whoever can reach the port.
const debugListenPublic = computed(() => {
  const listen = appConfig.value.experimental.debug?.listen
  if (!listen) return false
  let host = listen
  if (listen.startsWith('[')) host = listen.slice(0, listen.indexOf(']') + 1)
  else if (listen.includes(':')) host = listen.slice(0, listen.lastIndexOf(':'))
  if (host == '') return true
  // URL spells an address one way: an expanded IPv6 such as 0:0:0:0:0:0:0:1
  // comes back as [::1], a v4-mapped one in hex (::ffff:127.0.0.1 is
  // [::ffff:7f00:1]), and the host lower-cased. One it cannot read is warned
  // about rather than vouched for.
  try {
    host = new URL('http://' + host).hostname.replace(/\.$/, '')
  } catch {
    return true
  }
  return !(loopbackNames.includes(host) || host == '[::1]' || /^127\./.test(host) || /^\[::ffff:7f[0-9a-f]{2}:/.test(host))
})

const origin = computed({
  get() {
    return appConfig.value.experimental.clash_api?.access_control_allow_origin &&
      appConfig.value.experimental.clash_api.access_control_allow_origin.length > 0 ? appConfig.value.experimental.clash_api.access_control_allow_origin.join(',') : ''
  },
  set(v: string) {
    if (appConfig.value.experimental.clash_api?.access_control_allow_origin)
      appConfig.value.experimental.clash_api.access_control_allow_origin = v.length > 0 ? v.split(',') : undefined
  }
})
</script>

<style scoped>
.panel { padding: 0; overflow: hidden; }
.hc-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 0;
  border-bottom: 1px solid var(--line);
}
.hc-row:last-child { border-bottom: none; }

.panel-head {
  display: flex; align-items: center; gap: 10px;
  padding: 15px 18px;
  color: var(--text); font-size: 14px; font-weight: 700;
}
.panel-body { padding: 16px 18px 18px; border-top: 1px solid var(--line); }
.sub-label {
  font-size: 12px; font-weight: 700; color: var(--text-3);
  letter-spacing: .04em; text-transform: uppercase;
  margin: 16px 0 10px;
}
.switch-row { display: flex; align-items: center; gap: 24px; margin-top: 16px; flex-wrap: wrap; }
</style>
