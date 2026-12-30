package sync

import (
	"context"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

const winHome = `C:\Users\alice`

func TestWindowsNormalizeContent(t *testing.T) {
	m := mustMapper(t, winHome, map[string]string{`D:\work`: "WORK"})
	cases := []struct{ name, file, in, want string }{
		{"json value", "a.jsonl", `{"cwd":"C:\\Users\\alice\\proj\\api"}`, `{"cwd":"${HOME}/proj/api"}`},
		{"home itself", "a.jsonl", `{"cwd":"C:\\Users\\alice"}`, `{"cwd":"${HOME}"}`},
		{"spaces in a whole value", "a.jsonl", `{"cwd":"C:\\Users\\alice\\My Proj\\api"}`, `{"cwd":"${HOME}/My Proj/api"}`},
		{"trailing separator", "a.jsonl", `{"cwd":"C:\\Users\\alice\\proj\\"}`, `{"cwd":"${HOME}/proj/"}`},
		{"json in json", "a.jsonl", `{"arguments":"{\"workdir\":\"C:\\\\Users\\\\alice\\\\My Proj\\\\api\"}"}`, `{"arguments":"{\"workdir\":\"${HOME}/My Proj/api\"}"}`},
		{"forward slashes", "a.jsonl", `{"cwd":"C:/Users/alice/proj"}`, `{"cwd":"${HOME}/proj"}`},
		{"letter case", "a.jsonl", `{"cwd":"c:\\users\\ALICE\\Proj"}`, `{"cwd":"${HOME}/Proj"}`},
		{"verbatim prefix", "a.jsonl", `{"cwd":"\\\\?\\C:\\Users\\alice\\proj"}`, `{"cwd":"${HOME}/proj"}`},
		{"path_map", "a.jsonl", `{"cwd":"D:\\work\\api"}`, `{"cwd":"${WORK}/api"}`},
		{"after an escaped newline", "a.jsonl", `{"t":"at:\nC:\\Users\\alice\\x.go:12\nnext"}`, `{"t":"at:\n${HOME}/x.go:12\nnext"}`},
		{"escape right after the path", "a.jsonl", `{"t":"C:\\Users\\alice\\x\nnext"}`, `{"t":"${HOME}/x\nnext"}`},
		{"separator then escape", "a.jsonl", `{"t":"C:\\Users\\alice\\\nnext"}`, `{"t":"${HOME}/\nnext"}`},
		{"nested escape right after", "a.jsonl", `{"a":"{\"t\":\"C:\\\\Users\\\\alice\\\\x\\nnext\"}"}`, `{"a":"{\"t\":\"${HOME}/x\\nnext\"}"}`},
		{"other user", "a.jsonl", `{"cwd":"C:\\Users\\alice2\\p"}`, `{"cwd":"C:\\Users\\alice2\\p"}`},
		{"other user, dotted", "a.jsonl", `{"cwd":"C:\\Users\\alice.old\\p"}`, `{"cwd":"C:\\Users\\alice.old\\p"}`},
		{"other drive", "a.jsonl", `{"cwd":"E:\\Users\\alice\\p"}`, `{"cwd":"E:\\Users\\alice\\p"}`},
		{"not a drive", "a.jsonl", `{"t":"abc:/Users/alice/p"}`, `{"t":"abc:/Users/alice/p"}`},
		{"toml literal key", "config.toml", `[projects.'C:\Users\alice\My Proj']`, `[projects.'${HOME}/My Proj']`},
		{"toml basic key", "config.toml", `[projects."C:\\Users\\alice\\p"]`, `[projects."${HOME}/p"]`},
		{"markdown", "AGENTS.md", `Run C:\Users\alice\bin\x.exe now`, `Run ${HOME}/bin/x.exe now`},
		{"end of data", "AGENTS.md", `C:\Users\alice`, `${HOME}`},
	}
	for _, c := range cases {
		if got := string(m.NormalizeContent(c.file, []byte(c.in))); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestWindowsResolveContent(t *testing.T) {
	m := mustMapper(t, winHome, map[string]string{`D:\work`: "WORK"})
	cases := []struct{ name, file, in, want string }{
		{"json value", "a.jsonl", `{"cwd":"${HOME}/My Proj/api"}`, `{"cwd":"C:\\Users\\alice\\My Proj\\api"}`},
		{"home itself", "a.jsonl", `{"cwd":"${HOME}"}`, `{"cwd":"C:\\Users\\alice"}`},
		{"adjacent values", "a.jsonl", `["${HOME}/a","${WORK}/b"]`, `["C:\\Users\\alice\\a","D:\\work\\b"]`},
		{"json in json", "a.jsonl", `{"a":"{\"w\":\"${HOME}/p\"}"}`, `{"a":"{\"w\":\"C:/Users/alice/p\"}"}`},
		{"prose", "a.jsonl", `{"t":"see ${HOME}/a and b"}`, `{"t":"see C:/Users/alice/a and b"}`},
		{"value with more than a path", "a.jsonl", `{"t":"${HOME}/a.go:12"}`, `{"t":"C:/Users/alice/a.go:12"}`},
		{"toml literal key", "config.toml", `[projects.'${HOME}/p']`, `[projects.'C:\Users\alice\p']`},
		{"toml basic key", "config.toml", `[projects."${HOME}/p"]`, `[projects."C:\\Users\\alice\\p"]`},
		{"markdown", "AGENTS.md", `"${HOME}/p"`, `"C:/Users/alice/p"`},
		{"sidecar follows its file", "a.jsonl.conflict.20260101-000000", `{"cwd":"${HOME}/p"}`, `{"cwd":"C:\\Users\\alice\\p"}`},
		{"unknown token", "a.jsonl", `{"cwd":"${OTHER}/p"}`, `{"cwd":"${OTHER}/p"}`},
	}
	for _, c := range cases {
		if got := string(m.ResolveContent(c.file, []byte(c.in))); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// TestWindowsTranslationKeepsJSONValid is the property that matters most: a
// rollout Codex cannot parse is a lost conversation.
func TestWindowsTranslationKeepsJSONValid(t *testing.T) {
	win := mustMapper(t, winHome, nil)
	mac := mustMapper(t, "/Users/bob", nil)
	pieces := []string{
		`C:\Users\alice`, `C:/Users/alice`, `c:\users\alice`, `\\?\C:\Users\alice`, `/Users/bob`,
		`\`, `\\`, `/`, `"`, `'`, "\n", "\t", " ", ":", "proj", "é", "n", "u0041", `\n`, `{"k":"`, `"}`, "${HOME}", "C:",
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 50000; i++ {
		var b strings.Builder
		for n := rng.Intn(9); n >= 0; n-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		value := b.String()
		for depth := rng.Intn(3); depth >= 0; depth-- { // nested JSON strings
			enc, _ := json.Marshal(map[string]string{"cwd": value})
			value = string(enc)
		}
		line := []byte(value)

		portable := win.NormalizeContent("a.jsonl", line)
		onMac := mac.ResolveContent("a.jsonl", portable)
		back := win.ResolveContent("a.jsonl", portable)
		for name, got := range map[string][]byte{"portable": portable, "mac": onMac, "windows": back} {
			if !json.Valid(got) {
				t.Fatalf("%s form is invalid JSON\n in: %s\nout: %s", name, line, got)
			}
		}
		// What Windows writes must normalize to the same portable form, or
		// merged files would collect a new spelling on every round trip. Verbatim
		// prefixes run into other path fragments are the known exception, and a
		// literal ${HOME} in the input is indistinguishable from a token.
		if again := win.NormalizeContent("a.jsonl", back); !strings.Contains(value, "?") && !strings.Contains(value, "${HOME}") && string(again) != string(portable) {
			t.Fatalf("not stable\n in: %s\n 1st: %s\n 2nd: %s", line, portable, again)
		}
	}
}

func TestNetworkHomeResolvesToValidJSON(t *testing.T) {
	m := mustMapper(t, `\\server\homes\alice`, nil)
	got := m.ResolveContent("a.jsonl", []byte(`{"cwd":"${HOME}/p"}`))
	if want := `{"cwd":"\\\\server\\homes\\alice\\p"}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if _, err := NewPathMapper(winHome, map[string]string{`\\server\share`: "WORK"}); err == nil {
		t.Error("a network path in path_map should be rejected")
	}
}

// TestSessionTravelsBetweenMacAndWindows runs a rollout through both devices.
func TestSessionTravelsBetweenMacAndWindows(t *testing.T) {
	ctx := context.Background()
	mac := setupTestEnv(t)
	win := newPeer(t, mac)
	mac.syncer.paths = mustMapper(t, "/Users/bob", nil)
	win.syncer.paths = mustMapper(t, winHome, nil)
	const rollout = "sessions/2026/01/01/rollout-x.jsonl"

	writeFile(t, mac.claudeDir, rollout, `{"cwd":"/Users/bob/proj"}`+"\n")
	if _, err := mac.syncer.Push(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := win.syncer.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	onWindows := readFile(t, win.claudeDir, rollout)
	if want := `{"cwd":"C:\\Users\\alice\\proj"}` + "\n"; onWindows != want {
		t.Fatalf("on Windows: %s, want %s", onWindows, want)
	}

	writeFile(t, win.claudeDir, rollout, onWindows+`{"cwd":"C:\\Users\\alice\\proj\\sub"}`+"\n")
	if _, err := win.syncer.Push(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.syncer.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, mac.claudeDir, rollout), `{"cwd":"/Users/bob/proj"}`+"\n"+`{"cwd":"/Users/bob/proj/sub"}`+"\n"; got != want {
		t.Errorf("back on the Mac: %s, want %s", got, want)
	}
}

// TestWindowsHistoryMergeDoesNotDuplicate: a prompt that mentions a path comes
// back from the remote spelled differently, and is still the same prompt.
func TestWindowsHistoryMergeDoesNotDuplicate(t *testing.T) {
	ctx := context.Background()
	mac := setupTestEnv(t)
	win := newPeer(t, mac)
	mac.syncer.paths = mustMapper(t, "/Users/bob", nil)
	win.syncer.paths = mustMapper(t, winHome, nil)

	writeFile(t, win.claudeDir, "history.jsonl", `{"session_id":"s","ts":1,"text":"open C:\\Users\\alice\\a.txt please"}`+"\n")
	if _, err := win.syncer.Push(ctx); err != nil {
		t.Fatal(err)
	}
	writeFile(t, mac.claudeDir, "history.jsonl", `{"session_id":"m","ts":2,"text":"hi"}`+"\n")
	for _, d := range []*testEnv{mac, win} {
		if _, err := d.syncer.Pull(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := d.syncer.Push(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, win.claudeDir, "history.jsonl"); strings.Count(got, "\n") != 2 {
		t.Errorf("want 2 entries, got:\n%s", got)
	}
	pushed, err := win.syncer.Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pushed.Uploaded) != 0 {
		t.Errorf("nothing new, but push uploaded %v", pushed.Uploaded)
	}
}

func TestCheckWindowsName(t *testing.T) {
	for _, ok := range []string{"sessions/2026/01/rollout-2026-01-01T10-00-00-abc.jsonl", "skills/console/SKILL.md", "a/.hidden", "skills/com10/x", "AGENTS.md"} {
		if err := checkWindowsName(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"auth.json:stream", `skills\x.md`, "skills/NUL", "skills/con.md", "skills/a./x", "skills/a /x", "skills/what?.md", "x/a\nb"} {
		if checkWindowsName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
