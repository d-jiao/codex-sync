package desktop

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SettingsDB is the desktop app's own settings, relative to the Codex home. It
// holds the projects of this machine and which thread belongs to which.
const SettingsDB = ".codex-global-state.sqlite"

// projectRecord is where FileThreads remembers, under the backup root, the
// project each thread was last seen in.
const projectRecord = "desktop-projects.json"

const (
	keyProjects    = "local-projects"
	keyAssignments = "thread-project-assignments"
	keyProjectless = "projectless-thread-ids"
	keyMemberHosts = "thread-project-membership-host-ids"
)

// ProjectsReport describes what FileThreads did.
type ProjectsReport struct {
	Projects int    // projects on this machine
	Filed    int    // threads put into the project of their folder
	LeftOut  int    // threads left alone because the user took them out of it
	Note     string // why nothing was done, when set
}

func (r ProjectsReport) String() string {
	if r.Note != "" {
		return r.Note
	}
	s := fmt.Sprintf("%d threads put into the project of their folder (%d projects on this machine)", r.Filed, r.Projects)
	if r.LeftOut > 0 {
		s += fmt.Sprintf("; %d left out because you moved them out", r.LeftOut)
	}
	return s
}

// FileThreads puts threads into the desktop app's project for the folder they
// were started in. Which thread belongs to which project is machine-local, and
// the app does not derive it for threads that arrived via sync: creating a
// project first marks every thread already in its folder as belonging to none,
// and that mark wins over the folder from then on.
//
// Threads in another existing project are left alone. The mark does not say who
// set it, so recordDir keeps the project each thread was last seen in: a thread
// marked since then was taken out by the user and stays out.
func FileThreads(baseDir, recordDir string) (ProjectsReport, error) {
	path := filepath.Join(baseDir, SettingsDB)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProjectsReport{Note: "no desktop app settings (" + SettingsDB + ") — nothing to do"}, nil
		}
		return ProjectsReport{}, err
	}
	threads, err := userThreads(filepath.Join(baseDir, StateDB))
	if err != nil {
		return ProjectsReport{}, err
	}
	recordPath := filepath.Join(recordDir, projectRecord)
	record, err := readRecord(recordPath)
	if err != nil {
		return ProjectsReport{}, err
	}

	db, err := openDB(path)
	if err != nil {
		return ProjectsReport{}, err
	}
	defer func() { _ = db.Close() }()
	cols, err := tableColumns(db, "settings")
	if err != nil {
		return ProjectsReport{}, err
	}
	if !cols["scope"] || !cols["key"] || !cols["value"] {
		return ProjectsReport{Note: "desktop app settings not recognised — left untouched"}, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return ProjectsReport{}, err
	}
	defer func() { _ = tx.Rollback() }() // no-op once committed

	m, err := readMembership(tx)
	if err != nil {
		// Written by an app version this code does not know: hands off.
		return ProjectsReport{Note: "desktop app settings not recognised — left untouched: " + err.Error()}, nil
	}
	rep := ProjectsReport{Projects: len(m.projects)}
	if len(m.projects) == 0 {
		rep.Note = "none on this machine — add a folder as a project in the app, then refresh again"
		return rep, nil
	}
	m.file(threads, record, &rep)
	if rep.Filed > 0 {
		if err := m.write(tx); err != nil {
			return ProjectsReport{}, err
		}
		if err := tx.Commit(); err != nil {
			return ProjectsReport{}, err
		}
	}
	return rep, writeRecord(recordPath, record)
}

type localProject struct {
	RootPaths []string `json:"rootPaths"`
}

type assignment struct {
	Kind      string `json:"projectKind"`
	ProjectID string `json:"projectId"`
	Origin    string `json:"projectOrigin,omitempty"`
}

// membership is the part of the app's settings that FileThreads works on.
// Entries it does not change are written back as they were read.
type membership struct {
	projects    map[string]localProject
	assignments map[string]json.RawMessage
	projectless []string
	memberHosts map[string]string
	remote      string // every remote project list, unparsed
}

