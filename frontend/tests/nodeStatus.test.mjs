import assert from 'node:assert/strict'
import { test } from 'node:test'
import { nodeSnapshot } from '../src/views/nodeStatus.ts'

const now = 1700000000
const sample = { state: 'online', checkedAt: now, latency: 0, cpu: 12.6, mem: { current: 1, total: 4 } }

function assertHidden(row, state) {
  assert.equal(row.state, state)
  assert.equal(row.cpu, '—')
  assert.equal(row.memory, '—')
  assert.equal(row.mem, undefined)
  assert.equal(row.latency, undefined)
}

test('a reachable panel reports host metrics even when its core has stopped', () => {
  for (const state of ['online', 'core-stopped']) {
    const row = nodeSnapshot(true, { ...sample, state }, now)
    assert.equal(row.state, state)
    assert.equal(row.cpu, '13%')
    assert.equal(row.memory, '25%')
    assert.deepEqual(row.mem, sample.mem)
    assert.equal(row.latency, 0)
  }
})

test('missing, disabled and offline nodes hide metrics but keep the last probe error', () => {
  assertHidden(nodeSnapshot(true, undefined, now), 'pending')
  assertHidden(nodeSnapshot(false, sample, now), 'disabled')
  const row = nodeSnapshot(true, { ...sample, state: 'offline', error: 'timeout' }, now)
  assertHidden(row, 'offline')
  assert.equal(row.status.error, 'timeout')
})

test('a snapshot ages out without another push and a fresh heartbeat restores it', () => {
  assert.equal(nodeSnapshot(true, sample, now + 20).state, 'online')
  assertHidden(nodeSnapshot(true, sample, now + 21), 'stale')
  assertHidden(nodeSnapshot(true, sample, now - 21), 'stale')
  assertHidden(nodeSnapshot(true, { ...sample, checkedAt: undefined }, now), 'stale')
  assert.equal(nodeSnapshot(true, { ...sample, checkedAt: now + 21 }, now + 21).cpu, '13%')
})

test('unavailable measurements do not turn into zero usage', () => {
  const bad = { ...sample, cpu: NaN, latency: -1, mem: { current: 0, total: 0 } }
  assertHidden(nodeSnapshot(true, bad, now), 'online')
  const idle = nodeSnapshot(true, { ...sample, cpu: 0, mem: { current: 0, total: 4 } }, now)
  assert.equal(idle.cpu, '0%')
  assert.equal(idle.memory, '0%')
})
