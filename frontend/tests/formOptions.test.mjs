import assert from 'node:assert/strict'
import { test } from 'node:test'
import { resolve } from 'node:path'
import { computed, reactive } from 'vue'
import { runnerImport } from 'vite'
import { optionEnabled, setOption, tunRedirectFields, tunRouteFields } from '../src/plugins/formOptions.ts'
import { createOutbound } from '../src/types/outbounds.ts'

test('an empty editor stays visible and out of the JSON until switched off', () => {
  const data = reactive({})
  const field = { key: 'network', label: 'Network' }
  const active = computed(() => optionEnabled(data, field))
  assert.equal(active.value, false)
  setOption(data, field, true)
  assert.equal(active.value, true)
  assert.equal(JSON.stringify(data), '{}')
  data.network = 'tcp'
  data.network = undefined
  assert.equal(active.value, true)
  setOption(data, field, false)
  assert.equal(active.value, false)
})

test('opening existing settings keeps explicit false and zero and leaves other keys intact', () => {
  const data = { alter_id: 0, global_padding: false, unknown: false }
  const alter = { key: 'alter_id', initial: 12 }
  const padding = { key: 'global_padding', flag: true }
  assert.equal(optionEnabled(data, alter), true)
  assert.equal(optionEnabled(data, padding), false)
  setOption(data, alter, true)
  assert.deepEqual(data, { alter_id: 0, global_padding: false, unknown: false })
  setOption(data, padding, true)
  assert.equal(data.global_padding, true)
  setOption(data, padding, false)
  assert.deepEqual(data, { alter_id: 0, unknown: false })
})

test('nested defaults are isolated and removing a plugin clears its options on the correct side', () => {
  const data = { plugin: 'server', out_json: { plugin: 'client', plugin_opts: 'opts' } }
  const field = { key: 'udp_over_tcp', initial: () => ({ enabled: true, version: 2 }) }
  setOption(data, field, true)
  setOption(data.out_json, field, true)
  data.udp_over_tcp.version = 1
  setOption(data.out_json, { key: 'plugin', clear: ['plugin_opts'] }, false)
  assert.deepEqual(data.out_json, { udp_over_tcp: { enabled: true, version: 2 } })
  assert.equal(data.plugin, 'server')
})

test('orphan dependents can be removed without changing other fields', () => {
  const data = { quic_congestion_control: 'bbr', username: 'example' }
  const field = { key: 'quic', flag: true, clear: ['quic_congestion_control'] }
  assert.equal(optionEnabled(data, field), true)
  setOption(data, field, false)
  assert.deepEqual(data, { username: 'example' })
  assert.equal(optionEnabled(data, field), false)
})

test('turning off auto redirect preserves routes, turning off auto route clears both levels', () => {
  const data = {
    auto_route: true, strict_route: true, route_address: ['10.0.0.0/8'], route_exclude_address: ['10.1.0.0/16'],
    auto_redirect: true, exclude_mptcp: true, auto_redirect_iproute2_fallback_rule_index: 0, stack: 'system',
  }
  const copy = { ...data }
  setOption(copy, { key: 'auto_redirect', clear: tunRedirectFields }, false)
  assert.deepEqual(Object.keys(copy).sort(), ['auto_route', 'route_address', 'route_exclude_address', 'stack', 'strict_route'])
  setOption(data, { key: 'auto_route', clear: tunRouteFields }, false)
  assert.deepEqual(data, { stack: 'system' })
})

test('new forms omit implicit defaults, existing forms preserve explicit settings', async () => {
  const { module: { createInbound } } = await runnerImport('./src/types/inbounds.ts', {
    configFile: false, resolve: { alias: { '@': resolve('src') } },
  })
  for (const [make, type, key, value] of [
    [createInbound, 'tun', 'udp_timeout', '3m'],
    [createInbound, 'tun', 'auto_route', false],
    [createInbound, 'cloudflared', 'protocol', 'auto'],
    [createOutbound, 'vmess', 'global_padding', false],
  ]) {
    assert.equal(key in make(type), false)
    assert.equal(make(type, { [key]: value })[key], value)
  }
})