func readMembership(tx *sql.Tx) (*membership, error) {
	m := &membership{}
	for key, dst := range map[string]any{
		keyProjects: &m.projects, keyAssignments: &m.assignments,
		keyProjectless: &m.projectless, keyMemberHosts: &m.memberHosts,
	} {
		var value string
		err := tx.QueryRow(`SELECT value FROM settings WHERE scope = 'global' AND key = ?`, key).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(value), dst); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	if m.assignments == nil {
		m.assignments = map[string]json.RawMessage{}
	}
	var remote sql.NullString
	if err := tx.QueryRow(`SELECT group_concat(value) FROM settings WHERE instr(key, 'remote-projects') > 0`).Scan(&remote); err != nil {
		return nil, err
	}
	m.remote = remote.String
	return m, nil
}

// file assigns threads to projects and updates record to match.
func (m *membership) file(threads map[string]string, record map[string]string, rep *ProjectsReport) {
	marked := make(map[string]bool, len(m.projectless))
	for _, id := range m.projectless {
		marked[id] = true
	}
	filed := map[string]bool{}
	for id, cwd := range threads {
		if project, inProject := m.current(id); inProject {
			if project != "" {
				record[id] = project
			}
			continue
		}
		project := m.projectFor(cwd)
		if project == "" {
			continue
		}
		if marked[id] && record[id] == project {
			rep.LeftOut++
			continue
		}
		raw, _ := json.Marshal(assignment{Kind: "local", ProjectID: project})
		m.assignments[id] = raw
		if host, ok := m.memberHosts[id]; ok && host != "local" {
			m.memberHosts[id] = "local"
		}
		record[id] = project
		filed[id] = true
	}
	kept := make([]string, 0, len(m.projectless))
	for _, id := range m.projectless {
		if !filed[id] {
			kept = append(kept, id)
		}
	}
	m.projectless = kept
	rep.Filed = len(filed)
}

// current reports whether a thread is in a project that still exists, and the
// project's id when it is one of this machine's. An assignment that cannot be
// read, or that points at a ChatGPT project, counts as existing.
func (m *membership) current(id string) (project string, inProject bool) {
	raw, ok := m.assignments[id]
	if !ok {
		return "", false
	}
	var a assignment
	if json.Unmarshal(raw, &a) != nil || a.ProjectID == "" {
		return "", true
	}
	if _, ok := m.projects[a.ProjectID]; ok && a.Kind == "local" {
		return a.ProjectID, true
	}
	switch a.Kind {
	case "local":
		return "", a.Origin != ""
	case "remote":
		return "", strings.Contains(m.remote, a.ProjectID)
	}
	return "", true
}

// projectFor returns the project whose folder contains cwd, the innermost one
// when they nest, or "" when there is none or two projects share that folder.
func (m *membership) projectFor(cwd string) string {
	cwd = comparablePath(cwd)
	best, bestLen := "", 0
	for id, p := range m.projects {
		for _, root := range p.RootPaths {
			root = comparablePath(root)
			if root == "" || (cwd != root && !strings.HasPrefix(cwd, root+"/")) {
				continue
			}
			switch {
			case len(root) > bestLen:
				best, bestLen = id, len(root)
			case len(root) == bestLen && best != id:
				best = ""
			}
		}
	}
	return best
}

func (m *membership) write(tx *sql.Tx) error {
	values := map[string]any{keyAssignments: m.assignments, keyProjectless: m.projectless}
	if m.memberHosts != nil {
		values[keyMemberHosts] = m.memberHosts
	}
	for key, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO settings (scope, key, value) VALUES ('global', ?, ?)
			ON CONFLICT (scope, key) DO UPDATE SET value = excluded.value`, key, string(raw)); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

// comparablePath makes two spellings of a folder equal: no trailing separator
// and, for a Windows path, forward slashes, no \\?\ prefix and one case.
func comparablePath(p string) string {
	if strings.HasPrefix(p, `\\`) || (len(p) > 1 && p[1] == ':') {
		p = strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(p, `\\?\`), `\`, "/"))
	}
	return strings.TrimRight(p, "/")
}

// userThreads returns the folder of every user-visible thread by id.
// Sub-agent threads carry a JSON source and are children of another thread.
func userThreads(path string) (map[string]string, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT id, cwd FROM threads WHERE cwd <> '' AND source NOT LIKE '{%'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	threads := map[string]string{}
	for rows.Next() {
		var id, cwd string
		if err := rows.Scan(&id, &cwd); err != nil {
			return nil, err
		}
		threads[id] = cwd
	}
	return threads, rows.Err()
}

func readRecord(path string) (map[string]string, error) {
	record := map[string]string{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return record, nil
}

func writeRecord(path string, record map[string]string) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
