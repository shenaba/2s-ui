import assert from 'node:assert/strict'
import { test } from 'node:test'
import { planSync, runSync, stillSelected } from '../src/plugins/outboundSync.ts'

const node = { id: 1, name: 'East', baseUrl: 'https://east.example', enable: true, tokenSet: true }
const second = { ...node, id: 2, name: 'West', baseUrl: 'https://west.example', insecure: true, certPin: 'pin' }
const policies = [{ id: 3, tag: 'first', type: 'http' }, { id: 4, tag: 'second', type: 'socks' }]
const reply = changed => ({ success: true, obj: { changed } })
const runner = {
  current: () => true, stopped: () => false,
  wait: async () => {}, send: async () => reply(false),
}

test('plan only eligible pairs, send IDs and opt each policy into rules separately', async () => {
  const tasks = planSync([
    { ...node, token: 'private' }, second, { ...node, enable: false }, { ...node, tokenSet: false },
    { ...node, baseUrl: 'http://east.example' }, { ...second, certPin: ' ' },
  ], [...policies.map(p => ({ ...p, password: 'private' })), { type: 'direct', id: 5 }], [4])
  assert.equal(tasks.length, 4)
  assert.ok(!JSON.stringify(tasks).includes('private'))
  const calls = []
  await runSync(tasks, {
    ...runner,
    wait: async () => calls.push('wait'),
    send: async data => { calls.push(data); return reply(data.outboundId === 3) },
  })
  assert.deepEqual(calls, [1, 2].flatMap(nodeId => [
    { nodeId, outboundId: 3, includeRules: 'false' }, 'wait',
    { nodeId, outboundId: 4, includeRules: 'true' },
  ]))
})

test('failures and malformed replies do not replay successful pairs on retry', async () => {
  const tasks = planSync([node, second], policies, [])
  const outcomes = [reply(false), { success: false, msg: 'rejected' }, reply(undefined), null]
  await runSync(tasks, { ...runner, send: async () => {
    const value = outcomes.shift()
    if (!value) throw new Error('timeout')
    return value
  } })
  assert.deepEqual(tasks.map(t => t.state), ['unchanged', 'failed', 'failed', 'failed'])
  assert.equal(tasks[1].error, 'rejected')
  const retried = []
  await runSync(tasks, { ...runner, send: async data => { retried.push(data); return reply(false) } })
  assert.deepEqual(retried.map(d => [d.nodeId, d.outboundId]), [[1, 4], [2, 3], [2, 4]])
  assert.ok(tasks.every(t => t.state === 'unchanged' && !t.error))
})

test('stopping during the restart delay skips unsent pairs and allows a targeted resume', async () => {
  const tasks = planSync([node, second], policies, [])
  let stop = false
  await runSync(tasks, {
    ...runner, send: async () => reply(true),
    stopped: () => stop, wait: async () => { stop = true },
  })
  assert.deepEqual(tasks.map(t => t.state), ['changed', 'skipped', 'skipped', 'skipped'])
  await runSync(tasks, runner)
  assert.deepEqual(tasks.map(t => t.state), ['changed', 'unchanged', 'unchanged', 'unchanged'])
})

test('recheck the reviewed target and tag after waiting, including on retries', async () => {
  const tasks = planSync([node], policies, [])
  let live = [node]
  const current = task => stillSelected(task, live, policies)
  assert.equal(stillSelected(tasks[0], live, [{ ...policies[0], tag: 'renamed' }]), false)
  assert.equal(stillSelected(tasks[0], [{ ...node, enable: false }], policies), false)
  await runSync(tasks, {
    ...runner, current, send: async () => reply(true),
    wait: async () => { live = [{ ...node, baseUrl: 'https://different.example' }] },
  })
  assert.deepEqual(tasks.map(t => t.state), ['changed', 'stale'])
  await runSync(tasks, runner)
  assert.equal(tasks[1].state, 'stale')
})

test('WireGuard routes use only endpoint and node IDs, even when an outbound shares the ID', async () => {
  const endpoint = {
    id: policies[0].id, tag: 'wg', type: 'wireguard', private_key: 'private',
    address: ['192.0.2.1/32'], peers: [{ pre_shared_key: 'secret' }],
  }
  const mixed = [...policies, endpoint, { ...endpoint, id: 5, type: 'warp' }]
  assert.deepEqual(planSync([node], mixed, [endpoint.id]).map(t => t.policy), policies)
  const tasks = planSync([node, second, { ...node, tokenSet: false }], mixed, 'wireguard')
  assert.equal(tasks.length, 2)
  assert.ok(tasks.every(t => t.includeRules))
  assert.deepEqual(tasks[0].policy, { id: endpoint.id, tag: 'wg', type: 'wireguard' })
  assert.equal(stillSelected(tasks[0], [node], policies), false)
  assert.equal(stillSelected(tasks[0], [node], [{ ...endpoint, tag: 'renamed' }]), false)

  const calls = []
  const send = async data => {
    calls.push(data)
    return calls.length === 2 ? { success: false, msg: 'unsupported' } : reply(false)
  }
  await runSync(tasks, { ...runner, send })
  assert.deepEqual(tasks.map(t => t.state), ['unchanged', 'failed'])
  await runSync(tasks, { ...runner, send })
  assert.deepEqual(calls, [1, 2, 2].map(nodeId => ({ nodeId, endpointId: endpoint.id })))
})
