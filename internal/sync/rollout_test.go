package sync

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/d-jiao/codex-sync/internal/storage"
)

const (
	testRollout = "sessions/2026/01/02/rollout-2026-01-02T03-04-05-019a0000-0000-7000-8000-000000000001.jsonl"
	macHome     = "/Users/ana"
)

func zst(t *testing.T, content string) string {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	return string(enc.EncodeAll([]byte(content), nil))
}

// compress does what Codex does to an idle session.
func compress(t *testing.T, env *testEnv, rel string) {
	t.Helper()
	full := filepath.Join(env.claudeDir, rel)
	info, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.claudeDir, rel+".zst", zst(t, readLocal(t, env, rel)))
	if err := os.Chtimes(full+".zst", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
}

func readLocal(t *testing.T, env *testEnv, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(env.claudeDir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func onDisk(env *testEnv, rel string) bool { return fileExists(env.claudeDir, rel) }

func setHome(t *testing.T, env *testEnv, home string) {
	t.Helper()
	mapper, err := NewPathMapper(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.syncer.paths = mapper
}

func mustPush(t *testing.T, env *testEnv) *SyncResult {
	t.Helper()
	res, err := env.syncer.Push(context.Background())
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("push: %v %v", err, res)
	}
	return res
}

func mustPull(t *testing.T, env *testEnv) *SyncResult {
	t.Helper()
	res, err := env.syncer.Pull(context.Background())
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("pull: %v %v", err, res)
	}
	return res
}

func liveKeys(t *testing.T, env *testEnv) map[string]bool {
	t.Helper()
	objs, err := env.store.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, o := range liveObjects(objs) {
		if !strings.HasPrefix(o.Key, "_metadata/") {
			keys[o.Key] = true
		}
	}
	return keys
}

func remotePlain(t *testing.T, env *testEnv, key string) string {
	t.Helper()
	data, err := env.syncer.fetchRemotePortable(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// pushLikeV020 stores the compressed session the way releases up to 0.2.0 did:
// raw bytes under the compressed name, and a state entry hashing those bytes.
func pushLikeV020(t *testing.T, env *testEnv, rel string) {
	t.Helper()
	ctx := context.Background()
	raw := readLocal(t, env, rel+".zst")
	gz, err := gzipCompress([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := env.syncer.encryptor.Encrypt(gz)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.Upload(ctx, rel+".zst.age", enc); err != nil {
		t.Fatal(err)
	}
	head, err := env.store.Head(ctx, rel+".zst.age")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(env.claudeDir, rel+".zst"))
	if err != nil {
		t.Fatal(err)
	}
	env.syncer.state.UpdateFile(rel+".zst", info, hashBytes([]byte(raw)))
	env.syncer.state.MarkRemote(rel+".zst", head.LastModified, head.Version)
}

func TestLogicalPath(t *testing.T) {
	for in, want := range map[string]string{
		testRollout + ".zst":                       testRollout,
		testRollout:                                testRollout,
		"archived_sessions/rollout-a.jsonl.zst":    "archived_sessions/rollout-a.jsonl",
		"attachments/rollout-a.jsonl.zst":          "attachments/rollout-a.jsonl.zst",
		"sessions/notes.jsonl.zst":                 "sessions/notes.jsonl.zst",
		"skills/x/rollout-a.jsonl.zst":             "skills/x/rollout-a.jsonl.zst",
		"sessions/rollout-a.jsonl.conflict.1.zst":  "sessions/rollout-a.jsonl.conflict.1.zst",
		"archived_sessions/rollout-a.jsonl.zst.gz": "archived_sessions/rollout-a.jsonl.zst.gz",
	} {
		if got := LogicalPath(in); got != want {
			t.Errorf("LogicalPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// Codex compressing a synced session is not a change, in any command.
func TestCompressingASyncedSessionIsNotAChange(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	writeFile(t, env.claudeDir, testRollout, "{\"a\":1}\n")
	mustPush(t, env)
	compress(t, env, testRollout)

	if changes, err := env.syncer.Status(ctx); err != nil || len(changes) != 0 {
		t.Errorf("status: %v %v", changes, err)
	}
	if res := mustPush(t, env); len(res.Uploaded)+len(res.PendingDeletes) != 0 {
		t.Errorf("push saw a change: %+v", res)
	}
	if res := mustPull(t, env); len(res.Downloaded)+len(res.Removed) != 0 {
		t.Errorf("pull saw a change: %+v", res)
	}
	entries, err := env.syncer.Diff(ctx)
	if err != nil || len(entries) != 1 || entries[0].Status != "synced" {
		t.Errorf("diff: %+v %v", entries, err)
	}

	// Continuing the thread turns it back into plain text plus new lines.
	if err := os.Remove(filepath.Join(env.claudeDir, testRollout+".zst")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.claudeDir, testRollout, "{\"a\":1}\n{\"b\":2}\n")
	if res := mustPush(t, env); len(res.Uploaded) != 1 || res.Uploaded[0] != testRollout {
		t.Errorf("continuation not uploaded: %+v", res)
	}
	if keys := liveKeys(t, env); len(keys) != 1 || !keys[testRollout+".age"] {
		t.Errorf("remote keys: %v", keys)
	}
}

// A session first seen compressed still gets its paths translated.
func TestCompressedSessionIsTranslatedForOtherDevices(t *testing.T) {
	for name, tc := range map[string]struct{ home, cwd string }{
		"other user": {"/home/bob", "/home/bob/proj"},
		"windows":    {`C:\Users\bob`, `C:\Users\bob\proj`},
	} {
		t.Run(name, func(t *testing.T) {
			env := setupTestEnv(t)
			setHome(t, env, macHome)
			writeFile(t, env.claudeDir, testRollout, `{"cwd":"`+macHome+`/proj"}`+"\n")
			compress(t, env, testRollout)
			mustPush(t, env)
			if got := remotePlain(t, env, testRollout+".age"); got != `{"cwd":"${HOME}/proj"}`+"\n" {
				t.Fatalf("remote content = %q", got)
			}

			peer := newPeer(t, env)
			setHome(t, peer, tc.home)
			mustPull(t, peer)
			var line struct {
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal([]byte(readLocal(t, peer, testRollout)), &line); err != nil || line.Cwd != tc.cwd {
				t.Errorf("cwd = %q (%v), want %q", line.Cwd, err, tc.cwd)
			}
			if res := mustPush(t, peer); len(res.Uploaded) != 0 {
				t.Errorf("peer pushed what it just pulled: %v", res.Uploaded)
			}
		})
	}
}

func TestPullReplacesACompressedSession(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, testRollout, "one\n")
	mustPush(t, env)
	peer := newPeer(t, env)
	mustPull(t, peer)
	compress(t, peer, testRollout)

	writeFile(t, env.claudeDir, testRollout, "one\ntwo\n")
	mustPush(t, env)
	mustPull(t, peer)
	if got := readLocal(t, peer, testRollout); got != "one\ntwo\n" {
		t.Errorf("content = %q", got)
	}
	if onDisk(peer, testRollout+".zst") {
		t.Error("the outdated compressed file is still there")
	}
}

func TestCompressedSessionStillConflicts(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, testRollout, "one\n")
	mustPush(t, env)
	peer := newPeer(t, env)
	mustPull(t, peer)

	writeFile(t, env.claudeDir, testRollout, "one\nfrom env\n")
	mustPush(t, env)
	writeFile(t, peer.claudeDir, testRollout, "one\nfrom peer\n")
	compress(t, peer, testRollout)

	if res := mustPull(t, peer); len(res.Conflicts) != 1 {
		t.Fatalf("no conflict: %+v", res)
	}
	sidecars, _ := filepath.Glob(filepath.Join(peer.claudeDir, testRollout+".conflict.*"))
	if len(sidecars) != 1 || !onDisk(peer, testRollout+".zst") {
		t.Fatalf("sidecars %v, local kept: %v", sidecars, onDisk(peer, testRollout+".zst"))
	}
	res, err := peer.syncer.Push(context.Background())
	if err != nil || len(res.Uploaded) != 0 || len(res.Errors) != 1 {
		t.Errorf("push must wait for the resolution: %+v %v", res, err)
	}
}

func TestPullMovesACompressedSessionToTheTrash(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, testRollout, "one\n")
	writeFile(t, env.claudeDir, "AGENTS.md", "x")
	mustPush(t, env)
	peer := newPeer(t, env)
	mustPull(t, peer)
	compress(t, peer, testRollout)

	if err := os.Remove(filepath.Join(env.claudeDir, testRollout)); err != nil {
		t.Fatal(err)
	}
	env.syncer.SetAllowRemoteDeletes(true)
	mustPush(t, env)
	if res := mustPull(t, peer); len(res.Removed) != 1 {
		t.Fatalf("removed: %+v", res)
	}
	if onDisk(peer, testRollout+".zst") {
		t.Error("compressed file still in place")
	}
	if m, _ := filepath.Glob(filepath.Join(peer.stateDir, "trash", "*", testRollout+".zst")); len(m) != 1 {
		t.Errorf("trash holds %v", m)
	}
}

// The bucket and state 0.2.0 leaves behind: both names stored, both tracked.
func TestUpgradeFromSeparateCompressedUploads(t *testing.T) {
	env := setupTestEnv(t)
	setHome(t, env, macHome)
	content := `{"cwd":"` + macHome + `/proj"}` + "\n"
	writeFile(t, env.claudeDir, testRollout, content)
	mustPush(t, env)
	time.Sleep(5 * time.Millisecond)
	compress(t, env, testRollout)
	pushLikeV020(t, env, testRollout)

	// A device that has the compressed session too, last synced before that.
	twin := newPeer(t, env)
	setHome(t, twin, macHome)
	writeFile(t, twin.claudeDir, testRollout+".zst", zst(t, content))
	if res := mustPull(t, twin); len(res.Conflicts) != 0 {
		t.Errorf("twin: %+v", res)
	}
	if !onDisk(twin, testRollout+".zst") || onDisk(twin, testRollout) {
		t.Error("an identical compressed session was rewritten")
	}

	// A device with another home gets readable text, and must not claim it can
	// translate paths that are not its own.
	other := newPeer(t, env)
	setHome(t, other, "/home/bob")
	mustPull(t, other)
	if got := readLocal(t, other, testRollout); got != content {
		t.Errorf("other device got %q", got)
	}
	if res := mustPush(t, other); len(res.Uploaded) != 0 {
		t.Errorf("other device re-uploaded %v", res.Uploaded)
	}

	// The device the paths belong to uploads the session properly, once.
	res := mustPush(t, env)
	if len(res.Uploaded) != 1 || len(res.PendingDeletes) != 0 {
		t.Fatalf("upgrade push: %+v", res)
	}
	if got := remotePlain(t, env, testRollout+".age"); !strings.Contains(got, "${HOME}/proj") {
		t.Errorf("still untranslated: %q", got)
	}
	if res := mustPush(t, env); len(res.Uploaded) != 0 {
		t.Errorf("uploaded again: %v", res.Uploaded)
	}
	mustPull(t, other)
	if got := readLocal(t, other, testRollout); !strings.Contains(got, "/home/bob/proj") {
		t.Errorf("other device not repaired: %q", got)
	}

	// Leftovers go only on --force, into the recycle bin.
	if keys := liveKeys(t, env); len(keys) != 2 {
		t.Fatalf("live keys before --force: %v", keys)
	}
	env.syncer.SetAllowRemoteDeletes(true)
	res = mustPush(t, env)
	if len(res.Superseded) != 1 || len(res.Deleted) != 0 || res.TrashBatch == "" {
		t.Errorf("cleanup: %+v", res)
	}
	if keys := liveKeys(t, env); len(keys) != 1 || !keys[testRollout+".age"] {
		t.Errorf("live keys after --force: %v", keys)
	}
	if res := mustPull(t, other); len(res.Removed)+len(res.Downloaded) != 0 {
		t.Errorf("cleanup disturbed another device: %+v", res)
	}
}

// The re-keyed state must survive a push that finds nothing to do.
func TestMigratedStateIsSaved(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, testRollout, "no paths\n")
	compress(t, env, testRollout)
	pushLikeV020(t, env, testRollout)
	if res := mustPush(t, env); len(res.Uploaded) != 0 {
		t.Errorf("nothing to translate, yet uploaded %v", res.Uploaded)
	}
	state, err := LoadStateFromDir(env.stateDir)
	if err != nil || state.Files[testRollout] == nil || len(state.Files) != 1 {
		t.Errorf("saved state: %+v %v", state, err)
	}
}

// Changed since 0.2.0 synced it: that is a local edit, not a conflict.
func TestMigrationTreatsAContinuedSessionAsModified(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, testRollout, "one\n")
	compress(t, env, testRollout)
	pushLikeV020(t, env, testRollout)
	if err := os.Remove(filepath.Join(env.claudeDir, testRollout+".zst")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, env.claudeDir, testRollout, "one\ntwo\n")
	if res := mustPull(t, env); len(res.Conflicts)+len(res.Downloaded)+len(res.Removed) != 0 {
		t.Errorf("pull: %+v", res)
	}
	if res := mustPush(t, env); len(res.Uploaded) != 1 {
		t.Errorf("push: %+v", res)
	}
}

func TestForcedPushDeletesBothUploadsAndRestoreBringsBackTheNewer(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	writeFile(t, env.claudeDir, "AGENTS.md", "x")
	writeFile(t, env.claudeDir, testRollout, "old\n")
	mustPush(t, env)
	time.Sleep(5 * time.Millisecond)
	writeFile(t, env.claudeDir, testRollout, "newer\n")
	compress(t, env, testRollout)
	pushLikeV020(t, env, testRollout)
	if err := os.Remove(filepath.Join(env.claudeDir, testRollout+".zst")); err != nil {
		t.Fatal(err)
	}

	env.syncer.SetAllowRemoteDeletes(true)
	// A coarse clock (WebDAV reports whole seconds) stamps both copies alike.
	env.store.freezeTime = time.Now()
	res := mustPush(t, env)
	if len(res.Deleted) != 1 || res.Deleted[0] != testRollout {
		t.Fatalf("deleted: %+v", res)
	}
	if keys := liveKeys(t, env); len(keys) != 1 {
		t.Fatalf("live keys: %v", keys)
	}
	restored, _, err := env.syncer.RestoreRemoteTrash(ctx, res.TrashBatch)
	if err != nil || len(restored) != 1 {
		t.Fatalf("restored %v, %v", restored, err)
	}
	mustPull(t, env)
	if got := readLocal(t, env, testRollout); got != "newer\n" {
		t.Errorf("restored %q", got)
	}
	// Restoring over a live session is refused, whichever form is live.
	if restored, skipped, err := env.syncer.RestoreRemoteTrash(ctx, res.TrashBatch); err != nil || len(restored) != 0 || len(skipped) != 1 {
		t.Errorf("second restore: %v %v %v", restored, skipped, err)
	}
}

func TestDamagedCompressedSessionFailsAlone(t *testing.T) {
	env := setupTestEnv(t)
	writeFile(t, env.claudeDir, "AGENTS.md", "x")
	writeFile(t, env.claudeDir, testRollout+".zst", "not zstd at all")
	res, err := env.syncer.Push(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Uploaded) != 1 || len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), testRollout) {
		t.Errorf("result: %+v", res)
	}
}

func TestExcludeCoversBothForms(t *testing.T) {
	env := setupTestEnv(t)
	env.syncer.cfg.Exclude = []string{"sessions/**/*.jsonl"}
	writeFile(t, env.claudeDir, testRollout+".zst", zst(t, "secret\n"))
	writeFile(t, env.claudeDir, "archived_sessions/rollout-compress-locked-abc.tmp", "partial")
	writeFile(t, env.claudeDir, "sessions/2026/01/02/.rollout-materialize-abc", "partial")
	if res := mustPush(t, env); len(res.Uploaded) != 0 {
		t.Errorf("uploaded %v", res.Uploaded)
	}
}

// slowStorage measures how many recycle-bin copies overlap.
type slowStorage struct {
	*mockStorage
	running, peak atomic.Int32
}

func (s *slowStorage) Copy(ctx context.Context, src, dst string) error {
	n := s.running.Add(1)
	defer s.running.Add(-1)
	for p := s.peak.Load(); n > p && !s.peak.CompareAndSwap(p, n); p = s.peak.Load() {
	}
	time.Sleep(20 * time.Millisecond)
	return s.mockStorage.Copy(ctx, src, dst)
}

var _ storage.ObjectCopier = (*slowStorage)(nil)

func TestForcedDeletesRunInParallel(t *testing.T) {
	env := setupTestEnv(t)
	slow := &slowStorage{mockStorage: env.store}
	env.syncer.storage = slow
	const files = 40
	for i := 0; i < files; i++ {
		writeFile(t, env.claudeDir, filepath.Join("rules", string(rune('A'+i%26))+strings.Repeat("x", i/26)+".md"), "x")
	}
	mustPush(t, env)
	if err := os.RemoveAll(filepath.Join(env.claudeDir, "rules")); err != nil {
		t.Fatal(err)
	}
	env.syncer.SetAllowRemoteDeletes(true)
	res := mustPush(t, env)
	if len(res.Deleted) != files || len(liveKeys(t, env)) != 0 {
		t.Errorf("deleted %d", len(res.Deleted))
	}
	if batches, err := env.syncer.ListRemoteTrash(context.Background()); err != nil || len(batches) != 1 || batches[0].Files != files {
		t.Errorf("recycle bin: %+v %v", batches, err)
	}
	if peak := slow.peak.Load(); peak < 2 || peak > defaultWorkers {
		t.Errorf("%d copies overlapped", peak)
	}
}
