package sync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d-jiao/codex-sync/internal/storage"
)

// outdatedBatchSuffix names the recycle-bin batch for copies that were already
// out of date when their session was deleted.
const outdatedBatchSuffix = "-outdated"

// deleteJob is one file whose remote objects a forced push removes.
type deleteJob struct {
	path string
	// objects holds the file's live objects, oldest first. There is one,
	// except for a session an older release also uploaded in compressed form.
	objects []storage.ObjectInfo
	// superseded marks a leftover of a file that is still synced: the objects
	// were replaced by a newer copy under the file's plain key.
	superseded bool
}

// applyDeletes propagates local deletions to the remote. Without --force it
// only reports them. With --force each object is removed only while it still
// matches the revision this device last saw, so a copy another device updated
// in the meantime survives a deletion decided from stale local state. The
// revision is checked again just before each delete and once more by the
// provider itself, so the window in which a concurrent upload can be lost is a
// single round trip rather than the whole batch.
//
// Those checks narrow the window but cannot close it: a server that accepts
// If-Match on a DELETE and ignores it can still lose the race. Every object
// is therefore copied into the recycle bin before it is removed, and a delete
// whose copy could not be written does not happen at all.
//
// That is three requests per object, so files are processed in parallel; the
// order of requests within one file is what the guarantees rest on.
func (s *Syncer) applyDeletes(ctx context.Context, deletes []FileChange, result *SyncResult) {
	if !s.allowRemoteDeletes {
		for _, change := range deletes {
			result.PendingDeletes = append(result.PendingDeletes, change.Path)
		}
		return
	}

	// One listing answers "is it even still there" without a per-file Head
	// whose not-found error every provider spells differently; the revision it
	// reports is refreshed per object below.
	listing, err := s.storage.List(ctx, "")
	if err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("failed to list remote objects before deleting: %w", err))
		return
	}
	byKey := make(map[string]storage.ObjectInfo, len(listing))
	for _, obj := range listing {
		byKey[obj.Key] = obj
	}

	var jobs []deleteJob
	for _, change := range deletes {
		objects := s.remoteCopies(byKey, change.Path)
		if len(objects) == 0 {
			// Already gone remotely; just stop tracking it.
			s.state.RemoveFile(change.Path)
			result.Deleted = append(result.Deleted, change.Path)
			continue
		}
		jobs = append(jobs, deleteJob{path: change.Path, objects: objects})
	}
	jobs = append(jobs, s.supersededCopies(byKey, deletes)...)

	batch := time.Now().UTC().Format("20060102-150405Z")
	var mu sync.Mutex
	forEach(jobs, func(n int, job deleteJob) {
		s.progress(ProgressEvent{Action: "delete", Path: job.path, Current: n, Total: len(jobs)})
		trashed, unverified, err := s.deleteCopies(ctx, job, batch)

		mu.Lock()
		defer mu.Unlock()
		if trashed {
			result.TrashBatch = batch
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("%s: %w", job.path, err))
			return
		}
		if job.superseded {
			result.Superseded = append(result.Superseded, job.path)
		} else {
			s.state.RemoveFile(job.path)
			result.Deleted = append(result.Deleted, job.path)
		}
		if unverified {
			// Nothing to put in an If-Match, so the only thing that stood
			// between this delete and a concurrent upload was a timestamp.
			result.UnverifiedDeletes = append(result.UnverifiedDeletes, job.path)
		}
	})
	sort.Strings(result.Deleted)
	sort.Strings(result.Superseded)
	sort.Strings(result.UnverifiedDeletes)
}

// remoteCopies returns the live objects holding relPath, oldest first.
func (s *Syncer) remoteCopies(byKey map[string]storage.ObjectInfo, relPath string) []storage.ObjectInfo {
	var copies []storage.ObjectInfo
	if obj, ok := byKey[s.remoteKey(relPath)]; ok {
		copies = append(copies, obj)
	}
	if isRollout(relPath) {
		if obj, ok := byKey[s.remoteKey(relPath+compressedSuffix)]; ok {
			if len(copies) == 1 && preferRemote(copies[0], obj) {
				copies = []storage.ObjectInfo{obj, copies[0]}
			} else {
				copies = append(copies, obj)
			}
		}
	}
	return copies
}

// preferRemote reports whether a, rather than b, holds the current content of
// a session stored under both its plain and its compressed key: the later
// upload does, and the plain key wins a tie.
func preferRemote(a, b storage.ObjectInfo) bool {
	if a.LastModified.Equal(b.LastModified) {
		return !strings.HasSuffix(a.Key, ".jsonl"+compressedSuffix+".age")
	}
	return a.LastModified.After(b.LastModified)
}

