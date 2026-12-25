//go:build windows

// Package winlang 读取 Windows 用户语言设置，语言映射和回退顺序由调用方决定。
package winlang

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	muiLanguageName     = 0x08
	localeNameMaxLength = 85
)

var (
	kernel32                        = windows.NewLazySystemDLL("kernel32.dll")
	procGetUserPreferredUILanguages = kernel32.NewProc("GetUserPreferredUILanguages")
	procGetUserDefaultUILanguage    = kernel32.NewProc("GetUserDefaultUILanguage")
	procGetUserDefaultLocaleName    = kernel32.NewProc("GetUserDefaultLocaleName")
)

// PreferredUILanguage 返回首选显示语言列表中的第一个标签，读取失败时返回空字符串。
func PreferredUILanguage() string {
	if procGetUserPreferredUILanguages.Find() != nil {
		return ""
	}
	var numLangs, bufLen uint32
	ret, _, _ := procGetUserPreferredUILanguages.Call(
		muiLanguageName,
		uintptr(unsafe.Pointer(&numLangs)),
		0,
		uintptr(unsafe.Pointer(&bufLen)),
	)
	if ret == 0 || bufLen == 0 {
		return ""
	}
	buf := make([]uint16, bufLen)
	ret, _, _ = procGetUserPreferredUILanguages.Call(
		muiLanguageName,
		uintptr(unsafe.Pointer(&numLangs)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufLen)),
	)
	if ret == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

// DefaultUILangID 返回默认显示语言的 LANGID，读取失败时返回 0。
func DefaultUILangID() uint16 {
	if procGetUserDefaultUILanguage.Find() != nil {
		return 0
	}
	langID, _, _ := procGetUserDefaultUILanguage.Call()
	return uint16(langID)
}

// DefaultLocaleName 返回默认区域名称，读取失败时返回空字符串。
func DefaultLocaleName() string {
	if procGetUserDefaultLocaleName.Find() != nil {
		return ""
	}
	buf := make([]uint16, localeNameMaxLength)
	ret, _, _ := procGetUserDefaultLocaleName.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if ret == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}
