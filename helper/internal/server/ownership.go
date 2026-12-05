// Which video a finished file belongs to. Final names carry no " [id]" and long titles are cut,
// so two videos can share a name, and "a file with this name exists" says nothing about whose
// it is. Each file the queue finishes is tagged with its video id in an NTFS alternate data
// stream, "<path>:vidgrab.id", which travels with the file when it is renamed or moved on the
// same volume. Volumes without streams (exFAT, FAT, some network shares) fall back to an
// in-memory record of the files written this session. A skip tags nothing: the file it points
// at was not downloaded by the job, so a file of unknown owner stays unknown.

package server

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"vidgrab/internal/core"
)

// ownerStream is the alternate data stream that holds a file's video id.
const ownerStream = ":vidgrab.id"

// ownerTagFailed is set after the first failed tag, so a volume without streams logs once
// rather than once per download.
var ownerTagFailed atomic.Bool

// ownerRecord is a session record of a tagged file: its video id, and the size and modified
// time it had once tagged, so a file swapped in by hand under the same name is not taken for it.
type ownerRecord struct {
	id      string
	size    int64
	modTime time.Time
}

// ownerKey normalises path the way core.SamePath compares paths: cleaned and case-insensitive.
func ownerKey(path string) string { return strings.ToLower(filepath.Clean(path)) }

// tagOwnerLocked records id as the video of the file at path, in its stream (best effort) and
// in q.owners along with the file's size and modified time. Callers hold q.mu.
func (q *JobQueue) tagOwnerLocked(path, id string) {
	if path == "" || id == "" {
		return
	}
	if err := os.WriteFile(path+ownerStream, []byte(id), 0o644); err != nil && !ownerTagFailed.Swap(true) {
		log.Printf("jobs: could not tag %s with its video id, so only this session knows it: %v", filepath.Base(path), err)
	}
	// Stat after the stream write, which updates the file's modified time
	info, err := os.Stat(path)
	if err != nil {
		delete(q.owners, ownerKey(path))
		return
	}
	q.owners[ownerKey(path)] = ownerRecord{id: id, size: info.Size(), modTime: info.ModTime()}
}

// ownerLocked returns the video id the file at path belongs to: its stream first, then what
// this session wrote there, as long as the file still has the size and modified time it was
// tagged with. known is false for a file with neither, such as one an older helper saved or
// one made by hand. Callers hold q.mu.
func (q *JobQueue) ownerLocked(path string) (id string, known bool) {
	if data, err := os.ReadFile(path + ownerStream); err == nil {
		if id := strings.TrimSpace(string(data)); core.IsVideoID(id) {
			return id, true
		}
	}
	record, ok := q.owners[ownerKey(path)]
	if !ok {
		return "", false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != record.size || !info.ModTime().Equal(record.modTime) {
		return "", false
	}
	return record.id, true
}

// fileOwner is ownerLocked for callers that don't hold q.mu.
func (q *JobQueue) fileOwner(path string) (id string, known bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ownerLocked(path)
}
