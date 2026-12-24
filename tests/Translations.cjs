const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const { test } = require('node:test')
const vm = require('node:vm')
const acorn = require('acorn')
const walk = require('acorn-walk')

const languages = ['en', 'fr', 'ru', 'pt']
const read = file => fs.readFileSync(path.join(__dirname, '../frontend', file), 'utf8')
const parse = (source, file) => acorn.parse(source, { ecmaVersion: 'latest', locations: true, sourceFile: file })

// Inspect the syntax before JS can silently overwrite an earlier property.
function properties(object) {
  assert.equal(object?.type, 'ObjectExpression', 'Expected a translation object literal')
  const entries = new Map()
  for (const prop of object.properties) {
    const line = prop.loc.start.line
    const key = prop.computed ? prop.key.value : prop.key?.value ?? prop.key?.name
    assert.ok(typeof key === 'string' && prop.kind === 'init', 'Expected static key at translations.js:' + line)
    if (entries.has(key)) {
      assert.fail('Duplicate key ' + key + ' at translations.js:' + line + ', first defined at line ' + entries.get(key).loc.start.line)
    }
    entries.set(key, prop)
  }
  return entries
}

function checkTable(source) {
  const ast = parse(source, 'translations.js')
  const declaration = ast.body.flatMap(node => node.declarations || []).find(d => d.id.name === 'translations')
  const entries = properties(declaration?.init)
  const errors = []
  for (const [key, prop] of entries) {
    const where = 'translations.js:' + prop.loc.start.line + ' ' + key
    if (key !== key.trim()) errors.push(where + ' has outer whitespace ignored by tr')
    const fields = properties(prop.value)
    for (const lang of languages) {
      const value = fields.get(lang)?.value.value
      if (typeof value !== 'string' || !value.trim()) errors.push(where + ' missing or empty ' + lang)
    }
  }
  assert.equal(errors.length, 0, errors.join('\n'))
  return entries
}

// Follow static tr arguments and the nested values translated lazily by labels().
// Do not guess at variables, concatenations, interpolations or indirect calls.
function callsIn(file, source) {
  const calls = []
  function collect(arg, lazy = false) {
    if (lazy && arg?.type === 'ArrayExpression') {
      for (const element of arg.elements) collect(element, true)
      return
    }
    if (lazy && arg?.type === 'ObjectExpression') {
      for (const prop of arg.properties) collect(prop.value, true)
      return
    }
    if (arg?.type === 'ConditionalExpression') {
      collect(arg.consequent, lazy)
      collect(arg.alternate, lazy)
      return
    }
    const text = arg?.type === 'TemplateLiteral' && !arg.expressions.length ? arg.quasis[0].value.cooked : arg?.value
    if (typeof text === 'string' && (lazy ? /[一-龥]/ : /\p{Script=Han}/u).test(text)) {
      calls.push({ text, key: text.trim(), where: file + ':' + arg.loc.start.line })
    }
  }
  walk.simple(parse(source, file), {
    CallExpression(node) {
      if (node.callee.name === 'tr') collect(node.arguments[0])
      if (node.callee.name === 'labels') collect(node.arguments[0], true)
    }
  })
  return calls
}

function checkCalls(entries, calls) {
  const missing = calls.filter(c => !entries.has(c.key))
  assert.equal(missing.length, 0, missing.map(c => c.where + ' missing ' + c.key).join('\n'))
}

