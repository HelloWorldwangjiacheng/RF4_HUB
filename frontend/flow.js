'use strict'

// Display data only. The live picker and the workshop use the same components.
function railButtons(kind) {
  return '<span class="railTools ' + kind + '">' +
    [-1, 1].map(step => `<button data-action="railStep" data-value="${step}" class="plain"
      aria-label="${step < 0 ? tr('向前滚动') : tr('向后滚动')}">${icon(step < 0 ? 'back' : 'arrow')}</button>`).join('') +
    '</span>'
}
actions.railStep = (step, button) => {
  const rail = button.closest('.railTools')?.classList.contains('galleryRail')
    ? button.closest('.ffBlock').querySelector('.worldGrid,.catalogGrid')
    : button.closest('.flowRegion').querySelector('.flowItems')
  if (!rail) return
  rail.scrollBy({ left: Number(step) * Math.max(180, rail.clientWidth * .82),
    behavior: db.preferences.reducedMotion ? 'instant' : 'smooth' })
}

function choiceCard(p, index, slot) {
  const m = p.mod
  const pending = p.id.startsWith('@mod:')
  const id = 'chooseMod' + index
  const source = pending ? (sampleFor(m.id) ? tr('随附示例') : tr('确认后下载')) : tr('本地储备')
  return `<article class="choiceItem" data-pack="${esc(p.id)}">
    <div class="modStamp">${icon(m.server ? 'server' : 'mods')}</div>
    <div class="choiceText">
      <label for="${id}"><strong>${esc(m.name)}</strong></label>
      <small>${sides(m)} · ${esc(m.version)} · ${source}${modContents(m)}</small>
      ${m.description ? '<p>' + esc(m.description) + '</p>' : ''}
    </div>
    <div class="actions">${plain(tr('详情'), 'choiceInfo', p.id)}
      <label class="choiceCheck">
        <input type="checkbox" id="${id}" data-package="${esc(p.id)}" aria-label="${esc(m.name)}" ${slot ? 'checked' : ''}>
        <span>${slot ? slot.enabled ? (slot.automatic ? tr('前置 MOD') : tr('已选')) : tr('已停用') : tr('选择')}</span>
      </label>
    </div></article>`
}
function chooserBody(view, localCount, communityCount, term, rows, report) {
  const tools = `<div class="row choiceTabs">${tabs('chooserTab', [
    ['local', tr('本地储备 · ') + localCount], ['community', tr('探索社区 · ') + communityCount],
  ], view)}${button(tr('导入本地包'), 'addDraftMod', '', '', 'plus')}</div>
  <div class="choiceSearch">${icon('search')}
    <input id="choiceSearch" type="search" aria-label="${tr('搜索 MOD')}" placeholder="${tr('名称、作者或功能')}" value="${esc(term)}">
    ${railButtons('pickerRail')}</div>`
  const items = `<div id="choices" class="flowItems" tabindex="0" aria-label="${tr('选择 MOD')}">${rows}</div>`
  const support = `<div id="supportReport" aria-live="polite">${report}</div>`
  const layout = freeLayout('chooser', { 'chooser.tools':tools, 'chooser.items':items, 'chooser.report':support })
  return layout ? `<section class="flowRegion">${layout}</section>` : `<section class="flowRegion">${tools}${items}</section>${support}`
}
function choiceDetails(p) {
  const m = p.mod
  const intro = `<div class="modIntro">${icon('mods')}<div><strong>${sides(m)} · ${esc(m.version)}</strong>
    <p>${esc(m.description || m.name)}</p></div></div>`
  const facts = group(line(tr('作者'), esc(m.author || '—')) + line(tr('标识'), esc(m.id)) +
      line(tr('依赖'), esc(m.dependencies?.join('、') || tr('无'))) +
      line(tr('游戏'), esc(m.gameVersion)) + line(tr('MOD 接口'), esc(m.apiVersion)) + modContents(m, true) +
      line(tr('来源'), esc(m.repo || p.source || tr('本地导入'))))
  return freeLayout('detail', { 'detail.intro':intro, 'detail.facts':facts }) || intro + facts
}
function configSections(basics, mods, info, more) {
  const custom = freeLayout('config', { 'config.basics': basics, 'config.mods': mods,
    'config.info': info, 'config.more': more })
  if (custom) return custom
  return '<div class="configLayout"><div class="configBasics">' + basics + info +
    '</div><div class="configMods">' + mods + '</div><div class="configMore">' + more + '</div></div>'
}
function flowPalette() {
  const selected = selectedDesign()
  const options = [...palettes().map(t => [t.id, tr(t.name)]),
    ...[...freeCatalog().values()].map(d => ['free:' + d.source.id, d.source.name]),
    ...localDesigns().map(d => ['local:' + d.source.id, d.source.name])]
  const key = selected ? (selected.free ? 'free:' : 'local:') + selected.source.id : palette().id
  return '<select class="flowPalette" aria-label="' + tr('界面主题') + '">' +
    options.map(([id, name]) => '<option value="' + esc(id) + '"' + (key === id ? ' selected' : '') +
      '>' + esc(name) + '</option>').join('') + '</select>'
}

