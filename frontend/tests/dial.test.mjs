import assert from 'node:assert/strict'
import { test } from 'node:test'
import { stripUnsupportedDialOptions, supportsTcpFastOpen } from '../src/types/dial.ts'

test('TCP Fast Open is hidden and stripped for anytls only', () => {
  assert.equal(supportsTcpFastOpen('anytls'), false)
  assert.equal(supportsTcpFastOpen('vless'), true)
  assert.equal(supportsTcpFastOpen(undefined), true)

  const anytls = { tcp_fast_open: true, tcp_multi_path: true, udp_fragment: true }
  stripUnsupportedDialOptions('anytls', anytls)
  assert.deepEqual(anytls, { tcp_multi_path: true, udp_fragment: true })

  const vless = { tcp_fast_open: true, tcp_multi_path: true }
  stripUnsupportedDialOptions('vless', vless)
  assert.deepEqual(vless, { tcp_fast_open: true, tcp_multi_path: true })

  stripUnsupportedDialOptions('anytls', undefined)
})
