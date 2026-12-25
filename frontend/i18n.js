'use strict'

// The original text is the stable fallback. Never translate paths, player names or third-party metadata.
const languages = { zh: '简体中文', en: 'English', fr: 'Français', ru: 'Русский', pt: 'Português (Brasil)' }
function language() {
  const key = db?.preferences?.language || model?.systemLanguage || navigator.language.split('-')[0]
  return Object.hasOwn(languages, key) ? key : 'zh'
}
const locale = () => ({ zh: 'zh-CN', en: 'en-US', fr: 'fr-FR', ru: 'ru-RU', pt: 'pt-BR' })[language()]
function tr(text) {
  const lang = language()
  if (lang === 'zh' || !text) return text
  const key = text.trim()
  const mapped = translations[key]?.[lang] || (lang === 'pt' ? translations[key]?.en : '')
  return mapped ? text.replace(key, () => mapped) : text
}

// Static menus are defined before the library loads. Resolve their labels at render time.
function labels(values) {
  for (const [key, value] of Object.entries(values)) {
    if (typeof value === 'string' && /[一-龥]/.test(value)) {
      Object.defineProperty(values, key, { enumerable: true, get: () => tr(value) })
    } else if (value && typeof value === 'object') labels(value)
  }
  return values
}

function languagePicker() {
  return (
    '<label class="languagePicker"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><ellipse cx="12" cy="12" rx="4" ry="9"/><path d="M3 12h18"/></svg>' +
    '<select id="language" aria-label="' +
    tr('界面语言') +
    '">' +
    Object.entries(languages)
      .map(
        ([k, name]) =>
          '<option lang="' +
          k +
          '" value="' +
          k +
          '" ' +
          (language() === k ? 'selected' : '') +
          '>' +
          name +
          '</option>'
      )
      .join('') +
    '</select></label>'
  )
}
document.addEventListener('change', async event => {
  if (event.target.id !== 'language') return
  const choice = event.target.value
  event.target.disabled = true
  while (savingPreferences) await savingPreferences.catch(() => {})
  await savePreference('language', choice)
  draw()
  $('language')?.focus({ preventScroll: true })
})
// Dynamic backend messages may carry filenames or versions. Only replace known message boundaries.
let nativeKeys
function nativeText(value) {
  if (!value || language() === 'zh') return value
  if (translations[value.trim()]) return tr(value)
  nativeKeys ??= Object.keys(translations)
    .filter(key => translations[key].native)
    .sort((a, b) => b.length - a.length)
  const prefix = nativeKeys.find(k => value.startsWith(k))
  const suffix = nativeKeys.find(k => value.endsWith(k) && k.length + (prefix?.length || 0) <= value.length)
  return (
    (prefix ? tr(prefix) + ' ' : '') +
    value.slice(prefix?.length || 0, value.length - (suffix?.length || 0)) +
    (suffix ? ' ' + tr(suffix) : '')
  )
}
