package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/d-jiao/codex-sync/internal/sync"
)

// The local side of a conflict may be a session Codex has compressed since.
func TestConflictsWithACompressedLocalSession(t *testing.T) {
	const rel = "sessions/2026/01/02/rollout-2026-01-02T03-04-05-019a0000-0000-7000-8000-000000000001.jsonl"
	for _, keep := range []string{"local", "remote"} {
		t.Run(keep, func(t *testing.T) {
			base := t.TempDir()
			plain := filepath.Join(base, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(plain), 0o700); err != nil {
				t.Fatal(err)
			}
			enc, _ := zstd.NewWriter(nil)
			for path, data := range map[string][]byte{
				plain + ".zst":                      enc.EncodeAll([]byte("local\n"), nil),
				plain + ".conflict.20260103-000000": []byte("remote\n"),
			} {
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			found, err := findConflicts(base)
			if err != nil || len(found) != 1 || found[0].OriginalPath != plain+".zst" {
				t.Fatalf("found %+v, %v", found, err)
			}
			readable, cleanup := plainCopy(base, found[0].OriginalPath)
			if data, err := os.ReadFile(readable); err != nil || string(data) != "local\n" {
				t.Errorf("diff would show %q, %v", data, err)
			}
			cleanup()
			if _, err := os.Stat(readable); !os.IsNotExist(err) {
				t.Error("the decompressed transcript was left behind")
			}

			state, err := sync.LoadStateFromDir(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			resolve := keepLocal
			if keep == "remote" {
				resolve = keepRemote
			}
			if err := resolve(found[0], base, state); err != nil {
				t.Fatal(err)
			}
			if data, err := sync.ReadContent(base, rel); err != nil || string(data) != keep+"\n" {
				t.Errorf("content = %q, %v", data, err)
			}
			_, plainErr := os.Stat(plain)
			_, zstErr := os.Stat(plain + ".zst")
			if (plainErr == nil) == (zstErr == nil) {
				t.Error("exactly one form should remain")
			}
			// State always records what the remote holds.
			want, _ := sync.HashContent(base, rel)
			if got := state.GetFile(rel); got == nil || (got.Hash == want) != (keep == "remote") {
				t.Errorf("state = %+v", got)
			}
		})
	}
}