test('main UI translations and runtime fallback', () => {
  const html = read('index.html').replace(/<!--[\s\S]*?-->/g, '')
  const files = [...html.matchAll(/<script\b[^>]*?\ssrc\s*=\s*["']([^"']+)["']/gi)]
    .map(m => m[1].split(/[?#]/)[0].replace(/^\.\//, ''))
  assert.ok(files.includes('translations.js') && files.includes('i18n.js'))
  const source = read('translations.js')
  const entries = checkTable(source)
  const calls = files.flatMap(file => callsIn(file, read(file)))
  assert.ok(calls.length, 'No static tr calls found')
  checkCalls(entries, calls)
  console.log(files.length, 'scripts,', calls.length, 'static strings,',
    new Set(calls.map(c => c.key)).size, 'keys,', entries.size, 'translations')

  const preferences = {}
  const context = vm.createContext({ db: { preferences }, document: { addEventListener() {} } })
  vm.runInContext(source, context)
  vm.runInContext(read('i18n.js'), context)
  const { tr, translations, nativeText } = vm.runInContext('({ tr, translations, nativeText })', context)
  for (const lang of [...languages, 'zh']) {
    preferences.language = lang
    for (const { text, key, where } of calls) {
      const expected = lang === 'zh' ? text : text.replace(key, () => translations[key][lang])
      assert.equal(tr(text), expected, where + ' ' + lang + ' ' + key)
      if (lang !== 'zh') assert.notEqual(tr(text), text, where + ' fell back to ' + key)
    }
    const unknown = ' 未登记的测试文字 '
    assert.equal(tr(unknown), unknown)
    const file = 'D:\\玩家甲\\MOD $&\\进度.zip'
    const prefix = '找不到链接路径，请检查原游戏目录和资料库位置。文件：'
    assert.equal(nativeText(prefix + file), lang === 'zh' ? prefix + file : tr(prefix) + ' ' + file)
    assert.equal(nativeText('进入游戏' + file), '进入游戏' + file)
    assert.match('2' + tr(' 人在线。') + tr('停服会断开所有玩家。只想自己离开，请直接退出游戏。'),
      lang === 'zh' ? /^2 人在线。停服/ : /^2 [^.]+\. \S/)
  }
})

test('native messages preserve paths when i18n loads before the dictionary', () => {
  const preferences = {}
  const context = vm.createContext({ db: { preferences }, document: { addEventListener() {} } })
  vm.runInContext(read('i18n.js'), context)
  vm.runInContext(read('translations.js'), context)
  const { nativeText, translations } = vm.runInContext('({ nativeText, translations })', context)
  const prefix = '找不到链接路径，请检查原游戏目录和资料库位置。文件：'
  const file = 'D:\\玩家甲\\MOD $&\\进度.zip'
  const suffix = '已保留原目录链接设置和游戏进度。'
  const message = prefix + file + suffix
  for (const lang of [...languages, 'zh']) {
    preferences.language = lang
    const expected = lang === 'zh' ? message : [translations[prefix][lang], file, translations[suffix][lang]].join(' ')
    assert.equal(nativeText(message), expected)
    assert.equal(nativeText('进入游戏' + file), '进入游戏' + file)
  }
})

test('reject duplicate keys before evaluation, including escaped spellings', () => {
  assert.throws(() => checkTable('const translations = {"键": fail(), "\\u952e": {}}'), /Duplicate key 键/)
})

test('validate every language even on unused keys', () => {
  for (const lang of languages) {
    for (const invalid of [undefined, '　 ', 42]) {
      const item = { en: 'A', fr: 'B', ru: 'C', [lang]: invalid }
      assert.throws(() => checkTable('const translations = {"键":' + JSON.stringify(item) + '}'),
        new RegExp('missing or empty ' + lang))
    }
  }
})

test('trim static keys and report missing calls without matching code in comments or strings', () => {
  const calls = callsIn('example.js', [
    '// tr("注释")', '"tr(\'文本\')"', 'obj.tr("方法")', 'tr("动态" + name)', 'tr(`动态${name}`)',
    'tr("　缺失 ")', "tr(ok ? '已知' : `其他`)"
  ].join('\n'))
  assert.deepEqual(calls.map(c => c.key), ['缺失', '已知', '其他'])
  assert.throws(() => checkCalls(new Set(['已知', '其他']), calls), /example.js:6 missing 缺失/)
})

test('follow nested labels values without treating property names or service IDs as text', () => {
  const calls = callsIn('menu.js', 'labels({标题: [["gateway", "登录服务"]], state: {joining: "正在连接"}})')
  assert.deepEqual(calls.map(c => c.key), ['登录服务', '正在连接'])
  assert.throws(() => checkCalls(new Set(['登录服务']), calls), /menu.js:1 missing 正在连接/)
})

test('theme kit dictionary covers Portuguese and falls back to English', () => {
  const file = path.join(__dirname, '../theme-kit/reference/vendor.js')
  const source = fs.readFileSync(file, 'utf8')
  let dictionary
  walk.simple(parse(source, file), {
    VariableDeclarator(node) {
      if (node.id.name === 'dictionary') dictionary = node.init
    }
  })
  const entries = properties(dictionary)
  assert.ok(entries.size >= 200, 'Expected the theme kit dictionary')
  for (const [key, prop] of entries) {
    const fields = properties(prop.value)
    for (const lang of ['en', 'fr', 'ru', 'pt']) {
      const value = fields.get(lang)?.value.value
      assert.ok(typeof value === 'string' && value.trim(), 'Theme dictionary missing ' + lang + ': ' + key)
    }
  }
  assert.match(source, /pt:'Português \(Brasil\)'/)
  assert.match(source, /dictionary\[k\]\?\.\[state\.language\]\|\|dictionary\[k\]\?\.en\|\|k/)
})
