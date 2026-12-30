package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain turns the test binary into a fake `codex app-server` when it was
// spawned through fakeEngine, which needs no shell and so works on Windows too.
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		runFakeEngine()
	}
	os.Exit(m.Run())
}

// fakeEngine returns an engine binary: this test binary, switched by the
// environment to runFakeEngine. Every request it receives is appended to logPath.
func fakeEngine(t *testing.T, logPath, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("FAKE_CODEX_LOG", logPath)
	t.Setenv("FAKE_CODEX_MODE", mode)
	return exe
}

// runFakeEngine is the fake app-server. It never returns.
func runFakeEngine() {
	args := os.Args[len(os.Args)-2:]
	if strings.Join(args, " ") != "app-server --stdio" {
		_, _ = fmt.Fprintf(os.Stderr, "unexpected args %v\n", os.Args)
		os.Exit(2)
	}
	mode := os.Getenv("FAKE_CODEX_MODE")
	if mode == "die" {
		_, _ = fmt.Fprintln(os.Stderr, "boom: unknown subcommand app-server")
		os.Exit(2)
	}
	if mode == "orphan" {
		// A grandchild that inherits our stderr and outlives us, like an MCP
		// server the real engine spawns; it must not keep the client waiting.
		// Not this test binary: Windows could not delete it while it runs.
		child := exec.Command("sleep", "20")
		if runtime.GOOS == "windows" {
			child = exec.Command("ping", "-n", "20", "127.0.0.1")
		}
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	logf, _ := os.OpenFile(os.Getenv("FAKE_CODEX_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	defer func() { _ = logf.Close() }()
	_, _ = fmt.Fprintf(logf, "{\"env\":{\"CODEX_HOME\":%q}}\n", os.Getenv("CODEX_HOME"))

	in := bufio.NewScanner(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		_, _ = fmt.Fprintln(logf, in.Text())
		var req struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue // notification or noise
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"userAgent": "fake"}
		case "thread/list":
			var p struct {
				Cursor   string `json:"cursor"`
				Archived bool   `json:"archived"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if mode == "error" {
				_, _ = fmt.Fprintf(out, `{"id":%d,"error":{"code":-32000,"message":"database is locked"}}`+"\n", *req.ID)
				_ = out.Flush()
				continue
			}
			if mode == "chatty" {
				// A server-initiated request reusing our id, a notification, and a
				// non-JSON line must all be skipped, not taken for the response.
				_, _ = fmt.Fprintf(out, `{"id":%d,"method":"item/tool/call","params":{"name":"x"}}`+"\n", *req.ID)
				_, _ = fmt.Fprintln(out, `{"method":"thread/started","params":{"threadId":"t"}}`)
				_, _ = fmt.Fprintln(out, `warning: not json`)
				_ = out.Flush()
			}
			switch {
			case p.Archived:
				result = map[string]any{"data": []map[string]any{{"id": "arch-1"}}, "nextCursor": nil}
			case p.Cursor == "":
				result = map[string]any{"data": []map[string]any{{"id": "live-1"}, {"id": "live-2"}}, "nextCursor": "page-2"}
			default:
				result = map[string]any{"data": []map[string]any{{"id": "live-3"}}, "nextCursor": nil}
			}
		default:
			_, _ = fmt.Fprintf(out, `{"id":%d,"error":{"code":-32601,"message":"unknown method %s"}}`+"\n", *req.ID, req.Method)
			_ = out.Flush()
			continue
		}
		b, _ := json.Marshal(map[string]any{"id": *req.ID, "result": result})
		_, _ = out.Write(b)
		_, _ = out.WriteString("\n")
		_ = out.Flush()
	}
	os.Exit(0)
}

func TestIndexRolloutsPagesThroughLiveAndArchivedThreads(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "requests.log")
	base := t.TempDir()
	bin := fakeEngine(t, logPath, "ok")

	listed, err := IndexRollouts(context.Background(), bin, base, []string{"acme", "openai"})
	if err != nil {
		t.Fatal(err)
	}
	if listed.Live != 3 || listed.Archived != 1 {
		t.Errorf("listed = %+v, want 3 live, 1 archived", listed)
	}

	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if !strings.Contains(lines[0], fmt.Sprintf("%q", base)) {
		t.Errorf("engine was not started with CODEX_HOME=%s: %s", base, lines[0])
	}
	var methods []string
	for _, l := range lines[1:] {
		var m struct {
			Method string `json:"method"`
			Params struct {
				UseStateDbOnly *bool    `json:"useStateDbOnly"`
				SourceKinds    []string `json:"sourceKinds"`
				ModelProviders []string `json:"modelProviders"`
				Limit          int      `json:"limit"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad request line %q: %v", l, err)
		}
		methods = append(methods, m.Method)
		if m.Method == "thread/list" {
			if m.Params.UseStateDbOnly == nil || *m.Params.UseStateDbOnly {
				t.Errorf("thread/list must pass useStateDbOnly=false so the engine scans rollouts: %s", l)
			}
			if len(m.Params.SourceKinds) == 0 || len(m.Params.ModelProviders) != 2 || m.Params.Limit == 0 {
				t.Errorf("thread/list params incomplete: %s", l)
			}
		}
	}
	if want := "initialize initialized thread/list thread/list thread/list"; strings.Join(methods, " ") != want {
		t.Errorf("request sequence = %q, want %q", strings.Join(methods, " "), want)
	}
}

func TestIndexRolloutsReportsAnEngineThatExits(t *testing.T) {
	bin := fakeEngine(t, filepath.Join(t.TempDir(), "requests.log"), "die")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := IndexRollouts(ctx, bin, t.TempDir(), []string{"openai"})
	if err == nil {
		t.Fatal("expected an error when the engine exits before answering")
	}
}

func TestIndexRolloutsReportsAMissingBinary(t *testing.T) {
	_, err := IndexRollouts(context.Background(), filepath.Join(t.TempDir(), "nope"), t.TempDir(), []string{"openai"})
	if err == nil {
		t.Fatal("expected an error for a missing engine binary")
	}
}

func TestIndexRolloutsSkipsServerRequestsAndNotifications(t *testing.T) {
	bin := fakeEngine(t, filepath.Join(t.TempDir(), "requests.log"), "chatty")

	listed, err := IndexRollouts(context.Background(), bin, t.TempDir(), []string{"openai"})
	if err != nil {
		t.Fatal(err)
	}
	if listed.Live != 3 || listed.Archived != 1 {
		t.Errorf("listed = %+v, want 3 live, 1 archived", listed)
	}
}

func TestIndexRolloutsReportsAnErrorResponse(t *testing.T) {
	bin := fakeEngine(t, filepath.Join(t.TempDir(), "requests.log"), "error")

	_, err := IndexRollouts(context.Background(), bin, t.TempDir(), []string{"openai"})
	if err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("err = %v, want the engine's error message", err)
	}
}

func TestIndexRolloutsIncludesStderrAndExitStatusWhenTheEngineDies(t *testing.T) {
	bin := fakeEngine(t, filepath.Join(t.TempDir(), "requests.log"), "die")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := IndexRollouts(ctx, bin, t.TempDir(), []string{"openai"})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"boom", "exit status 2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

func TestIndexRolloutsReturnsWhenAGrandchildKeepsStderrOpen(t *testing.T) {
	bin := fakeEngine(t, filepath.Join(t.TempDir(), "requests.log"), "orphan")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	start := time.Now()
	listed, err := IndexRollouts(ctx, bin, t.TempDir(), []string{"openai"})
	if err != nil {
		t.Fatalf("err = %v (after %s)", err, time.Since(start))
	}
	if listed.Live != 3 || listed.Archived != 1 {
		t.Errorf("listed = %+v, want 3 live, 1 archived", listed)
	}
	if elapsed := time.Since(start); elapsed > 12*time.Second {
		t.Errorf("IndexRollouts took %s; the orphaned grandchild kept it waiting", elapsed)
	}
}
