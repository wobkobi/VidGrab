// Final file names. yt-dlp writes "Title [id].ext" (core.OutputTemplate), so two videos with
// one title never share a working or finished file; once a job is done its file moves to a
// free name without the id: "Title.ext" for a normal download, "Title (N MB).mp4" for a
// size-limited one, with " (2)", " (3)" and so on when that name is taken. A job whose
// file_exists policy (or the user's decision) is "replace" takes the name even when it is
// taken, swapping the new file in over the old one, but only over a file of the same video or
// one the user chose to replace (see moveToFinal and ownership.go).

package server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vidgrab/internal/core"
)

// maxNameTries bounds the " (2)", " (3)" suffixes freeName tries before giving up.
const maxNameTries = 100

// renameTries is how many times moveToFinal tries the rename, 200 ms apart.
const renameTries = 5

// freeName returns stem+ext, or the first of stem+" (2)"+ext, stem+" (3)"+ext... that does not
// exist yet.
func freeName(stem, ext string) (string, error) {
	for n := 1; n <= maxNameTries; n++ {
		name := stem + ext
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		_, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s%s and %d numbered copies already exist", filepath.Base(stem), ext, maxNameTries-1)
}

// moveToFinal moves a finished file to freeName(stem, ext), never over an existing file unless
// the job is set to replace (below), marks the job complete with that file and tags the file
// with the job's video (see tagOwnerLocked), all in one locked step. It returns the final path,
// or stopped when a pause, cancel or shutdown claimed the run first.
//
// A job set to replace moves the file to stem+ext when that name is taken by (see replaceTarget):
// a file of the same video; or, when the user chose Replace for this job, the very file they
// were shown, unless it is known to be another video's. Anything else is numbered as with keep,
// with a warning when the replace was asked for. q.rename (os.Rename, which on Windows is
// MoveFileEx with MOVEFILE_REPLACE_EXISTING) swaps the file in one step, so the old one is never
// deleted before the new one is in place. When that keeps failing (the old file is open in a
// player, or is a folder) the new file is saved under a free name instead, with a warning.
//
// Checking the run, picking the name and renaming under the lock means a pause or cancel either
// lands first (nothing is renamed) or finds the job already complete and is refused, so a
// stopped job never has its file moved behind its back, and two jobs finishing with one title
// cannot pick the same free name. The rename is retried for about a second because Windows can
// briefly hold a handle on a file ffmpeg, yt-dlp or an antivirus scanner just closed; on
// persistent failure the last error is returned and from stays where it is.
func (q *JobQueue) moveToFinal(j *job, runID int, from, stem, ext string) (final string, stopped bool, err error) {
	q.mu.Lock()
	replace := j.policy() == core.FileExistsReplace
	q.mu.Unlock()
	if !replace {
		return q.renameFinal(j, runID, from, func() (string, error) { return freeName(stem, ext) })
	}
	// The choice is made under the lock right before each rename try, so a job that replaced
	// the name a moment ago (and tagged it) is seen
	target := stem + ext
	overwrite, note := false, ""
	final, stopped, err = q.renameFinal(j, runID, from, func() (string, error) {
		overwrite, note = q.replaceTargetLocked(j, target)
		if overwrite {
			return target, nil
		}
		return freeName(stem, ext)
	})
	switch {
	case stopped:
		return final, true, nil
	case err == nil:
		if note != "" {
			q.warn(j, runID, note)
		}
		return final, false, nil
	case !overwrite:
		return final, false, err
	}
	log.Printf("jobs: could not replace %s, saving %s beside it: %v", filepath.Base(target), j.videoID, err)
	q.warn(j, runID, "Couldn't replace the existing file, so this was saved beside it")
	return q.renameFinal(j, runID, from, func() (string, error) { return freeName(stem, ext) })
}

// replaceTargetLocked decides whether a job set to replace may move its file over target:
// yes when nothing is there or the file there is this video's. A file known to be another
// video's is never overwritten. A file of unknown owner (an older helper's download, or one made
// by hand) is overwritten only when the user chose Replace for exactly that file. note is the
// warning for a numbered copy the job asked to replace ("" when the numbering needs none).
// Callers hold q.mu.
func (q *JobQueue) replaceTargetLocked(j *job, target string) (overwrite bool, note string) {
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return true, ""
	}
	explicit := j.resolved == core.FileExistsReplace
	owner, known := q.ownerLocked(target)
	switch {
	case known && owner == j.videoID:
		return true, ""
	case known && explicit:
		log.Printf("jobs: %s now belongs to %s, so %s is saved beside it", filepath.Base(target), owner, j.videoID)
		return false, "The file you chose to replace is now another video's, so this was saved beside it"
	case known:
		return false, ""
	case explicit && core.SamePath(j.approved, target):
		return true, ""
	case explicit:
		log.Printf("jobs: %s was approved for replacing, not %s, so %s is saved beside it", filepath.Base(j.approved), filepath.Base(target), j.videoID)
		return false, "The file name changed after you chose Replace, so this was saved beside it"
	}
	return false, "A file with this name wasn't downloaded by VidGrab, so this was saved beside it"
}

// renameFinal is moveToFinal's locked rename, tried renameTries times, to the name pick
// returns on each try.
func (q *JobQueue) renameFinal(j *job, runID int, from string, pick func() (string, error)) (final string, stopped bool, err error) {
	for try := 0; try < renameTries; try++ {
		if try > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		q.mu.Lock()
		if j.stoppedRun == runID {
			q.mu.Unlock()
			return "", true, nil
		}
		if final, err = pick(); err == nil {
			err = q.rename(from, final)
		}
		if err == nil {
			j.status, j.stage = StatusComplete, ""
			j.percent, j.speed, j.eta = 100, "", ""
			j.filepath, j.filename = final, filepath.Base(final)
			q.tagOwnerLocked(final, j.videoID)
			q.mu.Unlock()
			return final, false, nil
		}
		q.mu.Unlock()
	}
	return "", false, err
}

// finishDownload moves a normal download from the "Title [id].ext" yt-dlp reported to its
// id-less final name and returns the outcome to settle.
//
// The file keeps its yt-dlp name (and the job still completes with it) when there is nothing
// this job should rename: yt-dlp found the file already on disk (preExisting, normally a
// download made before files lost their id, which is left as the user has it), the name lacks
// the " [id]" marker, the file is not there, or the rename keeps failing. The exception is a
// file this job downloaded itself in an earlier run that was stopped just before its rename:
// yt-dlp reports that one as already downloaded too, but it is still renamed.
func (q *JobQueue) finishDownload(j *job, runID int, path string, preExisting bool) outcome {
	keep := outcome{filepath: path}
	q.mu.Lock()
	own := core.SamePath(j.unrenamed, path)
	q.mu.Unlock()
	if preExisting && !own {
		log.Printf("jobs: %s was already downloaded as %s, leaving its name", j.videoID, filepath.Base(path))
		return keep
	}
	ext := filepath.Ext(path)
	stem, ok := core.StripID(strings.TrimSuffix(path, ext), j.videoID)
	if !ok {
		return keep
	}
	if _, err := os.Lstat(path); err != nil {
		return keep
	}
	final, stopped, err := q.moveToFinal(j, runID, path, stem, ext)
	switch {
	case stopped:
		// The next run (resume or retry) finds this file "already downloaded" and renames it
		q.mu.Lock()
		j.unrenamed = path
		q.mu.Unlock()
		return outcome{}
	case err != nil:
		log.Printf("jobs: could not rename %s, keeping it as %s: %v", j.videoID, filepath.Base(path), err)
		return keep
	}
	return outcome{filepath: final}
}