// supersededCopies finds compressed uploads by older releases that a newer
// plain copy has replaced. Only sessions whose current remote copy this device
// has already synced qualify.
func (s *Syncer) supersededCopies(byKey map[string]storage.ObjectInfo, deletes []FileChange) []deleteJob {
	deleting := make(map[string]bool, len(deletes))
	for _, change := range deletes {
		deleting[change.Path] = true
	}
	var jobs []deleteJob
	for key := range byKey {
		if strings.HasPrefix(key, TrashPrefix) || !isLegacyRolloutKey(key) {
			continue
		}
		relPath := LogicalPath(strings.TrimSuffix(key, ".age"))
		copies := s.remoteCopies(byKey, relPath)
		entry := s.state.GetFile(relPath)
		if deleting[relPath] || len(copies) != 2 || copies[0].Key != key ||
			entry == nil || entry.NeedsUpload || remoteChanged(copies[1], entry) {
			continue
		}
		jobs = append(jobs, deleteJob{path: relPath, objects: copies[:1], superseded: true})
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].path < jobs[j].path })
	return jobs
}

// deleteCopies removes a job's objects, each one copied to the recycle bin
// first. The newest goes last, so an interrupted delete never leaves an
// outdated copy as the only live one.
func (s *Syncer) deleteCopies(ctx context.Context, job deleteJob, batch string) (trashed, unverified bool, err error) {
	objects := make([]storage.ObjectInfo, len(job.objects))
	for i, obj := range job.objects {
		// Re-read the revision immediately before removing the object. The
		// listing can be minutes old by the time a long batch reaches this
		// entry, and some S3-compatible servers accept If-Match on a DELETE
		// and then disregard it, which leaves this comparison as the only
		// thing between a stale local decision and another device's upload.
		// A failed Head is not fatal: the listing remains a weaker guard.
		objects[i] = obj
		if fresh, err := s.storage.Head(ctx, obj.Key); err == nil && fresh != nil {
			// Keep the listed revision if Head reports none, rather than
			// downgrading the delete to an unconditional one.
			if fresh.Version != "" || obj.Version == "" {
				objects[i] = *fresh
				objects[i].Key = obj.Key
			}
		}
		// State describes the newest copy of a file being deleted. Any other
		// copy is compared with the listing the decision was based on.
		known := &FileState{Uploaded: obj.LastModified, RemoteVersion: obj.Version}
		if !job.superseded && i == len(job.objects)-1 {
			known = s.state.GetFile(job.path)
		}
		if remoteChanged(objects[i], known) {
			return false, false, errors.New("the remote copy changed on another device since this one last synced it; " +
				"run 'codex-sync pull' and delete it again if you still want it gone")
		}
	}

	for i, obj := range objects {
		// An outdated copy gets a batch of its own. Next to the current one,
		// only a timestamp would tell a restore which of the two to bring back.
		into := batch
		if i < len(objects)-1 {
			into += outdatedBatchSuffix
		}
		// Keep a copy before removing anything. This is the part of the
		// guarantee that does not depend on the provider honouring a
		// precondition, so a failure here cancels the delete.
		if err := s.copyToRemoteTrash(ctx, obj.Key, into); err != nil {
			return trashed, unverified, fmt.Errorf(
				"could not copy the remote file to %s%s/ before deleting it, so it was left alone: %w",
				TrashPrefix, into, err)
		}
		trashed = true
		if err := s.deleteRemoteObject(ctx, obj.Key, obj.Version); err != nil {
			if errors.Is(err, storage.ErrPreconditionFailed) {
				return trashed, unverified, errors.New("the remote copy changed while deleting it, so it was kept")
			}
			return trashed, unverified, err
		}
		unverified = unverified || obj.Version == ""
	}
	return trashed, unverified, nil
}

// deleteRemoteObject removes key, preferring a conditional delete so the
// object survives a change that lands between the listing and the request.
// Providers that report no usable revision (some WebDAV servers omit ETags)
// fall back to a plain delete, which the staleness check above already
// guarded with timestamps.
func (s *Syncer) deleteRemoteObject(ctx context.Context, key, version string) error {
	if cd, ok := s.storage.(storage.ConditionalDeleter); ok && version != "" {
		return cd.DeleteIfUnchanged(ctx, key, version)
	}
	return s.storage.Delete(ctx, key)
}

// copyToRemoteTrash duplicates key under TrashPrefix/<batch>/ so a delete can
// be undone with 'codex-sync trash restore'. The copy is the stored
// ciphertext, so it needs the same key to read as the original and adds no
// plaintext exposure.
func (s *Syncer) copyToRemoteTrash(ctx context.Context, key, batch string) error {
	return s.copyRemoteObject(ctx, key, TrashPrefix+batch+"/"+key)
}
