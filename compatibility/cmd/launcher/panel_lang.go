package main

import (
	"net/http"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/panelui"
)

// 面板语言判定与页面壳渲染在 internal/panelui：cmd/launcher 整包依赖
// golang.org/x/sys/windows，Linux 上编译不了，函数留在本包里就没有可跑的测试。
// 这里只保留同名转发，main.go 的调用点不动。

const (
	panelLangCookieMaxAge  = panelui.CookieMaxAge
	panelLangCookieName    = "lang"
	panelSysLangCookieName = "last_sys_lang"
)

// panelLangFromRequest 读取本次请求应使用的面板语言。
// 优先级：?lang= 参数 > lang cookie（配合 last_sys_lang 前置识别）> Accept-Language > 默认 zh。
//
// 双轨 cookie：
//   - lang          = 用户界面语言偏好（手动选择或自动检测结果）
//   - last_sys_lang = 上次启动时检测到的 Windows 系统语言 subtag
//
// 前置识别规则：只有当 last_sys_lang 存在且与当前系统语言不一致时，
// 才清除 lang cookie。这样用户手动选择的与系统不同的语言不会被误清——
// 因为系统没变，last_sys_lang 仍等于当前系统语言。
//
// 返回值：(选择的语言, 是否由用户 ?lang= 参数主动选择)
func panelLangFromRequest(r *http.Request, w http.ResponseWriter) (string, bool) {
	cookieLang := ""
	if c, err := r.Cookie(panelLangCookieName); err == nil {
		cookieLang = c.Value
	}
	cookieSystem := ""
	if c, err := r.Cookie(panelSysLangCookieName); err == nil {
		cookieSystem = c.Value
	}
	resolved := panelui.ResolveLangRequest(
		r.URL.Query().Get("lang"),
		cookieLang,
		cookieSystem,
		panelSystemPrimaryLanguage(),
		r.Header.Get("Accept-Language"),
	)
	if resolved.ClearLang {
		http.SetCookie(w, &http.Cookie{
			Name: panelLangCookieName, Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode,
		})
	}
	if resolved.SetSystemLang != "" {
		http.SetCookie(w, &http.Cookie{
			Name: panelSysLangCookieName, Value: resolved.SetSystemLang, Path: "/", MaxAge: panelLangCookieMaxAge, SameSite: http.SameSiteLaxMode,
		})
	}
	return resolved.Lang, resolved.FromQuery
}

// setPanelLangCookies 把用户选择的语言和当前系统语言同时写入 cookie。
// 每次用户通过 ?lang= 切换时都调用，确保 next request 有最新的双轨记录。
func setPanelLangCookies(w http.ResponseWriter, lang string) {
	http.SetCookie(w, &http.Cookie{
		Name: panelLangCookieName, Value: lang, Path: "/", MaxAge: panelLangCookieMaxAge, SameSite: http.SameSiteLaxMode,
	})
	if sysLang := panelSystemPrimaryLanguage(); sysLang != "" {
		http.SetCookie(w, &http.Cookie{
			Name: panelSysLangCookieName, Value: sysLang, Path: "/", MaxAge: panelLangCookieMaxAge, SameSite: http.SameSiteLaxMode,
		})
	}
}

func renderPanel(raw []byte, lang string) []byte { return panelui.RenderPanel(raw, lang) }
