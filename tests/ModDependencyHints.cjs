const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { test } = require('node:test')
const vm = require('node:vm')

const source = fs.readFileSync(path.join(__dirname, '../frontend/mods.js'), 'utf8')

function preview(dependencies, commonEnabled = false) {
  const context = {
    actions: {},
    pages: {},
    base: () => ({ version: '1' }),
    pkg: id => ({ mod: { id, dependencies: dependencies[id], gameVersion: '*', apiVersion: 1 } }),
    supportedOfcmApis: () => [1],
    mode: () => 0,
    tr: String,
    esc: String,
    tag: String,
    line: () => '',
    group: String,
    hint: String,
  }
  vm.runInNewContext(source, context, { filename: 'frontend/mods.js' })
  const mods = Object.keys(dependencies).map(packageId => ({
    packageId,
    enabled: packageId !== 'COMMON' || commonEnabled,
  }))
  return context.matchMods({ mods }).report
}

test('前置提示忽略大小写去重，保留首次拼写和出现顺序', () => {
  const report = preview({ first: ['Zeta', 'Common'], second: ['common', 'Alpha', 'ZETA'] })
  assert.equal(report, '预览时将查找前置 · Zeta、Common、Alpha')
})

test('启用 COMMON 后只移除对应的缺失提示', () => {
  const mods = { first: ['Common'], second: ['common', 'Extra'], COMMON: [] }
  assert.equal(preview(mods, true), '预览时将查找前置 · Extra')
  assert.equal(preview(mods), '预览时将查找前置 · Common、Extra')
})

test('全部前置已启用时不显示前置提示', () => {
  assert.equal(preview({ first: ['Common'], second: ['common'], COMMON: [] }, true), '')
})
