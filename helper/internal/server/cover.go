package server

import (
	"log"
	"os"
	"path/filepath"
	"time"

	"vidgrab/internal/core"
)

// squareCover crops the cover of the audio file at path to its album art when the
// thumbnail it came from is square art on flat filler, as a YouTube Music track's is (see
// core.SquareCoverRect); a music video's real 16:9 frame is kept whole. The new file
// replaces the old one under the same name. Anything that fails or is stopped leaves the
// download as it was: it still has its cover, only in the thumbnail's shape, so nothing is
// reported beyond the log.
func (q *JobQueue) squareCover(j *job, runID int, tools core.Tools, path string) {
	parts := core.PartsDir(j.outDir)
	if err := os.MkdirAll(parts, 0o755); err != nil {
		log.Printf("jobs: could not create %s for %s's cover: %v", parts, j.videoID, err)
		return
	}
	hideDir(parts)
	// Named by video id, not title: ffmpeg's image2 muxer reads "%d" in a name as a frame
	// number. "name [id].temp.ext" is a partial (partialRe), so a cancel or the startup sweep
	// clears any a killed helper left
	ext := filepath.Ext(path)
	name := func(kind, ext string) string {
		return filepath.Join(parts, kind+" ["+j.videoID+"].temp"+ext)
	}
	thumb, square, temp := name("cover", ".jpg"), name("square", ".jpg"), name("cover", ext)
	defer func() {
		removeWithRetry(thumb)
		removeWithRetry(square)
		removeWithRetry(temp)
	}()
	ffmpeg := core.FfmpegPath(tools)
	code, err := q.runProcess(j, runID, core.CoverExtractArgs(ffmpeg, path, thumb), func(string) {})
	if err != nil || code != 0 || q.stopped(j, runID) {
		log.Printf("jobs: could not read %s's cover (exit %d, %v), keeping it as it is", j.videoID, code, err)
		return
	}
	cropped, err := core.CropCoverFile(thumb, square)
	switch {
	case err != nil:
		log.Printf("jobs: could not crop %s's cover, keeping it as it is: %v", j.videoID, err)
		return
	case !cropped:
		return
	}
	argv := core.CoverReplaceArgs(ffmpeg, path, square, temp)
	code, err = q.runProcess(j, runID, argv, func(string) {})
	if err != nil || code != 0 || q.stopped(j, runID) {
		log.Printf("jobs: could not embed %s's square cover (exit %d, %v), keeping the thumbnail's shape", j.videoID, code, err)
		return
	}
	if err := renameWithRetry(temp, path); err != nil {
		log.Printf("jobs: could not replace %s with its square-cover copy: %v", j.videoID, err)
		return
	}
	log.Printf("jobs: %s's cover is album art on filler, cropped to the art", j.videoID)
}

// renameWithRetry is os.Rename tried a few times: a file ffmpeg has just written is often
// held for a moment by Windows Defender or the search indexer.
func renameWithRetry(from, to string) error {
	var err error
	for try := 0; try < 5; try++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}
