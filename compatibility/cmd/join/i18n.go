//go:build windows

package main

import (
	"os"
	"strings"
	"sync/atomic"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/joini18n"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/winlang"
)

var currentJoinLang atomic.Value

var (
	detectWindowsPreferredUILangFn   = winlang.PreferredUILanguage
	detectWindowsDefaultUILangIDFn   = winlang.DefaultUILangID
	detectWindowsDefaultLocaleNameFn = winlang.DefaultLocaleName
)

func init() {
	currentJoinLang.Store(joini18n.Default)
}

func currentJoinLanguage() string {
	if code, _ := currentJoinLang.Load().(string); joini18n.IsSupported(code) {
		return code
	}
	return joini18n.Default
}

func setJoinLanguage(code string) bool {
	code = joini18n.Normalize(code)
	if !joini18n.IsSupported(code) {
		code = joini18n.Default
	}
	if currentJoinLanguage() == code {
		return false
	}
	currentJoinLang.Store(code)
	return true
}

func joinLanguageFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("RF4_JOIN_LANG")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("RF4_LANG"))
}

func scanLanguageArg(args []string) string {
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		if name != "--lang" {
			continue
		}
		if inline {
			return strings.TrimSpace(value)
		}
		if i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
	}
	return ""
}

func windowsLangIDToLocaleTag(langID uint16) string {
	switch langID & 0x3ff {
	case 0x04:
		return "zh"
	case 0x09:
		return "en"
	case 0x0c:
		return "fr"
	case 0x11:
		return "ja"
	case 0x19:
		return "ru"
	case 0x07:
		return "de"
	case 0x15:
		return "pl"
	case 0x12:
		return "ko"
	case 0x0a:
		return "es"
	case 0x16:
		return "pt"
	case 0x10:
		return "it"
	default:
		return ""
	}
}

func detectWindowsLanguageTag() (string, bool) {
	if tag := strings.TrimSpace(detectWindowsPreferredUILangFn()); tag != "" {
		return tag, true
	}
	if langID := detectWindowsDefaultUILangIDFn(); langID != 0 {
		return windowsLangIDToLocaleTag(langID), true
	}
	if tag := strings.TrimSpace(detectWindowsDefaultLocaleNameFn()); tag != "" {
		return tag, true
	}
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if val := strings.TrimSpace(os.Getenv(name)); val != "" {
			return val, true
		}
	}
	return "", false
}

func primaryLanguageSubtag(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(tag, "_,;-."); i >= 0 {
		tag = tag[:i]
	}
	return tag
}

func systemPrimaryLanguage() string {
	tag, _ := detectWindowsLanguageTag()
	return primaryLanguageSubtag(tag)
}

// reconcileStartupLanguage 在读取上次保存的语言配置前做前置识别：
// 对比当前 Windows 语言与上次记录的 Windows 语言（cfg.SystemLanguage）。
// 若上次记录存在且与当前不一致，自动丢弃上次手动语言设置，切换为当前 Windows 语言。
//
// 升级迁移安全：旧版本 join.json 没有 system_language 字段时，
// 只初始化 cfg.SystemLanguage = currentSys，绝不触碰 cfg.Language——
// 否则用户升级前手动设置的非系统语言（如中文系统上手动设 fr）会被误清。
//
// 返回值 true 表示 cfg 已被修改（无论是首次初始化 SystemLanguage，
// 还是系统语言真的变了），调用方应将配置落盘。
func reconcileStartupLanguage(cfg *config, currentSysLang string) bool {
	language, system, changed := joini18n.ReconcileStartupLanguage(cfg.Language, cfg.SystemLanguage, currentSysLang)
	cfg.Language = language
	cfg.SystemLanguage = system
	return changed
}

func joinLanguageFromLocaleTag(tag string) string {
	if code := joini18n.Normalize(tag); code != "" {
		return code
	}
	return joini18n.Default
}

func gameRegionFromLocaleTag(tag string) string {
	switch primaryLanguageSubtag(tag) {
	case "zh", "chs", "cn":
		return "CN"
	case "en":
		return "EN"
	case "ru":
		return "RU"
	case "fr":
		return "FR"
	case "de":
		return "DE"
	case "pl":
		return "PL"
	case "ko", "kr":
		return "KR"
	case "es":
		return "ES"
	case "pt":
		// 4.0.25034 在 CN 不列出 Português (Brasil)，而网关也不接受地区 PT。
		return "EN"
	case "it":
		return "IT"
	default:
		return "CN"
	}
}

func systemJoinLanguage() string {
	tag, _ := detectWindowsLanguageTag()
	return joinLanguageFromLocaleTag(tag)
}

func systemGameRegion() string {
	tag, _ := detectWindowsLanguageTag()
	return gameRegionFromLocaleTag(tag)
}

func resolveJoinLanguage(cli, env, saved string) string {
	return joini18n.Resolve(cli, env, saved, systemJoinLanguage())
}

func joinText(source string) string {
	return joini18n.Text(currentJoinLanguage(), source)
}

func joinTextf(format string, args ...any) string {
	return joini18n.Sprintf(currentJoinLanguage(), format, args...)
}

func workflowText(zh, en, fr, ru, pt string) string {
	switch currentJoinLanguage() {
	case "en":
		return en
	case "fr":
		return fr
	case "ru":
		return ru
	case "pt":
		return pt
	default:
		return zh
	}
}
