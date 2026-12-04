package server

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vidgrab/internal/core"
)

// titleQueue is a queue whose /info lookup knows every video's title (titles, by video id,
// else "Clip") and whose fake yt-dlp writes "<title> [id].mp4".
func titleQueue(t *testing.T, dir string, titles map[string]string, opts ...queueOpt) (*JobQueue, *fakeStarter) {
	t.Helper()
	titleOf := func(url string) string {
		_, id, _ := strings.Cut(url, "v=")
		if title, ok := titles[id]; ok {
			return title
		}
		return "Clip"
	}
	starter := &fakeStarter{byArgs: func(argv []string) *fakeProc {
		url := last(argv)
		_, id, _ := strings.Cut(url, "v=")
		path := fillTemplate(outputPath(argv), titleOf(url), id, "mp4")
		if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
			t.Error(err)
		}
		return newFakeProc([]string{"YTDLP_TITLE " + titleOf(url), "YTDLP_FILE " + path}, 0, false)
	}}
	opts = append([]queueOpt{func(c *QueueConfig) { c.TitleLookup = titleOf }}, opts...)
	return makeQueue(t, dir, starter, opts...), starter
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func policy(name string) core.JobOptions {
	opts := defaults()
	opts.FileExists = name
	return opts
}

func TestSkipPolicyCompletesWithTheExistingFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, starter := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	job := snapshot(t, q, id)
	if !job.Skipped || str(job.Filepath) != old || job.Warning != "Already downloaded" || job.Percent != 100 {
		t.Fatalf("job %+v", job)
	}
	if starter.count() != 0 || fileSize(t, old) != 7 {
		t.Fatalf("downloaded anyway: %d runs, files %v", starter.count(), listDir(t, dir))
	}
	// Open and Show in folder work on the file it points at
	if path, err := q.FinishedFile(id); err != nil || path != old {
		t.Fatalf("finished file %q, %v", path, err)
	}
}

func TestSkipPolicyDownloadsWhenNothingIsThere(t *testing.T) {
	dir := t.TempDir()
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if job := snapshot(t, q, id); job.Skipped || str(job.Filename) != "Clip.mp4" {
		t.Fatalf("job %+v", job)
	}
}

func TestSkipPolicyFetchesAnUnknownTitle(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Fetched.mp4"), "old")
	starter := newBlockingStarter()
	var fetched []string
	q := makeQueue(t, dir, starter, func(c *QueueConfig) {
		c.VideoInfo = func(_ context.Context, url string, _ bool) (map[string]any, time.Time, error) {
			fetched = append(fetched, url)
			return map[string]any{"title": "Fetched"}, time.Time{}, nil
		}
	})
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if job := snapshot(t, q, id); !job.Skipped || str(job.Title) != "Fetched" || len(fetched) != 1 || starter.count() != 0 {
		t.Fatalf("job %+v, fetched %v, runs %d", job, fetched, starter.count())
	}
}

func TestAskWaitsAndHoldsNoSlot(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, starter := titleQueue(t, dir, map[string]string{videos[1]: "Other"}, withConcurrency(1))
	waiting := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, waiting) == "waiting" })
	if job := snapshot(t, q, waiting); job.Existing != old || job.Percent != 0 {
		t.Fatalf("waiting job %+v", job)
	}
	if q.Busy() {
		t.Fatal("a waiting job keeps the helper busy")
	}
	// The one slot is free for the next download
	other := create(t, q, watchURL(videos[1]), defaults())
	waitFor(t, func() bool { return status(t, q, other) == "complete" })
	if starter.count() != 1 || status(t, q, waiting) != "waiting" {
		t.Fatalf("runs %d, waiting job %s", starter.count(), status(t, q, waiting))
	}
}

func TestAskThenReplaceOverwritesTheFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	view, err := q.Resolve(id, core.FileExistsReplace)
	if err != nil || view.Status != "queued" || view.Existing != "" {
		t.Fatalf("resolve %+v, %v", view, err)
	}
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if got := listDir(t, dir); !slices.Equal(got, []string{"Clip.mp4"}) || fileSize(t, old) != 3 {
		t.Fatalf("files %v", got)
	}
	if job := snapshot(t, q, id); str(job.Filepath) != old || job.Skipped || job.Warning != "" {
		t.Fatalf("job %+v", job)
	}
}

func TestAskThenKeepBothNumbersTheNewFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Clip.mp4"), "keep me")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	if _, err := q.Resolve(id, core.FileExistsKeep); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if got := str(snapshot(t, q, id).Filename); got != "Clip (2).mp4" || fileSize(t, filepath.Join(dir, "Clip.mp4")) != 7 {
		t.Fatalf("saved as %s, files %v", got, listDir(t, dir))
	}
}

func TestAskThenSkipCompletesWithTheExistingFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, starter := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	view, err := q.Resolve(id, core.FileExistsSkip)
	if err != nil || view.Status != "complete" || !view.Skipped || str(view.Filepath) != old {
		t.Fatalf("resolve %+v, %v", view, err)
	}
	if starter.count() != 0 {
		t.Fatal("skip downloaded")
	}
	// A retry is refused like any finished download's, and a second decision too
	var jobErr *JobError
	if _, err := q.Resolve(id, core.FileExistsReplace); !errors.As(err, &jobErr) || jobErr.Status != 409 ||
		jobErr.Message != "Cannot resolve a complete download" {
		t.Fatalf("second resolve %v", err)
	}
}

func TestResolveErrors(t *testing.T) {
	q, _ := titleQueue(t, t.TempDir(), nil, withConcurrency(0))
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	var jobErr *JobError
	if _, err := q.Resolve(id, core.FileExistsReplace); !errors.As(err, &jobErr) || jobErr.Status != 409 {
		t.Fatalf("queued job: %v", err)
	}
	if _, err := q.Resolve(id, "ask"); !errors.As(err, &jobErr) || jobErr.Status != 400 {
		t.Fatalf("unknown action: %v", err)
	}
	if _, err := q.Resolve("missing", core.FileExistsSkip); !errors.As(err, &jobErr) || jobErr.Status != 404 {
		t.Fatalf("unknown job: %v", err)
	}
}

func TestCancelWaitingJob(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	if _, err := q.Pause(id); err == nil {
		t.Fatal("a waiting job paused")
	}
	view, err := q.Cancel(id)
	if err != nil || view.Status != "cancelled" || view.Existing != "" {
		t.Fatalf("cancel %+v, %v", view, err)
	}
	if fileSize(t, old) != 7 {
		t.Fatal("cancel touched the existing file")
	}
	// A retry checks again rather than following an old decision
	if _, err := q.Retry(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
}

// own tags the file at path as video id's, as a finished download of it would be.
func own(q *JobQueue, path, id string) {
	q.mu.Lock()
	q.tagOwnerLocked(path, id)
	q.mu.Unlock()
}

func TestReplacePolicyOverwritesTheSameVideosFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	own(q, old, videos[0])
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if got := listDir(t, dir); !slices.Equal(got, []string{"Clip.mp4"}) || fileSize(t, old) != 3 {
		t.Fatalf("files %v", got)
	}
}

func TestReplaceFailureSavesBesideIt(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	own(q, old, videos[0])
	q.rename = func(from, to string) error {
		if to == old {
			return errors.New("Access is denied.")
		}
		return os.Rename(from, to)
	}
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	job := snapshot(t, q, id)
	if str(job.Filename) != "Clip (2).mp4" || job.Warning != "Couldn't replace the existing file, so this was saved beside it" {
		t.Fatalf("job %+v", job)
	}
	if fileSize(t, old) != 7 {
		t.Fatal("the existing file changed")
	}
}

func TestNumberPrefixForPlaylistItems(t *testing.T) {
	listing := func(count any) func(string, []core.ItemRange) (map[string]any, error) {
		return func(string, []core.ItemRange) (map[string]any, error) {
			var entries []any
			for i, v := range videos[:3] {
				entries = append(entries, map[string]any{"id": v, "title": string(rune('A' + i))})
			}
			return map[string]any{"title": "List", "playlist_count": count, "entries": entries}, nil
		}
	}
	numbered := defaults()
	numbered.NumberPrefix = true
	cases := []struct {
		count any
		opts  core.JobOptions
		want  string
	}{
		{nil, numbered, "02 - %(title)."},
		{float64(250), numbered, "002 - %(title)."},
		{nil, defaults(), "%(title)."},
	}
	for _, c := range cases {
		dir := t.TempDir()
		starter := newBlockingStarter()
		q := makeQueue(t, dir, starter, withConcurrency(0), func(cfg *QueueConfig) { cfg.FetchInfo = listing(c.count) })
		if _, err := q.Create("https://www.youtube.com/playlist?list=PLBCF2DAC6FFB574DE", c.opts, []core.ItemRange{{Start: 2, End: 2}}); err != nil {
			t.Fatal(err)
		}
		q.SetConcurrency(1)
		waitFor(t, func() bool { return starter.count() == 1 })
		if got := filepath.Base(outputPath(starter.proc(0).args)); !strings.HasPrefix(got, c.want) {
			t.Errorf("count %v: -o %q, want it to start %q", c.count, got, c.want)
		}
	}
	// A single video never gets one
	starter := newBlockingStarter()
	q := makeQueue(t, t.TempDir(), starter)
	create(t, q, watchURL(videos[0]), numbered)
	waitFor(t, func() bool { return starter.count() == 1 })
	if got := filepath.Base(outputPath(starter.proc(0).args)); !strings.HasPrefix(got, "%(title).") {
		t.Fatalf("-o %q", got)
	}
}

func TestPrefixedPlaylistItemFindsItsFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "List"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "List", "02 - B.mp4"), "old")
	fetcher := func(string, []core.ItemRange) (map[string]any, error) {
		return map[string]any{"title": "List", "entries": []any{
			map[string]any{"id": videos[0], "title": "A"}, map[string]any{"id": videos[1], "title": "B"},
		}}, nil
	}
	starter := newBlockingStarter()
	q := makeQueue(t, dir, starter, func(c *QueueConfig) { c.FetchInfo = fetcher })
	opts := policy(core.FileExistsAsk)
	opts.NumberPrefix = true
	jobs, err := q.Create("https://www.youtube.com/playlist?list=PLBCF2DAC6FFB574DE", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return status(t, q, jobs[1].ID) == "waiting" && starter.count() == 1 })
	if got := snapshot(t, q, jobs[1].ID).Existing; got != filepath.Join(dir, "List", "02 - B.mp4") {
		t.Fatalf("existing %q", got)
	}
}

func TestDownloadFolder(t *testing.T) {
	dir, chosen := t.TempDir(), t.TempDir()
	q, _ := titleQueue(t, dir, nil)
	opts := defaults()
	opts.DownloadDir = chosen
	id := create(t, q, watchURL(videos[0]), opts)
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if job := snapshot(t, q, id); str(job.Filepath) != filepath.Join(chosen, "Clip.mp4") || job.Warning != "" {
		t.Fatalf("job %+v", job)
	}
	if len(listDir(t, dir)) != 0 {
		t.Fatalf("default folder used: %v", listDir(t, dir))
	}
}

func TestUnusableDownloadFolderFallsBackToDefault(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "file.txt")
	writeFile(t, file, "x")
	dotted := filepath.Join(t.TempDir(), "a..b")
	if err := os.Mkdir(dotted, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{filepath.Join(t.TempDir(), "missing"), "relative", `..\up`, dotted, file} {
		q, _ := titleQueue(t, dir, nil)
		opts := defaults()
		opts.DownloadDir = bad
		id := create(t, q, watchURL(videos[0]), opts)
		waitFor(t, func() bool { return status(t, q, id) == "complete" })
		job := snapshot(t, q, id)
		want := "Couldn't save to " + bad + ", so this was saved to " + dir + " instead"
		if filepath.Dir(str(job.Filepath)) != dir || job.Warning != want {
			t.Fatalf("%s: job %+v", bad, job)
		}
	}
}

func TestDownloadFolderResolvesDotDotSteps(t *testing.T) {
	// An absolute path's ".." steps are resolved, and the job saves to the folder they name
	dir, chosen := t.TempDir(), t.TempDir()
	q, _ := titleQueue(t, dir, nil)
	opts := defaults()
	opts.DownloadDir = filepath.Join(chosen, "sub") + `\..`
	id := create(t, q, watchURL(videos[0]), opts)
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if job := snapshot(t, q, id); str(job.Filepath) != filepath.Join(chosen, "Clip.mp4") || job.Warning != "" {
		t.Fatalf("job %+v", job)
	}
}

func TestCheckFolder(t *testing.T) {
	dir := t.TempDir()
	if err := checkFolder(dir); err != nil {
		t.Fatal(err)
	}
	if got := listDir(t, dir); len(got) != 0 {
		t.Fatalf("test file left behind: %v", got)
	}
	if err := checkFolder("relative"); err == nil || err.Error() != "not an absolute path" {
		t.Fatalf("relative: %v", err)
	}
	// Device paths skip Windows' own path checks; a network share is a normal folder path
	for _, device := range []string{`\\?\` + dir, `\\.\` + dir, `\\.\pipe\x`, `//?/` + dir} {
		if err := checkFolder(device); err == nil || err.Error() != "a device path" {
			t.Errorf("%s: %v", device, err)
		}
	}
	if err := checkFolder(`\\localhost\no-such-share-vidgrab`); err != nil && err.Error() == "a device path" {
		t.Error("a network share was taken for a device path")
	}
}

