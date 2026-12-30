import assert from 'node:assert/strict'
import { test } from 'node:test'
import { displayOutbound, maxLabelLength, outboundLabelStore } from '../src/plugins/outboundLabels.ts'

function browserStorage() {
  const data = new Map()
  const localStorage = {
    getItem: key => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value),
    removeItem: key => data.delete(key),
  }
  return { localStorage, data }
}

test('display names preserve the original tag and match it exactly', () => {
  const browser = browserStorage()
  const store = outboundLabelStore('/panel', browser)
  const labels = store.save('Edge', '  出口  ')
  assert.equal(displayOutbound('Edge', labels), '出口 (Edge)')
  for (const tag of ['edge', 'Edge-1', 'Edge ', '', 'constructor', '__proto__']) {
    assert.equal(displayOutbound(tag, labels), tag)
  }
  assert.equal(displayOutbound('Edge', outboundLabelStore('/panel', browser).read()), '出口 (Edge)')
  assert.deepEqual([...browser.data.values()], [JSON.stringify({ Edge: '出口' })])
})

test('different panels and logins on one origin use separate aliases', () => {
  const browser = browserStorage()
  browser.localStorage.setItem('2sui-user', 'first')
  const first = outboundLabelStore('/panel', browser)
  first.save('tag', 'First')
  assert.equal(outboundLabelStore('/other', browser).read().size, 0)
  browser.localStorage.setItem('2sui-user', 'second')
  const second = outboundLabelStore('/panel', browser)
  assert.equal(second.read().size, 0)
  second.save('tag', 'Second')
  first.save('tag', 'Renamed')
  assert.equal(second.read().get('tag'), 'Second')
})

test('clearing one alias preserves other edits and removing the last clears storage', () => {
  const browser = browserStorage()
  const store = outboundLabelStore('/panel', browser)
  store.save('__proto__', 'One')
  outboundLabelStore('/panel', browser).save('constructor', 'Two')
  assert.equal(store.read().get('__proto__'), 'One')
  assert.deepEqual([...store.save('__proto__', '  ')], [['constructor', 'Two']])
  store.save('constructor', '')
  assert.equal(browser.data.size, 0)
})

test('invalid preferences are ignored and storage failures are reported', () => {
  const browser = browserStorage()
  const store = outboundLabelStore('/panel', browser)
  store.save('tag', 'Alias')
  const [key] = browser.data.keys()
  for (const raw of ['{', 'null', '["a"]', '{"a":false,"b":"  "}', JSON.stringify({ a: 'x'.repeat(maxLabelLength + 1) })]) {
    browser.localStorage.setItem(key, raw)
    assert.equal(store.read().size, 0)
  }
  browser.localStorage.setItem = () => { throw new Error('quota') }
  assert.equal(store.save('tag', 'Alias'), undefined)
  assert.equal(outboundLabelStore('/panel', { get localStorage() { throw new Error('disabled') } }), undefined)
})
