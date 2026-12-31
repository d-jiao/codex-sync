package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/d-jiao/codex-sync/internal/config"
)

type FileState struct {
	Path     string    `json:"path"`
	Hash     string    `json:"hash"`
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"mod_time"`
	Uploaded time.Time `json:"uploaded,omitempty"`
	// RemoteVersion is the provider's identifier for the exact remote revision
	// this entry describes (an S3/WebDAV ETag, a GCS generation). State written
	// before it existed simply leaves it empty, and comparisons fall back to
	// Uploaded.
	RemoteVersion string `json:"remote_version,omitempty"`
	// NeedsUpload asks the next push to send the file even though its content
	// is unchanged: the remote copy was stored without path translation.
	NeedsUpload bool `json:"needs_upload,omitempty"`
}

type SyncState struct {
	Files    map[string]*FileState `json:"files"`
	LastSync time.Time             `json:"last_sync"`
	DeviceID string                `json:"device_id"`
	LastPush time.Time             `json:"last_push,omitempty"`
	LastPull time.Time             `json:"last_pull,omitempty"`
	// ManifestDirty records that the remote manifest is behind this state,
	// because its upload failed. The next push retries it even when no file
	// changed, so mtimes do not drift on the other devices.
	ManifestDirty bool `json:"manifest_dirty,omitempty"`

	// savePath is the custom path to save state to (if set)
	savePath string     `json:"-"`
	migrated bool       `json:"-"` // entries were re-keyed since loading; worth saving
	mu       sync.Mutex `json:"-"`
}

func LoadState() (*SyncState, error) {
	return loadStateFromPath(config.StateFilePath())
}

// LoadStateFromDir loads state from a custom directory (for testing)
func LoadStateFromDir(dir string) (*SyncState, error) {
	statePath := filepath.Join(dir, config.StateFile)
	state, err := loadStateFromPath(statePath)
	if err != nil {
		return nil, err
	}
	state.savePath = statePath
	return state, nil
}

func loadStateFromPath(statePath string) (*SyncState, error) {
	data, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return NewState(), nil
		}
		return nil, fmt.Errorf("failed to read state: %w", err)
	}

	var state SyncState
	if err := json.Unmarshal(data, &state); err != nil {
		// state.json is a regenerable sync cache (hashes, timestamps), not user
		// config. A corrupt cache must never brick push/pull: back it up and start
		// fresh so the next sync simply re-scans, without touching real config.
		backup := fmt.Sprintf("%s.corrupt-%d", statePath, time.Now().Unix())
		if renameErr := os.Rename(statePath, backup); renameErr == nil {
			fmt.Fprintf(os.Stderr, "Warning: state file was corrupt (%v); backed up to %s and starting fresh\n", err, backup)
		} else {
			fmt.Fprintf(os.Stderr, "Warning: state file was corrupt (%v); starting fresh\n", err)
		}
		return NewState(), nil
	}

	if state.Files == nil {
		state.Files = make(map[string]*FileState)
	}

	return &state, nil
}

func NewState() *SyncState {
	hostname, _ := os.Hostname()
	return &SyncState{
		Files:    make(map[string]*FileState),
		DeviceID: hostname,
	}
}

func (s *SyncState) Save() error {
	statePath := s.savePath
	if statePath == "" {
		statePath = config.StateFilePath()
	}

	// Ensure directory exists
	dir := filepath.Dir(statePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create state directory: %w", err)
	}

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize state: %w", err)
	}

	// Write atomically: write to a temp file in the same directory, then rename.
	// A crash or concurrent run mid-write can never leave a half-written/corrupt
	// state.json this way (rename is atomic on the same filesystem).
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp state file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }() // no-op if rename succeeded

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write state: %w", err)
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set state permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to flush state: %w", err)
	}
	if err := replaceFile(tmpPath, statePath); err != nil {
		return fmt.Errorf("failed to write state: %w", err)
	}

	return nil
}

func (s *SyncState) UpdateFile(relativePath string, info os.FileInfo, hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var version string
	if prev, ok := s.Files[relativePath]; ok {
		version = prev.RemoteVersion
	}
	s.Files[relativePath] = &FileState{
		Path:          relativePath,
		Hash:          hash,
		Size:          info.Size(),
		ModTime:       info.ModTime(),
		RemoteVersion: version,
	}
}

func (s *SyncState) MarkUploaded(relativePath string) {
	s.MarkUploadedAt(relativePath, time.Now())
}

// MarkUploadedAt records when the remote copy of relativePath was last known to
// match the local one. Pull treats a remote object as changed only when its
// LastModified is after this stamp, so callers pass the remote's own timestamp
// when it is later than the local clock.
func (s *SyncState) MarkUploadedAt(relativePath string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.Files[relativePath]; ok {
		f.Uploaded = at
	}
}

// MarkRemote records which remote revision the local copy of relativePath now
// matches. modified is the remote object's own timestamp, used when the
// provider reports no usable version; version is that provider identifier.
func (s *SyncState) MarkRemote(relativePath string, modified time.Time, version string) {
	if modified.IsZero() {
		modified = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.Files[relativePath]; ok {
		f.Uploaded = modified
		f.RemoteVersion = version
	}
}

// MarkNeedsUpload makes the next push send relativePath regardless of its hash.
// Recording a sync (UpdateFile) clears it.
func (s *SyncState) MarkNeedsUpload(relativePath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.Files[relativePath]; ok {
		f.NeedsUpload = true
	}
}

func (s *SyncState) GetFile(relativePath string) *FileState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Files[relativePath]
}

func (s *SyncState) RemoveFile(relativePath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Files, relativePath)
}

// IsEmpty returns true if no files have been synced yet (first sync)
func (s *SyncState) IsEmpty() bool {
	return len(s.Files) == 0 && s.LastSync.IsZero()
}

func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// isWithin reports whether target is root itself or lives underneath it.
// Both are cleaned first so ".." segments cannot slip through.
func isWithin(root, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, "../"))
}

func GetLocalFiles(claudeDir string, syncPaths []string, excludeFn ...func(string) bool) (map[string]os.FileInfo, error) {
	files := make(map[string]os.FileInfo)

	// Use the first exclude function if provided
	var isExcluded func(string) bool
	if len(excludeFn) > 0 && excludeFn[0] != nil {
		isExcluded = excludeFn[0]
	}

	for _, syncPath := range syncPaths {
		fullPath := filepath.Join(claudeDir, syncPath)

		// Sync paths are user-configurable via sync_paths, so a traversing
		// entry could otherwise walk outside the sync root and turn files like
		// ~/.ssh/id_rsa into remote objects. Skip anything that escapes.
		if !isWithin(claudeDir, fullPath) {
			continue
		}

		info, err := os.Stat(fullPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("failed to stat %s: %w", syncPath, err)
		}

		if info.IsDir() {
			err := filepath.Walk(fullPath, func(path string, fi os.FileInfo, err error) error {
				if err != nil {
					return err
				}

				relPath, _ := filepath.Rel(claudeDir, path)
				// Normalize to forward slashes for consistent matching
				relPath = filepath.ToSlash(relPath)

				// Skip excluded directories entirely
				if fi.IsDir() {
					if isExcluded != nil && isExcluded(relPath) {
						return filepath.SkipDir
					}
					return nil
				}
				// Skip symlinks
				if fi.Mode()&os.ModeSymlink != 0 || isDirectoryJunction(path, fi) {
					return nil
				}
				// Skip excluded files
				if isExcluded != nil && isExcluded(relPath) {
					return nil
				}

				files[relPath] = fi
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("failed to walk %s: %w", syncPath, err)
			}
		} else {
			// Skip symlinks
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			// Skip excluded files
			relPath := filepath.ToSlash(syncPath)
			if isExcluded != nil && isExcluded(relPath) {
				continue
			}
			files[relPath] = info
		}
	}

	return files, nil
}

// isDirectoryJunction reports a Windows junction, the link type Windows users
// create without administrator rights. Go does not flag it as a symlink, but it
// has to be skipped like one: it cannot be read as a file.
func isDirectoryJunction(path string, fi os.FileInfo) bool {
	if fi.Mode()&os.ModeIrregular == 0 {
		return false
	}
	target, err := os.Stat(path)
	return err != nil || target.IsDir()
}

type FileChange struct {
	Path      string
	Action    string // "add", "modify", "delete"
	LocalHash string
	LocalSize int64
	LocalTime time.Time
}

func (s *SyncState) DetectChanges(claudeDir string, syncPaths []string, excludeFn ...func(string) bool) ([]FileChange, error) {
	var changes []FileChange

	localFiles, err := GetLocalFiles(claudeDir, syncPaths, excludeFn...)
	if err != nil {
		return nil, err
	}
	var isExcluded func(string) bool
	if len(excludeFn) > 0 {
		isExcluded = excludeFn[0]
	}
	localFiles = logicalFiles(localFiles, isExcluded)

	// Hash in parallel: compressed sessions unpack to several gigabytes.
	paths := make([]string, 0, len(localFiles))
	for relPath := range localFiles {
		paths = append(paths, relPath)
	}
	hashes := make([]string, len(paths))
	hashErrs := make([]error, len(paths))
	forEach(paths, func(n int, relPath string) {
		hashes[n-1], hashErrs[n-1] = HashContent(claudeDir, relPath)
	})

	// Check for new or modified files
	for i, relPath := range paths {
		info, hash, err := localFiles[relPath], hashes[i], hashErrs[i]
		if errors.Is(err, errUnreadableRollout) {
			hash, err = "", nil // reported as changed; its own upload then fails
		}
		if err != nil {
			return nil, fmt.Errorf("failed to hash %s: %w", relPath, err)
		}

		existing := s.GetFile(relPath)
		if existing == nil {
			changes = append(changes, FileChange{
				Path:      relPath,
				Action:    "add",
				LocalHash: hash,
				LocalSize: info.Size(),
				LocalTime: info.ModTime(),
			})
		} else if existing.Hash != hash || hash == "" || existing.NeedsUpload {
			changes = append(changes, FileChange{
				Path:      relPath,
				Action:    "modify",
				LocalHash: hash,
				LocalSize: info.Size(),
				LocalTime: info.ModTime(),
			})
		}
	}

	// Check for deleted files - snapshot keys under lock to avoid race condition
	s.mu.Lock()
	knownPaths := make([]string, 0, len(s.Files))
	for relPath := range s.Files {
		knownPaths = append(knownPaths, relPath)
	}
	s.mu.Unlock()

	for _, relPath := range knownPaths {
		if _, exists := localFiles[relPath]; !exists {
			changes = append(changes, FileChange{
				Path:   relPath,
				Action: "delete",
			})
		}
	}

	return changes, nil
}
