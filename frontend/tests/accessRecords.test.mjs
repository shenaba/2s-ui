import assert from 'node:assert/strict'
import { test } from 'node:test'
import { defaultProbeFilters, healthCheckParams, isTarget, pageCount, timeBounds } from '../src/plugins/accessRecords.ts'

test('health checks are visible by default and disabling the filter omits the host', () => {
  assert.deepEqual(healthCheckParams(defaultProbeFilters), {})
  assert.deepEqual(healthCheckParams({ ...defaultProbeFilters, hideHealthChecks: true }), {
    hideHealthChecks: '1', probeHost: 'www.gstatic.com',
  })
  assert.deepEqual(healthCheckParams({ hideHealthChecks: false, probeHost: 'https://example.org/private' }), {})
})

test('probe filters accept an exact DNS name and block URLs, IPs and malformed hosts', () => {
  const params = probeHost => healthCheckParams({ hideHealthChecks: true, probeHost })
  assert.deepEqual(params('A-1.Example'), { hideHealthChecks: '1', probeHost: 'a-1.example' })
  const label = 'a'.repeat(63)
  const longest = [label, label, label, 'b'.repeat(61)].join('.')
  assert.equal(params(longest).probeHost, longest)
  for (const host of [
    '', 'example', 'user:pass@example.org', 'https://example.org', 'example.org/path', 'example.org:443',
    '192.0.2.1', 'example.123', 'one..example', 'one.example.', '*.example', '-a.example', 'a-.example',
    label + 'a.example', longest + 'a',
  ]) {
    assert.equal(params(host), undefined, host)
  }
})

test('relative history ranges use the same snapshot time across pages', () => {
  const now = 1_800_000_017
  for (const [range, duration] of [['quarterHour', 900], ['hour', 3600], ['day', 86400]]) {
    assert.deepEqual(timeBounds(range, now, 0, 0), { from: now - duration, to: now })
  }
})

test('custom dates include the entire final minute and reject missing or reversed bounds', () => {
  assert.deepEqual(timeBounds('custom', 0, 120, 180), { from: 120, to: 239 })
  assert.deepEqual(timeBounds('custom', 0, 127, 127), { from: 120, to: 179 })
  for (const [from, to] of [[0, 0], [0, 120], [120, 0], [180, 120], [NaN, 120]]) {
    assert.equal(timeBounds('custom', 0, from, to), undefined)
  }
})

test('target filters accept fragments and masked addresses without forwarding private URL data', () => {
  for (const input of ['EXample.Org', '例子.测试', '.example', '192.0.2.0/24', '2001:db8::/48', ':db8:']) {
    assert.ok(isTarget(input))
  }
  for (const input of ['https://user:pass@example.org', 'user:pass', 'example.org/private', 'example.org?a=b', 'user@example.org', '#token']) {
    assert.ok(!isTarget(input))
  }
})

test('pagination honors the combined-node cap without limiting individual nodes', () => {
  const result = { total: 2001, limit: 50 }
  assert.equal(pageCount(result), 41)
  assert.equal(pageCount({ ...result, maxPage: 40 }), 40)
  assert.equal(pageCount({ total: 10, limit: 50, maxPage: 40 }), 1)
  assert.equal(pageCount({ total: 0, limit: 50 }), 1)
})
