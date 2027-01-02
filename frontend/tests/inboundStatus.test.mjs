import assert from 'node:assert/strict'
import { test } from 'node:test'
import { inboundTlsEnabled } from '../src/views/inboundStatus.ts'

test('replica TLS state comes from the list projection when tls_id is cleared', () => {
  assert.equal(inboundTlsEnabled({ tls_id: 0, tls_enabled: true }), true)
  assert.equal(inboundTlsEnabled({ tls_id: 0, tls_enabled: false }), false)
})

test('local inbounds keep their TLS template reference', () => {
  assert.equal(inboundTlsEnabled({ tls_id: 3 }), true)
  assert.equal(inboundTlsEnabled({ tls_id: 0 }), false)
  assert.equal(inboundTlsEnabled({}), false)
})
