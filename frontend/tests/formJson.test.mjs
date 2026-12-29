import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formJson } from '../src/plugins/formJson.ts'
import { hasTuicUdpConflict } from '../src/types/outbounds.ts'
import { createEndpoint } from '../src/types/endpoints.ts'
import { asList, queryTypes, ruleForm, ruleOptions } from '../src/plugins/ruleOptions.ts'
import { rulesetFile } from '../src/plugins/rulesetImport.ts'
import { checkHopInterval, durationSeconds, setPortHopping } from '../src/types/hysteria2.ts'

for (const type of ['wireguard', 'openvpn-server', 'openvpn-client']) {
  test(type + ' form accepts both single and multiple addresses from JSON', () => {
    const source = { type, tag: 'vpn', id: 8, ...(type === 'openvpn-client' ? { mode: 'static_key' } : {}) }
    const edit = formJson(source, 'entity')
    for (const address of ['192.0.2.8/32', ['192.0.2.8/32', '2001:db8::8/128']]) {
      const data = edit.parse(JSON.stringify({ ...source, address }))
      const endpoint = createEndpoint(type, data)
      assert.equal(endpoint.address.join(','), [address].join(','))
      assert.equal(endpoint.id, 8)
      assert.deepEqual(data.address, address)
    }
  })
}

test('WireGuard peer allowed_ips is listable but its host stays a string', () => {
  const peer = { address: 'peer.example', allowed_ips: '192.0.2.0/24' }
  const endpoint = createEndpoint('wireguard', { peers: [peer] })
  assert.deepEqual(endpoint.peers[0], { address: peer.address, allowed_ips: [peer.allowed_ips] })
  assert.equal(peer.allowed_ips, '192.0.2.0/24')
  assert.equal(createEndpoint('openvpn-client').address, undefined)
})

test('JSON edits preserve panel identity and do not mutate the drawer or its nested options', () => {
  const inbound = {
    id: 7, stamp: 'old', panel_uid: 'inbound', node_id: 8, up: 11, down: 22, nextReset: 400,
    type: 'hysteria2', tag: 'one', out_json: { hop_interval: '30s' },
  }
  const edit = formJson(inbound, 'inbound')
  const shown = JSON.parse(edit.text)
  assert.deepEqual(shown, { type: 'hysteria2', tag: 'one', out_json: { hop_interval: '30s' } })
  const applied = edit.parse(JSON.stringify({
    ...shown, id: 1, node_id: 2, remote_uid: 'other', up: 50, users: [{}], tag: 'two', netns: 'ns',
  }))
  assert.deepEqual(applied, { ...inbound, tag: 'two', netns: 'ns' })
  applied.out_json.hop_interval = '1m'
  assert.equal(inbound.out_json.hop_interval, '30s')
  assert.equal(inbound.tag, 'one')
})

test('invalid JSON, invalid shapes and entity type changes stay in the editor', () => {
  const edit = formJson({ type: 'direct', tag: 'foo' }, 'entity')
  for (const bad of ['{', '[]', 'true', 'null', '1', '"value"']) {
    assert.equal(edit.parse(bad), 'error.invalidJsonObject')
  }
  assert.equal(edit.parse('{"tag":"foo"}'), 'error.typeLocked')
  assert.equal(edit.parse('{"type":"block","tag":"foo"}'), 'error.typeLocked')
  assert.equal(edit.parse('{"type":"direct","tag":"  "}'), 'error.tagRequired')
  assert.deepEqual(edit.parse('{"id":2,"stamp":"other","type":"direct","tag":"bar"}'), { type: 'direct', tag: 'bar' })
  const server = formJson({ type: 'https', tag: 'dns' }, 'dns')
  assert.equal(server.parse('{"type":"tcp"}'), 'error.typeLocked')
  assert.deepEqual(server.parse('{"type":"https","server":"example.org"}'), { type: 'https', server: 'example.org' })
})

