'use strict'
const worldOptions = items => items.map(w => [w.id, w.name + ' · ' + kinds[mode(w.setup)]])
const artPicker = i =>
  '<fieldset><legend>' +
  tr('环境封面') +
  '</legend><div class="artPicker">' +
  coverNames()
    .map(
      (t, k) =>
        '<label class="' +
        cover(k) +
        '"><input name="cover" type="radio" value="' +
        k +
        '" ' +
        (k === i ? 'checked' : '') +
        '><span>' +
        t +
        '</span></label>'
    )
    .join('') +
  '</div></fieldset>'
const getArt = () => Number(dlg.querySelector('[name=cover]:checked')?.value || 0)
function worldNameTaken(name) {
  const key = name.toLowerCase()
  return db.worlds.some(w => w.name.toLowerCase() === key)
}
function newName(stem) {
  let i = 1,
    name = stem
  while (worldNameTaken(name)) name = stem + ' ' + ++i
  return name
}
function plannedPack(id) {
  if (!id?.startsWith('@')) return
  if (id === '@client') return { id, kind: 'framework', version: model.ofcm.api, digest: '' }
  if (id === '@enhanced') return { id, kind: 'enhanced', version: draft?.setup?.stockTag || model.ofcm.stock, digest: '' }
  if (id.startsWith('@stock:')) return { id, kind: 'server', version: id.slice(7), digest: '' }
  if (id.startsWith('@mod:')) {
    const m = getListing(id.slice(5))
    if (m)
      return {
        id,
        kind: 'mod',
        version: m.version,
        label: m.name,
        mod: {
          ...m,
          client: m.sides.includes('client'),
          server: m.sides.some(x => x.startsWith('server')),
          gameVersion: '*',
          dependencies: [],
          settings: {},
        },
      }
  }
}
function serverChoices(v) {
  const stock = findPack('server', v)
  const offers = orderedReleases(v)
    .filter(r => !stock.some(p => p.version === r.tag))
    .map(r => plannedPack('@stock:' + r.tag))
  return [...servers(v).filter(p => p.kind === 'server'), ...offers, ...findPack('enhanced', v)]
}
// A choice is either a repository revision, a library ID for a legacy import, or "latest" until preview.
function buildChoice(s, side) {
  const item = pkg(side === 'client' ? s.frameworkId : s.serverId)
  if (item && !item.id.startsWith('@') && ['framework','enhanced'].includes(item.kind))
    return /^[0-9a-f]{40}$/.test(item.source) ? item.source : item.id
  return s[side + 'Revision'] || 'latest'
}
function resourceVersion(p) {
  return p.pair?.resourceTag || p.version.split('+')[0]
}
function supportsResources(r, stock) {
  return r.resourceTags ? r.resourceTags.includes(stock) : r.stock === stock
}
function matchesDistribution(p, r) {
  if (p.source !== r.commit) return false
  if (!r.release?.server) return true
  if (p.kind === 'framework') return p.clientArchive === r.release.client.sha256
  return p.pair?.serverSha256 === r.release.server.sha256 && p.pair?.manifestSha256 === r.release.manifest?.sha256
}
function buildRows(side, version, stock) {
  const kind = side === 'client' ? 'framework' : 'enhanced'
  const packs = findPack(kind,version).filter(p => side === 'client'
    ? supportedOfcmApis().includes(p.version) : resourceVersion(p) === stock)
  const builds = (model.ofcm.builds || []).filter(r => r.game === version &&
    (!model.ofcm.needsCatalog || !r.release || r[side+'Ready']) && (side==='client' || supportsResources(r,stock)))
  const options = builds.map(r => ({
    key:r.commit, id:packs.find(p=>matchesDistribution(p,r) && (side==='client'||p.version===r.serverVersion))?.id,
    revision:r, available:r[side+'Available'], title:releaseName(r)+(r.api ? ' · API '+r.api : '')+(r.date ? ' · '+r.date.slice(0,10) : '')
  }))
  for (const p of packs) if (!options.some(x=>x.id===p.id || x.key===p.source))
    options.push({key:/^[0-9a-f]{40}$/.test(p.source)?p.source:p.id,id:p.id,title:p.version+' · '+(p.source==='local'?tr('本地导入'):(p.source||p.id).slice(0,8))})
  return options
}
function chooseBuild(s, side, choice, stock) {
  const version = base(s.baseId).version
  const rows = buildRows(side,version,stock)
  const target = rows.find(x=>x.key===choice)
  if (choice !== 'latest' && (!target || target.available===false)) return false
  if (side === 'server' && !target && stock!==model.ofcm.stock && !rows.some(row=>row.available!==false)) {
    const pending = model.ofcm.needsCatalog && (db.releases.some(r=>r.tag===stock && r.host) ||
      findPack('server',version).some(p=>p.version===stock && p.host))
    if (!pending) return false
  }
  s[side+'Revision'] = choice
  if (side==='server') s.stockTag=stock
  const id = target?.id
  s[side==='client'?'frameworkId':'serverId'] = id || (side==='client'?'@client':'@enhanced')
  return true
}
function changeEdition(s, side, enabled, requested) {
  const service=pkg(s.serverId)
  const stock=s.serverId==='@enhanced' ? s.stockTag||model.ofcm.stock : resourceVersion(service)
  const choice=requested || buildChoice(s,side)
  if(enabled) return chooseBuild(s,side,choice,stock)
  s[side+'Revision']=choice
  if(side==='client') s.frameworkId=''
  else {
    const pure=serverChoices(base(s.baseId).version).find(p=>p.kind==='server' && p.version===stock)
    if(!pure) return false
    s.serverId=pure.id
    s.stockTag=stock
  }
  return true
}
const gameRegionForLanguage = (lang = language()) =>
  ({ zh: 'CN', en: 'EN', fr: 'FR', ru: 'RU', pt: 'EN' })[lang] || 'CN'
const gameRegionOptions = () => [
  ['CN', '中文 · CN'],
  ['RU', 'Русский · RU'],
  ['EN', 'English · EN'],
  ['US', 'English (US) · US'],
  ['GL', tr('全球') + ' · GL'],
  ['DE', 'Deutsch · DE'],
  ['FR', 'Français · FR'],
  ['PL', 'Polski · PL'],
  ['ES', 'Español · ES'],
  ['IT', 'Italiano · IT'],
  ['KR', '한국어 · KR'],
  ['JP', '日本語 · JP'],
  ['ID', 'Bahasa Indonesia · ID'],
]
actions.retryRevision=side=>popup(tr('增强版本'),hint(tr('找不到匹配的增强版本，请重新选择。')),
  button(tr('返回'),'draftBack')+hot(tr('最新兼容版本'),'pickLatest',side))
