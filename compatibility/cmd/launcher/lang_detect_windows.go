//go:build windows

package main

import (
	"os"
	"strings"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/panelui"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/winlang"
)

// panelLangIDToPrimarySubtag 把 LANGID 映射到主语言 subtag（zh/en/ru/fr/pt）。
// 只支持 launcher 面板当前受支持的语言；其他返回空字符串。
func panelLangIDToPrimarySubtag(langID uint16) string {
	switch langID & 0x3ff {
	case 0x04:
		return "zh"
	case 0x09:
		return "en"
	case 0x0c:
		return "fr"
	case 0x19:
		return "ru"
	case 0x16:
		return "pt"
	default:
		return ""
	}
}

// detectPanelWindowsLanguageTag 综合调用 Windows API 与环境变量，
// 返回当前 Windows 用户的首选语言标签（如 zh-CN、en-US），以及是否检测成功。
func detectPanelWindowsLanguageTag() (string, bool) {
	if tag := strings.TrimSpace(winlang.PreferredUILanguage()); tag != "" {
		return tag, true
	}
	if langID := winlang.DefaultUILangID(); langID != 0 {
		if subtag := panelLangIDToPrimarySubtag(langID); subtag != "" {
			return subtag, true
		}
	}
	if tag := strings.TrimSpace(winlang.DefaultLocaleName()); tag != "" {
		return tag, true
	}
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if val := strings.TrimSpace(os.Getenv(name)); val != "" {
			return val, true
		}
	}
	return "", false
}

// panelPrimaryLangSubtag 从任意 locale 标签（zh-CN、zh、en_US.UTF-8）里提取主语言 subtag。
// 只保留 alphanumeric 字符，支持下划线、分号、点作为分隔符。
func panelPrimaryLangSubtag(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	for _, sep := range []string{"_", ",", ";", ".", "-"} {
		if i := strings.Index(tag, sep); i >= 0 {
			tag = tag[:i]
		}
	}
	return strings.TrimSpace(tag)
}

// panelSystemPrimaryLanguage 返回 Windows 当前用户主语言的 subtag（zh/en/ru/fr/pt），
// 且该 subtag 必须是 launcher 面板支持的语言。返回空字符串表示无法检测或检测到不支持的语言。
func panelSystemPrimaryLanguage() string {
	tag, ok := detectPanelWindowsLanguageTag()
	if !ok {
		return ""
	}
	subtag := panelPrimaryLangSubtag(tag)
	if panelui.IsLang(subtag) {
		return subtag
	}
	return ""
}