func TestCheckFolderKeepsAFolderWhoseProbeStays(t *testing.T) {
	// An antivirus scanner can hold the test file; the folder itself is still fine
	dir := t.TempDir()
	removeProbe = func(string) {}
	t.Cleanup(func() { removeProbe = removeWithRetry })
	if err := checkFolder(dir); err != nil {
		t.Fatal(err)
	}
}

// idQueue is a queue whose /info lookup gives each video the title lookup names, and whose fake
// yt-dlp writes the title written names with "video <id>" as the contents, so files can be told
// apart.
func idQueue(t *testing.T, dir string, lookup, written map[string]string, opts ...queueOpt) *JobQueue {
	t.Helper()
	idOf := func(url string) string { _, id, _ := strings.Cut(url, "v="); return id }
	starter := &fakeStarter{byArgs: func(argv []string) *fakeProc {
		id := idOf(last(argv))
		path := fillTemplate(outputPath(argv), written[id], id, "mp4")
		if err := os.WriteFile(path, []byte("video "+id), 0o644); err != nil {
			t.Error(err)
		}
		return newFakeProc([]string{"YTDLP_TITLE " + written[id], "YTDLP_FILE " + path}, 0, false)
	}}
	opts = append([]queueOpt{func(c *QueueConfig) { c.TitleLookup = func(url string) string { return lookup[idOf(url)] } }}, opts...)
	return makeQueue(t, dir, starter, opts...)
}

// contents maps each file in dir to its text.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range listDir(t, dir) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(data)
	}
	return out
}

func expectFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := contents(t, dir)
	if len(got) != len(want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	for name, text := range want {
		if got[name] != text {
			t.Fatalf("files %v, want %v", got, want)
		}
	}
}

func TestReplaceNeverOverwritesAnotherVideoWithTheSameTitle(t *testing.T) {
	dir := t.TempDir()
	titles := map[string]string{videos[0]: "Same", videos[1]: "Same"}
	q := idQueue(t, dir, titles, titles, withConcurrency(1))
	a := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	b := create(t, q, watchURL(videos[1]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, a) == "complete" && status(t, q, b) == "complete" })
	expectFiles(t, dir, map[string]string{"Same.mp4": "video " + videos[0], "Same (2).mp4": "video " + videos[1]})
	// Numbering beside another video's file is what keep does too, so it needs no warning
	if job := snapshot(t, q, b); str(job.Filename) != "Same (2).mp4" || job.Warning != "" {
		t.Fatalf("job B %+v", job)
	}
	// Downloading A again replaces its own file
	again := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, again) == "complete" })
	if got := str(snapshot(t, q, again).Filename); got != "Same.mp4" || len(listDir(t, dir)) != 2 {
		t.Fatalf("again saved as %s, files %v", got, listDir(t, dir))
	}
}

func TestSkipIgnoresAnotherVideoWithTheSameTitle(t *testing.T) {
	dir := t.TempDir()
	titles := map[string]string{videos[0]: "Same", videos[1]: "Same"}
	q := idQueue(t, dir, titles, titles, withConcurrency(1))
	a := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	b := create(t, q, watchURL(videos[1]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, a) == "complete" && status(t, q, b) == "complete" })
	if job := snapshot(t, q, b); job.Skipped || str(job.Filename) != "Same (2).mp4" {
		t.Fatalf("job B %+v", job)
	}
	expectFiles(t, dir, map[string]string{"Same.mp4": "video " + videos[0], "Same (2).mp4": "video " + videos[1]})
	// The video whose file it is is skipped
	again := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, again) == "complete" })
	if job := snapshot(t, q, again); !job.Skipped {
		t.Fatalf("not skipped: %+v", job)
	}
}

func TestAskNeverWaitsOnAnotherVideosFile(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Same.mp4")
	writeFile(t, old, "video A")
	titles := map[string]string{videos[0]: "Same", videos[1]: "Same"}
	q := idQueue(t, dir, titles, titles)
	own(q, old, videos[0])
	b := create(t, q, watchURL(videos[1]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, b) == "complete" })
	expectFiles(t, dir, map[string]string{"Same.mp4": "video A", "Same (2).mp4": "video " + videos[1]})
	a := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, a) == "waiting" })
}