test('rules can change shape, keep action options and default to route', () => {
  const editor = formJson({ type: 'logical', rules: [], action: 'reject' }, 'rule')
  const simple = editor.parse('{"type":"default","domain":"example.org","server":"local","rewrite_ttl":0}')
  const result = ruleForm(simple, ['action', 'server', 'rewrite_ttl'])
  assert.deepEqual(result.rules, [{ domain: 'example.org' }])
  assert.equal(result.action, 'route')
  assert.deepEqual(ruleOptions(result, 'route'), { server: 'local', rewrite_ttl: 0 })
  assert.deepEqual(ruleOptions(result, 'reject'), {})
  const logical = ruleForm(editor.parse('{"type":"logical","action":"reject","extra":42}'), [])
  assert.equal(logical.mode, 'and')
  assert.deepEqual(logical.rules, [{}])
  assert.deepEqual(ruleOptions(logical, 'reject'), { extra: 42 })
  assert.equal(editor.parse('{"type":"logical","rules":[null]}'), 'error.invalidData')
})

test('single matchers, sniffers and DNS records display as one item', () => {
  assert.deepEqual(asList('udp'), ['udp'])
  assert.deepEqual(asList('tls'), ['tls'])
  assert.deepEqual(asList('example.org. 60 IN A 192.0.2.1'), ['example.org. 60 IN A 192.0.2.1'])
  assert.deepEqual(asList(0), [0])
  assert.deepEqual(asList(['AAAA', 65]), ['AAAA', 65])
  assert.deepEqual(asList(undefined), [])
})

test('DNS query types include arbitrary names and numeric record types', () => {
  assert.deepEqual(queryTypes([' a ', 'A', '65', 65, 'aaaa', '  ', 'caa', '65280']), ['A', 65, 'AAAA', 'CAA', 65280])
})

test('rule-set import uses the final path extension and falls back for unknown formats', () => {
  assert.deepEqual(rulesetFile('https://x/geo.cn.SRS?file=.json#test', 'source'), { tag: 'geo.cn', format: 'binary' })
  assert.deepEqual(rulesetFile('https://x/list.Json#other.srs', 'binary'), { tag: 'list', format: 'source' })
  assert.deepEqual(rulesetFile('https://x/download?file=x.srs', 'source'), { tag: 'download', format: 'source' })
  assert.deepEqual(rulesetFile('file.srs?x', 'source'), { tag: 'file', format: 'binary' })
})

test('hop validation understands mixed units and rejects invalid intervals', () => {
  const hop = (min, max) => checkHopInterval({ server_ports: ['500:600'], hop_interval: min, hop_interval_max: max })
  assert.equal(durationSeconds('1h2m3.5s'), 3723.5)
  assert.equal(durationSeconds('1m30s'), 90)
  assert.equal(durationSeconds('5500ms'), 5.5)
  assert.equal(hop('30s', '1m'), null)
  assert.equal(hop('1m30s', '70s'), 'types.hy.hopOrder')
  assert.equal(hop('4999ms', '5s'), 'types.hy.hopTooShort')
  assert.equal(hop(undefined, '1m'), 'types.hy.hopBothRequired')
  for (const value of ['10sbad', '2m-1s', '-1s', '10', 10]) assert.equal(hop(value, '1m'), 'types.hy.hopInvalid')
  assert.equal(checkHopInterval({ server_ports: [], hop_interval_max: '1s' }), null)
})

test('switching off hopping clears both intervals while retaining other client options', () => {
  const data = { server_ports: ['443:500'], hop_interval: '5s', hop_interval_max: '1m', bbr_profile: 'standard' }
  setPortHopping(data, false)
  assert.deepEqual(data, { bbr_profile: 'standard' })
  setPortHopping(data, true)
  assert.deepEqual(data.server_ports, [])
})

test('TUIC rejects a relay mode only while UDP over stream is enabled', () => {
  for (const mode of ['native', 'quic']) {
    const options = { udp_over_stream: true, udp_relay_mode: mode }
    assert.equal(hasTuicUdpConflict('tuic', options), true)
    assert.equal(hasTuicUdpConflict('tuic', { ...options, udp_over_stream: false }), false)
    assert.equal(hasTuicUdpConflict('hysteria2', options), false)
  }
  assert.equal(hasTuicUdpConflict('tuic', { udp_over_stream: true }), false)
  assert.equal(hasTuicUdpConflict('tuic', { udp_over_stream: true, udp_relay_mode: '' }), false)
  assert.equal(hasTuicUdpConflict('tuic'), false)
})
