//go:build e2e

// Package integration's e2e tests run the real binary for two devices against
// a WebDAV server in this process, so they need no credentials:
//
//	go test -tags=e2e -v ./integration/
//
// With CODEX_E2E_BIN set to a codex binary they also check that the engine
// indexes a pulled session. That step refuses to run while Codex is open.
package integration

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/net/webdav"
	"gopkg.in/yaml.v3"

	"github.com/d-jiao/codex-sync/internal/config"
	"github.com/d-jiao/codex-sync/internal/crypto"
	"github.com/d-jiao/codex-sync/internal/storage"
)

const (
	e2eThread  = "019a0000-0000-7000-8000-000000000001"
	e2eRollout = "sessions/2026/01/02/rollout-2026-01-02T03-04-05-" + e2eThread + ".jsonl"
)

type device struct {
	home, codex, bin string
}

func newDevice(t *testing.T, bin, url string, key []byte, name string) *device {
	t.Helper()
	// Spaces and non-ASCII letters are common in Windows profile names.
	d := &device{home: filepath.Join(t.TempDir(), name), bin: bin}
	d.codex = filepath.Join(d.home, ".codex")
	dir := filepath.Join(d.home, ".codex-sync")
	for _, p := range []string{d.codex, dir} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := yaml.Marshal(&config.Config{
		EncryptionKey: "~/.codex-sync/age-key.txt",
		Storage: &storage.StorageConfig{Provider: storage.ProviderWebDAV, WebDAVURL: url,
			WebDAVUsername: "u", WebDAVPassword: "p", PathPrefix: "codex-sync"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.write(t, filepath.Join(dir, "config.yaml"), string(cfg))
	d.write(t, filepath.Join(dir, "age-key.txt"), string(key))
	return d
}

func (d *device) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (d *device) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.codex, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (d *device) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(d.bin, args...)
	cmd.Env = append(os.Environ(), "HOME="+d.home, "USERPROFILE="+d.home, "CODEX_HOME=")
	out, err := cmd.CombinedOutput()
	t.Logf("%s: codex-sync %s\n%s", filepath.Base(d.home), strings.Join(args, " "), out)
	return string(out), err
}

func (d *device) must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := d.run(t, args...)
	if err != nil {
		t.Fatalf("codex-sync %v: %v", args, err)
	}
	return out
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestTwoDevicesThroughTheBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex-sync")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "../cmd/codex-sync")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fs := webdav.NewMemFS()
	if err := fs.Mkdir(context.Background(), "/codex-sync", 0o700); err != nil { // init does this
		t.Fatal(err)
	}
	srv := httptest.NewServer(&webdav.Handler{FileSystem: fs, LockSystem: webdav.NewMemLS()})
	defer srv.Close()
	keyPath := filepath.Join(t.TempDir(), "key")
	if err := crypto.GenerateKey(keyPath); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	a := newDevice(t, bin, srv.URL, key, "Ana Müller")
	b := newDevice(t, bin, srv.URL, key, "bob")

	// ${HOME} is what any other platform uploads for its own home directory.
	line := func(typ, payload string) string {
		return `{"timestamp":"2026-01-02T03:04:05.000Z","type":"` + typ + `","payload":` + payload + "}\n"
	}
	rollout := line("session_meta", `{"id":"`+e2eThread+`","session_id":"`+e2eThread+`","timestamp":"2026-01-02T03:04:05.000Z","cwd":"${HOME}/My Proj","originator":"codex_cli_rs","cli_version":"0.180.0","source":"cli","model_provider":"openai"}`) +
		line("response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"hello from the other device"}]}`) +
		line("event_msg", `{"type":"user_message","message":"hello from the other device","images":[],"local_images":[],"text_elements":[]}`)
	a.write(t, filepath.Join(a.codex, filepath.FromSlash(e2eRollout)), rollout)
	a.write(t, filepath.Join(a.codex, "session_index.jsonl"), `{"id":"`+e2eThread+`","thread_name":"Travelling thread","updated_at":"2026-01-02T03:04:05Z"}`+"\n")
	a.write(t, filepath.Join(a.codex, "history.jsonl"), `{"session_id":"a","ts":1,"text":`+jsonString("open "+filepath.Join(a.home, "x.txt"))+"}\n")
	a.write(t, filepath.Join(a.codex, "auth.json"), "secret")
	a.write(t, filepath.Join(a.codex, "AGENTS.md"), "original")
	a.must(t, "push")
	b.must(t, "pull", "-q", "--force")

	// The pulled session names this device's own directory, natively spelled.
	first, _, _ := strings.Cut(b.read(t, e2eRollout), "\n")
	var meta struct {
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(first), &meta); err != nil {
		t.Fatalf("pulled rollout is not valid JSON: %v\n%s", err, first)
	}
	if want := filepath.Join(b.home, "My Proj"); meta.Payload.Cwd != want {
		t.Errorf("cwd = %q, want %q", meta.Payload.Cwd, want)
	}
	if _, err := os.Stat(filepath.Join(b.codex, "auth.json")); err == nil {
		t.Error("auth.json was synced")
	}

	// Continue on b, return to a.
	b.write(t, filepath.Join(b.codex, filepath.FromSlash(e2eRollout)), b.read(t, e2eRollout)+line("event_msg", `{"type":"note","dir":`+jsonString(b.home)+`}`))
	b.write(t, filepath.Join(b.codex, "history.jsonl"), b.read(t, "history.jsonl")+`{"session_id":"b","ts":2,"text":"second"}`+"\n")
	b.must(t, "push", "-q")
	a.must(t, "pull", "-q", "--force")
	if got := a.read(t, e2eRollout); !strings.Contains(got, `"dir":`+jsonString(a.home)) {
		t.Errorf("continuation does not name device a's home %s:\n%s", a.home, got)
	}
	if got := a.read(t, "history.jsonl"); strings.Count(got, "\n") != 2 {
		t.Errorf("history should have 2 entries:\n%s", got)
	}

	// Codex compresses a session once it has been idle for a week. That is no
	// change to sync, and a later edit elsewhere still arrives, as plain text.
	aRollout := filepath.Join(a.codex, filepath.FromSlash(e2eRollout))
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	a.write(t, aRollout+".zst", string(enc.EncodeAll([]byte(a.read(t, e2eRollout)), nil)))
	if err := os.Remove(aRollout); err != nil {
		t.Fatal(err)
	}
	if out := a.must(t, "status"); strings.Contains(out, "rollout-") {
		t.Errorf("compression shows up as a change:\n%s", out)
	}
	a.must(t, "push", "-q", "--force")
	if remote, err := fs.Stat(context.Background(), "/codex-sync/"+e2eRollout+".age"); err != nil {
		t.Errorf("compression removed the remote copy: %v %v", remote, err)
	}
	b.write(t, filepath.Join(b.codex, filepath.FromSlash(e2eRollout)), b.read(t, e2eRollout)+line("event_msg", `{"type":"note","dir":"later"}`))
	b.must(t, "push", "-q")
	a.must(t, "pull", "-q")
	if got := a.read(t, e2eRollout); !strings.Contains(got, "later") {
		t.Errorf("edit did not reach the compressed copy:\n%s", got)
	}
	if _, err := os.Stat(aRollout + ".zst"); !os.IsNotExist(err) {
		t.Errorf("outdated compressed copy left behind: %v", err)
	}
	// Leave b's copy compressed, so the engine step also reads that form.
	bRollout := filepath.Join(b.codex, filepath.FromSlash(e2eRollout))
	b.write(t, bRollout+".zst", string(enc.EncodeAll([]byte(b.read(t, e2eRollout)), nil)))
	if err := os.Remove(bRollout); err != nil {
		t.Fatal(err)
	}

	// Both sides change the same file.
	for _, d := range []*device{a, b} {
		d.write(t, filepath.Join(d.codex, "AGENTS.md"), "from "+filepath.Base(d.home))
	}
	a.must(t, "push", "-q")
	if _, err := b.run(t, "pull", "-q"); err != nil {
		t.Logf("pull reported the conflict: %v", err)
	}
	if out := b.must(t, "conflicts", "--list"); !strings.Contains(out, "AGENTS.md") {
		t.Errorf("conflict not listed: %s", out)
	}
	b.must(t, "conflicts", "--keep", "remote")
	if got := b.read(t, "AGENTS.md"); got != "from Ana Müller" {
		t.Errorf("AGENTS.md = %q", got)
	}

	// Deletion travels, and goes through the trash.
	if err := os.Remove(filepath.Join(a.codex, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	a.must(t, "push", "-q", "--force")
	b.must(t, "pull", "-q")
	if _, err := os.Stat(filepath.Join(b.codex, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("AGENTS.md should be gone, stat: %v", err)
	}
	if trashed, _ := filepath.Glob(filepath.Join(b.home, ".codex-sync", "trash", "*", "AGENTS.md")); len(trashed) != 1 {
		t.Errorf("trash holds %v", trashed)
	}

	t.Run("engine", func(t *testing.T) {
		engine := os.Getenv("CODEX_E2E_BIN")
		if engine == "" {
			t.Skip("CODEX_E2E_BIN not set")
		}
		out := b.must(t, "desktop", "refresh", "--codex-bin", engine)
		if !strings.Contains(out, "1 live") || !strings.Contains(out, "named threads 0 -> 1") {
			t.Errorf("the engine did not index and name the pulled thread")
		}
	})
}
