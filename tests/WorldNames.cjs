const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { test } = require('node:test')
const vm = require('node:vm')

const filename = path.join(__dirname, '../frontend/worlds.js')
const script = new vm.Script(fs.readFileSync(filename, 'utf8'), { filename })

function suggestName(stem, names) {
  const context = {
    actions: {},
    pages: {},
    labels: values => values,
    db: { worlds: names.map(name => ({ name })) },
  }
  script.runInNewContext(context)
  return context.newName(stem)
}

test('newName ignores case for both the stem and numbered names', () => {
  assert.equal(suggestName('Lake', ['LAKE', 'lake 2']), 'Lake 3')
})

test('newName keeps the original spelling when the stem is available', () => {
  assert.equal(suggestName('Lake', ['Lake 2', 'Lakes']), 'Lake')
})

test('newName fills the first gap in the numbering', () => {
  assert.equal(suggestName('Lake', ['Lake', 'LAKE 3']), 'Lake 2')
})
