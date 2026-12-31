package sync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Codex compresses a rollout that has been idle for a week: `rollout-X.jsonl`
// becomes `rollout-X.jsonl.zst`, and turns back into plain text when the thread
// is continued. Both names are one session. codex-sync therefore knows it only
// by its plain name: state entries, remote keys and content hashes all describe
// the decompressed text, so a compression pass is not a change at all, and the
// text is available for path translation. Only code that touches the disk deals
// with the physical name.

const compressedSuffix = ".zst"

// errUnreadableRollout marks a compressed rollout that does not decompress.
// One damaged file must fail on its own, not stop the whole scan.
var errUnreadableRollout = errors.New("damaged compressed session")

// isRollout reports whether relPath is the plain name of a session rollout.
func isRollout(relPath string) bool {
	if !strings.HasPrefix(relPath, "sessions/") && !strings.HasPrefix(relPath, "archived_sessions/") {
		return false
	}
	base := path.Base(relPath)
	return strings.HasPrefix(base, "rollout-") && strings.HasSuffix(base, ".jsonl")
}

// isCompressedRollout reports whether relPath is the compressed name of one.
func isCompressedRollout(relPath string) bool {
	plain, ok := strings.CutSuffix(relPath, compressedSuffix)
	return ok && isRollout(plain)
}

// LogicalPath returns the name codex-sync tracks relPath under: the plain name
// for a compressed rollout, relPath itself for everything else.
func LogicalPath(relPath string) string {
	if isCompressedRollout(relPath) {
		return strings.TrimSuffix(relPath, compressedSuffix)
	}
	return relPath
}

// PhysicalPath returns the relative path relPath has on disk right now. It
// differs only for a rollout that exists solely in compressed form; when both
// forms exist the plain one counts, which is the rule Codex itself follows.
func PhysicalPath(root, relPath string) string {
	if !isRollout(relPath) || fileExists(root, relPath) || !fileExists(root, relPath+compressedSuffix) {
		return relPath
	}
	return relPath + compressedSuffix
}

func fileExists(root, relPath string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(relPath)))
	return err == nil
}

// logicalFiles re-keys a scan by logical path. The plain form wins over a
// compressed sibling, and an exclude pattern naming the plain form covers both.
func logicalFiles(files map[string]os.FileInfo, isExcluded func(string) bool) map[string]os.FileInfo {
	out := make(map[string]os.FileInfo, len(files))
	for relPath, info := range files {
		logical := LogicalPath(relPath)
		if logical != relPath {
			if _, plain := files[logical]; plain || (isExcluded != nil && isExcluded(logical)) {
				continue
			}
		}
		out[logical] = info
	}
	return out
}

// rolloutReader decompresses a rollout. The decoder is not embedded: its
// WriteTo would let io.Copy bypass Read, and with it the error marking.
type rolloutReader struct {
	dec  *zstd.Decoder
	file *os.File
}

func (r *rolloutReader) Read(p []byte) (int, error) {
	n, err := r.dec.Read(p)
	if err != nil && err != io.EOF {
		err = fmt.Errorf("%w: %w", errUnreadableRollout, err)
	}
	return n, err
}

func (r *rolloutReader) Close() error {
	r.dec.Close()
	return r.file.Close()
}

// openContent opens the logical content of relPath, decompressing a compressed
// rollout. Codex can switch between the two forms at any moment, always
// publishing the new one before removing the old, so a file that vanished
// between the lookup and the open is looked up again.
func openContent(root, relPath string) (io.ReadCloser, error) {
	for attempt := 0; ; attempt++ {
		physical := PhysicalPath(root, relPath)
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(physical)))
		if err != nil {
			if os.IsNotExist(err) && isRollout(relPath) && attempt < 3 {
				continue
			}
			return nil, err
		}
		// A conflict sidecar has the same format as the file it belongs to.
		if !isCompressedRollout(stripConflictSuffix(physical)) {
			return f, nil
		}
		dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %w", errUnreadableRollout, err)
		}
		return &rolloutReader{dec: dec, file: f}, nil
	}
}

