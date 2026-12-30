package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d-jiao/codex-sync/internal/config"
	"github.com/d-jiao/codex-sync/internal/crypto"
	"github.com/d-jiao/codex-sync/internal/storage"
)

// mockStorage implements storage.Storage in-memory for testing.
type mockStorage struct {
	mu      sync.Mutex
	objects map[string]mockObject
	// clockSkew is added to every object's LastModified, simulating a storage
	// service whose timestamps land slightly after the client's clock (R2 does
	// this by a few milliseconds).
	clockSkew time.Duration
	// freezeTime, when set, is reported as every object's LastModified,
	// simulating a provider with a coarse or stuck clock so tests can prove
	// that version identity alone detects a remote change.
	freezeTime time.Time
	// nextVersion feeds the per-object revision counter that stands in for an
	// S3 ETag or a GCS generation.
	nextVersion int
	// onUpload runs inside Upload, before the object is stored, so tests can
	// simulate a process writing to the local file mid-upload.
	onUpload func(key string)
	// onDelete runs inside DeleteIfUnchanged, before the precondition is
	// evaluated, so tests can simulate another device replacing the object.
	onDelete func(key string)
	// afterList runs once List has released the lock, so tests can simulate
	// the remote moving on between a listing and the requests based on it.
	afterList func()
	// ignorePreconditions makes DeleteIfUnchanged delete whatever the expected
	// revision says, standing in for the S3-compatible servers that accept
	// If-Match on a DELETE and then disregard it.
	ignorePreconditions bool
	// omitVersions blanks every reported revision, standing in for a WebDAV
	// server that returns no ETag.
	omitVersions bool
	// copyErr, when set, makes Copy fail, standing in for a bucket that
	// refuses the server-side copy.
	copyErr error
	// downloadErr, when set for a key, makes Download fail.
	downloadErr map[string]error
	// uploadErr, when set for a key, makes Upload fail.
	uploadErr map[string]error
}

type mockObject struct {
	data         []byte
	lastModified time.Time
	version      string
}

func newMockStorage() *mockStorage {
	return &mockStorage{objects: make(map[string]mockObject)}
}

// modTime reports the timestamp the mock stamps on a newly written object.
func (m *mockStorage) modTime() time.Time {
	if !m.freezeTime.IsZero() {
		return m.freezeTime
	}
	return time.Now().Add(m.clockSkew)
}

func (m *mockStorage) Upload(_ context.Context, key string, data []byte) error {
	if hook := m.onUpload; hook != nil {
		hook(key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.uploadErr[key]; err != nil {
		return err
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.nextVersion++
	m.objects[key] = mockObject{
		data:         cp,
		lastModified: m.modTime(),
		version:      fmt.Sprintf("v%d", m.nextVersion),
	}
	return nil
}

func (m *mockStorage) Download(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.downloadErr[key]; err != nil {
		return nil, err
	}
	obj, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("object not found: %s", key)
	}
	cp := make([]byte, len(obj.data))
	copy(cp, obj.data)
	return cp, nil
}

func (m *mockStorage) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

func (m *mockStorage) DeleteBatch(_ context.Context, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.objects, k)
	}
	return nil
}

func (m *mockStorage) List(_ context.Context, prefix string) ([]storage.ObjectInfo, error) {
	m.mu.Lock()
	var result []storage.ObjectInfo
	for key, obj := range m.objects {
		if strings.HasPrefix(key, prefix) {
			info := storage.ObjectInfo{
				Key:          key,
				Size:         int64(len(obj.data)),
				LastModified: obj.lastModified,
				ETag:         obj.version,
				Version:      obj.version,
			}
			if m.omitVersions {
				info.ETag, info.Version = "", ""
			}
			result = append(result, info)
		}
	}
	hook := m.afterList
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
	return result, nil
}

func (m *mockStorage) Head(_ context.Context, key string) (*storage.ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("object not found: %s", key)
	}
	info := &storage.ObjectInfo{
		Key:          key,
		Size:         int64(len(obj.data)),
		LastModified: obj.lastModified,
		ETag:         obj.version,
		Version:      obj.version,
	}
	if m.omitVersions {
		info.ETag, info.Version = "", ""
	}
	return info, nil
}

