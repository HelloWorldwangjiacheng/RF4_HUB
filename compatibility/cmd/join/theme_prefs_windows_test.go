//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadThemePrefsLegacyFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		raw    string
		want   uiThemePrefs
		wantOK bool
	}{
		{
			name:   "UTF-8 BOM",
			raw:    "\ufeff" + `{"theme":" OcEaN ","accent_color":" 38bdf8 "}`,
			want:   uiThemePrefs{Theme: "ocean", AccentColor: "#38BDF8"},
			wantOK: true,
		},
		{
			name:   "invalid accent",
			raw:    `{"theme":"violet","accent_color":"#12ZZ34"}`,
			want:   uiThemePrefs{Theme: "violet"},
			wantOK: true,
		},
		{
			name:   "unknown theme",
			raw:    `{"theme":"obsolete","accent_color":"#abc123"}`,
			want:   uiThemePrefs{Theme: "mono", AccentColor: "#ABC123"},
			wantOK: true,
		},
		{name: "empty theme", raw: `{"theme":"","accent_color":"#123456"}`},
		{name: "blank theme", raw: `{"theme":"  ","accent_color":"#123456"}`},
		{name: "broken JSON", raw: `{"theme":"light",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "ui_prefs.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			var wantMod time.Time
			if tc.wantOK {
				stamp := time.Date(2020, 1, 2, 3, 4, 6, 0, time.UTC)
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				wantMod = info.ModTime()
			}

			got, mod, ok := loadThemePrefs(dir)
			if got != tc.want || !mod.Equal(wantMod) || ok != tc.wantOK {
				t.Fatalf("loadThemePrefs() = (%+v, %v, %t), want (%+v, %v, %t)",
					got, mod, ok, tc.want, wantMod, tc.wantOK)
			}
		})
	}
}
