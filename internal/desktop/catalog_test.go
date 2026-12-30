package desktop

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// newCatalogDB creates the app's current catalog, sqlite/codex.db.
func newCatalogDB(t *testing.T, baseDir string, hosts map[string]int64) string {
	t.Helper()
	return newNamedCatalogDB(t, baseDir, "codex.db", hosts)
}

// newNamedCatalogDB creates sqlite/<name> with the sync-state table the app keeps.
func newNamedCatalogDB(t *testing.T, baseDir, name string, hosts map[string]int64) string {
	t.Helper()
	dir := filepath.Join(baseDir, "sqlite")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TABLE local_thread_catalog_sync_state (
		host_id TEXT PRIMARY KEY, watermark_updated_at REAL,
		initial_build_complete INTEGER NOT NULL DEFAULT 0,
		observation_sequence INTEGER NOT NULL DEFAULT 0, last_full_reconciled_at INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for host, at := range hosts {
		if _, err := db.Exec(`INSERT INTO local_thread_catalog_sync_state VALUES (?, 1789508916.0, 1, 585, ?)`, host, at); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func lastFullReconciledAt(t *testing.T, path, host string) sql.NullInt64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var v sql.NullInt64
	if err := db.QueryRow(`SELECT last_full_reconciled_at FROM local_thread_catalog_sync_state WHERE host_id = ?`, host).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestResetCatalogSchedulesFullSweepForLocalHostOnly(t *testing.T) {
	base := t.TempDir()
	path := newCatalogDB(t, base, map[string]int64{"local": 1788448848586, "chatgpt:ws:user": 1788449125439})

	rep, err := ResetCatalog(base)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Reset {
		t.Errorf("report = %+v, want Reset", rep)
	}
	if v := lastFullReconciledAt(t, path, "local"); v.Valid {
		t.Errorf("local last_full_reconciled_at = %v, want NULL", v.Int64)
	}
	if v := lastFullReconciledAt(t, path, "chatgpt:ws:user"); !v.Valid {
		t.Error("remote host row was touched")
	}
}

func TestResetCatalogWithoutDesktopCatalogIsSkipped(t *testing.T) {
	base := t.TempDir()

	rep, err := ResetCatalog(base)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reset || rep.Note == "" {
		t.Errorf("report = %+v, want a skip note and Reset=false", rep)
	}
}

func TestResetCatalogLeavesUnknownSchemaAlone(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "sqlite")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "codex.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE something_else (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	rep, err := ResetCatalog(base)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reset || rep.Note == "" {
		t.Errorf("report = %+v, want a skip note and Reset=false", rep)
	}
}

func TestResetCatalogHandlesBothDatabaseNames(t *testing.T) {
	hosts := map[string]int64{"local": 1788448848586}
	for _, tc := range []struct {
		name  string
		files []string
		want  string
	}{
		{"current app", []string{"codex.db"}, "sqlite/codex.db"},
		{"older app", []string{"codex-dev.db"}, "sqlite/codex-dev.db"},
		{"upgraded app with the old file left behind", []string{"codex-dev.db", "codex.db"}, "sqlite/codex.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			var paths []string
			for _, f := range tc.files {
				paths = append(paths, newNamedCatalogDB(t, base, f, hosts))
			}
			rep, err := ResetCatalog(base)
			if err != nil {
				t.Fatal(err)
			}
			if !rep.Reset || rep.DB != tc.want {
				t.Errorf("report = %+v, want %s reset", rep, tc.want)
			}
			for _, p := range paths {
				if v := lastFullReconciledAt(t, p, "local"); v.Valid {
					t.Errorf("%s was not reset", filepath.Base(p))
				}
			}
		})
	}
}

// A reset leftover must not be reported as success when the catalog the app
// actually opens could not be reset.
func TestResetCatalogReportsTheCurrentCatalogNotTheLeftover(t *testing.T) {
	base := t.TempDir()
	newNamedCatalogDB(t, base, "codex-dev.db", map[string]int64{"local": 1788448848586})
	newNamedCatalogDB(t, base, "codex.db", nil)

	rep, err := ResetCatalog(base)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reset || rep.DB != "sqlite/codex.db" || rep.Note == "" {
		t.Errorf("report = %+v, want a note about sqlite/codex.db", rep)
	}
}

func TestResetCatalogIgnoresACorruptLeftover(t *testing.T) {
	base := t.TempDir()
	newCatalogDB(t, base, map[string]int64{"local": 1788448848586})
	junk := []byte("this is not a database, just a long enough line of text")
	if err := os.WriteFile(filepath.Join(base, "sqlite", "codex-dev.db"), junk, 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err := ResetCatalog(base)
	if err != nil || !rep.Reset {
		t.Fatalf("report = %+v, err = %v, want codex.db reset", rep, err)
	}
}

func TestResetCatalogDropsTheLocalScanCheckpoint(t *testing.T) {
	base := t.TempDir()
	path := newCatalogDB(t, base, map[string]int64{"local": 1788448848586})
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TABLE local_thread_catalog_scan_checkpoints (
		host_id TEXT PRIMARY KEY, checkpoint TEXT NOT NULL, failed_at INTEGER);
		INSERT INTO local_thread_catalog_scan_checkpoints VALUES ('local', '{}', NULL), ('remote', '{}', NULL)`); err != nil {
		t.Fatal(err)
	}

	if _, err := ResetCatalog(base); err != nil {
		t.Fatal(err)
	}
	var hosts string
	if err := db.QueryRow(`SELECT group_concat(host_id) FROM local_thread_catalog_scan_checkpoints`).Scan(&hosts); err != nil {
		t.Fatal(err)
	}
	if hosts != "remote" {
		t.Errorf("checkpoints left for %q, want only the remote host's", hosts)
	}
}