// DeleteIfUnchanged implements storage.ConditionalDeleter so deletion tests
// exercise the same path the real adapters take.
func (m *mockStorage) DeleteIfUnchanged(_ context.Context, key, expectedVersion string) error {
	if hook := m.onDelete; hook != nil {
		hook(key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[key]
	if !ok {
		return nil
	}
	if !m.ignorePreconditions && (expectedVersion == "" || obj.version != expectedVersion) {
		return fmt.Errorf("%w: %s", storage.ErrPreconditionFailed, key)
	}
	delete(m.objects, key)
	return nil
}

// Copy implements storage.ObjectCopier, duplicating the stored bytes the way
// a server-side copy does.
func (m *mockStorage) Copy(_ context.Context, srcKey, dstKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.copyErr != nil {
		return m.copyErr
	}
	obj, ok := m.objects[srcKey]
	if !ok {
		return fmt.Errorf("object not found: %s", srcKey)
	}
	cp := make([]byte, len(obj.data))
	copy(cp, obj.data)
	m.nextVersion++
	m.objects[dstKey] = mockObject{
		data:         cp,
		lastModified: m.modTime(),
		version:      fmt.Sprintf("v%d", m.nextVersion),
	}
	return nil
}

// setVersion replaces an object's revision without changing its bytes or
// timestamp, standing in for another device overwriting it.
func (m *mockStorage) setVersion(key, version string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, ok := m.objects[key]
	if !ok {
		return
	}
	obj.version = version
	m.objects[key] = obj
}

func (m *mockStorage) BucketExists(_ context.Context) (bool, error) {
	return true, nil
}

// ListUserObjects returns objects excluding metadata (_metadata/), external
// (_external/) files and recycle-bin copies (_trash/).
// Use this in tests to count only actual synced user files.
func (m *mockStorage) ListUserObjects(ctx context.Context) ([]storage.ObjectInfo, error) {
	objs, err := m.List(ctx, "")
	if err != nil {
		return nil, err
	}
	var result []storage.ObjectInfo
	for _, obj := range objs {
		if strings.HasPrefix(obj.Key, "_metadata/") || strings.HasPrefix(obj.Key, "_external/") ||
			strings.HasPrefix(obj.Key, TrashPrefix) {
			continue
		}
		result = append(result, obj)
	}
	return result, nil
}

// helper to create a test syncer with mock storage and temp dirs
type testEnv struct {
	syncer    *Syncer
	store     *mockStorage
	claudeDir string
	stateDir  string
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	tmpDir := t.TempDir()
	claudeDir := filepath.Join(tmpDir, ".codex")
	stateDir := filepath.Join(tmpDir, ".codex-sync")

	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatalf("Failed to create base dir: %v", err)
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatalf("Failed to create state dir: %v", err)
	}

	// Generate encryption key
	keyPath := filepath.Join(stateDir, "age-key.txt")
	if err := crypto.GenerateKeyFromPassphrase(keyPath, "test-passphrase"); err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}
	enc, err := crypto.NewEncryptor(keyPath)
	if err != nil {
		t.Fatalf("Failed to create encryptor: %v", err)
	}

	state, err := LoadStateFromDir(stateDir)
	if err != nil {
		t.Fatalf("Failed to load state: %v", err)
	}

	store := newMockStorage()
	syncer := &Syncer{
		storage:   store,
		encryptor: enc,
		state:     state,
		claudeDir: claudeDir,
		quiet:     true,
		cfg:       &config.Config{},
		trashDir:  filepath.Join(stateDir, "trash"),
	}

	return &testEnv{
		syncer:    syncer,
		store:     store,
		claudeDir: claudeDir,
		stateDir:  stateDir,
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("Failed to create dir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("Failed to write %s: %v", name, err)
	}
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("Failed to read %s: %v", name, err)
	}
	return string(data)
}

func TestPushUploadsNewFiles(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	writeFile(t, env.claudeDir, "AGENTS.md", "# My Settings")
	writeFile(t, env.claudeDir, "config.toml", `{"theme":"dark"}`)

	result, err := env.syncer.Push(ctx)
	if err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	if len(result.Uploaded) != 2 {
		t.Errorf("Expected 2 uploads, got %d: %v", len(result.Uploaded), result.Uploaded)
	}
	if len(result.Errors) > 0 {
		t.Errorf("Unexpected errors: %v", result.Errors)
	}

	// Verify files exist in mock storage with .age suffix (excluding metadata)
	objs, _ := env.store.ListUserObjects(ctx)
	if len(objs) != 2 {
		t.Errorf("Expected 2 objects in storage, got %d", len(objs))
	}
	for _, obj := range objs {
		if !strings.HasSuffix(obj.Key, ".age") {
			t.Errorf("Expected .age suffix on key %s", obj.Key)
		}
	}
}

