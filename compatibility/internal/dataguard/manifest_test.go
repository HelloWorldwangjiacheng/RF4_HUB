package dataguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotManifestRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		root string
	}{
		{"nested-only", ""},
		{"root-file", "manifest.json"},
		{"root-directory", "manifest.json/config"},
		{"mixed-case", "Manifest.JSON"},
	} {
		for _, exact := range []bool{false, true} {
			mode := "Restore"
			if exact {
				mode = "RestoreExact"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir, g := mkData(t)
				files := map[string]string{
					g.DBName:                      "original-db",
					g.DBName + "-wal":             "original-wal",
					g.DBName + "-shm":             "original-shm",
					"nested/manifest.json":        "nested-file",
					"profiles/manifest.json/info": "nested-directory",
					"payload/manifest.json":       "user-payload",
				}
				if tc.root != "" {
					files[tc.root] = "original-root"
				}
				for name, value := range files {
					writeFile(t, filepath.Join(dir, name), value)
				}
				snap, err := g.Backup()
				if err != nil {
					t.Fatal(err)
				}
				meta, err := os.ReadFile(filepath.Join(snap.Dir, "manifest.json"))
				if err != nil {
					t.Fatal(err)
				}
				var m Manifest
				if err := json.Unmarshal(meta, &m); err != nil {
					t.Fatal(err)
				}
				if len(m.Files) != len(files) || snap.Files != len(files) {
					t.Fatalf("unexpected inventory: %+v", m.Files)
				}
				for _, f := range m.Files {
					if _, ok := files[f.Name]; !ok {
						t.Errorf("unexpected path %q", f.Name)
					}
				}
				for name := range files {
					writeFile(t, filepath.Join(dir, name), "changed")
				}
				extra := filepath.Join(dir, "added")
				writeFile(t, extra, "new")
				restore := g.Restore
				if exact {
					restore = g.RestoreExact
				}
				// Reopen from the snapshot directory without relying on in-memory flags.
				if err := restore(&Snapshot{Dir: snap.Dir}); err != nil {
					t.Fatal(err)
				}
				for name, want := range files {
					if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
						t.Errorf("%s: got %q, %v; want %q", name, data, err, want)
					}
				}
				if tc.root == "" {
					if _, err := os.Stat(filepath.Join(dir, "manifest.json")); !os.IsNotExist(err) {
						t.Error("snapshot metadata leaked into data")
					}
				}
				if _, err := os.Stat(extra); exact && !os.IsNotExist(err) || !exact && err != nil {
					t.Fatalf("unexpected extra file state: %v", err)
				}
				if _, err := os.Stat(snap.Dir); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestRestoreLegacyManifest(t *testing.T) {
	dir, g := mkData(t)
	snap := &Snapshot{Dir: filepath.Join(g.BackupRoot, "data-legacy")}
	writeFile(t, filepath.Join(snap.Dir, "manifest.json"), `{"files":[{"name":"nested/manifest.json","size":3}]}`)
	writeFile(t, filepath.Join(snap.Dir, "nested", "manifest.json"), "old")
	if err := g.RestoreExact(snap); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "nested", "manifest.json")); err != nil || string(b) != "old" {
		t.Fatalf("nested manifest: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); !os.IsNotExist(err) {
		t.Fatal("restored metadata as user data")
	}
}

func TestRestoreEmptySnapshot(t *testing.T) {
	_, g := mkData(t)
	snap, err := g.Backup()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, g.DBPath(), "new")
	if err := g.RestoreExact(snap); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(g.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("expected empty data directory, got %v", err)
	}
}

func TestInvalidSnapshotPreservesCurrentData(t *testing.T) {
	for _, tc := range []struct {
		name, metadata string
	}{
		{"legacy-overwrite", `{"files":[{"name":"manifest.json","size":4}]}`},
		{"missing-payload", `{"layout":"payload","files":[{"name":"manifest.json","size":4}]}`},
		{"unknown-layout", `{"layout":"other","files":[]}`},
		{"broken-manifest", "{"},
		{"missing-inventory", `{"created_at":"2026-01-01T00:00:00Z"}`},
		{"missing-file", `{"files":[{"name":"absent","size":3}]}`},
		{"truncated-file", `{"files":[{"name":"partial","size":7}]}`},
		{"invalid-path", `{"files":[{"name":"../other","size":7}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, g := mkData(t)
			snap := &Snapshot{Dir: filepath.Join(g.BackupRoot, "data-bad")}
			writeFile(t, filepath.Join(snap.Dir, "manifest.json"), tc.metadata)
			writeFile(t, filepath.Join(snap.Dir, "partial"), "short")
			for _, restore := range []func(*Snapshot) error{g.Restore, g.RestoreExact} {
				paths := []string{g.DBPath(), g.DBPath() + "-wal", g.DBPath() + "-shm", filepath.Join(dir, "manifest.json")}
				for _, path := range paths {
					writeFile(t, path, "current")
				}
				if err := restore(snap); err == nil {
					t.Error("accepted incomplete snapshot")
				}
				for _, path := range paths {
					if b, err := os.ReadFile(path); err != nil || string(b) != "current" {
						t.Errorf("changed %s before validation: %q, %v", filepath.Base(path), b, err)
					}
				}
			}
		})
	}
}
