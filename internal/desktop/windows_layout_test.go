package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsAppEnginePicksTheNewestCopy(t *testing.T) {
	local := t.TempDir()
	if got := windowsAppEngine(local); got != "" {
		t.Errorf("no app installed, got %q", got)
	}
	if got := windowsAppEngine(""); got != "" {
		t.Errorf("LOCALAPPDATA unset, got %q", got)
	}
	bin := filepath.Join(local, "OpenAI", "Codex", "bin")
	now := time.Now()
	add := func(rel string, age time.Duration) string {
		p := filepath.Join(bin, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	flat := add("codex.exe", 3*time.Hour)
	if got := windowsAppEngine(local); got != flat {
		t.Errorf("got %q, want %q", got, flat)
	}
	add("aaaa/codex.exe", 2*time.Hour)
	newest := add("0000/codex.exe", time.Hour)
	add(".staging-1/codex.exe", 0)
	if got := windowsAppEngine(local); got != newest {
		t.Errorf("got %q, want the newest finished copy %q", got, newest)
	}
}

func TestIsCodexImage(t *testing.T) {
	for _, name := range []string{"codex.exe", "Codex.exe", "ChatGPT.exe"} {
		if !isCodexImage(name) {
			t.Errorf("should match %q", name)
		}
	}
	for _, name := range []string{"codex-sync.exe", "node.exe", "codex", ""} {
		if isCodexImage(name) {
			t.Errorf("must not match %q", name)
		}
	}
}