func TestReplaceAllOnTwoWaitsForOneFile(t *testing.T) {
	// What a first run with keep left: A and B share a title, and neither file is tagged
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Same.mp4"), "old A")
	writeFile(t, filepath.Join(dir, "Same (2).mp4"), "old B")
	titles := map[string]string{videos[0]: "Same", videos[1]: "Same"}
	q := idQueue(t, dir, titles, titles, withConcurrency(1))
	a := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	b := create(t, q, watchURL(videos[1]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, a) == "waiting" && status(t, q, b) == "waiting" })
	for _, id := range []string{a, b} {
		if _, err := q.Resolve(id, core.FileExistsReplace); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return status(t, q, a) == "complete" && status(t, q, b) == "complete" })
	// The first Replace takes the file both were shown; the second finds it A's and numbers
	expectFiles(t, dir, map[string]string{
		"Same.mp4":     "video " + videos[0],
		"Same (2).mp4": "old B",
		"Same (3).mp4": "video " + videos[1],
	})
	if job := snapshot(t, q, b); job.Warning != "The file you chose to replace is now another video's, so this was saved beside it" {
		t.Fatalf("job B %+v", job)
	}
}

func TestResolvedReplaceOnlyOverwritesTheFileShown(t *testing.T) {
	// The title the lookup gave and the one yt-dlp saved under differ, so the final name is not
	// the file the user chose to replace
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Listed.mp4"), "shown")
	writeFile(t, filepath.Join(dir, "Real.mp4"), "never shown")
	q := idQueue(t, dir, map[string]string{videos[0]: "Listed"}, map[string]string{videos[0]: "Real"})
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	if _, err := q.Resolve(id, core.FileExistsReplace); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	expectFiles(t, dir, map[string]string{"Listed.mp4": "shown", "Real.mp4": "never shown", "Real (2).mp4": "video " + videos[0]})
	if job := snapshot(t, q, id); job.Warning != "The file name changed after you chose Replace, so this was saved beside it" {
		t.Fatalf("job %+v", job)
	}
}

func TestReplacePolicyKeepsAFileOfUnknownOwner(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	job := snapshot(t, q, id)
	if str(job.Filename) != "Clip (2).mp4" || job.Warning != "A file with this name wasn't downloaded by VidGrab, so this was saved beside it" {
		t.Fatalf("job %+v", job)
	}
	if fileSize(t, old) != 7 {
		t.Fatal("the unknown file was replaced")
	}
}

func TestResolveSkipOnAFileThatIsGoneDownloads(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, q, id) == "waiting" })
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	view, err := q.Resolve(id, core.FileExistsSkip)
	if err != nil || view.Status != "queued" {
		t.Fatalf("resolve %+v, %v", view, err)
	}
	waitFor(t, func() bool { return status(t, q, id) == "complete" })
	if job := snapshot(t, q, id); job.Skipped || str(job.Filepath) != old || fileSize(t, old) != 3 {
		t.Fatalf("job %+v", job)
	}
}

func TestSkipRemovesThePartialsOfAnEarlierRun(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Clip.mp4"), "keep me")
	parts := core.PartsDir(dir)
	if err := os.MkdirAll(parts, 0o755); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(parts, "Clip ["+videos[0]+"].f137.mp4.part")
	other := filepath.Join(parts, "Other ["+videos[1]+"].f137.mp4.part")
	writeFile(t, partial, "half")
	writeFile(t, other, "half")
	q, _ := titleQueue(t, dir, nil)
	id := create(t, q, watchURL(videos[0]), policy(core.FileExistsSkip))
	waitFor(t, func() bool { return status(t, q, id) == "complete" && !exists(partial) })
	if !exists(other) {
		t.Fatal("another video's partial was removed")
	}
}

func TestFileOwnerFromTheSessionRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Clip.mp4")
	writeFile(t, path, "x")
	q, _ := titleQueue(t, dir, nil, withConcurrency(0))
	if _, known := q.fileOwner(path); known {
		t.Fatal("an untagged file has an owner")
	}
	// A volume without streams has only the session's record, matched like core.SamePath
	record(t, q, path, videos[2])
	if id, known := q.fileOwner(strings.ToUpper(filepath.Join(dir, ".", "Clip.mp4"))); !known || id != videos[2] {
		t.Fatalf("owner %q %v", id, known)
	}
}

