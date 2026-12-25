const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { test } = require('node:test')
const vm = require('node:vm')

const context = vm.createContext({
  document: { getElementById: () => ({ addEventListener() {} }), addEventListener() {} },
  labels: value => value,
  tr: text => text,
  packages: [
    { id: 'old', mod: { id: 'gear', name: 'Gear & Co', version: '1<beta>' } },
    { id: 'new', mod: { id: 'gear', name: 'A & B <"Pro">', version: "2&'rc'" } },
    { id: 'other', mod: { id: 'map', name: 'Map', version: '3' } },
  ],
})
for (const filename of ['base.js', 'flow.js']) {
  const source = fs.readFileSync(path.join(__dirname, '../frontend', filename), 'utf8')
  vm.runInContext(source, context, { filename })
}
vm.runInContext('db = { packages }', context)
const { modChanges } = context
const slot = packageId => ({ packageId, enabled: true })

test('upgrade escapes the new MOD name once and omits unchanged entries', () => {
  const html = modChanges([slot('old'), slot('other')], [slot('new'), slot('other')])
  assert.match(html, /<span>A &amp; B &lt;&quot;Pro&quot;&gt;<\/span>/)
  assert.doesNotMatch(html, /Map/)
})

test('upgrade keeps both versions escaped in the change description', () => {
  const html = modChanges([slot('old')], [slot('new')])
  assert.match(html, /1&lt;beta&gt; · 已启用 → 2&amp;&#39;rc&#39; · 已启用/)
})

test('removal escapes the previous MOD name once', () => {
  assert.match(modChanges([slot('old')], []), /<span>Gear &amp; Co<\/span>/)
})

test('an unchanged selection renders no change group', () => {
  assert.equal(modChanges([slot('other')], [slot('other')]), '')
})
