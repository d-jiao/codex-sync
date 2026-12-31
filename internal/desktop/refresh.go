package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Options configures Refresh.
type Options struct {
	BaseDir    string // the Codex home
	BackupRoot string // directory that receives db-backup-<ts>/ (normally ~/.codex-sync)
	EngineBin  string // engine binary; see ResolveEngine
	NoBackup   bool
	NoNames    bool
	NoProjects bool
	// Processes lists Codex/ChatGPT processes that would hold the databases.
	// nil asks the operating system; tests inject their own.
	Processes func() ([]string, error)
}

// Report is what Refresh did, for the CLI to print.
type Report struct {
	BackupDir  string
	Engine     string // the engine binary that indexed the rollouts
	Listed     Listed
	ThreadRows int
	Names      *NamesReport // nil when the step was skipped
	Catalog    CatalogReport
	Projects   *ProjectsReport // nil when the step was skipped
}

// String renders the report as the CLI prints it.
func (r *Report) String() string {
	var b strings.Builder
	if r.BackupDir != "" {
		fmt.Fprintf(&b, "backup: %s\n", r.BackupDir)
	}
	if r.Engine != "" {
		fmt.Fprintf(&b, "engine: %s\n", r.Engine)
	}
	fmt.Fprintf(&b, "engine indexed rollouts: %d live + %d archived threads listed, %d thread rows\n",
		r.Listed.Live, r.Listed.Archived, r.ThreadRows)
	if r.Names != nil {
		fmt.Fprintf(&b, "names: %d in session_index.jsonl; named threads %d -> %d\n",
			r.Names.InIndex, r.Names.NamedBefore, r.Names.NamedAfter)
	}
	if r.Catalog.Reset {
		fmt.Fprintf(&b, "desktop catalog: full sweep of %s scheduled for the next launch\n", r.Catalog.DB)
	} else {
		fmt.Fprintf(&b, "desktop catalog: %s\n", r.Catalog.Note)
	}
	if r.Projects != nil {
		fmt.Fprintf(&b, "projects: %s\n", r.Projects)
	}
	b.WriteString("Launch the ChatGPT app; its first scan rebuilds the sidebar.")
	return b.String()
}

// AppRunningError reports that the desktop app or an engine holds the databases.
type AppRunningError struct {
	Processes []string
}

func (e *AppRunningError) Error() string {
	return "the ChatGPT app or a codex engine is running; quit it first:\n  " + strings.Join(e.Processes, "\n  ")
}

// Refresh performs the steps described in the package comment. It refuses
// to run while the desktop app or an engine is open, before touching anything.
func Refresh(ctx context.Context, opts Options) (*Report, error) {
	if _, err := os.Stat(filepath.Join(opts.BaseDir, "sessions")); err != nil {
		return nil, fmt.Errorf("%s has no sessions/ directory — is this the Codex home?", opts.BaseDir)
	}
	lister := opts.Processes
	if lister == nil {
		lister = runningCodexProcesses
	}
	procs, err := lister()
	if err != nil {
		return nil, err
	}
	if len(procs) > 0 {
		return nil, &AppRunningError{Processes: procs}
	}

	rep := &Report{Engine: opts.EngineBin}
	if !opts.NoBackup {
		dir, err := Backup(opts.BaseDir, opts.BackupRoot)
		if err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
		rep.BackupDir = dir
	}
	rep.Listed, err = IndexRollouts(ctx, opts.EngineBin, opts.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	rep.ThreadRows, err = threadRows(opts.BaseDir)
	if err != nil {
		return nil, err
	}
	if !opts.NoNames {
		n, err := ReconcileNames(opts.BaseDir)
		if err != nil {
			return nil, fmt.Errorf("names: %w", err)
		}
		rep.Names = &n
	}
	rep.Catalog, err = ResetCatalog(opts.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("desktop catalog: %w", err)
	}
	if !opts.NoProjects {
		p, err := FileThreads(opts.BaseDir, opts.BackupRoot)
		if err != nil {
			return nil, fmt.Errorf("projects: %w", err)
		}
		rep.Projects = &p
	}
	return rep, nil
}

func threadRows(baseDir string) (int, error) {
	db, err := openDB(filepath.Join(baseDir, StateDB))
	if err != nil {
		return 0, fmt.Errorf("engine left no %s: %w", StateDB, err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM threads`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// codexExecutables are the programs that hold the databases open: the desktop
// app and any codex engine or CLI. Matching is exact and case-sensitive, so
// codex-sync itself and the app's "Codex (Renderer)" helpers are left alone.
var codexExecutables = map[string]bool{"codex": true, "ChatGPT": true}

// isCodexExecutable reports whether an executable path belongs to a program
// that holds the databases.
func isCodexExecutable(command string) bool {
	if command == "" {
		return false
	}
	return codexExecutables[filepath.Base(command)]
}

// parseProcessLines turns `ps -o pid=,comm=` output into "PID executable"
// lines, keeping only Codex processes other than our own. The executable path
// may contain spaces, so only the first field is split off.
func parseProcessLines(out string, self int) []string {
	var procs []string
	for _, l := range strings.Split(out, "\n") {
		pidField, command, found := strings.Cut(strings.TrimSpace(l), " ")
		if !found {
			continue
		}
		command = strings.TrimSpace(command)
		if pid, err := strconv.Atoi(pidField); err != nil || pid == self {
			continue
		}
		if !isCodexExecutable(command) {
			continue
		}
		procs = append(procs, pidField+" "+command)
	}
	return procs
}