func TestPushUploadsModifiedFiles(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	writeFile(t, env.claudeDir, "AGENTS.md", "# V1")

	// Initial push
	result, err := env.syncer.Push(ctx)
	if err != nil {
		t.Fatalf("Initial push failed: %v", err)
	}
	if len(result.Uploaded) != 1 {
		t.Fatalf("Expected 1 upload, got %d", len(result.Uploaded))
	}

	// Modify the file
	writeFile(t, env.claudeDir, "AGENTS.md", "# V2 - modified")

	// Second push
	result, err = env.syncer.Push(ctx)
	if err != nil {
		t.Fatalf("Second push failed: %v", err)
	}
	if len(result.Uploaded) != 1 {
		t.Errorf("Expected 1 modified upload, got %d", len(result.Uploaded))
	}
}

func TestPushDeletesRemovedFiles(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	env.syncer.SetAllowRemoteDeletes(true) // push --force

	writeFile(t, env.claudeDir, "AGENTS.md", "# Settings")

	// Push
	if _, err := env.syncer.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	// Delete local file
	_ = os.Remove(filepath.Join(env.claudeDir, "AGENTS.md"))

	// Push again
	result, err := env.syncer.Push(ctx)
	if err != nil {
		t.Fatalf("Delete push failed: %v", err)
	}
	if len(result.Deleted) != 1 {
		t.Errorf("Expected 1 delete, got %d", len(result.Deleted))
	}

	// Verify removed from storage (excluding metadata)
	objs, _ := env.store.ListUserObjects(ctx)
	if len(objs) != 0 {
		t.Errorf("Expected 0 objects in storage after delete, got %d", len(objs))
	}
	if env.syncer.state.GetFile("AGENTS.md") != nil {
		t.Error("state entry should be dropped after a successful delete")
	}
}

func TestPullDownloadsNewRemoteFiles(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	// Simulate remote files by encrypting and uploading directly to mock storage
	content := []byte("# Remote Settings")
	encrypted, err := env.syncer.encryptor.Encrypt(content)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if err := env.store.Upload(ctx, "AGENTS.md.age", encrypted); err != nil {
		t.Fatalf("Upload to mock failed: %v", err)
	}

	// Pull
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(result.Downloaded) != 1 {
		t.Errorf("Expected 1 download, got %d: %v", len(result.Downloaded), result.Downloaded)
	}

	// Verify local file
	got := readFile(t, env.claudeDir, "AGENTS.md")
	if got != "# Remote Settings" {
		t.Errorf("Expected '# Remote Settings', got %q", got)
	}
}

func TestPullSkipsUnchangedFiles(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	writeFile(t, env.claudeDir, "AGENTS.md", "# Synced")

	// Push to establish state
	if _, err := env.syncer.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	// Pull — nothing should be downloaded since remote hasn't changed beyond our push
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(result.Downloaded) != 0 {
		t.Errorf("Expected 0 downloads (unchanged), got %d: %v", len(result.Downloaded), result.Downloaded)
	}
}

func TestPullDetectsConflicts(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	const relPath = "sessions/2026/01/01/rollout-conflict.jsonl"
	writeFile(t, env.claudeDir, relPath, `{"event":"local-v1"}`)

	// Push to establish baseline
	if _, err := env.syncer.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	// Modify local file (simulating local changes)
	writeFile(t, env.claudeDir, relPath, `{"event":"local-v2"}`)

	// Modify remote file (simulating another device pushing)
	remoteContent := []byte(`{"event":"remote-v2"}`)
	encrypted, err := env.syncer.encryptor.Encrypt(remoteContent)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	// Small delay to ensure remote timestamp is after the state's Uploaded time
	time.Sleep(10 * time.Millisecond)
	if err := env.store.Upload(ctx, env.syncer.remoteKey(relPath), encrypted); err != nil {
		t.Fatalf("Upload to mock failed: %v", err)
	}

	// Pull — should detect conflict
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(result.Conflicts) != 1 {
		t.Errorf("Expected 1 conflict, got %d: %v", len(result.Conflicts), result.Conflicts)
	}

	// Local file should be preserved
	got := readFile(t, env.claudeDir, relPath)
	if got != `{"event":"local-v2"}` {
		t.Errorf("Local file should be preserved, got %q", got)
	}

	// A .conflict file should exist alongside the rollout
	dir := filepath.Join(env.claudeDir, filepath.Dir(relPath))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	conflictFound := false
	prefix := filepath.Base(relPath) + ".conflict."
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			conflictFound = true
			// Verify conflict file contains remote content
			data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if string(data) != `{"event":"remote-v2"}` {
				t.Errorf("Conflict file should contain remote content, got %q", string(data))
			}
		}
	}
	if !conflictFound {
		t.Error("Expected a .conflict file to be created")
	}
}

