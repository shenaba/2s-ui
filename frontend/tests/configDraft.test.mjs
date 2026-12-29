import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createRenderer, h, nextTick, reactive, ref } from 'vue'
import { mergeEdits } from '../src/plugins/mergeEdits.ts'
import { useConfigDraft } from '../src/plugins/useConfigDraft.ts'
import { ruleOptions } from '../src/plugins/ruleOptions.ts'
import { useReorder } from '../src/plugins/useReorder.ts'

test('a drag cannot reorder a replacement list', () => {
  let rows = [{ id: 5 }, { id: 8 }, { id: 17 }]
  const drag = useReorder(() => rows)
  drag.onDragStart(2)
  rows = rows.slice(0, 2)
  assert.equal(drag.onDrop(0), undefined)
  drag.onDragStart(1)
  assert.deepEqual(drag.onDrop(0), { from: [5, 8], ids: [8, 5] })
  assert.deepEqual(rows, [{ id: 5 }, { id: 8 }])
  assert.equal(drag.move(1, 2), undefined)
})

test('a rule keeps hidden options only for its original action', () => {
  const original = {
    type: 'logical', mode: 'or', action: 'resolve', rules: [{ domain: ['a'] }], invert: true,
    rewrite_ttl: 0, disable_cache: true, timeout: '3s',
  }
  assert.deepEqual(ruleOptions(original, 'resolve'), { rewrite_ttl: 0, disable_cache: true, timeout: '3s' })
  assert.deepEqual(ruleOptions(original, 'reject'), {})
})

// Exercise the same watchers and lifecycle hooks as the three views.
async function mount(t) {
  const store = reactive({
    config: { log: { level: 'warn' }, route: { rules: [{ outbound: 'a' }], rule_set: [] } },
    lastLoad: 1,
    waitReady: async () => true,
    save: async () => { throw new Error('unexpected save') },
  })
  const renderer = createRenderer({
    createElement: () => ({}), insert() {}, remove() {}, parentNode() {}, nextSibling() {},
  })
  const open = ref(false)
  let form
  const app = renderer.createApp({
    setup() {
      form = useConfigDraft(store, 'route', () => open.value)
      return () => h('div')
    },
  })
  app.mount({})
  t.after(() => app.unmount())
  await nextTick()
  assert.equal(form.ready.value, true)
  return { form, store, open }
}

test('a push and the save reply keep typing after submit and prevent double submits', async t => {
  const { store, form } = await mount(t)
  const pending = Promise.withResolvers()
  let calls = 0
  store.save = async (obj, action, sent) => {
    calls++
    assert.equal(obj, 'config')
    assert.equal(action, 'set')
    await pending.promise
    assert.equal(sent.route.final, 'one')
    store.config = { ...sent, log: { level: 'info' } }
    return true
  }
  form.appConfig.value.route.final = 'one'
  assert.equal(store.config.route.final, undefined)
  const save = form.saveConfig()
  await form.saveConfig()
  form.appConfig.value.route.final = 'two'
  store.config = { ...store.config, route: { ...store.config.route, final: 'one' } }
  await nextTick()
  assert.equal(form.appConfig.value.route.final, 'two')
  pending.resolve()
  await save
  assert.equal(calls, 1)
  assert.equal(form.appConfig.value.route.final, 'two')
  assert.equal(form.appConfig.value.log.level, 'info')
  assert.equal(form.unchanged.value, false)
  assert.deepEqual(form.conflicts.value, [])
})

test('failed save keeps the draft and merges an unrelated update', async t => {
  const { store, form } = await mount(t)
  form.appConfig.value.route.final = 'local'
  store.save = async () => {
    store.config = { ...store.config, log: { level: 'debug' } }
    return false
  }
  await form.saveConfig()
  assert.equal(form.appConfig.value.route.final, 'local')
  assert.equal(form.appConfig.value.log.level, 'debug')
  assert.equal(form.unchanged.value, false)
  assert.equal(form.loading.value, false)
})

for (const choice of ['local', 'server']) {
  test('an open drawer keeps its original row and asks about a concurrent deletion: ' + choice, async t => {
    const { store, form, open } = await mount(t)
    open.value = true
    store.config = { ...store.config, route: { rules: [], rule_set: [] } }
    await nextTick()
    assert.equal(form.appConfig.value.route.rules[0].outbound, 'a')
    form.appConfig.value.route.rules[0].outbound = 'b'
    form.appConfig.value.route.final = 'local'
    open.value = false
    await nextTick()
    assert.deepEqual(form.conflicts.value, ['route.rules'])
    await form.saveConfig()
    form.resolveConflict(choice)
    assert.deepEqual(form.conflicts.value, [])
    assert.equal(form.appConfig.value.route.final, 'local')
    assert.deepEqual(form.appConfig.value.route.rules, choice === 'server' ? [] : [{ outbound: 'b' }])
    assert.deepEqual(store.config.route.rules, [])
  })
}

test('merges deletions, omitted fields and reordered JSON keys', () => {
  const before = { log: { level: 'info', output: 'file' }, dns: { final: 'old' } }
  const local = { log: { level: 'info', output: undefined }, dns: { final: 'old' } }
  const server = { dns: { final: 'new' }, log: { output: 'file', level: 'debug' } }
  assert.deepEqual(mergeEdits(before, local, server), {
    merged: { log: { level: 'debug' }, dns: { final: 'new' } },
    conflicts: [],
  })
})