actions.pickLatest=side=>{
  editDraft()
  switchEdition(side,'latest')
}
function suggest(game = preferredBase()) {
  return {
    baseId: game?.id || '',
    serverId: game ? serverChoices(game.version).find(p => !previewServer(p.version))?.id || '' : '',
    frameworkId: '',
    mods: [],
    strict: false,
    region: gameRegionForLanguage(),
    regionExplicit: true,
    logLevel: 'info',
  }
}
function compose(values = {}) {
  const requested = values.setup || suggest()
  const game = base(requested.baseId)
  const ready = game?.healthy && (standalone(game) || values.restore || values.id || values.plan)
  const matching = ready ? serverChoices(game.version) : []
  if (!ready || !matching.length || !requested.serverId) {
    const rel = ready && matchingRelease(game.version)
    const resume = installed => {
      if (installed.gameVersion !== game.version) {
        library('servers')
        toast(tr('已收录此版本。当前游戏需要匹配 ') + game.version + tr(' 的本地服务。'))
        return
      }
      compose({ ...values, setup: { ...requested, serverId: installed.id } })
    }
    actions.installFirst = () => actions.downloadAsk(rel.tag, resume)
    actions.localFirst = () => importLocalServer(resume)
    popup(
      tr('先准备游戏环境'),
      panel(
        tr('游戏文件'),
        ready
          ? channelName(game) + ' · ' + esc(game.version)
          : game && !game.healthy
            ? tr('文件检查未通过，请在资料库重新校验。')
            : tr('选择包含 rf4_x64.exe 的游戏目录。'),
        ready
          ? tag(tr('已就绪'))
          : game && !game.healthy
            ? hot(tr('查看文件'), 'lib', 'base')
            : hot(tr('选择目录'), 'scan'),
        'camp'
      ) +
        panel(
          tr('本地服务'),
          !ready
            ? tr('确认游戏版本后，Hub 会匹配本地服务。')
            : rel
              ? tr('纯净版 ') + esc(rel.tag) + tr(' · 下载包 ') + bytes(rel.bytes) + tr(' · 与游戏版本匹配')
              : tr('请检查更新，或导入社区完整 ZIP。'),
          !ready
            ? tag(tr('等待游戏版本'), 'neutral')
            : (rel
                ? hot(tr('下载并安装'), 'installFirst', '', 'download')
                : button(tr('查看版本'), 'lib', 'servers')) + button(tr('使用本地 ZIP'), 'localFirst'),
          'beacon'
        ) +
        note(tr('单机也需要本地服务来运行游戏世界和保存进度。想玩 MOD 时再添加扩展支持。')),
      cancel()
    )
    return
  }
  draft = {
    setup: requested,
    name: newName(tr('我的湖畔')),
    cover: 3 + (db.worlds.length % daylight().length),
    ...values,
  }
  if (requested.serverId !== '@enhanced' && !matching.some(p => p.id === requested.serverId)) {
    popup(
      tr('本地服务不匹配'),
      hint(tr('需要适配游戏 ') + game.version + tr(' 的服务，请核对原搭配。')),
      button(tr('查看版本'), 'lib', 'servers')
    )
    return
  }
  if (values.choose) return chooseDraftMods()
  editDraft()
}
function releaseKind(r) {
  return tr(!r.release ? '源码' : r.release.archived ? '已下架' : r.release.preview ? '预览版' : '正式版')
}
function releaseName(r) {
  if (!r) return ''
  return releaseKind(r) + ' · ' + (r.release?.tag.replace(/^preview-/, '') || r.commit.slice(0, 8))
}
function releaseOptions(rows, current) {
  return [[ 'latest', tr('最新兼容版本') ], ...rows
    .filter(r => r.available !== false || r.key === current)
    .map(r => [r.key, r.title + (r.id ? ' · ' + tr('已就绪') : '')])]
}
function editionBuilds(s) {
  if (!s.baseId) return '<div class="fields">'+['客户端增强版本','服务端增强版本'].map((label,i)=>
    select('demoBuild'+i,tr(label),[['demo',tr('最新兼容版本')]],'demo')).join('')+'</div>'
  const stock = s.serverId === '@enhanced' ? s.stockTag || model.ofcm.stock : resourceVersion(pkg(s.serverId))
  const version = base(s.baseId).version
  const tags = [...new Set([stock, ...serverChoices(version).filter(p=>p.kind==='server').map(p=>p.version)])]
  const service = !draft.id && tags.length > 1
    ? select('stockVersion',tr('服务端版本'),tags.map(x=>[x,x]),stock)
    : '<div class="versionMeta"><small>'+tr('服务端版本')+'</small><strong>'+esc(stock)+'</strong></div>'
  const sides = ['client','server'].filter(side=>side==='client' ? s.frameworkId : mode(s)>=2)
  if (!sides.length) return tags.length > 1 && !draft.id ? service : ''
  const rows = {client:buildRows('client',version,stock),server:buildRows('server',version,stock)}
  const selected = sides.map(side=>buildChoice(s,side))
  const shared = rows.server.filter(x=>x.available!==false && rows.client.some(y=>y.key===x.key && y.available!==false))
  const unified = sides.length===2 && !draft.separate && selected[0]===selected[1] &&
    (selected[0]==='latest' || shared.some(x=>x.key===selected[0]))
  const fields = unified
    ? select('pairedBuild', tr('双端增强版本'), releaseOptions(shared,selected[0]), selected[0])
    : sides.map((side,i)=>select(side+'Build',tr(side==='client'?'客户端增强版本':'服务端增强版本'),
      releaseOptions(rows[side],selected[i]),selected[i])).join('')
  const choices = unified ? shared : rows[sides[0]].filter(x=>x.available!==false)
  const local = choices.find(x=>x.id && (!unified || rows.client.some(y=>y.key===x.key && y.id)))
  const automatic = sides.includes('client') && !draft.componentPath && choices.find(x=>
    x.revision?.release?.interop && !x.revision.release.archived && (!unified || x.revision.release.server))
  const recommended = (local || automatic || (sides.includes('server') && choices.find(x=>x.revision?.release?.server)) || choices[0])?.revision
  const info = selected.includes('latest')
    ? (recommended && db.ofcmChecked ? releaseName(recommended) : tr('最新兼容版本')) : tr('已锁定版本')
  return '<section class="releasePicker"><div class="versionChoices">'+service+fields+'</div>'+
    '<div class="versionCaption">'+tag(info,'neutral')+
    (sides.length===2 ? plain(tr(unified?'分别选择':'统一版本'),'linkVersions',unified?'split':'link') : '')+
    plain(tr('检查增强版本'),'refreshBuilds','draft','refresh')+'</div>'+
    (selected.includes('latest') ? hint(tr('确认时锁定版本，已有环境不会自动升级。')) : '')+'</section>'
}
actions.linkVersions = value => {
  readDraft(false)
  draft.separate = value === 'split'
  if (!draft.separate) {
    const s = draft.setup
    const chosen = buildChoice(s,'server')
    const stock = s.serverId==='@enhanced' ? s.stockTag : resourceVersion(pkg(s.serverId))
    const common = buildRows('client',base(s.baseId).version,stock).some(x=>x.key===chosen && x.available!==false)
    for (const side of ['client','server']) changeEdition(s,side,true,common ? chosen : 'latest')
    draft.components = {frameworkId:s.frameworkId,serverId:s.serverId}
  }
  editDraft()
}
actions.refreshBuilds = async value => {
  const editing = value === 'draft'
  if (editing) readDraft(false)
  if (db.preferences.localResourcesOnly) {
    const back = editing ? editDraft : actions.close
    return downloadOptions(() => {
      if (db.preferences.localResourcesOnly) return back()
      if (editing) editDraft()
      return actions.refreshBuilds(value)
    }, back)
  }
  const sources = value === 'sources'
  const page = sources ? sourcePage + 1 : Number(value) || 1
  return run('revisions',{page,sources}, count=>{
    if (editing) { draft.checkedCatalog = true; editDraft() }
    else {
      if (sources) sourcePage=page
      else {
        buildPage=page
        if (page===1) { sourcePage=0; selectedBuild='' }
      }
      draw()
    }
    toast(count ? tr('兼容版本')+' · '+count : tr('本页没有匹配的增强版本。'))
  })
}
function needsLocalClient(s) {
  if (model.localClient || draft?.componentPath) return false
  const choice = s.clientRevision || 'latest'
  if (choice === 'latest' && model.ofcm.needsCatalog) return false
  return !model.ofcm.builds.some(r => (choice === 'latest' ? !r.release?.archived : choice === r.commit) &&
    (r.clientReady || r.release?.interop && r.clientAvailable !== false))
}
function editionRows(s) {
  const row = (key, title, enabled, art) =>
    '<div class="editionRow art ' +
    art +
    '"><div><small>' +
    title +
    '</small><h3>' +
    edition(enabled) +
    '</h3>' +
    ((key === 'client' ? s.frameworkId : s.serverId)?.startsWith('@')
      ? '<small>' + (key === 'client' && needsLocalClient(s)
        ? tr('此版本需要本地客户端组件。') : tr('确认后自动准备')) + '</small>'
      : '') +
    '</div>' +
    '<button type="button" role="switch" class="editionSwitch" aria-label="' +
    title +
    (tr(' MOD 增强') + '" aria-checked="') +
    enabled +
    '" data-action="switchEdition" data-value="' +
    key +
    '"><span></span></button></div>'
  return (
    '<div class="editionGrid">' +
    row('client', tr('客户端'), !!s.frameworkId, 'lantern') +
    row('server', tr('服务端'), mode(s) >= 2, 'beacon') +
    '</div>' +
    editionBuilds(s) +
    (mode(s) < 2 ? tick('keepPure', tr('锁定纯净版服务端，仅允许客户端 MOD'), s.keepPureServer) : '')
  )
}
async function affectedMods(s) {
  const slots = s.mods.filter(x => x.enabled)
  if (!slots.length) return []
  const mods = slots.map(slot => {
    const { id, client, server, required, dependencies } = pkg(slot.packageId).mod
    return { id, client, server, required, dependencies }
  })
  const disabled = new Set(await post('editionImpact', {
    draft: { client: !!s.frameworkId, server: mode(s) >= 2, mods },
  }))
  return slots.filter(slot => disabled.has(pkg(slot.packageId).mod.id))
}
async function switchEdition(side,override) {
  readDraft(false)
  const d = draft,
    s = structuredClone(d.setup),
    service = pkg(s.serverId)
  const back = () => editDraft()
  if (side === 'client') {
    if (!changeEdition(s,'client',!s.frameworkId,override)) return actions.retryRevision('client')
  } else {
    if (s.keepPureServer) {
      actions.unlockEdition = () => {
        d.setup.keepPureServer = false
        editDraft()
        return switchEdition('server', override)
      }
      return popup(tr('纯净版服务端已锁定'), hint(tr('确认后自动准备')),
        button(tr('返回'), 'draftBack') + hot(tr('解除锁定并启用增强'), 'unlockEdition'))
    }
    const switched=changeEdition(s,'server',service.kind==='server',override)
    if (!switched && !override && service.kind==='server' && s.serverRevision && s.serverRevision!=='latest')
      return actions.retryRevision('server')
    if (!switched) {
      actions.checkEdition = () => checkBuildCatalog(() => {
        editDraft()
        return switchEdition('server', 'latest')
      }, back)
      return popup(tr('需要匹配的服务端'), hint(tr('找不到匹配的增强版本，请重新选择。')),
        button(tr('返回'), 'draftBack') + hot(tr('检查增强版本'), 'checkEdition'))
    }
  }
  const editor = $('envName')
  const affected = await affectedMods(s)
  if (draft !== d || !dlg.open || editor !== $('envName')) return
  {
    if (mode(s) !== 3) s.strict = false
    const apply = () => {
      for (const slot of affected) slot.enabled = false
      s.mods = s.mods.filter(x => x.enabled || !x.packageId.startsWith('@'))
      d.setup = s
      d.components = {
        ...(d.components || { frameworkId: s.frameworkId, serverId: s.serverId }),
        [side === 'client' ? 'frameworkId' : 'serverId']: side === 'client' ? s.frameworkId : s.serverId,
      }
      back()
    }
    actions.stopAffected = apply
    if (affected.length)
      return popup(
        tr('同时停用 ') + affected.length + tr(' 个 MOD'),
        hint(tr('以下 MOD 依赖即将关闭的组件或其他受影响的 MOD。保留本地包和设置，之后可以重新启用。')) +
          group(affected.map(x => line(pkg(x.packageId).mod.name, tag(tr('将停用'), 'warm'))).join('')),
        plain(tr('返回'), 'draftBack') + hot(tr('切换并停用'), 'stopAffected')
      )
    apply()
  }
}
function editDraft() {
  const d = draft,
    s = d.setup
  const edit = d.id,
    source = d.source && world(d.source)
  const name = edit
    ? tr('调整搭配 · ') + world(edit).name
    : d.restore
      ? tr('恢复到新环境')
      : source
        ? tr('复制环境')
        : tr('创建游戏环境')
  const canChange = !edit && !d.restore && !d.plan
  const game = base(s.baseId)
  const identity = edit ? '' : input('envName', tr('环境名称'), d.name, tr('为这套环境起个名字'))
  const editions = d.restore || d.plan ? '' : '<div id="editions">' + editionRows(s) + '</div>'
  let form = '', advanced = ''
  if (canChange) {
    form += '<div id="summary"></div>'
    advanced +=
      select(
        'baseSelect',
        tr('游戏文件'),
        db.bases
          .filter(b => usableBase(b) && serverChoices(b.version).length)
          .map(b => [b.id, channelName(b) + ' · ' + b.version]),
        s.baseId
      )
  } else {
    form += group(
      line(tr('游戏版本'), channelName(game) + ' · ' + esc(game.version)) +
        line(tr('本地服务'), esc(serverTitle(pkg(s.serverId)))) +
        line(tr('游玩方式'), kinds[mode(s)])
    )
  }
  if (!d.restore && !d.plan)
    form +=
      select('gameRegion', tr('游戏地区'), gameRegionOptions(), s.region) +
      hint(tr('同时设置客户端启动地区和服务器地区。'))
  if (edit)
    form +=
      '<div class="row">' +
      hint('RF4 ' + game.version + tr(' · 服务端 ') + pkg(s.serverId).version.split('+')[0]) +
      button(tr('选择 MOD'), 'draftMods', '', '', 'mods') +
      '</div>'
  if (s.mods.length)
    form += detailBox(
      tr('当前搭配 · ') + s.mods.length + tr(' 个 MOD'),
      s.mods.map(slot => line(pkg(slot.packageId).label, slot.enabled ? tr('启用') : tr('停用'))).join('')
    )
  const setup = form
  form = edit ? '' : artPicker(d.cover)
  if (source && model.saveIds.includes(source.id))
    form += tick(
      'cloneSave',
      tr('复制“') + source.name + tr('”当前进度，使用独立存档'),
      d.clone === source.id
    )
  else if (d.restore) {
    const b = db.backups.find(b => b.id === d.restore)
    form += note(
      backupRoute(b) + tr('。按原搭配恢复 ') + time(b.created) + tr(' 的进度，保留现有环境和备份。')
    )
  } else if (d.external) form += note(tr('从已登记的本地服务端复制标准进度数据。需先在 RF4 Hub 安全停服。'))
  else if (!edit) form += hint(tr('使用独立新档。存档和配置不会与其他环境共用。'))
  if (!d.restore && !d.plan) {
    advanced +=
      select(
        'level',
        tr('服务端日志级别'),
        [
          ['info', tr('常规')],
          ['warn', tr('只看警告与错误')],
          ['error', tr('只看错误')],
          ['debug', tr('详细调试')],
        ],
        s.logLevel
      ) +
      '<div id="strictLine">' +
      tick('strict', tr('要求双端完成 MOD 协商后再进入游戏'), s.strict) +
      '</div>'
    advanced = detailBox(edit ? tr('高级设置 · 运行参数') : tr('高级设置 · 游戏版本、运行组件与日志'), advanced)
  }
  const editor = freeSections('editor', {identity, editions, setup, cover:form, options:advanced})
  popup(name, editor, cancel() + hot(tr('检查并预览'), 'previewDraft', '', 'arrow'), true, 'editor')
  function summary() {
    const opt = {...s}
    const k = mode(opt)
    if ($('editions')) {
      opt.keepPureServer = $('keepPure')?.checked ?? s.keepPureServer
      opt.baseId = $('baseSelect')?.value || s.baseId
      $('editions').innerHTML = editionRows(opt)
      if ($('stockVersion')) $('stockVersion').onchange=()=>{
        readDraft(false)
        const tag=$('stockVersion').value
        const next=serverChoices(base(s.baseId).version).find(p=>p.kind==='server' && p.version===tag)
        if(!next) return
        s.serverId=next.id
        s.serverRevision=''
        s.stockTag=tag
        if(k>=2 && !changeEdition(s,'server',true,'latest')) s.strict=false
        if(d.components) d.components.serverId=s.serverId
        editDraft()
      }
      if ($('pairedBuild')) $('pairedBuild').onchange = () => {
        readDraft(false)
        const choice = $('pairedBuild').value
        const next = { ...s }
        if (changeEdition(next,'server',true,choice) && changeEdition(next,'client',true,choice)) {
          Object.assign(s,next)
          d.components = {frameworkId:s.frameworkId,serverId:s.serverId}
        }
        editDraft()
      }
      for (const side of ['client','server']) {
        const el=$(side+'Build')
        if (el) el.onchange=()=>{
          readDraft(false)
          if (!changeEdition(s,side,true,el.value)) return
          const key=side==='client'?'frameworkId':'serverId'
          if(d.components) d.components[key]=s[key]
          editDraft()
        }
      }
      if ($('keepPure'))
        $('keepPure').onchange = () => {
          s.keepPureServer = $('keepPure').checked
        }
    }
    if ($('strictLine')) $('strictLine').hidden = k !== 3
    if ($('summary')) {
      const b = base($('baseSelect').value)
      $('summary').innerHTML = panel(
        'RF4 ' + esc(b.version) + '　' + tag(counts(s) + tr(' 个 MOD'), 'neutral'),
        tr('服务端 ') + esc(pkg(opt.serverId).version.split('+')[0]),
        button(s.mods.length ? tr('调整 MOD') : tr('选择 MOD'), 'draftMods', '', 'mods'),
        sketches[k]
      )
    }
  }
  if (canChange) {
    $('baseSelect').onchange = () => {
      readDraft(false)
      editDraft()
    }
  }
  summary()
}
function installRows(steps = [], importAction = 'reviewAsset') {
  if (!steps?.length) return ''
  const size = steps.reduce((sum, p) => sum + p.bytes, 0)
  const build = steps.some(x => x.buildOnline)
  const choose = steps.find(x => x.key === '@client' && x.action === '缺少本地组件')
  const ofcm = steps.some(x => x.revision?.release && x.bytes > 0)
  return (
    bar(tr('确认后由 Hub 准备'), size ? tag(tr('下载约 ') + bytes(size), 'neutral') :
      build ? tag(tr('构建需要联网'), 'warm') :
        steps.some(x => x.action === '缺少本地组件' || x.stock?.kind === 'invalid') ? '' : tag(tr('下载 0 B'))) +
    group(
      steps
        .map(
          x =>
            line(
              esc(nativeText(x.label)) + (x.bytes ? ' · ' + bytes(x.bytes) : ''),
              tag(nativeText(x.action), x.action === '已就绪' ? 'good' : 'warm')
            ) + (x.revision ? '<small>OFCM · '+esc(releaseName(x.revision))+'</small>' : '') +
            (x.client?.publishedInterop ? hint(tr('Hub 会自动准备 BepInEx 和匹配的运行组件。')) : '') +
            (x.source && !(x.stock && x.bytes) ? '<small>' + esc(x.source) + '</small>' : '') +
            (x.stock?.received ? hint(tr('已接收 ') + bytes(x.stock.received) + tr('，来源支持时可续传。')) : '')
        )
        .join('')
    ) +
    (build
      ? note(tr('构建需要联网'),'warning') + hint(tr('首次构建需要几分钟，源码与构建依赖的下载量另计。'))
      : '') +
    (size && !db.preferences.localResourcesOnly ? hint(esc(releaseSource())) : '') +
    (ofcm ? button(tr('导入本地组件 ZIP'), importAction, '', '', 'folder') : '') +
    (steps.some(x => x.stock && !x.stock.local) ? button(tr('使用本地 ZIP'), 'draftServer', '', '', 'folder') : '') +
    (choose
      ? hint(tr('也可选择游戏对应的 BepInEx/interop 目录或独立 interop ZIP，Hub 将校验并安装运行库。')) + '<div class="actions">' +
        plain(tr('指定本地 ZIP'), 'componentPath', 'zip') +
        plain(tr('指定已有目录'), 'componentPath', 'folder') +
        (draft?.componentPath && choose.revision?.release?.interop ? plain(tr('自动获取'), 'autoComponent') : '') +
        '</div>'
      : '') +
    hint(tr('全部校验通过后才应用搭配。已完成的组件可供其他环境复用。'))
  )
}
function dependencyReview(plan) {
  const automatic = [...new Set([...(plan.addedDependencies || []), ...plan.proposed.mods
    .filter(x=>x.enabled && x.automatic && !(draft?.id && world(draft.id)?.setup.mods.some(y=>y.packageId===x.packageId && y.enabled)))
    .map(x=>pkg(x.packageId)?.mod?.id).filter(Boolean)])]
  const name = id => {
    const m = plan.proposed.mods.map(x=>pkg(x.packageId)?.mod).find(x=>x?.id===id)
    return m ? m.name + ' ' + m.version : id
  }
  return (automatic.length ? note(tr('自动补齐前置')+' · '+automatic.map(id=>esc(name(id))).join('、')) : '') +
    (plan.loadOrder?.length>1 ? detailBox(tr('依赖顺序')+' · '+plan.loadOrder.length,
      '<ol class="modOrder">'+plan.loadOrder.map(id=>'<li>'+esc(name(id))+'</li>').join('')+'</ol>') : '')
}
function previewBody(plan) {
  const s = plan.proposed
  const list = (items, fallback) =>
    items.length ? items.map(x => '<p>' + esc(nativeText(x)) + '</p>').join('') : hint(fallback)
  return (
    (plan.blocks.length
      ? note(plan.blocks.map(t => esc(nativeText(t))).join('<br>'), 'warning')
      : plan.steps?.length
        ? ''
        : tag(tr('搭配检查通过'))) +
    installRows(plan.steps) +
    dependencyReview(plan) +
    [s.frameworkId,s.serverId].map((id,i)=>{
      const sha=id && !id.startsWith('@') && pkg(id)?.source
      return /^[0-9a-f]{40}$/.test(sha) ? line(tr(i?'服务端增强版本':'客户端增强版本'),
        esc(releaseName(model.ofcm.builds?.find(x=>x.commit===sha)) || sha.slice(0,8))) : ''
    }).join('') +
    pairedSections('review', {
      client: panel(tr('客户端'), '', '', 'lantern', list(plan.client, tr('沿用现有客户端'))),
      server: panel(tr('服务端'), '', '', 'beacon', list(plan.server, tr('保持原配置'))),
      summary: group(
      line(tr('方式'), kinds[mode(s)]) +
        line(tr('游戏地区'), esc(s.region)) +
        line(tr('启用 MOD'), counts(s) + tr(' 个')) +
        line(tr('环境预计新增'), bytes(plan.additional)) +
        line(tr('部署所需空间'), bytes(plan.temporary)) +
        line(tr('磁盘可用'), bytes(model.available))
      )
    }) +
    (plan.notices.length ? note(plan.notices.map(t => esc(nativeText(t))).join('<br>')) : '') +
    (draft?.clone || draft?.restore || draft?.external
      ? hint(tr('额外的进度副本按实际存档大小占用空间。'))
      : '')
  )
}
function readDraft(validate = true) {
  const d = draft
  if (!d.id) {
    d.name = $('envName').value.trim()
    if (validate && (!d.name || d.name.length > 40 || worldNameTaken(d.name))) {
      $('envName').setCustomValidity(tr('请使用不同的环境名称（1–40 字）'))
      $('envName').oninput = () => $('envName').setCustomValidity('')
      $('envName').reportValidity()
      return
    }
    d.cover = getArt()
    d.clone = $('cloneSave')?.checked ? d.source : ''
  }
  const s = d.setup
  if ($('baseSelect') && $('baseSelect').value !== s.baseId) {
    s.baseId=$('baseSelect').value
    delete d.components
  }
  if ($('keepPure')) s.keepPureServer = $('keepPure').checked
  if ($('level')) s.logLevel = $('level').value
  if ($('strict')) s.strict = !!$('strict').checked && mode(s) === 3
  if ($('gameRegion')) {
    const region = $('gameRegion').value
    if (!d.id || region !== s.region) {
      s.region = region
      s.regionExplicit = true
    }
  }
  return true
}
async function previewDraft() {
  if (!readDraft()) return
  if (!draft.restore && !draft.plan && missingSupport(draft.setup)) return chooseDraftMods()
  await previewSetup()
}
async function previewSetup() {
  const d = draft
  const s = d.setup
  const floating = s.serverId === '@enhanced' && s.serverRevision === 'latest' ||
    s.frameworkId === '@client' && s.clientRevision === 'latest'
  // Confirm metadata access separately. Planning itself stays offline, and a
  // withdrawn bootstrap preview must never become the default first download.
  const oldCatalog = s.frameworkId === '@client' && s.clientRevision === 'latest' && needsLocalClient(s)
  if (floating && (model.ofcm.needsCatalog || oldCatalog) && !db.preferences.localResourcesOnly && !d.checkedCatalog) {
    const back = () => actions.draftBack()
    const checked = () => {
      d.checkedCatalog = true
      if (draft === d) return previewSetup()
    }
    actions.checkDraftBuilds = () => checkBuildCatalog(checked, back)
    actions.configureDraftSource = () => downloadOptions(() => previewSetup(), back)
    return popup(tr('检查增强版本'), hint(tr('先从 GitHub 查看可用版本。确认搭配后才会下载组件。')),
      plain(tr('返回'), 'draftBack') + button(tr('自定义更新源'), 'configureDraftSource') +
      hot(tr('检查并继续'), 'checkDraftBuilds'), false, '', back)
  }
  const args = { id: d.id || '', setup: d.setup, componentPath: d.componentPath || '' }
  if (
    d.setup.serverId.startsWith('@') || d.setup.frameworkId.startsWith('@') || d.setup.mods.length
  )
    return run('plan', args, plan => renderPreview(d, plan))
  renderPreview(d, await post('plan', args))
}
function draftRemedies(d, plan) {
  const s = d.setup
  const enhanced = s.serverId === '@enhanced' || s.frameworkId === '@client'
  const blocked = !plan || plan.blocks.length > 0
  const actions = []
  if (blocked && s.mods.length) {
    actions.push(button(tr('调整 MOD'), 'reviewModsAgain'), button(tr('导入本地 MOD'), 'reviewModFile', '', '', 'folder'))
  }
  const invalid = plan?.steps?.find(step => step.stock?.kind === 'invalid')?.stock
  if (invalid?.tag && !db.preferences.localResourcesOnly)
    actions.push(button(tr('重新下载并安装'), 'reviewDownload', invalid.tag, '', 'download'))
  if (blocked && enhanced) actions.push(button(tr('检查增强版本'), 'reviewBuilds'))
  if (blocked && !plan && enhanced) actions.push(button(tr('导入本地组件 ZIP'), 'reviewAsset'))
  if (!plan && (s.serverId.startsWith('@stock:') || s.serverId === '@enhanced'))
    actions.push(button(tr('使用本地 ZIP'), 'draftServer', '', '', 'folder'))
  if (!plan || plan.requiresNetwork || invalid || (blocked && enhanced)) actions.push(button(tr('自定义更新源'), 'reviewSource'))
  return actions.length ? '<div class="actions reviewFixes">' + actions.join('') + '</div>' : ''
}
function renderPreview(d, plan) {
  if (plan.missingMod) return showListing(plan.missingMod, () => previewSetup())
  d.reviewedSetup = plan.proposed
  d.network = !!plan.requiresNetwork
  const noChanges = d.id && !plan.client.length && !plan.server.length
  const queued = d.id && !d.queued && db.pending.some(p => p.worldId === d.id)
  const running = d.id && d.id === live.worldId
  const lowSpace = spaceWarning(plan.temporary)
  const offline = d.network && db.preferences.localResourcesOnly
  const blocked = plan.blocks.length || lowSpace || offline
  const confirmText = running ? (d.network ? tr('联网准备并排队') : tr('加入等待队列')) :
    d.network ? tr('联网获取并确认') : d.id ? tr('确认应用') : tr('确认创建')
  const proceed = (lowSpace ? button(tr('切换资料库'), 'switchRoot') : '') +
    (queued ? button(tr('查看排队任务'), 'nav', 'history') : '') +
    (blocked ? button(tr('重新检查'), 'previewDraftAgain', '', '', 'refresh') : '') +
    (noChanges && !blocked && !queued ? plain(tr('关闭'), 'close') :
      button(confirmText, running ? 'queue' : 'commitDraft', '', 'hot', '', blocked || queued))
  popup(
    tr('确认变更 · ') + d.name,
    draftRemedies(d, plan) + previewBody(plan) +
      (offline ? note(tr('已启用仅使用本地资源。请导入本地包，或在设置中关闭此选项。'),'warning') :
        d.network ? note(tr('本次操作需要联网。确认后才会获取所列文件和构建依赖。'),'warning') : '') +
      modChanges(d.id ? world(d.id).setup.mods : [], plan.proposed.mods) +
      (d.id
        ? hint(tr('先创建搭配快照。撤销搭配不会回退进度。'))
        : hint(tr('游戏文件可复用 ') + bytes(base(d.setup.baseId).sharedBytes) + '。')) +
      (queued
        ? note(tr('此环境已有等待中的修改。确认或取消排队任务后再更换搭配。'), 'warning')
        : noChanges
          ? hint(tr('当前选择与使用中的搭配一致。'))
          : running
            ? note(tr('环境正在运行。退出游戏和服务后，可在「任务与记录」中再次确认。'), 'warning')
            : '') +
      lowSpace,
    plain(tr('返回修改'), 'draftBack') + proceed,
    true, 'review'
  )
}
Object.assign(actions, {
  draftServer: () => importLocalServer(() => previewSetup()),
  reviewAsset: () => importOfcmAsset(previewSetup),
  reviewDownload: tag => actions.downloadAsk(tag, previewSetup, previewSetup),
  reviewModsAgain: () => chooseDraftMods(draft.setup.mods, 'local', true),
  reviewModFile: () => importModPrompt(previewSetup, previewSetup),
  reviewSource: () => downloadOptions(previewSetup),
  reviewBuilds: () => checkBuildCatalog(() => {
    draft.checkedCatalog = true
    return previewSetup()
  }, actions.draftBack),
  previewDraftAgain: previewSetup,
  autoComponent: () => { delete draft.componentPath; return previewSetup() },
  componentPath: async kind => {
    const path = await pick(kind)
    if (path) {
      draft.componentPath = path
      await previewSetup()
    }
  },
  switchEdition:side=>switchEdition(side),
  new: () => newSetup(preferredBase(), () => compose()),
  fromBase: id =>
    standalone(base(id))
      ? newSetup(base(id), () => compose({ setup: { ...suggest(base(id)), baseId: id } }))
      : actions.standaloneCopy(''),
  standaloneCopy: (id, modId) => {
    const source = world(id)
    const target = localBase(source ? base(source.setup.baseId)?.version : '')
    if (!target) {
      popup(
        tr('准备本地游戏'),
        note(tr('请重新选择原游戏目录，核对本地游玩需要的文件。')) +
          hint(
            tr(
              '选择独立启动器中同版本的 Game 文件夹，内含 package.conf 和 rf4_x64.exe。核验通过后，回到原环境即可复制进度与搭配。'
            )
          ),
        cancel() + hot(tr('检查游戏目录'), 'scan', '', 'folder')
      )
      return
    }
    if (!source) return actions.fromBase(target.id)
    if (live.worldId === id) return actions.blocked(id)
    const setup = { ...structuredClone(source.setup), baseId: target.id }
    const adding = typeof modId === 'string' && pkg(modId)?.mod
    if (adding) {
      setup.mods = setup.mods.filter(slot => pkg(slot.packageId)?.mod?.id !== adding.id)
      setup.mods.push({ packageId: modId, enabled: true })
    }
    compose({
      source: id, choose: !!adding,
      name: newName(source.name.slice(0, 27) + tr(' · 本地副本')),
      setup,
      cover: source.cover,
      clone: model.saveIds.includes(id) ? id : '',
    })
  },
  fromServer: id => compose({ setup: { ...suggest(localBase(pkg(id).gameVersion)), serverId: id } }),
  migrate: external => compose({ external, name: newName(tr('迁移存档')) }),
  clone: id => {
    const w = world(id)
    if (!canPlayLocal(w)) return actions.standaloneCopy(id)
    compose({
      source: id,
      name: newName(w.name.slice(0, 30) + tr(' 副本')),
      setup: structuredClone(w.setup),
      cover: w.cover,
    })
  },
  config: id => compose({ id, name: world(id).name, setup: structuredClone(world(id).setup) }),
  draftBack: () => (reviewReturns.get(draft) || editDraft)(),
  previewDraft,
  commitDraft: () =>
    run(draft.id ? 'apply' : 'create', { ...draft, setup:draft.reviewedSetup || draft.setup }, w => {
      draft = null
      go('world', w.id, ui.page === 'world' && ui.tab === 'config' ? 'config' : 'overview')
      toast(tr('已准备好 · ') + w.name)
    }),
})
pages.worlds = () => {
  let rows = ui.filter === 'archived' ? db.worlds.filter(w => w.archived) : active()
  if (ui.filter === 'pinned') rows = rows.filter(w => w.pinned)
  if (ui.filter === 'modded') rows = rows.filter(w => mode(w.setup) !== 0)
  const grid =
    '<div class="worldGrid">' + rows.map(card).join('') + (ui.filter === 'all' ? addCard() : '') + '</div>'
  return renderSections('worlds', {
    'worlds.filter': tabs(
      'worldFilter',
      [
        ['all', tr('全部环境')],
        ['pinned', tr('固定')],
        ['modded', tr('带扩展')],
        ['archived', tr('已归档')],
      ],
      ui.filter
    ),
    'worlds.actions': '<div class="actions">' +
    (ui.plan ? button(tr('复查待补方案'), 'retryPlan') : '') +
    (db.worlds.length > 1 ? button(tr('对比环境'), 'compare') : '') +
    button(tr('导入方案'), 'readPlan', '', 'copy') +
    '</div>',
    'worlds.items': (rows.length || ui.filter === 'all'
      ? grid
      : empty(
          tr('暂无匹配的环境'),
          tr('换个筛选条件，或返回全部环境。'),
          button(tr('全部环境'), 'worldFilter', 'all')
        ))
  })
}
const detailTabs = labels([
  ['overview', '概览'],
  ['config', '环境配置'],
  ['save', '存档'],
  ['diagnose', '历史与诊断'],
])
function configPanel(w, game = base(w.setup.baseId), resolve = pkg) {
  const s = w.setup
  return configSections(
    (resolve===pkg && needsModReview(w) ? note(tr('后台 MOD 已变化，请先在环境配置中核对。'),'warning') : '') +
    bar(tr('基础设置')) +
    '<div class="grid split">' +
    panel(
      tr('名称与封面'),
      esc(w.name) + (w.pinned ? tr(' · 已固定') : ''),
      button(tr('编辑资料'), 'edit', w.id),
      'camp'
    ) +
    panel(tr('版本与运行参数'), dualTitle(s), button(tr('切换版本'), 'config', w.id), 'beacon') +
    '</div>',
    installed(w, resolve),
    detailBox(
      tr('运行信息'),
      group(
        line(tr('游戏文件'), channelName(game) + ' · ' + esc(game.version)) +
          line(tr('本地服务'), esc(serverTitle(resolve(s.serverId)))) +
          [s.frameworkId,s.serverId].map((id,i)=>{
            const pack = id && resolve(id)
            if (!['framework','enhanced'].includes(pack?.kind)) return ''
            const r=model.ofcm.builds?.find(x=>x.commit===pack.source)
            return line(tr(i?'服务端增强版本':'客户端增强版本'),esc(r?releaseName(r):pack.version))
          }).join('') +
          line(tr('游戏地区'), tr('RF4 Hub · 本地单机 · ') + esc(s.region)) +
          line(tr('日志级别'), esc(s.logLevel)) +
          line(
            tr('MOD 准入'),
            s.strict ? tr('严格协商') : mode(s) === 3 ? tr('可选协商') : tr('无需双端协商')
          )
      )
    ),
    bar(tr('更多操作')) +
    panel(
      tr('搭配方案'),
      tr('导出版本和 MOD 清单，或复制环境测试其他搭配。'),
      button(tr('导出方案'), 'export', w.id, '', 'export') +
        button(tr('创建副本'), 'clone', w.id, '', 'copy'),
      'journal'
    ) +
    panel(
      tr('环境管理'),
      tr('归档可隐藏环境；移除会先备份已有进度。'),
      button(w.archived ? tr('取消归档') : tr('归档'), 'archive', w.id) +
        removeBtn(tr('移除环境'), 'deleteWorld', w.id)
    )
  )
}
// Only the comparison is arranged by a theme; checks, warnings and approval remain native.
function pairedSections(page, sections) {
  const {client,server,...rest} = sections
  const parts = Object.entries(sections).map(([k,v]) => [page + '.' + k,v])
  return freeLayout(page,Object.fromEntries(parts)) ||
    '<div class="grid split">' + client + server + '</div>' + Object.values(rest).join('')
}
function overview(w) {
  const s = w.setup,
    b = base(s.baseId),
    server = pkg(s.serverId)
  const latestBackup = db.backups.filter(x => x.worldId === w.id).at(-1)
  return pairedSections('overview', {
    client: panel(
      tr('客户端 · ') + clientTitle(s),
      'RF4 ' + esc(b.version),
      link(tr('目录'), 'client', w.id),
      'lantern'
    ),
    server: panel(
      tr('服务端 · ') + edition(server.kind === 'enhanced'),
      esc(server.version.split('+')[0]) + (s.keepPureServer ? tr(' · 已锁定') : ''),
      link(tr('目录'), 'server', w.id),
      'beacon'
    ),
    mods: panel(
      tr('当前搭配 · ') + counts(s) + tr(' 个已启用'),
      s.mods.length ? s.mods.map(x => esc(pkg(x.packageId).label)).join('、') : tr('还没有添加 MOD'),
      '',
      'tackle'
    ),
    save: panel(
      tr('存档与备份'),
      latestBackup
        ? tr('最近备份 ') + time(latestBackup.created)
        : model.saveIds.includes(w.id)
          ? tr('当前进度尚未备份')
          : tr('启动并完成初始化后生成存档'),
      button(tr('查看存档'), 'worldTab', 'save'),
      'journal'
    ),
    usage: bar(tr('存储与使用记录')) +
    group(
      line(tr('创建时间'), time(w.created)) +
        line(tr('最近启动'), w.lastRun ? time(w.lastRun) : tr('尚未启动')) +
        line(tr('独立占用（创建时）'), bytes(w.private)) +
        line(tr('复用游戏文件'), bytes(w.shared))
    )
  })
}
const issueLabels = labels({
  'unity-types': [
    'Unity 核心类型加载警告',
    'OFCM 客户端维护者',
    'HarmonyX 扫描 UnityEngine.CoreModule 时有类型加载失败。仅凭此警告无法定位具体 MOD。',
    'HarmonyX · GetTypesFromAssembly · UnityEngine.CoreModule · ReflectionTypeLoadException',
  ],
  'assembly-types': [
    '程序集类型加载警告',
    '客户端组件维护者',
    'HarmonyX 扫描程序集时有类型加载失败。',
    'HarmonyX · GetTypesFromAssembly · ReflectionTypeLoadException',
  ],
  'overlay-il': [
    '增强版界面初始化失败',
    'OFCM 客户端维护者',
    '可能影响确认框、通知和商店面板。',
    'OFCM native overlay failed · InvalidProgramException',
  ],
  overlay: [
    '增强版界面异常',
    'OFCM 客户端维护者',
    '可能影响增强版的界面显示。',
    'OFCM native overlay failed',
  ],
  framework: [
    '客户端增强组件启动失败',
    'OFCM 客户端维护者',
    '请附上启动前最后一次配置变更。',
    'OFCM failed to initialize',
  ],
  negotiation: ['双端 MOD 协商异常', 'OFCM 维护者', '请先核对两端的 MOD 版本和依赖。', 'OFCM negotiation'],
  steam: ['启动时请求 Steam', 'Hub 维护者', '请核对游戏目录和启动渠道。', 'Steamworks not running'],
  locale: ['语言初始化失败', 'Hub 维护者', '请检查游戏文件完整性和区域。', 'Locale initialization failed'],
  seed: ['存档初始化异常', '服务端维护者', '先检查服务状态。如已自动恢复，可忽略此项。', 'seed.exe'],
  server: ['本地服务异常', '服务端维护者', '日志没有明确指出具体 MOD。', 'Server error'],
  client: ['客户端加载异常', '客户端组件维护者', '日志没有明确指出具体 MOD。', 'BepInEx error'],
  unity: ['游戏运行异常', '待确认', '记录触发步骤，并核对切换 MOD 前后的表现。', 'Unity exception'],
})
function issueInfo(issue) {
  if (issue.modId) {
    const entry = db.community.find(m => m.id === issue.modId)
    return [
      entry?.name || issue.modId,
      entry?.author || issue.modId + tr(' 的作者'),
      tr('日志标出了这个 MOD。请附上出现问题时的操作，方便作者复现。'),
      issue.modId + ' · ' + issue.severity,
    ]
  }
  return issueLabels[issue.code] || issueLabels.unity
}
function issueHistory(w) {
  const runs = model.diagnostics?.[w.id] || []
  const title = bar(tr('运行异常'), button(tr('导出诊断报告'), 'report', w.id, '', 'download'))
  if (!runs.length)
    return title + hint(tr('暂无已识别的异常。保持 Hub 开启，游戏和本地服务运行时会自动检查日志。'))
  return (
    title +
    hint(tr('保留最近 3 次有异常的运行记录。反馈对象仅供参考，复制前请核对摘要。')) +
    runs
      .map((run, index) => {
        const body =
          hint(
            'RF4 ' +
              run.game +
              tr('　·　客户端 ') +
              (run.client || tr('纯净版')) +
              tr('　·　服务端 ') +
              run.server +
              (run.partial ? tr('　·　只读取了部分日志') : '')
          ) +
          group(
            run.findings
              .map((issue, n) => {
                const [name, author, advice] = issueInfo(issue)
                return panel(
                  tag(
                    issue.severity === 'error' ? tr('错误') : tr('警告'),
                    issue.severity === 'error' ? 'bad' : 'warm'
                  ) +
                    '　' +
                    esc(name),
                  tr('建议反馈给：') +
                    esc(author) +
                    '　·　' +
                    esc(issue.source) +
                    tr('　·　记录 ') +
                    esc(issue.count) +
                    tr(' 次'),
                  button(tr('反馈摘要'), 'feedback', index + ':' + n, '', 'copy'),
                  '',
                  hint((issue.exceptionType ? issue.exceptionType + ' · ' : '') + advice)
                )
              })
              .join('')
          )
        const label = time(run.started) + tr(' 启动　·　') + run.findings.length + tr(' 类异常')
        return index ? detailBox(label, body) : '<h3>' + esc(label) + '</h3>' + body
      })
      .join('')
  )
}
function saveVersions(w) {
  const {serverId, frameworkId, mods, baseId} = w.setup
  const server = pkg(serverId), client = pkg(frameworkId)
  const revision = model.ofcm.builds?.find(r => r.commit === server?.source)
  const row = (name, item) => item ? line(name,esc(item.version || tr('版本未识别')) +
    (item.digest ? ' · ' + esc(item.digest.slice(0,12)) : '')) : ''
  const last = db.backups?.filter(b=>b.worldId===w.id).sort((a,b)=>b.created.localeCompare(a.created))[0]
  return detailBox(tr('存档版本与修复') + ' · ' + esc(w.name),group(
    line('RF4 Hub',esc(model.version)) + row('RF4',base(baseId)) +
    row(server?.kind === 'enhanced' ? tr('RF4SS · MOD 增强版') : 'RF4SS',server) +
    (revision ? line(tr('服务端上游'),esc(revision.stock + ' · ' + revision.simulator.slice(0,12))) : '') +
    (server?.pair ? line(tr('服务端资源'),esc(server.pair.resourceTag)) +
      line('OFCM · API '+esc(server.serverApi),esc(server.pair.overlay.slice(0,12))) : '') +
    row(tr('OFCM 客户端'),client) +
    mods.map(slot => row(esc(pkg(slot.packageId)?.mod?.name || 'MOD') +
      (slot.enabled ? tr(' · 已启用') : tr(' · 已停用')),pkg(slot.packageId))).join('') +
    line(tr('最近备份'),last ? time(last.created) : tr('尚无备份'))) +
    plain(tr('查看备份'),'allSaves') + (!live.busy ? button(tr('备份当前进度'),'backup',w.id) : ''))
}
function diagnostics(w) {
  const snaps = db.snapshots.filter(s => s.worldId === w.id).reverse()
  return freeSections('diagnose', {
    checks: saveVersions(w) + issueHistory(w) +
    bar(tr('环境检查')) +
    panel(
      tr('游戏与扩展文件'),
      w.problem
        ? esc(nativeText(w.problem))
        : w.lastCheck
          ? tr('上次检查 ') + time(w.lastCheck)
          : tr('尚未执行完整校验'),
      button(tr('完整检查'), 'verify', w.id, '', 'refresh') + button(tr('修复文件'), 'repairAsk', w.id)
    ) +
    panel(
      tr('本机运行状态'),
      live.worldId === w.id
        ? tr('运行中：') + esc(live.active.join(' · '))
        : live.busy
          ? tr('其他环境或服务占用端口：') + esc(live.conflicts.join('、'))
          : tr('未检测到冲突'),
      (live.worldId === w.id && live.panel ? button(tr('服务状态'), 'controller', w.id) : '') +
        link(tr('服务端日志'), 'logs', w.id)
    ) +
    (mode(w.setup) === 3
      ? panel(
          tr('MOD 内容协商'),
          tr('查看客户端最近一次协商状态。仅提取状态，不展示日志原文。'),
          button(tr('查看结果'), 'negotiation', w.id),
          'bridge'
        )
      : ''),
    snapshots: '<div id="snapshotHistory">' +
    bar(tr('搭配快照 · ') + snaps.length, plain(tr('存储空间'), 'lib', 'space')) +
    '</div>' +
    hint(tr('仅记录环境搭配和受管参数。玩家进度请在“存档”中管理。')) +
    snaps
      .map(x =>
        panel(
          time(x.created) + ' · ' + esc(nativeText(x.reason)),
          counts(x.setup) + tr(' 个 MOD　·　') + kinds[mode(x.setup)],
          plain(tr('移除快照'), 'forgetSnap', x.id) + button(tr('查看并撤销'), 'undoAsk', x.id)
        )
      )
      .join(''),
    events: bar(tr('最近操作')) +
    eventList(db.events.filter(x => x.worldId === w.id).slice(0, 10))
  })
}
pages.world = () => {
  const w = world(),
    s = w.setup
  return freeSections('world', {
    status: panel(
      esc(w.name) + '　' + status(w),
      dualTitle(s) +
        '　 ·　' +
        counts(s) +
        tr(' 个已启用　 ·　') +
        (model.saveIds.includes(w.id) ? tr('独立存档') : tr('独立新档')),
      runningActions(w) + play(w),
      sketches[mode(s)]
    ),
    tabs: tabs(
      'worldTab',
      detailTabs.map(([key, label]) => [
        key,
        key === 'diagnose' && model.diagnostics?.[w.id]?.length ? label + tr(' · 有记录') : label,
      ]),
      ui.tab
    ),
    content: ({ overview, config: configPanel, save: saveList, diagnose: diagnostics }[ui.tab] || overview)(w)
  })
}
function nameConfirmation(title, item, description, action, label) {
  ask(
    title,
    note(description, 'warning') + input('confirmName', tr('输入名称以确认：') + item.name),
    label,
    () =>
      run(action, { id: item.id, name: $('confirmName').value }, () =>
        go(action === 'removeWorld' ? 'worlds' : 'saves')
      ),
    true
  )
}
function compare() {
  const a = world($('compareA')?.value) || world() || db.worlds[0]
  const b =
    db.worlds.find(x => x.id === $('compareB')?.value && x.id !== a.id) || db.worlds.find(x => x.id !== a.id)
  const mods = w =>
    w.setup.mods.map(
      x => pkg(x.packageId).label + ' ' + pkg(x.packageId).version + (x.enabled ? '' : tr('（停用）'))
    )
  const rows = [
    [tr('游戏文件'), w => channelName(base(w.setup.baseId)) + ' · ' + base(w.setup.baseId).build],
    [tr('服务端'), w => pkg(w.setup.serverId).version],
    [tr('框架'), w => kinds[mode(w.setup)]],
    [tr('搭配'), w => mods(w).join('、') || tr('无')],
    [tr('日志级别'), w => w.setup.logLevel],
    [tr('共享资源'), w => bytes(w.shared)],
  ]
  popup(
    tr('环境对比'),
    '<div class="fields">' +
      select('compareA', tr('左侧'), worldOptions(db.worlds), a.id) +
      select('compareB', tr('右侧'), worldOptions(db.worlds), b.id) +
      '</div>' +
      rows
        .map(
          ([label, get]) =>
            '<div class="compare ' +
            (get(a) !== get(b) ? 'diff' : '') +
            '"><small>' +
            label +
            '</small><span>' +
            esc(get(a)) +
            '</span><span>' +
            esc(get(b)) +
            '</span></div>'
        )
        .join(''),
    button(tr('完成'), 'close'),
    true
  )
  $('compareA').onchange = $('compareB').onchange = compare
}
Object.assign(actions, {
  edit: id => {
    const w = world(id)
    ask(
      tr('名称与封面'),
      input('rename', tr('环境名'), w.name) + artPicker(w.cover) + tick('pin', tr('固定在首页'), w.pinned),
      tr('保存'),
      () =>
        run('edit', {
          id,
          name: $('rename').value,
          pinned: $('pin').checked,
          cover: getArt(),
          archived: w.archived,
        })
    )
  },
  archive: id => {
    const w = world(id)
    return run('edit', { id, name: w.name, cover: w.cover, pinned: false, archived: !w.archived }, () => {
      ui.filter = 'all'
      go('worlds')
    })
  },
  worldTab: key => go('world', ui.id, key),
  diagnose: id => go('world', id, 'diagnose'),
  worldFilter: key => {
    ui.filter = key
    draw()
  },
  viewArchive: () => {
    ui.filter = 'archived'
    go('worlds')
  },
  deleteWorld: id =>
    nameConfirmation(
      tr('移除环境'),
      world(id),
      tr('移除这套环境的受管文件和搭配快照。已有存档会先备份，备份失败则停止移除。外部目录和共享基底保留。'),
      'removeWorld',
      tr('备份后移除')
    ),
  repairAsk: (id, resume) =>
    ask(
      tr('修复 · ') + world(id).name,
      hint(
        tr(
          '退出游戏和本环境服务后，按当前搭配重新部署客户端、框架和服务端文件。已有标准存档将先备份并原地保留。'
        )
      ) + note(tr('会重建受管配置。旧文件保留在资料库的 recovery 文件夹，供你取回自定义内容。'), 'warning'),
      tr('备份并修复'),
      () => run('repair', { id }, typeof resume === 'function' ? resume : () => go('world', id, 'diagnose'))
    ),
  compare,
  verify: id =>
    ask(
      tr('完整性检查'),
      hint(tr('逐项读取游戏文件和受管组件，可能需要几分钟。建议退出游戏后再运行。')),
      tr('开始检查'),
      () => run('verify', { id })
    ),
  export: id =>
    ask(
      tr('导出搭配方案'),
      hint(tr('记录游戏版本、本地服务版本和各个 MOD 的版本与哈希。方案不包含游戏文件或存档。')) +
        tick('exportSettings', tr('同时包含允许分享的数值与开关设置')),
      tr('选择保存位置'),
      async () => {
        if (await post('profile', { id, settings: $('exportSettings').checked })) {
          dlg.close()
          toast(tr('方案已保存'))
        }
      }
    ),
  feedback: key => {
    const [r, n] = key.split(':').map(Number)
    const run = model.diagnostics[ui.id][r]
    const issue = run.findings[n]
    const [title, author, , signature] = issueInfo(issue)
    const feedback = [
      tr('【RF4 Hub 运行反馈】') + title,
      tr('异常标记：') + signature,
      ...(issue.exceptionType && !signature.includes(issue.exceptionType)
        ? [tr('异常类型：') + issue.exceptionType]
        : []),
      tr('日志：') +
        issue.source +
        ' · ' +
        issue.severity +
        tr(' · 记录 ') +
        issue.count +
        tr(' 次') +
        (run.partial ? tr('（部分日志）') : ''),
      'RF4 ' + run.game + tr(' / 客户端 ') + (run.client || tr('纯净版')) + tr(' / 服务端 ') + run.server,
      tr('启用的 MOD：') + (run.mods.map(m => m.id + '@' + m.version).join('、') || tr('无')),
      tr('复现步骤：'),
      tr('实际表现：'),
    ].join('\n')
    ask(
      tr('反馈摘要'),
      note(
        tr('建议反馈给：') +
          esc(author) +
          (issue.modId && db.community.some(m => m.id === issue.modId)
            ? link(tr('作者项目'), 'community', issue.modId)
            : ['overlay', 'overlay-il', 'framework', 'negotiation', 'unity-types'].includes(issue.code)
              ? link(tr('OFCM 项目'), 'ofcm')
              : '')
      ) +
        '<pre>' +
        esc(feedback) +
        '</pre>' +
        hint(tr('只复制上面的文字。补充复现步骤和实际表现后，由你发给维护者。')),
      tr('复制摘要'),
      async () => {
        await post('copyFeedback', { feedback })
        dlg.close()
        toast(tr('已复制反馈摘要'))
      }
    )
  },
  report: async id => {
    const data = await post('report', { id })
    ask(
      tr('诊断摘要预览'),
      hint(tr('只导出下列内容。')) + '<pre>' + esc(JSON.stringify(data, null, 2)) + '</pre>',
      tr('导出摘要'),
      async () => {
        if (await post('exportReport', { id })) {
          dlg.close()
          toast(tr('已导出诊断摘要'))
        }
      }
    )
  },
  forgetSnap: id =>
    ask(
      tr('移除搭配快照'),
      hint(tr('删除此条历史记录，保留当前文件和存档。')),
      tr('移除快照'),
      () => run('removeSnapshot', { id }),
      true
    ),
  undoAsk: async id => {
    const snap = db.snapshots.find(x => x.id === id)
    const plan = await post('plan', { id: snap.worldId, setup: snap.setup })
    ask(
      tr('恢复历史搭配'),
      previewBody(plan) + note(tr('当前搭配会先生成快照。此操作只恢复搭配，不覆盖进度。')),
      tr('确认恢复'),
      () => run('undo', { id })
    )
  },
})
function backupRoute(b) {
  return standalone(base(b.setup.baseId))
    ? tr('本地游戏 · 恢复到新环境')
    : tr('Steam 旧环境 · 恢复后需创建本地副本才能游玩')
}
function backupPreference() {
  return (
    select(
      'keep',
      tr('单个环境的备份数量提醒'),
      [
        ['3', tr('超过 3 份提醒')],
        ['5', tr('超过 5 份提醒')],
        ['10', tr('超过 10 份提醒（默认）')],
      ],
      String(db.preferences.keepBackups || 10)
    ) + hint(tr('超过数量的旧备份会标为“较早备份”，由你逐份确认是否删除。'))
  )
}
const backupTime = x => time(x.created, true)
function saveList(w) {
  const saves = db.backups.filter(x => !w || x.worldId === w.id).reverse()
  const { list, limit } = historyUsage()
  const historical = new Set(list.flatMap(x => x.backups.slice(0, -limit).map(b => b.id)))
  const matching = new Set(list.flatMap(x => [...x.matching]))
  const existing = w && model.saveIds.includes(w.id)
  return freeSections('archive', {
    current: (w
      ? panel(
          tr('当前进度 · ') + esc(w.name),
          existing ? tr('存档就绪 · 请在停服后创建备份。') : tr('登录器完成首次初始化后才能备份。'),
          existing ? hot(tr('创建备份'), 'backup', w.id, 'saves') : '',
          'journal'
        )
      : ''),
    heading: bar(tr('存档备份 · ') + saves.length, plain(tr('存储空间'), 'lib', 'space')) +
    (saves.some(b => matching.has(b.id))
      ? hint(tr('“进度相同”表示同一环境内有内容一致的进度副本。请先查看搭配，确认是否还需要这个恢复选项。'))
      : ''),
    items: (saves
      .map(x =>
        panel(
          '<span class="saveName">' + esc(x.name) + '</span> <time>' + backupTime(x) + '</time>' +
            (matching.has(x.id) ? ' ' + tag(tr('进度相同'), 'neutral') : '') +
            (historical.has(x.id) ? ' ' + tag(tr('较早备份'), 'neutral') : ''),
          '<span class="saveRoute">' + backupRoute(x) + '</span><br>' +
            '<span class="saveBuild">' + kinds[mode(x.setup)] + ' · ' +
              esc(serverTitle(pkg(x.setup.serverId))) + ' · ' + counts(x.setup) + tr(' 个 MOD') + '</span>' +
            '<span class="saveVolume"><span> · </span><span class="saveBytes">' + bytes(x.bytes) + '</span> · ' + x.count + tr(' 个文件') + '</span>',
          plain(tr('搭配'), 'saveInfo', x.id) +
            plain(tr('校验'), 'checkSave', x.id) +
            plain(tr('删除'), 'deleteSave', x.id) +
            button(tr('恢复为副本'), 'restore', x.id),
          'journal'
        )
      )
      .join('') ||
      empty(tr('还没有存档备份'), tr('备份会记录当时的环境搭配。恢复时可以保留现有进度。'), '', 'journal'))
  })
}
pages.saves = () => freeSections('saves', {
  scope: tabs(
    'saveScope',
    [
      ['world', tr('按环境查看')],
      ['all', tr('全部备份')],
      ['transfer', tr('存档迁移')],
    ],
    ui.saveScope || 'world'
  ),
  content: (ui.saveScope === 'transfer'
    ? transferPage()
    : ui.saveScope === 'all' || !db.worlds.length
      ? saveList(null)
      : select('target', tr('选择环境'), worldOptions(db.worlds), ui.id) + saveList(world()))
})
Object.assign(actions, {
  saveInfo: id => {
    const b = db.backups.find(s => s.id === id),
      s = b.setup
    popup(
      b.name + ' · ' + backupTime(b),
      note(backupRoute(b)) +
        group(
          line(tr('客户端'), esc(base(s.baseId).version)) +
            line(tr('本地服务'), esc(serverTitle(pkg(s.serverId)))) +
            line(tr('客户端'), clientTitle(s)) +
            line(
              'MOD',
              esc(
                s.mods.map(x => pkg(x.packageId).label + ' ' + pkg(x.packageId).version).join('、') ||
                  tr('无')
              )
            )
        ) +
        detailBox(tr('备份索引摘要'), hint(b.digest)),
      cancel() + button(tr('校验'), 'checkSave', id) + hot(tr('恢复到副本'), 'restore', id)
    )
  },
  saveScope: k => {
    if (k !== ui.saveScope) ui.transfer = null
    ui.saveScope = k
    draw()
  },
  backup: id => run('backup', { id }),
  checkSave: id => run('checkBackup', { id }),
  deleteSave: id => {
    const b = db.backups.find(x => x.id === id)
    nameConfirmation(
      tr('永久删除备份 · ') + backupTime(b) + ' · ' + bytes(b.bytes),
      b,
      tr('只删除所选时间点的进度副本。此操作无法撤回。'),
      'removeBackup',
      tr('删除备份')
    )
  },
  restore: id => {
    const b = db.backups.find(x => x.id === id)
    compose({
      restore: id,
      name: newName(b.name.slice(0, 26) + tr(' 恢复副本')),
      setup: structuredClone(b.setup),
    })
  },
})
function eventList(events) {
  return events.length
    ? group(
        events
          .map(x =>
            panel(
              esc(tasks[x.task] || nativeText(x.task)),
              '<span class="eventDetail">' + esc(x.detail) + '</span> <span class="eventDate">·　<time>' + time(x.when) + '</time></span>',
              tag(
                x.state === 'ok' ? tr('已完成') : x.state === 'cancelled' ? tr('已停止') : tr('未完成'),
                x.state === 'ok' ? 'good' : 'warm'
              )
            )
          )
          .join('')
      )
    : empty(tr('这里会记录你的操作'), tr('创建环境、安装组件或备份后可在此查看结果。'), '', 'journal')
}
pages.history = () => freeSections('history', {
  queue: pendingRows() +
  model.partials
    .map(r =>
      panel(
        tr('下载已暂停 · ') + esc(r.tag),
        bytes(r.received) + ' / ' + bytes(r.bytes),
        hot(tr('继续下载'), 'downloadAsk', r.tag, 'download'),
        'beacon'
      )
    )
    .join(''),
  events: bar(tr('本机操作 · ') + db.events.length, link(tr('查看记录目录'), 'reports')) +
  eventList(db.events)
})
function pendingRows() {
  if (!db.pending.length) return ''
  return (
    bar(tr('等待应用 · ') + db.pending.length) +
    db.pending
      .map(x => {
        const w = world(x.worldId),
          running = live.worldId === x.worldId
        return panel(
          esc(w.name) + '　' + tag(running ? tr('等待退出') : tr('可以确认'), running ? 'warm' : 'good'),
          time(x.created) + '　·　' + counts(x.setup) + tr(' 个启用的 MOD · ') + kinds[mode(x.setup)],
          plain(tr('取消等待'), 'dequeue', w.id) +
            (running ? button(tr('查看运行状态'), 'diagnose', w.id) : hot(tr('核对搭配'), 'resume', w.id)),
          'tackle'
        )
      })
      .join('')
  )
}
Object.assign(actions, {
  queue: () =>
    run('enqueue', { id: draft.id, setup: draft.reviewedSetup || draft.setup, network: draft.network }, () => {
      draft = null
      go('history')
    }),
  dequeue: id => run('dequeue', { id }),
  resume: id => {
    draft = {
      id,
      name: world(id).name,
      setup: structuredClone(db.pending.find(x => x.worldId === id).setup),
      queued: true,
    }
    return previewSetup()
  },
})
actions.negotiation = async id => {
  const s = await post('negotiation', { id })
  const labels = {
    off: tr('当前环境没有开启双端协商'),
    none: tr('近期日志中没有协商结果'),
    pending: tr('上次记录为等待登录或服务端响应'),
    accepted: tr('最近一次记录：服务端已接受内容'),
    rejected: tr('服务端拒绝了当前搭配，请对照两端清单和版本'),
    error: tr('协商启动或连接失败，请检查本机服务与配置'),
    unavailable: tr('暂时无法读取客户端日志，请稍后重试'),
  }
  popup(
    tr('双端协商 · ') + world(id).name,
    note(labels[s.status] || labels.none, ['error', 'rejected'].includes(s.status) ? 'warning' : '') +
      (s.written ? hint(tr('日志最后写入：') + time(s.written)) : '') +
      hint(tr('只识别 MOD 近期记录。变更搭配后，需重新登录才会产生新的协商结果。')),
    plain(tr('关闭'), 'close') + button(tr('刷新'), 'negotiation', id, '', 'refresh')
  )
}
