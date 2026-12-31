package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMacAppEngineFollowsTheAppLayout(t *testing.T) {
	app := filepath.Join(t.TempDir(), "ChatGPT.app")
	if got, err := macAppEngine(app); got != "" || err != nil {
		t.Errorf("app not installed: %q, %v", got, err)
	}
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	// Using some other codex here would skip sessions without saying so.
	if got, err := macAppEngine(app); got != "" || err == nil {
		t.Errorf("unknown layout must be an error, got %q", got)
	}
	// Oldest layout first; each newer one takes over.
	for i := len(macEngines) - 1; i >= 0; i-- {
		want := filepath.Join(app, macEngines[i])
		if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(want, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := macAppEngine(app); got != want || err != nil {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
}

func TestResolveEnginePrecedence(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "flag-codex")
	env := filepath.Join(dir, "env-codex")
	app := filepath.Join(dir, "app-codex")
	for _, p := range []string{flag, env, app} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if got := resolveEngine(flag, env, app); got != flag {
		t.Errorf("flag should win, got %q", got)
	}
	if got := resolveEngine("", env, app); got != env {
		t.Errorf("env should beat the app engine, got %q", got)
	}
	if got := resolveEngine("", "", app); got != app {
		t.Errorf("app engine should beat PATH lookup, got %q", got)
	}
	if got := resolveEngine("", "", filepath.Join(dir, "missing")); got != "codex" {
		t.Errorf("fallback should be codex on PATH, got %q", got)
	}
}

func TestBackupCopiesDatabasesAndIndex(t *testing.T) {
	base := t.TempDir()
	for _, rel := range []string{"state_5.sqlite", "state_5.sqlite-wal", "memories_1.sqlite", "goals_1.sqlite-shm", "logs_2.sqlite", "logs_2.sqlite-wal", "session_index.jsonl", "sqlite/codex.db", "sqlite/codex.db-wal", "sqlite/codex-dev.db", "sqlite/codex-dev.db-shm", "sqlite/other.db", "config.toml"} {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()

	dest, err := Backup(base, root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dest) != root {
		t.Errorf("backup dir %q not under %q", dest, root)
	}
	for _, rel := range []string{"state_5.sqlite", "state_5.sqlite-wal", "memories_1.sqlite", "goals_1.sqlite-shm", "session_index.jsonl", "sqlite/codex.db", "sqlite/codex.db-wal", "sqlite/codex-dev.db", "sqlite/codex-dev.db-shm"} {
		b, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil || string(b) != rel {
			t.Errorf("%s not backed up (%v)", rel, err)
		}
	}
	for _, rel := range []string{"sqlite/other.db", "config.toml", "logs_2.sqlite", "logs_2.sqlite-wal"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s was copied but is not state the refresh needs to preserve", rel)
		}
	}
}

func TestBackupNeverReusesADirectory(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "state_5.sqlite"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	first, err := Backup(base, root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Backup(base, root)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Errorf("two backups in the same second share %q", first)
	}
}

func TestBackupToleratesMissingFiles(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "state_5.sqlite"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest, err := Backup(base, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "state_5.sqlite")); err != nil {
		t.Error("state_5.sqlite missing from backup")
	}
}
