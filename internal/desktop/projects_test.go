package desktop

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type thread struct{ id, cwd, source string }

// projectsFixture creates a Codex home with the engine's threads and the app's
// settings, as the app writes them.
func projectsFixture(t *testing.T, threads []thread, settings map[string]string) string {
	t.Helper()
	base := t.TempDir()
	exec := func(file string, stmts ...[]any) {
		db, err := sql.Open("sqlite", filepath.Join(base, file))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		for _, s := range stmts {
			if _, err := db.Exec(s[0].(string), s[1:]...); err != nil {
				t.Fatal(err)
			}
		}
	}
	stmts := [][]any{{`CREATE TABLE threads (id TEXT PRIMARY KEY, cwd TEXT NOT NULL, source TEXT NOT NULL)`}}
	for _, th := range threads {
		if th.source == "" {
			th.source = "vscode"
		}
		stmts = append(stmts, []any{`INSERT INTO threads VALUES (?, ?, ?)`, th.id, th.cwd, th.source})
	}
	exec(StateDB, stmts...)
	stmts = [][]any{{`CREATE TABLE settings (scope TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (scope, key)) WITHOUT ROWID`}}
	for k, v := range settings {
		stmts = append(stmts, []any{`INSERT INTO settings VALUES ('global', ?, ?)`, k, v})
	}
	exec(SettingsDB, stmts...)
	return base
}

func setting(t *testing.T, base, key string, dst any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(base, SettingsDB))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var v string
	if err := db.QueryRow(`SELECT value FROM settings WHERE scope = 'global' AND key = ?`, key).Scan(&v); err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	if err := json.Unmarshal([]byte(v), dst); err != nil {
		t.Fatal(err)
	}
}

func setSetting(t *testing.T, base, key, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(base, SettingsDB))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`UPDATE settings SET value = ? WHERE key = ?`, value, key); err != nil {
		t.Fatal(err)
	}
}

// projectOf returns the project id of each assigned thread.
func projectOf(t *testing.T, base string) map[string]string {
	t.Helper()
	var as map[string]assignment
	setting(t, base, keyAssignments, &as)
	got := map[string]string{}
	for id, a := range as {
		got[id] = a.ProjectID
	}
	return got
}

func fileThreads(t *testing.T, base, root string) ProjectsReport {
	t.Helper()
	rep, err := FileThreads(base, root)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestFileThreadsUsesTheFolder(t *testing.T) {
	base := projectsFixture(t, []thread{
		{id: "marked", cwd: "/u/work"},
		{id: "unmarked", cwd: "/u/work/sub"},
		{id: "nested", cwd: "/u/work/inner/x"},
		{id: "sibling", cwd: "/u/work-other"},
		{id: "elsewhere", cwd: "/u/chat"},
		{id: "subagent", cwd: "/u/work", source: `{"subagent":"review"}`},
		{id: "moved", cwd: "/u/work"},
		{id: "removed-project", cwd: "/u/work"},
		{id: "removed-remote", cwd: "/u/work"},
		{id: "live-remote", cwd: "/u/work"},
		{id: "online", cwd: "/u/work"},
		{id: "shared", cwd: "/u/both"},
	}, map[string]string{
		keyProjects:    `{"W":{"rootPaths":["/u/work/"]},"I":{"rootPaths":["/u/work/inner"]},"S1":{"rootPaths":["/u/both"]},"S2":{"rootPaths":["/u/both"]}}`,
		keyProjectless: `["marked","elsewhere","nested"]`,
		keyAssignments: `{"moved":{"projectKind":"local","projectId":"I"},"removed-project":{"projectKind":"local","projectId":"GONE"},
			"removed-remote":{"projectKind":"remote","projectId":"R0","hostId":"remote-control:x"},
			"live-remote":{"projectKind":"remote","projectId":"R1","hostId":"remote-control:x"},
			"online":{"projectKind":"local","projectId":"g-p-1","projectOrigin":"chatgpt"}}`,
		keyMemberHosts:    `{"removed-remote":"remote-control:x","live-remote":"remote-control:x"}`,
		"remote-projects": `[{"id":"R1","hostId":"remote-control:x"}]`,
		"unrelated":       `{"keep":true}`,
	})

	rep := fileThreads(t, base, t.TempDir())
	if rep.Filed != 5 || rep.Projects != 4 || rep.LeftOut != 0 || rep.Note != "" {
		t.Errorf("report = %+v", rep)
	}
	want := map[string]string{
		"marked": "W", "unmarked": "W", "nested": "I", "removed-project": "W", "removed-remote": "W",
		"moved": "I", "live-remote": "R1", "online": "g-p-1",
	}
	if got := projectOf(t, base); !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %v\nwant       %v", got, want)
	}
	var marks []string
	setting(t, base, keyProjectless, &marks)
	if !reflect.DeepEqual(marks, []string{"elsewhere"}) {
		t.Errorf("projectless = %v, want only the thread outside every project", marks)
	}
	var hosts map[string]string
	setting(t, base, keyMemberHosts, &hosts)
	if hosts["removed-remote"] != "local" || hosts["live-remote"] != "remote-control:x" {
		t.Errorf("member hosts = %v", hosts)
	}
	var online map[string]any
	var as map[string]map[string]any
	setting(t, base, keyAssignments, &as)
	online = as["online"]
	if online["projectOrigin"] != "chatgpt" {
		t.Errorf("an assignment that was not changed lost a field: %v", online)
	}
}