function rememberList() {
  const list = $('choices')
  if (!list) return null
  const box = list.getBoundingClientRect()
  // Prioritise the visible selection over a partially clipped leading card.
  const visible = [...list.children].filter(el => {
    const r = el.getBoundingClientRect()
    return r.right > box.left + 8 && r.bottom > box.top + 8 && r.left < box.right - 8 && r.top < box.bottom - 8
  })
  const first = visible.find(el => el.querySelector('input:checked')) || visible[0]
  return { left: list.scrollLeft, top: list.scrollTop, anchor: first?.dataset.pack,
    direction: document.body.dataset.collection, width: list.clientWidth, dialog: dlg.querySelector('.dialogBody').scrollTop }
}
function restoreList(pos, focus) {
  const list = $('choices')
  if (!list) return
  const find = id => [...list.children].find(el => el.dataset.pack === id)
  if (pos) {
    const anchor = find(pos.anchor)
    if (pos.direction === document.body.dataset.collection && list.clientWidth === pos.width)
      list.scrollTo(pos.left, pos.top)
    else if (anchor) {
      const rect = anchor.getBoundingClientRect(), box = list.getBoundingClientRect()
      list.scrollBy({ left: rect.left - box.left - 2, top: rect.top - box.top - 2, behavior: 'instant' })
    }
    dlg.querySelector('.dialogBody').scrollTop = pos.dialog
  }
  if (focus) find(focus)?.querySelector('button')?.focus({ preventScroll: true })
}

dlg.addEventListener('change', async ({ target }) => {
  if (!target.matches('.flowPalette')) return
  const pos = rememberList(), key = target.value
  target.disabled = true
  try {
    await (key.startsWith('free:') ? actions.useFree(key.slice(5)) : key.startsWith('local:') ? actions.useDesign(key.slice(6)) : actions.palette(key))
    restoreList(pos)
  } catch (error) {
    toast(error.message)
  } finally {
    target.disabled = false
    target.value = selectedDesign() ? (selectedDesign().free ? 'free:' : 'local:') + selectedDesign().source.id : palette().id
  }
})

// Match by mod id so an upgrade reads as a single change, even for a pending package.
function modChanges(previous, proposed) {
  const byId = slots => new Map(slots.flatMap(slot => {
    const m = pkg(slot.packageId)?.mod
    return m ? [[m.id.toLowerCase(), { slot, m }]] : []
  }))
  const before = byId(previous), after = byId(proposed)
  const describe = item => item ? esc(item.m.version) + ' · ' + (item.slot.enabled ? tr('已启用') : tr('已停用')) : '—'
  const rows = [...new Set([...before.keys(), ...after.keys()])].map(id => {
    const a = before.get(id), b = after.get(id)
    if (a && b && a.slot.packageId === b.slot.packageId && a.slot.enabled === b.slot.enabled) return ''
    return line((b || a).m.name, describe(a) + ' → ' + describe(b))
  }).join('')
  return rows ? group(rows) : ''
}