func TestNoConflictWhenOnlyRemoteChanged(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	writeFile(t, env.claudeDir, "AGENTS.md", "# V1")

	// Push to establish baseline
	if _, err := env.syncer.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	// Remote changes (another device pushes a new version)
	remoteContent := []byte("# V2 from other device")
	encrypted, err := env.syncer.encryptor.Encrypt(remoteContent)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := env.store.Upload(ctx, "AGENTS.md.age", encrypted); err != nil {
		t.Fatalf("Upload to mock failed: %v", err)
	}

	// Local file NOT modified (hash matches state)
	// Pull — should download without conflict
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(result.Conflicts) != 0 {
		t.Errorf("Expected 0 conflicts, got %d", len(result.Conflicts))
	}
	if len(result.Downloaded) != 1 {
		t.Errorf("Expected 1 download, got %d", len(result.Downloaded))
	}

	got := readFile(t, env.claudeDir, "AGENTS.md")
	if got != "# V2 from other device" {
		t.Errorf("Expected remote content, got %q", got)
	}
}

func TestPushThenPullRoundTrip(t *testing.T) {
	// Device A pushes, Device B (fresh) pulls — content should match
	tmpDir := t.TempDir()
	stateDir := filepath.Join(tmpDir, "shared-state")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatalf("Failed to create state dir: %v", err)
	}

	// Shared encryption key
	keyPath := filepath.Join(stateDir, "age-key.txt")
	if err := crypto.GenerateKeyFromPassphrase(keyPath, "round-trip-test"); err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}
	enc, err := crypto.NewEncryptor(keyPath)
	if err != nil {
		t.Fatalf("Failed to create encryptor: %v", err)
	}

	sharedStore := newMockStorage()

	// Device A setup
	deviceADir := filepath.Join(tmpDir, "deviceA", ".codex")
	deviceAStateDir := filepath.Join(tmpDir, "deviceA", ".codex-sync")
	if err := os.MkdirAll(deviceADir, 0755); err != nil {
		t.Fatalf("Failed to create deviceA base dir: %v", err)
	}
	if err := os.MkdirAll(deviceAStateDir, 0700); err != nil {
		t.Fatalf("Failed to create deviceA state dir: %v", err)
	}

	stateA, _ := LoadStateFromDir(deviceAStateDir)
	syncerA := &Syncer{
		storage:   sharedStore,
		encryptor: enc,
		state:     stateA,
		claudeDir: deviceADir,
		quiet:     true,
		cfg:       &config.Config{},
		trashDir:  filepath.Join(deviceAStateDir, "trash"),
	}

	// Device A creates files and pushes
	writeFile(t, deviceADir, "AGENTS.md", "# Shared config")
	writeFile(t, deviceADir, "config.toml", `{"theme":"dark","fontSize":14}`)
	writeFile(t, deviceADir, "skills/helper.json", `{"name":"helper","model":"opus"}`)

	ctx := context.Background()
	resultA, err := syncerA.Push(ctx)
	if err != nil {
		t.Fatalf("Device A push failed: %v", err)
	}
	if len(resultA.Uploaded) != 3 {
		t.Fatalf("Device A expected 3 uploads, got %d", len(resultA.Uploaded))
	}

	// Device B setup (fresh, no local files)
	deviceBDir := filepath.Join(tmpDir, "deviceB", ".codex")
	deviceBStateDir := filepath.Join(tmpDir, "deviceB", ".codex-sync")
	if err := os.MkdirAll(deviceBDir, 0755); err != nil {
		t.Fatalf("Failed to create deviceB base dir: %v", err)
	}
	if err := os.MkdirAll(deviceBStateDir, 0700); err != nil {
		t.Fatalf("Failed to create deviceB state dir: %v", err)
	}

	stateB, _ := LoadStateFromDir(deviceBStateDir)
	syncerB := &Syncer{
		storage:   sharedStore,
		encryptor: enc,
		state:     stateB,
		claudeDir: deviceBDir,
		quiet:     true,
		cfg:       &config.Config{},
		trashDir:  filepath.Join(deviceBStateDir, "trash"),
	}

	// Device B pulls
	resultB, err := syncerB.Pull(ctx)
	if err != nil {
		t.Fatalf("Device B pull failed: %v", err)
	}
	if len(resultB.Downloaded) != 3 {
		t.Errorf("Device B expected 3 downloads, got %d: %v", len(resultB.Downloaded), resultB.Downloaded)
	}

	// Verify content matches
	if got := readFile(t, deviceBDir, "AGENTS.md"); got != "# Shared config" {
		t.Errorf("AGENTS.md mismatch: %q", got)
	}
	if got := readFile(t, deviceBDir, "config.toml"); got != `{"theme":"dark","fontSize":14}` {
		t.Errorf("config.toml mismatch: %q", got)
	}
	if got := readFile(t, deviceBDir, "skills/helper.json"); got != `{"name":"helper","model":"opus"}` {
		t.Errorf("skills/helper.json mismatch: %q", got)
	}
}

