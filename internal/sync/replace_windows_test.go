package sync

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// openExclusive opens path without sharing, as a virus scanner does.
func openExclusive(t *testing.T, path string) syscall.Handle {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestReplaceFileWaitsForABriefLock(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "src", "new")
	writeFile(t, dir, "dst", "old")
	h := openExclusive(t, filepath.Join(dir, "dst"))
	time.AfterFunc(150*time.Millisecond, func() { _ = syscall.CloseHandle(h) })

	if err := replaceFile(filepath.Join(dir, "src"), filepath.Join(dir, "dst")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, "dst"); got != "new" {
		t.Errorf("dst = %q, want new", got)
	}
}

func TestReplaceFileGivesUpOnAHeldLockAndKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "dst", "old")
	h := openExclusive(t, filepath.Join(dir, "dst"))

	err := writeLocalFileAtomic(dir, "dst", []byte("new"), 0600)
	_ = syscall.CloseHandle(h)
	if err == nil {
		t.Fatal("expected an error while the file is held open")
	}
	if got := readFile(t, dir, "dst"); got != "old" {
		t.Errorf("dst = %q, want old", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}
}
