//go:build windows

package main

import "testing"

func TestPanelWindowsLanguageMapping(t *testing.T) {
	for _, tc := range []struct {
		langID uint16
		want   string
	}{
		{0x0804, "zh"},
		{0x0404, "zh"},
		{0x0409, "en"},
		{0x0c0c, "fr"},
		{0x0419, "ru"},
		{0x0816, "pt"},
		{0x0411, ""}, // 登录器识别日语，面板不支持。
		{0x0000, ""},
		{0xffff, ""},
	} {
		if got := panelLangIDToPrimarySubtag(tc.langID); got != tc.want {
			t.Errorf("panelLangIDToPrimarySubtag(%#04x) = %q, want %q", tc.langID, got, tc.want)
		}
	}

	for _, tc := range []struct {
		tag  string
		want string
	}{
		{" zh-Hant-TW ", "zh"},
		{"EN_US.UTF-8", "en"},
		{"fr ,en-US", "fr"},
		{"ru;en", "ru"},
		{"pt.UTF-8", "pt"},
		{"ja-JP", "ja"}, // 提取主语言后才由面板检查支持范围。
		{"-CN", ""},
		{"  ", ""},
	} {
		if got := panelPrimaryLangSubtag(tc.tag); got != tc.want {
			t.Errorf("panelPrimaryLangSubtag(%q) = %q, want %q", tc.tag, got, tc.want)
		}
	}
}