// record writes the session record tagOwnerLocked would for path, without its stream, as on a
// volume without streams.
func record(t *testing.T, q *JobQueue, path, id string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	q.owners[ownerKey(path)] = ownerRecord{id: id, size: info.Size(), modTime: info.ModTime()}
	q.mu.Unlock()
}

func TestSessionRecordIgnoresAChangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Clip.mp4")
	q, _ := titleQueue(t, dir, nil, withConcurrency(0))

	// Same size, another modified time
	writeFile(t, path, "abc")
	record(t, q, path, videos[2])
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if id, known := q.fileOwner(path); known {
		t.Fatalf("a retimed file kept owner %q", id)
	}

	// Another size
	record(t, q, path, videos[2])
	writeFile(t, path, "a longer file")
	if id, known := q.fileOwner(path); known {
		t.Fatalf("a rewritten file kept owner %q", id)
	}

	// Gone
	record(t, q, path, videos[2])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if id, known := q.fileOwner(path); known {
		t.Fatalf("a missing file has owner %q", id)
	}
}

func TestReplaceKeepsAFileSwappedInUnderADownloadsName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Clip.mp4")
	q, _ := titleQueue(t, dir, nil)
	first := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, first) == "complete" })
	// The user moves the download away and puts their own file under its name
	if err := os.Rename(path, filepath.Join(dir, "Moved.mp4")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "my own file")
	second := create(t, q, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, q, second) == "complete" })
	job := snapshot(t, q, second)
	if str(job.Filename) != "Clip (2).mp4" || job.Warning != "A file with this name wasn't downloaded by VidGrab, so this was saved beside it" {
		t.Fatalf("job %+v", job)
	}
	if fileSize(t, path) != 11 {
		t.Fatal("the user's file was replaced")
	}
}

func TestSkipLeavesAnUnknownFileUnknown(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "Clip.mp4")
	writeFile(t, old, "keep me")
	before, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := titleQueue(t, dir, nil)
	id := create(t, first, watchURL(videos[0]), policy(core.FileExistsAsk))
	waitFor(t, func() bool { return status(t, first, id) == "waiting" })
	if view, err := first.Resolve(id, core.FileExistsSkip); err != nil || !view.Skipped {
		t.Fatalf("resolve %+v, %v", view, err)
	}
	// A skip claims nothing: no stream, no record, the file untouched
	if _, err := os.Stat(old + ownerStream); err == nil {
		t.Fatal("the skip tagged the file")
	}
	if after, err := os.Stat(old); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("the skip changed the file: %v", err)
	}
	if owner, known := first.fileOwner(old); known {
		t.Fatalf("the skip recorded owner %q", owner)
	}
	// A later session's standing Replace still treats it as unknown
	second, _ := titleQueue(t, dir, nil)
	id = create(t, second, watchURL(videos[0]), policy(core.FileExistsReplace))
	waitFor(t, func() bool { return status(t, second, id) == "complete" })
	job := snapshot(t, second, id)
	if str(job.Filename) != "Clip (2).mp4" || job.Warning != "A file with this name wasn't downloaded by VidGrab, so this was saved beside it" {
		t.Fatalf("job %+v", job)
	}
	if fileSize(t, old) != 7 {
		t.Fatal("the skipped file was replaced")
	}
}

func TestFileOwnerFromTheStream(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Clip.mp4")
	writeFile(t, path, "x")
	if err := os.WriteFile(path+ownerStream, []byte("probe"), 0o644); err != nil {
		t.Skipf("no alternate data streams here: %v", err)
	}
	first, _ := titleQueue(t, dir, nil, withConcurrency(0))
	own(first, path, videos[3])
	// A new session (a restarted helper) reads the tag back from the file
	second, _ := titleQueue(t, dir, nil, withConcurrency(0))
	if id, known := second.fileOwner(path); !known || id != videos[3] {
		t.Fatalf("owner %q %v", id, known)
	}
	// The tag moves with a rename
	moved := filepath.Join(dir, "Moved.mp4")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if id, known := second.fileOwner(moved); !known || id != videos[3] {
		t.Fatalf("after rename %q %v", id, known)
	}
	if got := listDir(t, dir); !slices.Equal(got, []string{"Moved.mp4"}) {
		t.Fatalf("files %v", got)
	}
}

