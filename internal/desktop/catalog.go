package desktop

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
)

// catalogDBs are the names the desktop app has used for its thread catalog,
// relative to the Codex home, current one first. Release builds open codex.db;
// earlier ones opened codex-dev.db and left it behind when the name changed.
var catalogDBs = []string{"sqlite/codex.db", "sqlite/codex-dev.db"}

// CatalogReport describes what ResetCatalog did.
type CatalogReport struct {
	DB    string // the catalog this report is about, relative to the Codex home
	Reset bool   // the local host's full sweep was scheduled
	Note  string // why nothing was changed, when Reset is false
}

// ResetCatalog makes the desktop app's next launch perform a full catalog sweep
// of the local host instead of an incremental scan. A missing catalog — a
// machine without the desktop app — or an unrecognised schema is reported, not
// treated as an error.
//
// Every catalog present is reset, but the report covers only the first: success
// on a leftover file must not hide that the app's current one was not reset.
func ResetCatalog(baseDir string) (CatalogReport, error) {
	var report *CatalogReport
	for _, name := range catalogDBs {
		path := filepath.Join(baseDir, filepath.FromSlash(name))
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return CatalogReport{}, err
		}
		rep, err := resetCatalogDB(path)
		if report != nil {
			continue // a leftover: best effort
		}
		if err != nil {
			return CatalogReport{}, err
		}
		rep.DB = name
		report = &rep
	}
	if report == nil {
		return CatalogReport{Note: "no desktop app catalog (" + catalogDBs[0] + ") — nothing to schedule"}, nil
	}
	return *report, nil
}

// resetCatalogDB does what the app's own migrations do to force a full sweep:
// clear last_full_reconciled_at, and drop the checkpoint of an interrupted
// sweep, which would otherwise resume past threads that arrived since.
func resetCatalogDB(path string) (CatalogReport, error) {
	db, err := openDB(path)
	if err != nil {
		return CatalogReport{}, err
	}
	defer func() { _ = db.Close() }()

	state, err := tableColumns(db, "local_thread_catalog_sync_state")
	if err != nil {
		return CatalogReport{}, err
	}
	if !state["host_id"] || !state["last_full_reconciled_at"] {
		return CatalogReport{Note: "desktop catalog schema not recognised — left untouched"}, nil
	}
	checkpoints, err := tableColumns(db, "local_thread_catalog_scan_checkpoints")
	if err != nil {
		return CatalogReport{}, err
	}

	tx, err := db.Begin()
	if err != nil {
		return CatalogReport{}, err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := execRows(tx, `UPDATE local_thread_catalog_sync_state SET last_full_reconciled_at = NULL WHERE host_id = 'local'`)
	if err != nil {
		return CatalogReport{}, err
	}
	if checkpoints["host_id"] {
		if _, err := execRows(tx, `DELETE FROM local_thread_catalog_scan_checkpoints WHERE host_id = 'local'`); err != nil {
			return CatalogReport{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return CatalogReport{}, err
	}
	if n == 0 {
		return CatalogReport{Note: "desktop catalog has no local host row yet — it will build itself on first launch"}, nil
	}
	return CatalogReport{Reset: true}, nil
}

func execRows(tx *sql.Tx, query string) (int64, error) {
	res, err := tx.Exec(query)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
