import assert from 'node:assert/strict'
import { test } from 'node:test'
import { reactive } from 'vue'
import { useRoutingRows } from '../src/plugins/useRoutingRows.ts'
import { useRuleSets } from '../src/plugins/useRuleSets.ts'
import { ruleConditions } from '../src/plugins/ruleSummary.ts'

const row = { id: 4, stamp: 'original', name: 'one', enable: false, rule: { domain: 'a.example', action: 'reject' } }

test('rule-set edits follow a reordered tag, stale edits and deletes never overwrite a push', async () => {
  const a = { tag: 'a', path: 'one' }
  const b = { tag: 'b', path: 'two' }
  let writes = 0
  let conflicts = 0
  const store = reactive({
    config: { route: { rule_set: [a, b] } },
    save: async (obj, action, data) => { writes++; store.config = data; return true },
  })
  const sets = useRuleSets(store, useRoutingRows('rules', store).write, () => { conflicts++ })
  sets.showRulesetDrawer(0)
  store.config = { route: { rule_set: [b, a] } }
  const edited = { ...a, path: 'edited' }
  await sets.saveRulesetDrawer(edited)
  assert.deepEqual(sets.rulesets.value, [b, edited])
  sets.showRulesetDrawer(1)
  store.config = { route: { rule_set: [b, a] } }
  await sets.saveRulesetDrawer({ ...edited, path: 'stale' })
  assert.equal(sets.rulesetDrawer.value.open, true)
  sets.rulesetDrawer.value.open = false
  sets.askDelete(1)
  store.config = { route: { rule_set: [b] } }
  await sets.confirmDelete()
  assert.equal(conflicts, 2)
  assert.equal(writes, 1)
  sets.askDelete(0)
  await sets.confirmDelete()
  assert.equal(writes, 2)
  assert.deepEqual(sets.rulesetTags.value, [])
})

for (const target of ['rules', 'dnsrules']) {
  test(target + ' edit retains the opened row and stamp across a socket replacement', async () => {
    const calls = []
    const store = reactive({ [target]: [row], save: async (...args) => { calls.push(args); return false } })
    const form = useRoutingRows(target, store)
    form.showRuleDrawer(0)
    store[target] = [{ ...row, id: 10, stamp: 'other' }]
    await form.saveRuleDrawer(row.rule, 'two')
    assert.equal(form.ruleDrawer.value.open, true)
    assert.deepEqual(calls[0], [target, 'edit', { id: 4, stamp: 'original', name: 'two', rule: row.rule }])
    form.remove(row)
    await form.confirmRemove()
    assert.deepEqual(calls[1], [target, 'del', { id: 4, stamp: 'original' }])
    assert.equal(form.deletion.value.id, 4)
  })

  test(target + ' switch waits for the server and excludes concurrent edits', async () => {
    let release
    const pending = new Promise(resolve => { release = resolve })
    const calls = []
    const store = reactive({ [target]: [row], save: (...args) => { calls.push(args); return pending } })
    const form = useRoutingRows(target, store)
    const first = form.toggle(row)
    await form.toggle(row)
    form.showRuleDrawer(0)
    assert.equal(form.ruleDrawer.value.open, false)
    assert.equal(form.busy.value, true)
    assert.equal(form.rows.value[0].enable, false)
    release(true)
    await first
    assert.deepEqual(calls, [[target, 'edit', { ...row, enable: true }]])
    assert.equal(form.busy.value, false)
  })
}

test('rule summaries omit action options and shorten long lists', () => {
  assert.deepEqual(ruleConditions({ domain: ['a', 'b', 'c', 'd'], port: 0, invert: true, action: 'resolve', server: 'home' },
    ['action', 'server', 'invert']), [{ key: 'domain', text: 'a, b, c +1' }, { key: 'port', text: '0' }])
  assert.deepEqual(ruleConditions({ type: 'logical', mode: 'or', rules: [{ domain: 'a' }, { query_type: 65, invert: true }] },
    ['invert']), [{ key: '', text: 'domain: a' }, { key: 'or', text: '!(query_type: 65)' }])
  assert.deepEqual(ruleConditions({ action: 'sniff' }, ['action']), [])
})