func TestCustomFolderIsSweptOnce(t *testing.T) {
	dir, chosen := t.TempDir(), t.TempDir()
	parts := core.PartsDir(chosen)
	if err := os.MkdirAll(parts, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(parts, "Old ["+videos[1]+"].f137.mp4.part")
	queued := filepath.Join(parts, "Clip ["+videos[0]+"].f137.mp4.part")
	fresh := filepath.Join(parts, "New ["+videos[2]+"].f137.mp4.part")
	long := time.Now().Add(-48 * time.Hour)
	for _, path := range []string{stale, queued, fresh} {
		writeFile(t, path, "half")
	}
	for _, path := range []string{stale, queued} {
		if err := os.Chtimes(path, long, long); err != nil {
			t.Fatal(err)
		}
	}
	q, _ := titleQueue(t, dir, nil, withConcurrency(0))
	opts := defaults()
	opts.DownloadDir = chosen
	create(t, q, watchURL(videos[0]), opts)
	waitFor(t, func() bool { return !exists(stale) })
	// The queued job's pieces are live whatever their age, and new pieces are never stale
	if !exists(queued) || !exists(fresh) {
		t.Fatal("a live or fresh partial was removed")
	}
	q.mu.Lock()
	swept := q.swept[ownerKey(chosen)]
	q.mu.Unlock()
	if !swept {
		t.Fatal("the folder is not recorded as swept")
	}
}

func TestNumberPrefixWidthWithoutACount(t *testing.T) {
	// 120 videos and no playlist_count: three digits, whichever item is picked
	var entries []any
	for i := 1; i <= 120; i++ {
		entries = append(entries, map[string]any{"id": fmt.Sprintf("vid%08d", i), "title": "T"})
	}
	fetcher := func(string, []core.ItemRange) (map[string]any, error) {
		return map[string]any{"title": "Long", "entries": entries}, nil
	}
	starter := newBlockingStarter()
	q := makeQueue(t, t.TempDir(), starter, func(c *QueueConfig) { c.FetchInfo = fetcher })
	opts := defaults()
	opts.NumberPrefix = true
	if _, err := q.Create("https://www.youtube.com/playlist?list=PLBCF2DAC6FFB574DE", opts, []core.ItemRange{{Start: 5, End: 5}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return starter.count() == 1 })
	if got := filepath.Base(outputPath(starter.proc(0).args)); !strings.HasPrefix(got, "005 - ") {
		t.Fatalf("-o %q", got)
	}
}

// API

func TestHealthReportsFileHandling(t *testing.T) {
	body := newEnv(t).get("/health").json(t)
	if body["file_handling"] != true || body["pick_folder"] != true {
		t.Fatalf("file_handling %v, pick_folder %v", body["file_handling"], body["pick_folder"])
	}
}

func TestResolveRoute(t *testing.T) {
	e := newEnv(t)
	old := filepath.Join(e.dir, "Me at the zoo.mp4")
	writeFile(t, old, "old")
	id := e.createJob(map[string]any{"url": videoURL, "options": map[string]any{"file_exists": "ask"}})
	waitFor(t, func() bool { return e.jobStatus(id) == "waiting" })
	listed := e.get("/jobs").json(t)["jobs"].([]any)[0].(map[string]any)
	if listed["status"] != "waiting" || listed["existing"] != old {
		t.Fatalf("job %v", listed)
	}
	bad := e.post("/jobs/"+id+"/resolve", map[string]any{"action": "ask"})
	expectStatus(t, bad, 400)
	expectStatus(t, e.post("/jobs/"+id+"/resolve", map[string]any{}), 400)
	resp := e.post("/jobs/"+id+"/resolve", map[string]any{"action": "skip"})
	expectStatus(t, resp, 200)
	job := resp.json(t)["job"].(map[string]any)
	if job["status"] != "complete" || job["skipped"] != true || job["filepath"] != old {
		t.Fatalf("job %v", job)
	}
	again := e.post("/jobs/"+id+"/resolve", map[string]any{"action": "skip"})
	expectStatus(t, again, 409)
	expectStatus(t, e.post("/jobs/missing/resolve", map[string]any{"action": "skip"}), 404)
	if e.starter.count() != 0 {
		t.Fatal("skip downloaded")
	}
}

func withPicker(pick func(context.Context) (string, bool, error)) envOpt {
	return func(_ *testEnv, c *Config) { c.PickFolder = pick }
}

func TestPickFolder(t *testing.T) {
	cases := []struct {
		pick   func(context.Context) (string, bool, error)
		status int
		body   string
	}{
		{func(context.Context) (string, bool, error) { return `D:\Videos`, false, nil }, 200, `{"path":"D:\\Videos"}`},
		{func(context.Context) (string, bool, error) { return "", true, nil }, 200, `{"cancelled":true}`},
		{func(context.Context) (string, bool, error) { return "", false, errors.New("no desktop") }, 500, ""},
	}
	for _, c := range cases {
		e := newEnv(t, withPicker(c.pick))
		resp := e.post("/pick-folder", nil)
		expectStatus(t, resp, c.status)
		if c.body != "" && strings.TrimSpace(string(resp.body)) != c.body {
			t.Errorf("body %s, want %s", resp.body, c.body)
		}
		if c.status == 500 && resp.json(t)["error"] != "Could not open the folder window" {
			t.Errorf("body %s", resp.body)
		}
	}
}

func TestPickFolderOneWindowAtATime(t *testing.T) {
	opened, release := make(chan struct{}), make(chan struct{})
	e := newEnv(t, withPicker(func(ctx context.Context) (string, bool, error) {
		close(opened)
		select {
		case <-release:
			return `C:\Chosen`, false, nil
		case <-ctx.Done():
			return "", true, ctx.Err()
		}
	}))
	first := make(chan response, 1)
	go func() { first <- e.post("/pick-folder", nil) }()
	<-opened
	busy := e.post("/pick-folder", nil)
	expectStatus(t, busy, 409)
	if busy.json(t)["error"] != "A folder window is already open" {
		t.Fatalf("body %s", busy.body)
	}
	close(release)
	select {
	case resp := <-first:
		if resp.json(t)["path"] != `C:\Chosen` {
			t.Fatalf("body %s", resp.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first pick never answered")
	}
}

func TestPickFolderClosedWhenTheHelperStops(t *testing.T) {
	opened := make(chan struct{})
	e := newEnv(t, withPicker(func(ctx context.Context) (string, bool, error) {
		close(opened)
		<-ctx.Done()
		return "", true, ctx.Err()
	}))
	answer := make(chan response, 1)
	go func() { answer <- e.post("/pick-folder", nil) }()
	<-opened
	e.server.endLife()
	select {
	case resp := <-answer:
		if resp.json(t)["cancelled"] != true {
			t.Fatalf("body %s", resp.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stopping the helper left the folder window open")
	}
}

func TestPickFolderClosedWhenTheRequestEnds(t *testing.T) {
	// The add-on giving up (or the timeout) ends the dialog's context; the answer is cancelled
	e := newEnv(t, withPicker(func(ctx context.Context) (string, bool, error) {
		<-ctx.Done()
		return "", true, ctx.Err()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/pick-folder", nil).WithContext(ctx)
	code, body, err := e.server.handlePickFolder(req)
	if err != nil || code != 200 || body.(map[string]any)["cancelled"] != true {
		t.Fatalf("%d %v %v", code, body, err)
	}
	if e.server.picking.Load() {
		t.Fatal("the window is still marked open")
	}
}

func TestPlaylistDuplicateSkipsWithoutAsking(t *testing.T) {
	// A playlist listing one video twice downloads it once: the second completes with the first
	// one's file instead of asking about it, under every policy
	for _, p := range []string{core.FileExistsAsk, core.FileExistsKeep, core.FileExistsReplace} {
		dir := t.TempDir()
		fetcher := func(string, []core.ItemRange) (map[string]any, error) {
			return map[string]any{"title": "List", "entries": []any{
				map[string]any{"id": videos[0], "title": "A"}, map[string]any{"id": videos[1], "title": "B"},
				map[string]any{"id": videos[0], "title": "A"},
			}}, nil
		}
		q, starter := titleQueue(t, dir, map[string]string{videos[0]: "A", videos[1]: "B"}, withConcurrency(1),
			func(c *QueueConfig) { c.FetchInfo = fetcher })
		jobs, err := q.Create("https://www.youtube.com/playlist?list=PLBCF2DAC6FFB574DE", policy(p), nil)
		if err != nil {
			t.Fatal(err)
		}
		waitAll(t, q, []string{jobs[0].ID, jobs[1].ID, jobs[2].ID}, StatusComplete)
		first, dup := snapshot(t, q, jobs[0].ID), snapshot(t, q, jobs[2].ID)
		if !dup.Skipped || str(dup.Filepath) != str(first.Filepath) || starter.count() != 2 {
			t.Fatalf("%s: duplicate %+v after %d downloads, files %v", p, dup, starter.count(), listDir(t, filepath.Join(dir, "List")))
		}
	}
}
