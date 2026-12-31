const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { test } = require('node:test')
const vm = require('node:vm')

function fixture() {
  const nodes = {}
  const context = vm.createContext({
    document: {
      addEventListener() {},
      getElementById(id) {
        return nodes[id] ??= { addEventListener() {}, querySelector: () => ({ setAttribute() {} }) }
      },
    },
    structuredClone,
    labels: value => value,
    tr: String,
    chooserBody: () => '',
    restoreList() {},
  })
  for (const filename of ['base.js', 'worlds.js', 'mods.js']) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../frontend', filename), 'utf8'), context, { filename })
  }
  context.popup = () => {}
  vm.runInContext(`
    model = { ofcm: { stock: 'v1', builds: [] } }
    db = {
      bases: [{ id: 'game', version: '1' }], releases: [], community: [],
      worlds: [{ id: 'lake', setup: { mods: [] } }],
      packages: [
        { id: 'one', kind: 'server', gameVersion: '1', version: 'v1' },
        { id: 'two', kind: 'server', gameVersion: '1', version: 'v2' },
        { id: 'legacy', kind: 'enhanced', gameVersion: '1', version: 'v2+abcdef0' },
        { id: 'paired', kind: 'enhanced', gameVersion: '1', version: 'v1+abcdef0', pair: { resourceTag: 'v2' } },
      ],
    }
    draft = { setup: { stockTag: 'unrelated' } }
  `, context)
  return { context, nodes }
}

for (const [serverId, stockTag, expected, pure] of [
  ['two', undefined, 'v2', 'two'],
  ['legacy', undefined, 'v2', 'two'],
  ['paired', undefined, 'v2', 'two'],
  ['@enhanced', 'v2', 'v2', 'two'],
  ['@enhanced', undefined, 'v1', 'one'],
]) {
  test(`edition picker and pure server agree for ${serverId} (${stockTag || 'no tag'})`, () => {
    const { context } = fixture()
    const setup = { baseId: 'game', serverId, stockTag }
    assert.ok(context.editionBuilds(setup).includes(`<option value="${expected}" selected>`))
    assert.equal(context.changeEdition(setup, 'server', false), true)
    assert.equal(setup.serverId, pure)
    assert.equal(setup.stockTag, expected)
  })
}

for (const [stockTag, action] of [['v2', '下一步'], ['v1', '创建增强副本']]) {
  test(`MOD picker compares original ${stockTag} with paired v2 before requiring a copy`, () => {
    const { context, nodes } = fixture()
    context.original = { baseId: 'game', serverId: '@enhanced', stockTag, mods: [] }
    vm.runInContext(`draft = { id: 'lake', setup: original, components: { serverId: 'paired' } }`, context)
    context.chooseDraftMods()
    assert.ok(nodes.matchActions.innerHTML.includes(action))
  })
}