// HashContent returns the SHA-256 of the logical content of relPath.
func HashContent(root, relPath string) (string, error) {
	r, err := openContent(root, relPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReadContent returns the logical content of relPath.
func ReadContent(root, relPath string) ([]byte, error) {
	r, err := openContent(root, relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	if _, compressed := r.(*rolloutReader); !compressed {
		return io.ReadAll(r)
	}
	return readLimited(r)
}

// RemoveOtherForm deletes the sibling representation of the rollout stored at
// relPath, so the content just written there is the only copy of the session.
func RemoveOtherForm(root, relPath string) error {
	var other string
	switch {
	case isRollout(relPath):
		other = relPath + compressedSuffix
	case isCompressedRollout(relPath):
		other = LogicalPath(relPath)
	default:
		return nil
	}
	err := os.Remove(filepath.Join(root, filepath.FromSlash(other)))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// readLimited reads r, refusing content past maxDecompressedSize.
func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxDecompressedSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxDecompressedSize {
		return nil, fmt.Errorf("decompressed data exceeds %d bytes limit", maxDecompressedSize)
	}
	return data, nil
}

func decompressRollout(data []byte) ([]byte, error) {
	dec, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnreadableRollout, err)
	}
	defer dec.Close()
	plain, err := readLimited(dec)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress session: %w", err)
	}
	return plain, nil
}

// isLegacyRolloutKey reports whether a remote key holds a compressed rollout.
// Releases up to 0.2.0 uploaded those as they were, with untranslated paths.
func isLegacyRolloutKey(key string) bool {
	return isCompressedRollout(strings.TrimSuffix(key, ".age"))
}

// migrateCompressedState re-keys entries that releases up to 0.2.0 recorded
// under a compressed name. Such an entry hashes the compressed bytes; when they
// are still on disk its content hash can be computed, so the session stays
// "in sync". Otherwise the hash is left empty, which reads as modified here.
//
// NeedsUpload is set when this device's paths are in the content, because the
// remote copy was stored without translating them.
func (s *Syncer) migrateCompressedState() {
	s.state.mu.Lock()
	var legacy []*FileState
	for relPath, entry := range s.state.Files {
		if isCompressedRollout(relPath) {
			delete(s.state.Files, relPath)
			legacy = append(legacy, &FileState{Path: relPath, Hash: entry.Hash, Size: entry.Size,
				ModTime: entry.ModTime, Uploaded: entry.Uploaded, RemoteVersion: entry.RemoteVersion})
		}
	}
	s.state.mu.Unlock()
	if len(legacy) == 0 {
		return
	}
	s.state.migrated = true

	forEach(legacy, func(_ int, entry *FileState) {
		compressed := entry.Path
		rawHash := entry.Hash
		entry.Path, entry.Hash = LogicalPath(compressed), ""
		if PhysicalPath(s.claudeDir, entry.Path) == compressed {
			raw, err := HashFile(filepath.Join(s.claudeDir, filepath.FromSlash(compressed)))
			if err == nil && raw == rawHash {
				if data, err := ReadContent(s.claudeDir, entry.Path); err == nil {
					entry.Hash = hashBytes(data)
					entry.NeedsUpload = s.hasLocalPaths(entry.Path, data)
				}
			}
		}
		s.state.mu.Lock()
		defer s.state.mu.Unlock()
		// The plain name may be tracked too, from before the session was
		// compressed. Whichever was synced last describes the remote.
		if prev, ok := s.state.Files[entry.Path]; ok && prev.Uploaded.After(entry.Uploaded) {
			return
		}
		s.state.Files[entry.Path] = entry
	})
}

// hasLocalPaths reports whether content still names this device's directories,
// that is, whether uploading it from here would store something better.
func (s *Syncer) hasLocalPaths(relPath string, data []byte) bool {
	return hashBytes(s.paths.NormalizeContent(relPath, data)) != hashBytes(data)
}

// forEach runs fn for every item on defaultWorkers goroutines and waits. The
// index passed to fn counts started items from 1, for progress output.
func forEach[T any](items []T, fn func(n int, item T)) {
	sem := make(chan struct{}, defaultWorkers)
	var wg sync.WaitGroup
	for i, item := range items {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(i+1, item)
		}()
	}
	wg.Wait()
}
