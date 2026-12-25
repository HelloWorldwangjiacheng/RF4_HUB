'use strict'
function sides(m) {
  return m.client && m.server ? tr('双端') : m.client ? tr('客户端') : tr('服务端')
}
// Counts come from the inspected manifest, never from author descriptions.
function modContents(m, detail = false) {
  const { waters = 0, fish = 0, items = 0 } = m.contract || {}
  const summary = [[tr('独立水域'), waters], [tr('可投放鱼种'), fish], [tr('可投放物品'), items]]
    .filter(([, n]) => Number.isSafeInteger(n) && n > 0)
    .map(([label, n]) => label + ' ' + n).join(' · ')
  if (!summary) return ''
  if (!detail) return '<br>' + esc(summary)
  return line(tr('包内内容'), esc(summary)) +
    (fish || items ? hint(tr('跨包投放由管理员在服务端选择钓区或商店。')) : '')
}
function modRow(p, slot) {
  const m = p.mod
  const summary = slot
    ? '　' + tag(slot.enabled ? tr('已启用') : tr('已停用'), slot.enabled ? 'good' : 'neutral')
    : ''
  const extra = db.preferences.advanced ? '<br>' + esc(m.id) + ' · ' + esc(p.digest.slice(0, 12)) : ''
  return panel(
    esc(m.name) + '　' + tag(sides(m), 'neutral') + summary + (slot?.automatic ? ' ' + tag(tr('前置 MOD'),'neutral') : ''),
    esc(m.version) + ' · ' + bytes(p.bytes) + modContents(m) + extra,
    plain(tr(slot && m.id === portraitId ? '设置头像' : '详情'), 'modInfo', p.id) +
      (slot
        ? button(slot.enabled ? tr('停用') : tr('启用'), 'toggle', p.id) +
          plain(tr('移除'), 'removeMod', p.id)
        : installModButton(p.id) + plain(referenceList(p.id).length ? tr('查看引用') : tr('清理'), 'modRefs', p.id)),
    'tackle'
  )
}
actions.reviewMods = id => run('reviewMods', {id}, review => {
  const rows = [
    ['后台停用', review.disabled], ['已移出服务端', review.missing],
    ['同时停用', review.cascade], ['后台新增', review.external], ['内容已变化', review.changed],
  ]
  const extras = [...review.external, ...review.changed]
  const show = () => popup(tr('核对后台 MOD') + ' · ' + world(id).name,
    !review.hasChanges ? tag(tr('与 Hub 搭配一致')) :
    group(rows.filter(([,items])=>items.length).map(([label,items])=>line(tr(label),items.map(esc).join('、'))).join('')) +
    (extras.length ? extras.map(name=>panel(esc(name),'',button(tr('加入本地储备'),'saveExternalMod',name))).join('') : '') +
    hint(tr('恢复搭配会保留一份旧文件。信任名单和隔离区继续保留。')),
    cancel() + (review.hasChanges ? button(tr('恢复 Hub 搭配'),'chooseReconcile','restore') +
      (!extras.length ? hot(tr('同步停用项'),'chooseReconcile','sync') : '') : ''))
  const apply = (mode,key='') => run('reconcileMods',{id,mode,key,stamp:review.stamp},()=>{
    if (mode==='collect') {
      toast(tr('已加入本地储备'))
      return actions.reviewMods(id)
    }
    go('world',id,'config')
    toast(tr('已更新搭配'))
  })
  actions.saveExternalMod = key => apply('collect',key)
  actions.returnReview = show
  actions.chooseReconcile = mode => {
    actions.confirmReconcile = () => apply(mode)
    popup(tr('确认变更'),note(mode==='sync' ?
      tr('将同步停用这些 MOD 及其依赖方，保留本地包和设置。') :
      tr('将按 Hub 当前搭配重新部署 MOD，后台新增的包会移入恢复目录。'),'warning'),
      plain(tr('返回'),'returnReview') + hot(tr('确认应用'),'confirmReconcile'))
  }
  show()
})
function installed(w, resolve = pkg) {
  return ('<section class="flowRegion">' +
    bar(
      tr('环境 MOD · ') + counts(w.setup) + tr(' 个已启用'),
      (resolve === pkg && mode(w.setup)>=2 && !controlsFor(w)?.current
        ? plain(tr('核对后台 MOD'),'reviewMods',w.id,'refresh') : '') +
      railButtons('installedRail') + hot(w.setup.mods.length ? tr('调整 MOD') : tr('添加 MOD'), 'selectMods', w.id, 'plus')
    ) +
    (w.setup.mods.length ? '<div class="flowItems installedItems">' +
      w.setup.mods.map(s => modRow(resolve(s.packageId), s)).join('') + '</div>' :
      empty(
        tr('还没有添加 MOD'),
        tr('可以直接从社区或本地储备中选择。确认搭配后，Hub 会准备所需组件。'),
        '',
        'tackle'
      )) + '</section>'
  )
}
const catalogSide = m => {
  const client = m.sides.includes('client'),
    server = m.sides.some(x => x.startsWith('server'))
  return client && server ? tr('双端') : server ? tr('服务端') : tr('客户端')
}
const edition = enhanced => (enhanced ? tr('MOD 增强版') : tr('纯净版'))
const clientTitle = s => edition(!!s.frameworkId)
const dualTitle = s => tr('客户端 · ') + clientTitle(s) + tr('　 /　 服务端 · ') + edition(mode(s) >= 2)
const catalogPacks = m => findPack('mod').filter(p => p.mod.id === m.id)
const getListing = id => db.community.find(m => m.id === id)
const sampleFor = id => model.bundledMods?.[id]
function reserveSample(id) {
  const asset = sampleFor(id)
  if (!asset) return toast(tr('名录已变化，请刷新页面。'))
  return run('acquireMod', { id, asset }, p => toast(tr('已加入本地储备 · ') + p.mod.name))
}
function catalogCard(m) {
  const sample = sampleFor(m.id)
  const local = catalogPacks(m)
  const exact = local.find(p => p.version === m.version)
  const side = catalogSide(m)
  const state = exact
      ? tag(tr('已获取'))
      : local.length
        ? tag(tr('本地 ') + local[0].version, 'neutral')
        : ''
  const caption = side === tr('客户端')
      ? tr('可配纯净版服务端')
      : tr('需要服务端 MOD 增强版')
  const art =
    side === tr('双端')
      ? 'bridge'
      : side === tr('服务端')
        ? 'beacon'
        : m.categories?.includes('ui')
          ? 'lantern'
          : 'journal'
  const cta = installModButton(exact?.id || '@mod:' + m.id) +
    (sample && !exact ? button(tr('加入储备'), 'reserveSample', m.id, 'plus') : '')
  const custom = freeLayout('mod-card', {
    'mod.meta': '<div class="line">' + tag(side,'neutral') + (sample ? tag(tr('随附示例'),'neutral') : '') +
      '<small>' + esc(m.version) + '</small>' + state + '</div>',
    'mod.name':'<h3>' + esc(m.name) + '</h3>',
    'mod.author':'<small>' + esc(m.author) + '</small>',
    'mod.summary':'<p>' + esc(m.description) + '</p>',
    'mod.compatibility':'<small>' + esc(caption) + '</small>',
    'mod.actions':'<div class="actions">' + plain(tr('详情'),'catalogInfo',m.id) + cta + '</div>'
  })
  if (custom) return '<article class="ffItem">' + custom + '</article>'
  return (
    '<article class="modCard art ' +
    art +
    '"><div class="row"><span class="line">' +
    tag(side, 'neutral') +
    (sample ? tag(tr('随附示例'), 'neutral') : '') +
    '<small>' +
    esc(m.version) +
    '</small></span>' +
    state +
    '</div><h3>' +
    esc(m.name) +
    '</h3><small>' +
    esc(m.author) +
    '</small><p>' +
    esc(m.description) +
    '</p><div class="catalogFoot"><small>' +
    esc(caption) +
    '</small><div class="actions">' +
    plain(tr('详情'), 'catalogInfo', m.id) +
    cta +
    '</div></div></article>'
  )
}
function modRows() {
  const q = ui.search.trim().toLowerCase()
  const filter = (m, side) =>
    [m.name, m.id, m.author, m.description, ...(m.categories || [])].join(' ').toLowerCase().includes(q) &&
    (ui.side === 'all' || tr(ui.side) === side)
  if (ui.mods === 'community') {
    const rows = db.community.filter(m => filter(m, catalogSide(m)))
    return rows.length
      ? '<div class="catalogGrid">' + rows.map(catalogCard).join('') + '</div>'
      : empty(
          tr('没有匹配的社区条目'),
          tr('试试其他关键词，或刷新社区名录。'),
          button(tr('刷新名录'), 'refreshCommunity')
        )
  }
  const local = findPack('mod').filter(p => filter(p.mod, sides(p.mod)))
  return (
    local.map(p => modRow(p)).join('') ||
    empty(
      tr('没有匹配的本地资源'),
      tr('在社区获取 MOD，或导入作者发布的 ZIP 和目录。'),
      button(tr('探索社区'), 'modTab', 'community'),
      'tackle'
    )
  )
}
pages.mods = () => {
  const key = ui.mods
  const header = tabs(
    'modTab',
    [
      ['community', tr('探索社区 · ') + db.community.length],
      ['local', tr('本地储备 · ') + findPack('mod').length],
    ],
    key
  )
  const community = key === 'community'
  return renderSections('mods', {
    'mods.sources': '<div class="row">' + header +
      (community ? button(tr('刷新名录'), 'refreshCommunity', '', 'refresh') : '') + '</div>',
    'mods.search': input('search', tr('搜索 MOD'), ui.search, tr('名称、作者或功能')),
    'mods.side': select('side', tr('运行位置'),
      [['all', tr('全部')], ...['客户端', '服务端', '双端'].map(x => [x, tr(x)])], ui.side),
    'mods.notice': community
      ? '<p class="hint">' + (db.catalogTime ? tr('更新于 ') + time(db.catalogTime) : tr('随附社区名录')) +
        '　·　' + (latest() ? tr('安装到当前游戏') + ' · ' + esc(latest().name) : tr('新建环境并安装')) + '</p>'
      : hint(latest() ? tr('安装到当前游戏') + ' · ' + latest().name : tr('新建环境并安装')),
    'mods.results': '<section id="modList">' + modRows() + '</section>',
  })
}
function installModButton(id) {
  return hot(latest() ? tr('安装到当前游戏') : tr('新建环境并安装'), 'installMod', id, 'plus')
}
function installMod(id, targetId) {
  const p = pkg(id)
  if (!p?.mod) return toast(tr('名录已变化，请刷新页面。'))
  const target = targetId ? world(targetId) : latest()
  if (!target) {
    const game = preferredBase()
    if (!usableBase(game)) {
      actions.scanForMod = () => { ui.pick = { pendingMod: id }; scanPage() }
      return popup(p.mod.name, hint(tr('选择游戏目录后继续安装此 MOD。')),
        cancel() + hot(tr('选择目录'), 'scanForMod', '', 'folder'))
    }
    return newSetup(game, () => compose({ choose: true,
      setup: { ...suggest(game), mods: [{ packageId: id, enabled: true }] } }))
  }
  const game = base(target.setup.baseId)
  if (!standalone(game)) return actions.standaloneCopy(target.id, id)
  if (!game.healthy || target.problem) {
    const resume = () => installMod(id, target.id)
    actions.checkTarget = () => run(game.healthy ? 'verify' : 'verifyBase',
      { id: game.healthy ? target.id : game.id }, resume)
    actions.relocateTarget = () => actions.relink(game.id, resume)
    actions.repairTarget = () => actions.repairAsk(target.id, resume)
    return popup(p.mod.name, note(esc(target.problem || tr('游戏文件检查未通过，请在资料库重新校验。')), 'warning'),
      cancel() + (game.healthy ? button(tr('修复文件'), 'repairTarget') :
        game.linked ? button(tr('重新定位'), 'relocateTarget') : '') +
      hot(tr('重新校验'), 'checkTarget', '', 'refresh'))
  }
  const mods = structuredClone(target.setup.mods)
  const index = mods.findIndex(slot => pkg(slot.packageId)?.mod?.id === p.mod.id)
  if (index < 0) mods.push({ packageId: id, enabled: true })
  else if (mods[index].packageId === id) mods[index].enabled = true
  else mods[index] = { packageId: id, enabled: true }
  draft = { id: target.id, setup: structuredClone(target.setup), name: target.name, modAction: true }
  return chooseDraftMods(mods, id.startsWith('@mod:') ? 'community' : 'local')
}
actions.installMod = id => installMod(id)
function showListing(id, resume = null) {
  const m = getListing(id)
  const sample = sampleFor(id)
  const exact = catalogPacks(m).find(p => p.version === m.version)
  const current = latest()
  const detail =
    hint(m.description) +
    group(
      line(tr('作者'), esc(m.author)) +
        line(tr('版本'), esc(m.version)) +
        line(tr('运行位置'), catalogSide(m)) +
        line(tr('接口版本'), esc(m.apiVersion)) +
        line(
          tr('本地版本'),
          esc(
            catalogPacks(m)
              .map(x => x.version)
              .join('、') || tr('尚未获取')
          )
        )
    )
  const done = p => {
    if (resume) return resume()
    ui.search = ''
    actions.modTab('local')
    toast(tr('已存入本地储备 · ') + p.mod.name)
  }
  actions.installListing = () => installMod(exact?.id || '@mod:' + id)
  actions.backListing = resume ? actions.draftBack : actions.close
  actions.importListing = () => importModPrompt(done, () => showListing(id, resume))
  const footer =
    plain(tr('返回'), 'backListing') +
    link(tr('作者仓库'), 'community', id) +
    button(tr('导入本地包'), 'importListing')
  const back = () => showListing(id, resume)
  actions.listingSource = () => downloadOptions(back)
  actions.findAssets = () => db.preferences.localResourcesOnly ? actions.listingSource() :
    run('modAssets', { id }, list => {
      actions.confirmAsset = index => {
        const asset = list[Number(index)]
        ask(
          tr('获取 ') + m.name,
          hint(m.repo) +
            group(
              line(tr('发布标签'), esc(asset.tag)) +
                line(tr('压缩包'), esc(asset.name)) +
                line(tr('下载大小'), bytes(asset.bytes))
            ) +
            detailBox(tr('校验信息'), hint('SHA-256: ' + asset.sha256)) +
            note(tr('MOD 可能包含本地程序。确认发布者和版本后，Hub 将下载并校验，不会立即启用。')),
          tr('下载并校验'),
          () => run('acquireMod', { id, asset }, done)
        )
      }
      popup(
        m.name,
        detail +
          (list.length
            ? list
                .map((a, i) =>
                  panel(esc(a.name), esc(a.tag) + ' · ' + bytes(a.bytes), hot(tr('获取'), 'confirmAsset', i))
                )
                .join('')
            : note(tr('没有找到对应版本且提供校验值的 ZIP。可查看作者仓库，获取后从本地导入。'))),
        footer,
        true
      )
    })
  const install = resume ? '' : hot(current ? tr('安装到当前游戏') : tr('新建环境并安装'), 'installListing', id, 'plus')
  popup(
    m.name,
    (resume ? note(tr('需要先取得 MOD 包才能检查前置。') + tr('此次检查未联网，导入或获取后将继续原方案。'), 'warning') : '') +
      detail +
      hint(m.repo) +
      (sample
        ? note(
            m.id === portraitId ? tr('启用后，在环境的 MOD 详情中选择头像。仅限本机单人游玩。') : tr('Hub 随附的社区示例，按 OFCM 源码 ') +
              sample.bundledCommit.slice(0, 7) +
              tr(' 编译。加入本地储备后，可在环境配置中启用。')
          ) +
          detailBox(
            tr('来源与校验'),
            line(tr('随附包'), esc(sample.name)) +
              line(tr('大小'), bytes(sample.bytes)) +
              line(tr('提交'), esc(sample.bundledCommit)) +
              line('SHA-256', esc(sample.sha256))
          )
        : ''),
    footer + install + (sample ? '' : button(tr('自定义更新源'), 'listingSource')) +
      (sample
          ? exact
            ? button(tr('本地详情'), 'modInfo', exact.id)
            : hot(tr('加入储备'), 'reserveSample', id, 'plus')
          : hot(tr('联网查询发布包'), 'findAssets', '', 'download')),
    true, 'detail'
  )
}
// Preserve dependent slots and their settings. The preview lists each deactivation.
function disableDependents(slots, ids) {
  const off = new Set(ids.map(x => x.toLowerCase()))
  let changed = true
  while (changed) {
    changed = false
    for (const slot of slots) {
      const mod = pkg(slot.packageId).mod
      if (slot.enabled && mod.dependencies.some(dep => off.has(dep.toLowerCase()))) {
        slot.enabled = false
        off.add(mod.id.toLowerCase())
        changed = true
      }
    }
  }
}
async function modChange(p, method, settings) {
  const w = world()
  const s = structuredClone(w.setup)
  const current = s.mods.find(x => x.packageId === p.id)
  if (method === 'remove') s.mods = s.mods.filter(x => x !== current)
  else if (method === 'toggle') current.enabled = !current.enabled
  else if (method === 'settings') current.settings = settings
  if (method === 'remove' || (method === 'toggle' && !current.enabled)) disableDependents(s.mods, [p.mod.id])
  if (method === 'toggle' && current.enabled && missingSupport(s)) {
    if (!canPlayLocal(w)) return actions.standaloneCopy(w.id)
    draft = { id: w.id, setup: structuredClone(w.setup), name: w.name }
    return chooseDraftMods(s.mods)
  }
  draft = { id: w.id, setup: s, name: w.name, modAction: true }
  await previewSetup()
}
function supportNeeds(s) {
  const enabled = s.mods.filter(x => x.enabled).map(x => pkg(x.packageId).mod)
  return { enabled, client: enabled.some(m => m.client || m.required), server: enabled.some(m => m.server) }
}
function missingSupport(s) {
  const { client, server } = supportNeeds(s)
  return (client && !s.frameworkId) || (server && pkg(s.serverId).kind !== 'enhanced')
}
function matchMods(s) {
  const version = base(s.baseId).version
  const { client, server, enabled } = supportNeeds(s)
  const issues = []
  const incompatible = []
  const pending = new Map()
  const ids = new Set(enabled.map(m => m.id.toLowerCase()))
  if (ids.size !== enabled.length) issues.push(tr('同一个 MOD 只能选一个版本。'))
  for (const m of enabled) {
    const before = issues.length
    if (m.nativePatch) issues.push(m.name + tr(' 需要修改原始场景，不能在共享环境使用。'))
    if (!supportedOfcmApis().includes(m.apiVersion))
      issues.push(m.name + tr(' 需要 MOD 接口 ') + m.apiVersion + tr('，当前支持 ') + supportedOfcmApis().join(' / ') + '。')
    if (!['*', version].includes(m.gameVersion))
      issues.push(m.name + tr(' 适配游戏 ') + m.gameVersion + tr('，当前为 ') + version + '。')
    if (issues.length !== before) incompatible.push(m.id.toLowerCase())
    for (const id of m.dependencies) {
      const key = id.toLowerCase()
      if (!ids.has(key) && !pending.has(key)) pending.set(key, id)
    }
  }
  if (client && !s.frameworkId) changeEdition(s,'client',true)
  if (server && pkg(s.serverId).kind !== 'enhanced') {
    if (!changeEdition(s,'server',true)) issues.push(tr('找不到匹配的增强版本，请重新选择。'))
  }
  const needsServer = s.serverId === '@enhanced'
  const needsClient = s.frameworkId === '@client'
  const badge = (needed, missing) =>
    !needed ? tag(tr('无需准备'), 'neutral') : missing ? tag(tr('待准备'), 'warm') : tag(tr('已就绪'))
  const report =
    group(
      line(
        tr('客户端'),
        needsClient ? badge(true, true) : tag(clientTitle(s), s.frameworkId ? 'good' : 'neutral')
      ) +
        line(
          tr('服务端'),
          needsServer ? badge(true, true) : tag(edition(mode(s) >= 2), mode(s) >= 2 ? 'good' : 'neutral')
        )
    ) +
    (pending.size ? hint(tr('预览时将查找前置') + ' · ' + [...pending.values()].map(esc).join('、')) : '') +
    (s.mods.some(x=>x.enabled && x.packageId.startsWith('@mod:')) ?
      hint(tr('先检查本地 MOD。缺少前置时，可导入本地包或确认联网获取。')) : '') +
    (issues.length
      ? note(issues.map(esc).join('<br>'), 'warning')
      : needsClient && needsLocalClient(s)
        ? hint(tr('此版本需要本地客户端组件。'))
      : needsClient || needsServer
        ? hint(tr('确认创建或应用时，Hub 会自动准备所需组件。'))
        : '')
  return { report, issues, incompatible }
}
// Keep the picker draft outside the DOM and outside the payload submitted to the host.
const reviewReturns = new WeakMap()
function chooseDraftMods(preselected = draft.setup.mods, view = 'local', editing = false) {
  const d = draft
  const defaults = d.components || { serverId: d.setup.serverId, frameworkId: d.setup.frameworkId }
  const selected = new Map(structuredClone(preselected).map(x => [x.packageId, x]))
  const initial = structuredClone(selected)
  const planned = new Set(preselected.map(x => x.packageId).filter(id => id.startsWith('@mod:')))
  const searches = { community: '', local: '' }
  const positions = {}
  let copyTarget = false
  let unlock = false
  const local = () => [...findPack('mod'), ...[...planned].map(id => pkg(id)).filter(Boolean)]
  const community = () => db.community.map(m => {
    const p = catalogPacks(m).find(p => p.version === m.version) || pkg('@mod:' + m.id)
    return { ...p, mod: { ...p.mod, description: m.description, author: m.author, repo: m.repo } }
  })
  if (!local().length) view = 'community'
  const items = () => view === 'local' ? local() : community()
  const key = p => p.mod.id.toLowerCase()
  function include(p, seen = new Set(), dependency = false) {
    if (seen.has(key(p))) return
    seen.add(key(p))
    if (p.id.startsWith('@mod:')) planned.add(p.id)
    for (const id of selected.keys())
      if (id !== p.id && key(pkg(id)) === key(p)) selected.delete(id)
    const current = selected.get(p.id) || initial.get(p.id)
    selected.set(p.id, { ...current, packageId: p.id, enabled: true, automatic: dependency && (current?.automatic ?? !current) })
    for (const dep of p.mod.dependencies) {
      const matches = local().filter(q => key(q) === dep.toLowerCase() && !q.mod.nativePatch &&
        supportedOfcmApis().includes(q.mod.apiVersion) && ['*', base(d.setup.baseId).version].includes(q.mod.gameVersion))
      const resolved = matches.find(q => selected.has(q.id)) || (matches.length === 1 ? matches[0] : null)
      if (resolved) include(resolved, seen, true)
    }
  }
  function optionRows() {
    const q = searches[view].trim().toLowerCase()
    return items().map((p, i) => {
      const m = p.mod
      if (![m.name, m.id, m.author, m.description, m.version].join(' ').toLowerCase().includes(q)) return ''
      return choiceCard(p, i, selected.get(p.id))
    }).join('') || hint(tr('没有匹配的 MOD'))
  }
  function refresh(id) {
    const pos = rememberList()
    $('choices').innerHTML = optionRows()
    update()
    restoreList(pos)
    const row = [...$('choices').children].find(el => el.dataset.pack === id)
    row?.querySelector('input')?.focus({ preventScroll: true })
    if (document.body.classList.contains('authored')) {
      row?.classList.add('touched')
      $('matchActions').querySelector('.tag')?.classList.add('touched')
      $('supportReport').firstElementChild?.classList.add('touched')
    }
  }
  function toggle(id, checked) {
    if (checked) include(pkg(id))
    else {
      selected.delete(id)
      disableDependents([...selected.values()], [pkg(id).mod.id])
      for (const [key,slot] of selected)
        if (!slot.enabled && !initial.has(key)) selected.delete(key)
    }
  }
  const cancelSelection = () => {
    if (editing || !d.id) editDraft()
    else dlg.close()
  }
  function open(focus) {
    draft = d
    actions.leavePicker = cancelSelection
    actions.chooserTab = next => {
      positions[view] = rememberList()
      view = next
      open()
    }
    actions.addDraftMod = () => {
      positions[view] = rememberList()
      importModPrompt(p => {
        include(p)
        view = 'local'
        searches.local = ''
        open(p.id)
      }, () => open())
    }
    actions.choiceInfo = id => {
      positions[view] = rememberList()
      const p = items().find(x => x.id === id)
      const back = () => open(id)
      actions.choiceReturn = back
      actions.choiceToggle = () => { toggle(id, !selected.has(id)); back() }
      popup(p.mod.name, choiceDetails(p),
        plain(tr('返回列表'), 'choiceReturn', '', 'back') +
        (getListing(p.mod.id) ? link(tr('作者仓库'), 'community', p.mod.id) : '') +
        hot(selected.has(id) ? tr('移出搭配') : tr('加入搭配'), 'choiceToggle'),
        false, 'detail', back)
    }
    popup(tr('选择 MOD · ') + d.name,
      chooserBody(view, local().length, db.community.length, searches[view], optionRows(), ''),
      plain(editing || !d.id ? tr('返回修改') : tr('取消'), 'leavePicker') +
        '<div class="actions" id="matchActions"></div>', true, 'chooser', cancelSelection)
    $('choiceSearch').oninput = e => {
      searches[view] = e.target.value
      $('choices').innerHTML = optionRows()
      $('choices').scrollTo(0, 0)
    }
    $('choices').onchange = event => {
      const el = event.target
      if (!el.dataset.package) return
      toggle(el.dataset.package, el.checked)
      refresh(el.dataset.package)
    }
    update()
    restoreList(positions[view], focus)
  }
  function update() {
    const s = { ...structuredClone(d.setup), ...defaults, mods: structuredClone([...selected.values()]) }
    if (d.id) {
      const active = new Set(s.mods.filter(x => x.enabled).map(x => key(pkg(x.packageId))))
      const removed = world(d.id).setup.mods.filter(x => x.enabled)
        .map(x => key(pkg(x.packageId))).filter(id => !active.has(id))
      disableDependents(s.mods, removed)
      s.mods = s.mods.filter(x => x.enabled || !x.packageId.startsWith('@'))
    }
    if (unlock) s.keepPureServer = false
    const { report, issues, incompatible } = matchMods(s)
    const disabled = s.mods.filter(x => !x.enabled && initial.get(x.packageId)?.enabled)
    const changed = d.id && (s.serverId !== d.setup.serverId || s.frameworkId !== d.setup.frameworkId)
    const protectedServer = s.keepPureServer && supportNeeds(s).server
    const stockOf = setup => setup.serverId === '@enhanced' ? setup.stockTag || model.ofcm.stock :
      resourceVersion(pkg(setup.serverId))
    const forceCopy = !!d.id && (protectedServer || stockOf(s) !== stockOf(d.setup))
    const copyChoice = changed && !forceCopy
    $('supportReport').innerHTML =
      (s.mods.length ? report : hint(tr('选择需要的 MOD，Hub 会匹配客户端和服务端版本。'))) +
      (disabled.length
        ? note(tr('同时停用：') + disabled.map(x => esc(pkg(x.packageId).mod.name)).join('、'), 'warning')
        : '') +
      (protectedServer && !d.id ? note(tr('纯净版服务端已锁定'), 'warning') : '') +
      (forceCopy
        ? note(
            protectedServer
              ? tr('已锁定纯净版服务端。请创建增强副本，或返回设置解除锁定。')
              : tr('服务端版本不同，需要创建独立副本。'),
            'warning'
          )
        : copyChoice
          ? tick('copyTarget', tr('另建副本，保留原环境'), copyTarget)
          : '')
    const blocked = issues.length || (protectedServer && !d.id)
    const alternatives = incompatible.flatMap(id => {
      const matches = findPack('mod').filter(p => key(p) === id && !p.mod.nativePatch &&
        supportedOfcmApis().includes(p.mod.apiVersion) && ['*', base(s.baseId).version].includes(p.mod.gameVersion))
      return matches.length === 1 ? matches : []
    })
    const resolve = alternatives.map(p => button(tr('使用本地兼容版本') + ' · ' + p.mod.name + ' ' + p.version,
      'replaceSelection', p.id)).join('') +
      (protectedServer && !d.id ? button(tr('解除锁定并启用增强'), 'unlockSelection') : '') +
      (incompatible.length ? button(tr('移除不兼容的选择'), 'dropIncompatible') : '') +
      (issues.length > incompatible.length ? button(tr('检查增强版本'), 'checkSelection') : '') +
      (issues.length ? button(tr('导入本地包'), 'addDraftMod', '', '', 'folder') : '')
    if (resolve) $('supportReport').insertAdjacentHTML('beforeend', '<div class="actions">' + resolve + '</div>')
    $('matchActions').innerHTML = tag(tr('已选') + ' ' + selected.size, 'neutral') +
      (blocked ? button(tr('处理问题'), 'showSelectionIssues') : '') +
      hot(forceCopy ? tr('创建增强副本') : d.id ? tr('下一步') : tr('确认选择'), 'useMatch', '', 'check')
    const primary = $('matchActions').querySelector('[data-action=useMatch]')
    primary.disabled = !!blocked
    primary.setAttribute('aria-describedby', 'supportReport')
    actions.showSelectionIssues = () => {
      $('supportReport').scrollIntoView({ block: 'nearest' })
      $('supportReport').querySelector('button')?.focus({ preventScroll: true })
    }
    actions.unlockSelection = () => { unlock = true; update() }
    actions.replaceSelection = id => {
      const match = alternatives.find(p => p.id === id)
      if (!match) return
      include(match)
      view = 'local'
      searches.local = ''
      open(id)
    }
    actions.dropIncompatible = () => {
      for (const id of [...selected.keys()]) if (incompatible.includes(key(pkg(id)))) toggle(id, false)
      refresh()
    }
    actions.checkSelection = () => {
      positions[view] = rememberList()
      return checkBuildCatalog(() => open(), () => open())
    }
    if ($('copyTarget')) $('copyTarget').onchange = e => { copyTarget = e.target.checked }
    actions.useMatch = () => {
      if (blocked) return actions.showSelectionIssues()
      if (forceCopy || (copyChoice && copyTarget))
        return compose({
          source: d.id, components: defaults,
          name: newName(d.name.slice(0, 28) + tr(' · 增强副本')),
          cover: world(d.id).cover, setup: { ...s, keepPureServer: false },
        })
      if (d.id) {
        positions[view] = rememberList()
        draft = { ...d, components: defaults, setup: s }
        reviewReturns.set(draft, () => open())
        return previewSetup()
      }
      d.components = defaults
      d.setup = s
      editDraft()
    }
  }
  open()
}
function importModPrompt(after, back) {
  actions.importBack = back || actions.close
  actions.importMod = async kind => {
    const path = await pick(kind)
    if (path) await run('mod', { path }, after)
  }
  popup(
    tr('导入本地 MOD'),
    hint(tr('收录后可以选择要启用的 MOD。')) +
      note(tr('MOD 可以在本机运行代码。请核对作者和文件来源。'), 'warning'),
    plain(tr('返回'), 'importBack') +
      button(tr('选择目录'), 'importMod', 'folder') +
      hot(tr('选择 ZIP 或 mod.json'), 'importMod', 'mod'), false, '', back
  )
}
const portraitId = 'community.rf4hub.local-portrait'
function portraitEditor(key) {
  return '<div class="portraitPicker"><input type="hidden" id="setting0" value="' + esc(key) + '">' +
    '<img id="portraitImage" alt="' + esc(tr('角色头像')) + '" hidden>' +
    '<div><div id="portraitStatus" role="status">' + esc(tr('使用游戏默认头像')) + '</div>' +
    hint(tr('选择 8 MB 以内的 PNG，自动居中裁剪。仅在本机当前环境显示。')) +
    '<div class="actions">' + button(tr('选择头像'), 'pickPortrait') +
    plain(tr('恢复默认头像'), 'clearPortrait') + '</div></div></div>'
}
function displayPortrait(value, missing = false) {
  const img = $('portraitImage')
  if (!img) return
  img.hidden = !value
  if (value) img.src = value.url
  else img.removeAttribute('src')
  $('portraitStatus').textContent = tr(value ? '角色头像' : missing ? '找不到本地头像，请重新选择。' : '使用游戏默认头像')
}
async function loadPortrait(input) {
  const key = input.value
  if (!key) return
  const result = await post('readPortrait', { key })
  if ($('setting0') === input && input.value === key) displayPortrait(result, !result)
}
function modInfo(id) {
  const p = pkg(id),
    m = p.mod
  const slot = ui.page === 'world' && world()?.setup.mods.find(x => x.packageId === id)
  const fields = Object.keys(m.settings || {})
  const portrait = slot && m.id === portraitId && fields.length === 1 && fields[0] === 'portrait'
  const settings =
    slot && fields.length
      ? portrait ? portraitEditor(slot.settings?.portrait ?? m.settings.portrait) : bar(tr('作者公开设置')) +
        fields.map((key, i) => input('setting' + i, key, slot.settings?.[key] ?? m.settings[key])).join('')
      : ''
  popup(
    m.name,
    group(
      line(tr('版本'), esc(m.version)) +
        line(tr('运行端'), sides(m)) +
        line(tr('依赖'), esc(m.dependencies.join('、') || tr('无'))) +
        line(tr('游戏'), esc(m.gameVersion)) +
        line(tr('MOD 接口'), esc(m.apiVersion)) + modContents(m, true) +
        (m.clientBundle ? line(tr('配套内容'), tr('客户端插件与工具')) : '')
    ) +
      detailBox(
        tr('清单与来源'),
        line(tr('标识'), esc(m.id)) +
          line(tr('来源'), p.source?.startsWith('https:') ? esc(p.source) : tr('本地导入')) +
          line(tr('目录摘要'), esc(p.digest)) +
          line(tr('文件'), esc(m.entryFiles.join('、'))) +
          line(tr('声明能力'), esc(m.capabilities.join('、') || tr('无')))
      ) +
      settings,
    (slot ? '' : installModButton(id) + plain(tr('引用与清理'), 'modRefs', id)) +
      (settings ? hot(tr('预览设置'), 'modSettings', id) : button(tr('关闭'), 'close')),
    false, 'detail'
  )
  if (portrait) loadPortrait($('setting0')).catch(() => displayPortrait(null, true))
}
function planResult(result) {
  const p = result.plan
  ui.plan = p
  if (result.missing.length) {
    popup(
      tr('方案还缺少组件'),
      group(result.missing.map(hint).join('')) +
        hint(tr('导入后自动复查，已选方案会保留。')),
      button(tr('打开资料库'), 'lib', 'base') + button(tr('重新检查'), 'retryPlan') +
        button(tr('使用本地 ZIP'), 'planServer') + hot(tr('导入本地 MOD'), 'planMod')
    )
    return
  }
  ui.plan = null
  compose({ setup: result.setup, plan: true, name: newName(tr('导入的搭配')) })
}
Object.assign(actions, {
  draftMods: () => {
    readDraft(false)
    chooseDraftMods(draft.setup.mods, 'local', true)
  },
  selectMods: id => {
    const w = world(id)
    draft = { id, setup: structuredClone(w.setup), name: w.name }
    chooseDraftMods()
  },
  browseMods: () => {
    ui.mods = 'community'
    ui.side = 'all'
    ui.search = ''
    go('mods')
  },
  reserveSample,
  catalogInfo: id => showListing(id),
  pickMod: () =>
    importModPrompt(p => {
      ui.mods = 'local'
      ui.side = 'all'
      go('mods')
      modInfo(p.id)
    }),
  modTab: key => {
    ui.mods = key
    ui.side = 'all'
    ui.search = ''
    draw()
  },
  modInfo,
  modRefs: id => (referenceList(id).length ? actions.refs(id) : actions.release(id)),

  toggle: id => modChange(pkg(id), 'toggle'),
  removeMod: id => modChange(pkg(id), 'remove'),
  pickPortrait: async () => {
    const field = $('setting0')
    const value = await post('pickPortrait')
    if (!value || !field || $('setting0') !== field) return
    field.value = value.key
    displayPortrait(value)
  },
  clearPortrait: () => {
    $('setting0').value = ''
    displayPortrait(null)
  },
  modSettings: id =>
    modChange(
      pkg(id),
      'settings',
      Object.fromEntries(Object.keys(pkg(id).mod.settings).map((k, i) => [k, $('setting' + i).value]))
    ),
  refreshCommunity: () => db.preferences.localResourcesOnly
    ? downloadOptions(() => db.preferences.localResourcesOnly ? actions.close() : run('community'), actions.close)
    : run('community'),
  readPlan: async () => {
    const path = await pick('plan')
    if (path) planResult(await post('readPlan', { path }))
  },
  planMod: () => importModPrompt(actions.retryPlan, actions.retryPlan),
  planServer: () => importLocalServer(actions.retryPlan),
  retryPlan: async () => planResult(await post('resolve', { profile: ui.plan })),
})