func TestFileThreadsKeepsAThreadOutOnceTheUserMovedItOut(t *testing.T) {
	base := projectsFixture(t, []thread{{id: "a", cwd: "/u/work"}, {id: "b", cwd: "/u/work"}}, map[string]string{
		keyProjects:    `{"W":{"rootPaths":["/u/work"]}}`,
		keyProjectless: `["a"]`,
		keyAssignments: `{"b":{"projectKind":"local","projectId":"W"}}`,
	})
	root := t.TempDir()
	if rep := fileThreads(t, base, root); rep.Filed != 1 {
		t.Fatalf("first run = %+v", rep)
	}
	if rep := fileThreads(t, base, root); rep.Filed != 0 || rep.LeftOut != 0 {
		t.Errorf("second run changed something: %+v", rep)
	}

	// The user moves both out: one filed by us, one the app had filed.
	setSetting(t, base, keyAssignments, `{}`)
	setSetting(t, base, keyProjectless, `["a","b"]`)
	if rep := fileThreads(t, base, root); rep.Filed != 0 || rep.LeftOut != 2 {
		t.Errorf("after moving out = %+v, want both left out", rep)
	}

	// Removing and adding the project makes a new one and marks everything.
	setSetting(t, base, keyProjects, `{"W2":{"rootPaths":["/u/work"]}}`)
	if rep := fileThreads(t, base, root); rep.Filed != 2 {
		t.Errorf("after recreating the project = %+v, want both filed", rep)
	}
}

func TestFileThreadsLeavesWhatItDoesNotKnow(t *testing.T) {
	threads := []thread{{id: "a", cwd: "/u/work"}}
	noProjects := projectsFixture(t, threads, nil)
	if rep := fileThreads(t, noProjects, t.TempDir()); !strings.Contains(rep.String(), "add a folder") {
		t.Errorf("no projects = %q", rep)
	}

	changed := projectsFixture(t, threads, map[string]string{
		keyProjects: `{"W":{"rootPaths":["/u/work"]}}`, keyProjectless: `{"a":true}`,
	})
	if rep := fileThreads(t, changed, t.TempDir()); !strings.Contains(rep.Note, "not recognised") {
		t.Errorf("unknown format = %+v", rep)
	}
	var marks map[string]bool
	setting(t, changed, keyProjectless, &marks)
	if !marks["a"] {
		t.Error("settings of an unknown format were modified")
	}

	noApp := projectsFixture(t, threads, nil)
	if err := os.Remove(filepath.Join(noApp, SettingsDB)); err != nil {
		t.Fatal(err)
	}
	if rep := fileThreads(t, noApp, t.TempDir()); rep.Note == "" {
		t.Errorf("no app = %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(noApp, SettingsDB)); !os.IsNotExist(err) {
		t.Error("a settings database was created")
	}
}

func TestFileThreadsMatchesWindowsFolders(t *testing.T) {
	base := projectsFixture(t, []thread{
		{id: "slash", cwd: `c:/Users/Me/work`},
		{id: "long", cwd: `\\?\C:\Users\me\Work\sub`},
		{id: "other", cwd: `C:\Users\me\workshop`},
	}, map[string]string{keyProjects: `{"W":{"rootPaths":["C:\\Users\\me\\work"]}}`})
	fileThreads(t, base, t.TempDir())
	if got, want := projectOf(t, base), map[string]string{"slash": "W", "long": "W"}; !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %v, want %v", got, want)
	}
}
