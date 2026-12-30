import assert from 'node:assert/strict'
import { test } from 'node:test'
import { runnerImport } from 'vite'

async function messages(locale) {
  const { module } = await runnerImport('./src/locales/' + locale + '.ts', { configFile: false })
  return module.default
}

function checkMessages(reference, translated, prefix) {
  for (const [key, value] of Object.entries(reference)) {
    const path = prefix + '.' + key
    const actual = translated?.[key]
    if (typeof value === 'object') {
      checkMessages(value, actual, path)
    } else {
      assert.equal(typeof actual, 'string', path)
      assert.ok(actual.trim(), path)
      const placeholders = text => (text.match(/\{\w+\}/g) ?? []).sort()
      assert.deepEqual(placeholders(actual), placeholders(value), path)
    }
  }
}

test('all panel languages include English message keys and placeholders, including UI dictionaries', async () => {
  const reference = await messages('en')
  for (const locale of ['fa', 'ru', 'vi', 'zhcn', 'zhtw']) {
    checkMessages(reference, await messages(locale), locale)
  }
})