func TestConflictCreatesConflictFile(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	const relPath = "sessions/2026/01/01/rollout-conflict.jsonl"

	// Push initial version of the rollout
	writeFile(t, env.claudeDir, relPath, "line1\n")
	if _, err := env.syncer.Push(ctx); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	// Local appends
	writeFile(t, env.claudeDir, relPath, "line1\nline2-local\n")

	// Remote also changed
	remoteData := []byte("line1\nline2-remote\n")
	encrypted, _ := env.syncer.encryptor.Encrypt(remoteData)
	time.Sleep(10 * time.Millisecond)
	if err := env.store.Upload(ctx, env.syncer.remoteKey(relPath), encrypted); err != nil {
		t.Fatalf("Upload to mock failed: %v", err)
	}

	// Pull
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	// Should have conflict
	if len(result.Conflicts) != 1 {
		t.Fatalf("Expected 1 conflict, got %d", len(result.Conflicts))
	}
	if result.Conflicts[0] != relPath {
		t.Errorf("Expected conflict on %s, got %s", relPath, result.Conflicts[0])
	}

	// Local preserved
	local := readFile(t, env.claudeDir, relPath)
	if local != "line1\nline2-local\n" {
		t.Errorf("Local should be preserved, got %q", local)
	}

	// Conflict file has remote content, alongside the rollout
	dir := filepath.Join(env.claudeDir, filepath.Dir(relPath))
	entries, _ := os.ReadDir(dir)
	found := false
	prefix := filepath.Base(relPath) + ".conflict."
	for _, e := range entries {
		if strings.Contains(e.Name(), prefix) {
			found = true
			data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if string(data) != "line1\nline2-remote\n" {
				t.Errorf("Conflict file content mismatch: %q", string(data))
			}
		}
	}
	if !found {
		t.Error("No .conflict file created")
	}
}

func TestPushNoChangesIsNoop(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	// Push with no files — should be a no-op
	result, err := env.syncer.Push(ctx)
	if err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if len(result.Uploaded) != 0 {
		t.Errorf("Expected 0 uploads, got %d", len(result.Uploaded))
	}
	if len(result.Deleted) != 0 {
		t.Errorf("Expected 0 deletes, got %d", len(result.Deleted))
	}
}

func TestPullEmptyRemoteIsNoop(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	// Pull with nothing in remote
	result, err := env.syncer.Pull(ctx)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(result.Downloaded) != 0 {
		t.Errorf("Expected 0 downloads, got %d", len(result.Downloaded))
	}
}

// TestPullSetsRestrictivePermissions verifies that files created by a pull are
// 0600 and directories created by a pull are 0700. ~/.codex can contain API
// keys, prompts, and personal context, so it must not be world-readable.
//
// Uses a nested remote path (skills/helper.json) so the pull actually has to
// create the parent directory — os.MkdirAll does not modify the mode of
// pre-existing directories, and env.claudeDir was created at 0755 by setup.
func TestPullSetsRestrictivePermissions(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	content := []byte(`{"name":"helper","model":"opus"}`)
	encrypted, err := env.syncer.encryptor.Encrypt(content)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if err := env.store.Upload(ctx, "skills/helper.json.age", encrypted); err != nil {
		t.Fatalf("Upload to mock failed: %v", err)
	}

	if _, err := env.syncer.Pull(ctx); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	// File created by pull must be user-only readable/writable.
	filePath := filepath.Join(env.claudeDir, "skills/helper.json")
	fi, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("Stat file failed: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0600 && runtime.GOOS != "windows" {
		t.Errorf("Expected file mode 0600, got %o", got)
	}

	// Directory created by pull must be user-only.
	dirPath := filepath.Join(env.claudeDir, "skills")
	di, err := os.Stat(dirPath)
	if err != nil {
		t.Fatalf("Stat dir failed: %v", err)
	}
	if got := di.Mode().Perm(); got != 0700 && runtime.GOOS != "windows" {
		t.Errorf("Expected dir mode 0700, got %o", got)
	}
}
