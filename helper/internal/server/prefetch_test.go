package server

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vidgrab/internal/core"
)

// fakeReader stands in for PrefetchInfo. It records each read, and with block set every read
// waits for a value on release or for its ctx to end, so tests decide when one finishes.
type fakeReader struct {
	mu          sync.Mutex
	calls       []string
	cookies     []bool
	cancelled   []string
	inFlight    int
	maxInFlight int
	block       bool
	release     chan struct{}
	// result answers a finished read; loadable JSON fetched now when nil
	result func(url string) (map[string]any, time.Time, error)
}

func newReader(block bool) *fakeReader {
	return &fakeReader{block: block, release: make(chan struct{})}
}

func (r *fakeReader) read(ctx context.Context, url string, cookies bool) (map[string]any, time.Time, error) {
	r.mu.Lock()
	r.calls = append(r.calls, url)
	r.cookies = append(r.cookies, cookies)
	r.inFlight++
	r.maxInFlight = max(r.maxInFlight, r.inFlight)
	result := r.result
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.inFlight--
		r.mu.Unlock()
	}()
	if r.block {
		select {
		case <-r.release:
		case <-ctx.Done():
			r.mu.Lock()
			r.cancelled = append(r.cancelled, url)
			r.mu.Unlock()
			return nil, time.Time{}, ctx.Err()
		}
	}
	if result != nil {
		return result(url)
	}
	return loadableRaw(), time.Now(), nil
}

func (r *fakeReader) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// readsOf counts the reads of url.
func (r *fakeReader) readsOf(url string) int {
	n := 0
	for _, call := range r.recorded() {
		if call == url {
			n++
		}
	}
	return n
}

func (r *fakeReader) wasCancelled(url string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.cancelled, url)
}

// slowReader answers loadable JSON after delay (or when ctx ends) and counts its calls.
type slowReader struct {
	delay     time.Duration
	calls     atomic.Int32
	cancelled atomic.Int32
	inFlight  atomic.Int32
	maxSeen   atomic.Int32
}

func (r *slowReader) read(ctx context.Context, _ string, _ bool) (map[string]any, time.Time, error) {
	r.calls.Add(1)
	n := r.inFlight.Add(1)
	for {
		m := r.maxSeen.Load()
		if n <= m || r.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	defer r.inFlight.Add(-1)
	at := time.Now()
	select {
	case <-time.After(r.delay):
	case <-ctx.Done():
		r.cancelled.Add(1)
		return nil, time.Time{}, ctx.Err()
	}
	return loadableRaw(), at, nil
}

// withReader turns read-ahead on with r.
func withReader(r *fakeReader) queueOpt {
	return func(c *QueueConfig) { c.PrefetchInfo = r.read }
}

// noSettle drops the PrefetchSettle wait, so tests need not sleep through it.
func noSettle(q *JobQueue) *JobQueue {
	q.mu.Lock()
	q.prefetchSettle = 0
	q.mu.Unlock()
	return q
}

// serial reads two jobs ahead, one at a time, the counts the tests of read-ahead's rules are
// written for; TestPrefetchReadsAheadTwoAtATime covers the defaults.
func serial(q *JobQueue) *JobQueue {
	q.mu.Lock()
	q.prefetchDepth, q.prefetchParallel, q.prefetchKeep = 2, 1, 4
	q.mu.Unlock()
	return q
}

// progressLine is the first download progress, which tells read-ahead the run is past its
// extraction.
const progressLine = `YTDLP_PROGRESS {"status": "downloading", "_percent": 1.0}`

// progressStarter hands out processes that report progress at once and run until finished or
// killed.
func progressStarter() *fakeStarter {
	return &fakeStarter{factory: func() *fakeProc { return newFakeProc([]string{progressLine}, 0, true) }}
}

// countVideoInfo makes VideoInfo answer loadable JSON and counts its calls.
func countVideoInfo(n *atomic.Int32) queueOpt {
	return func(c *QueueConfig) {
		c.VideoInfo = func(context.Context, string, bool) (map[string]any, time.Time, error) {
			n.Add(1)
			return loadableRaw(), time.Now(), nil
		}
	}
}

// held returns the URL of each job with an entry in the read-ahead holding, mapped to whether
// its read has finished with usable details.
func held(q *JobQueue) map[string]bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := map[string]bool{}
	for j, p := range q.prefetches {
		out[j.url] = p.info != nil
	}
	return out
}

// queueVideos creates one job per video, in order, and returns their ids.
func queueVideos(t *testing.T, q *JobQueue, opts core.JobOptions, ids ...string) []string {
	t.Helper()
	var out []string
	for _, id := range ids {
		out = append(out, create(t, q, watchURL(id), opts))
	}
	return out
}

// settled waits a moment for goroutines that should not run, so a test can check they didn't.
func settled() { time.Sleep(50 * time.Millisecond) }

// fakeIDs returns n well-formed video ids.
func fakeIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("aaaaaaaaa%02d", i)
	}
	return ids
}

// titleByID names each video "T" + its id, as a playlist listing would.
func titleByID(url string) string {
	_, id, _ := strings.Cut(url, "v=")
	return "T" + id
}

func waitAll(t *testing.T, q *JobQueue, jobs []string, want string) {
	t.Helper()
	waitFor(t, func() bool {
		for _, id := range jobs {
			if status(t, q, id) != want {
				return false
			}
		}
		return true
	})
}

func TestPrefetchReadsTheNextTwoOneAtATime(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	queueVideos(t, q, defaults(), videos...)
	waitFor(t, func() bool { return starter.count() == 1 && len(reader.recorded()) == 1 })
	settled()
	if calls := reader.recorded(); !slices.Equal(calls, []string{watchURL(videos[1])}) {
		t.Fatalf("reads %v, want only the next job's while it runs", calls)
	}
	reader.release <- struct{}{}
	waitFor(t, func() bool { return len(reader.recorded()) == 2 })
	reader.release <- struct{}{}
	waitFor(t, func() bool { h := held(q); return h[watchURL(videos[1])] && h[watchURL(videos[2])] })
	settled()
	// The fourth job is past PrefetchDepth
	if calls := reader.recorded(); len(calls) != 2 || calls[1] != watchURL(videos[2]) || len(held(q)) != 2 {
		t.Fatalf("reads %v, held %v", calls, held(q))
	}
	reader.mu.Lock()
	most := reader.maxInFlight
	reader.mu.Unlock()
	if most != 1 {
		t.Fatalf("%d reads at once, want 1", most)
	}
	// The first job finishing moves the window on: the next job takes its entry and the fourth
	// is read
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 && len(reader.recorded()) == 3 })
	if h := held(q); len(h) != 2 || h[watchURL(videos[1])] {
		t.Fatalf("held %v after the second job started", h)
	}
	reader.release <- struct{}{}
}

func TestPrefetchReadsAheadTwoAtATime(t *testing.T) {
	// The defaults: the next PrefetchDepth jobs, PrefetchParallel reads at once, each job's view
	// saying where its read stands
	reader := newReader(true)
	starter := progressStarter()
	q := noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader)))
	ids := queueVideos(t, q, defaults(), videos...)
	details := func(id string) string {
		view, err := q.Snapshot(id)
		if err != nil {
			t.Fatal(err)
		}
		return view.Details
	}
	waitFor(t, func() bool { return starter.count() == 1 && len(reader.recorded()) == PrefetchParallel })
	settled()
	if calls := reader.recorded(); len(calls) != 2 || !slices.Contains(calls, watchURL(videos[1])) || !slices.Contains(calls, watchURL(videos[2])) {
		t.Fatalf("reads %v, want the next two jobs' at once", calls)
	}
	if got := []string{details(ids[0]), details(ids[1]), details(ids[2]), details(ids[3])}; !slices.Equal(got,
		[]string{"", DetailsReading, DetailsReading, ""}) {
		t.Fatalf("details %q while the first two reads run", got)
	}
	// A finished read frees its place for the last job
	reader.release <- struct{}{}
	waitFor(t, func() bool { return len(reader.recorded()) == 3 })
	reader.release <- struct{}{}
	reader.release <- struct{}{}
	waitFor(t, func() bool {
		return details(ids[1]) == DetailsReady && details(ids[2]) == DetailsReady && details(ids[3]) == DetailsReady
	})
	for _, id := range ids[1:] {
		if d := details(id); d != DetailsReady {
			t.Fatalf("details %q once read, want ready", d)
		}
	}
	reader.mu.Lock()
	most := reader.maxInFlight
	reader.mu.Unlock()
	if most != PrefetchParallel {
		t.Fatalf("%d reads at once, want %d", most, PrefetchParallel)
	}
	// The job that starts takes its details and stops reporting them
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 })
	if h := held(q); len(h) != 2 || h[watchURL(videos[1])] || details(ids[1]) != "" {
		t.Fatalf("held %v, details %q after the second job started", h, details(ids[1]))
	}
}

func TestPrefetchWaitsForTheRunningJobsExtraction(t *testing.T) {
	// A run still extracting its video gets no read beside it
	reader := newReader(false)
	starter := newBlockingStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return starter.count() == 1 })
	settled()
	if n := len(reader.recorded()); n != 0 {
		t.Fatalf("%d reads while the running job extracts", n)
	}
	starter.proc(0).emit(`YTDLP_FORMAT {"format_id": "18", "ext": "mp4", "vcodec": "avc1", "acodec": "mp4a.40.2"}`)
	waitFor(t, func() bool { return held(q)[watchURL(videos[1])] })
	starter.proc(0).finish(0)
}

func TestPrefetchWaitsForTheWindowToSettle(t *testing.T) {
	reader := newReader(false)
	starter := progressStarter()
	q := makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))
	q.mu.Lock()
	q.prefetchSettle = 200 * time.Millisecond
	q.mu.Unlock()
	start := time.Now()
	queueVideos(t, q, defaults(), videos[0], videos[1])
	// Nothing else happens in the queue, so the wake-up alone starts the read
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	if waited := time.Since(start); waited < 200*time.Millisecond {
		t.Fatalf("read after %s, before the window settled", waited)
	}
}

func TestQueuedJobStartsFromItsPrefetch(t *testing.T) {
	// The ask policy needs a title the jobs don't have: the first job reads it through
	// VideoInfo, the second has it from the read ahead
	withChildTemp(t)
	var fetches atomic.Int32
	reader := newReader(false)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader), countVideoInfo(&fetches))))
	opts := defaults()
	opts.FileExists = core.FileExistsAsk
	ids := queueVideos(t, q, opts, videos[0], videos[1])
	waitFor(t, func() bool { return held(q)[watchURL(videos[1])] })
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 })
	args := starter.proc(1).args
	if fetches.Load() != 1 || !slices.Contains(args, "--load-info-json") || slices.Contains(args, watchURL(videos[1])) {
		t.Fatalf("%d VideoInfo calls, args %v", fetches.Load(), args)
	}
	if job := snapshot(t, q, ids[1]); str(job.Title) != "Clip" {
		t.Fatalf("title %q", str(job.Title))
	}
	if len(held(q)) != 0 {
		t.Fatalf("held %v after the job took its entry", held(q))
	}
	starter.proc(1).finish(0)
	waitFor(t, func() bool { return status(t, q, ids[1]) == StatusComplete })
}

func TestJobWaitsForItsPrefetchInFlight(t *testing.T) {
	withChildTemp(t)
	var fetches atomic.Int32
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader), countVideoInfo(&fetches))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return status(t, q, ids[0]) == StatusComplete })
	settled()
	if starter.count() != 1 {
		t.Fatal("the job started before its read ahead finished")
	}
	reader.release <- struct{}{}
	waitFor(t, func() bool { return starter.count() == 2 })
	if args := starter.proc(1).args; !slices.Contains(args, "--load-info-json") || fetches.Load() != 0 {
		t.Fatalf("%d VideoInfo calls, args %v", fetches.Load(), args)
	}
	starter.proc(1).finish(0)
}

func TestPauseWhileWaitingForPrefetchStopsTheRead(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return status(t, q, ids[1]) == StatusDownloading })
	if _, err := q.Pause(ids[1]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return q.WaitIdle(0) })
	if !reader.wasCancelled(watchURL(videos[1])) || starter.count() != 1 || status(t, q, ids[1]) != StatusPaused {
		t.Fatalf("cancelled %v, %d runs, status %s", reader.cancelled, starter.count(), status(t, q, ids[1]))
	}
}

func TestJobDoesNotWaitOnAReadUnderOtherCookies(t *testing.T) {
	// The settings change starts the job and flips cookies at once: its read can't be used, so
	// it is cancelled rather than waited for
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	settings := core.DefaultSettings()
	settings.Concurrency = 2
	settings.Cookies = true
	q.ApplySettings(settings)
	waitFor(t, func() bool { return starter.count() == 2 })
	if !reader.wasCancelled(watchURL(videos[1])) || slices.Contains(starter.proc(1).args, "--load-info-json") {
		t.Fatalf("cancelled %v, args %v", reader.cancelled, starter.proc(1).args)
	}
}

func TestPrefetchFreedWhenTheJobLeavesTheQueue(t *testing.T) {
	for _, tc := range []struct {
		name     string
		inFlight bool
		action   func(q *JobQueue, id string) error
	}{
		{"pause in flight", true, func(q *JobQueue, id string) error { _, err := q.Pause(id); return err }},
		{"cancel in flight", true, func(q *JobQueue, id string) error { _, err := q.Cancel(id); return err }},
		{"pause held", false, func(q *JobQueue, id string) error { _, err := q.Pause(id); return err }},
		{"cancel and remove held", false, func(q *JobQueue, id string) error {
			if _, err := q.Cancel(id); err != nil {
				return err
			}
			return q.Remove(id)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := newReader(true)
			starter := progressStarter()
			q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
			ids := queueVideos(t, q, defaults(), videos[0], videos[1], videos[2])
			url := watchURL(videos[1])
			waitFor(t, func() bool { return len(reader.recorded()) == 1 })
			if !tc.inFlight {
				reader.release <- struct{}{}
				waitFor(t, func() bool { return held(q)[url] })
			}
			if err := tc.action(q, ids[1]); err != nil {
				t.Fatal(err)
			}
			if _, ok := held(q)[url]; ok {
				t.Fatalf("held %v after %s", held(q), tc.name)
			}
			if tc.inFlight {
				waitFor(t, func() bool { return reader.wasCancelled(url) })
			}
			// The window moves on to the job after it
			waitFor(t, func() bool { return slices.Contains(reader.recorded(), watchURL(videos[2])) })
			reader.release <- struct{}{}
		})
	}
}

func TestFinishedReadIsKeptWhenAnEarlierJobComesBack(t *testing.T) {
	// Resuming an earlier job pushes the last one out of the window; its finished read stays,
	// so toggling never reads it again
	reader := newReader(false)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos...)
	waitFor(t, func() bool { return len(held(q)) == 2 })
	if _, err := q.Pause(ids[1]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { h := held(q); return h[watchURL(videos[2])] && h[watchURL(videos[3])] })
	for range 3 {
		if _, err := q.Resume(ids[1]); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { h := held(q); return h[watchURL(videos[1])] && h[watchURL(videos[3])] })
		if _, err := q.Pause(ids[1]); err != nil {
			t.Fatal(err)
		}
	}
	if n := reader.readsOf(watchURL(videos[3])); n != 1 || len(held(q)) > q.prefetchKeep {
		t.Fatalf("the last job was read %d times, held %v", n, held(q))
	}
}

func TestPrefetchSkipsJobsThatEndAtTheirFile(t *testing.T) {
	// A known title and an existing file end the job without yt-dlp, so reading it ahead
	// would add an extraction per job at the pace such jobs free their slot
	for _, name := range []string{core.FileExistsSkip, core.FileExistsAsk} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ids := fakeIDs(10)
			for _, id := range ids[1:] {
				if err := os.WriteFile(filepath.Join(dir, "T"+id+".mp4"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			reader := &slowReader{delay: 300 * time.Millisecond}
			starter := progressStarter()
			q := serial(noSettle(makeQueue(t, dir, starter, withConcurrency(0), func(c *QueueConfig) {
				c.TitleLookup = titleByID
				c.PrefetchInfo = reader.read
			})))
			var jobs []string
			for _, id := range ids {
				jobs = append(jobs, create(t, q, watchURL(id), policy(name)))
			}
			want := StatusComplete
			if name == core.FileExistsAsk {
				want = StatusWaiting
			}
			start := time.Now()
			q.SetConcurrency(2)
			waitAll(t, q, jobs[1:], want)
			if took := time.Since(start); reader.calls.Load() != 0 || took > 250*time.Millisecond {
				t.Fatalf("%d reads, %s for jobs that need no yt-dlp", reader.calls.Load(), took)
			}
			waitFor(t, func() bool { return starter.count() == 1 })
			starter.proc(0).finish(0)
		})
	}
}

func TestWaitingJobKeepsItsDetailsForTheDecision(t *testing.T) {
	withChildTemp(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Clip.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader := newReader(false)
	starter := progressStarter()
	var fetches atomic.Int32
	q := serial(noSettle(makeQueue(t, dir, starter, withConcurrency(1), withReader(reader), countVideoInfo(&fetches))))
	first := create(t, q, watchURL(videos[0]), defaults())
	waiting := create(t, q, watchURL(videos[1]), policy(core.FileExistsAsk))
	last := create(t, q, watchURL(videos[2]), defaults())
	waitFor(t, func() bool { return len(held(q)) == 2 })
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return status(t, q, first) == StatusComplete })
	waitFor(t, func() bool { return status(t, q, waiting) == StatusWaiting && status(t, q, last) == StatusDownloading })
	if _, err := q.Resolve(waiting, core.FileExistsReplace); err != nil {
		t.Fatal(err)
	}
	starter.proc(1).finish(0)
	waitFor(t, func() bool { return starter.count() == 3 })
	if n := reader.readsOf(watchURL(videos[1])); n != 1 || fetches.Load() != 0 || !slices.Contains(starter.proc(2).args, "--load-info-json") {
		t.Fatalf("%d reads, %d VideoInfo calls, args %v", n, fetches.Load(), starter.proc(2).args)
	}
	starter.proc(2).finish(0)
}

func TestStalePrefetchIsNotUsed(t *testing.T) {
	withChildTemp(t)
	for name, age := range map[string]time.Duration{
		"too old when read": PrefetchMaxAge + time.Minute,
		// Kept for a moment, then freed by its expiry
		"expires while held": PrefetchMaxAge - 100*time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			reader := newReader(false)
			reader.result = func(string) (map[string]any, time.Time, error) {
				return loadableRaw(), time.Now().Add(-age), nil
			}
			starter := progressStarter()
			q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
			queueVideos(t, q, defaults(), videos[0], videos[1])
			waitFor(t, func() bool { return len(reader.recorded()) == 1 })
			waitFor(t, func() bool { return len(held(q)) == 0 })
			settled()
			// Not read again: the job reads its details itself when it starts
			starter.proc(0).finish(0)
			waitFor(t, func() bool { return starter.count() == 2 })
			if args := starter.proc(1).args; last(args) != watchURL(videos[1]) || len(reader.recorded()) != 1 {
				t.Fatalf("reads %v, args %v", reader.recorded(), args)
			}
			starter.proc(1).finish(0)
		})
	}
}

func TestAwaitPrefetchRefusesStaleOrOtherCookies(t *testing.T) {
	q := makeQueue(t, t.TempDir(), newBlockingStarter())
	j := newJob(watchURL(videos[0]), videos[0], defaults(), t.TempDir(), "", "", "")
	ready := func(cookies bool, at time.Time) *prefetch {
		p := &prefetch{cookies: cookies, cancel: func() {}, done: make(chan struct{}), info: &videoJSON{raw: loadableRaw(), at: at}}
		close(p.done)
		return p
	}
	if q.awaitPrefetch(j, 1, ready(false, time.Now().Add(-PrefetchMaxAge-time.Second)), false) != nil {
		t.Fatal("a stale read ahead was used")
	}
	if q.awaitPrefetch(j, 1, ready(false, time.Now()), true) != nil {
		t.Fatal("a read ahead under other cookies was used")
	}
	old := ready(false, time.Now())
	q.clearPrefetched()
	if q.awaitPrefetch(j, 1, old, false) != nil {
		t.Fatal("a read ahead from before a yt-dlp update was used")
	}
	// A read started after the update carries the new generation
	fresh := ready(false, time.Now())
	fresh.gen = 1
	if info := q.awaitPrefetch(j, 1, fresh, false); info == nil || j.title != "Clip" {
		t.Fatalf("a fresh read ahead was refused (title %q)", j.title)
	}
}

func TestCookiesChangeReadsAgainUnderTheNewSetting(t *testing.T) {
	withChildTemp(t)
	reader := newReader(false)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return held(q)[watchURL(videos[1])] })
	settings := core.DefaultSettings()
	settings.Concurrency = 1
	settings.Cookies = true
	q.ApplySettings(settings)
	waitFor(t, func() bool { return len(reader.recorded()) == 2 && held(q)[watchURL(videos[1])] })
	reader.mu.Lock()
	cookies := slices.Clone(reader.cookies)
	reader.mu.Unlock()
	if !slices.Equal(cookies, []bool{false, true}) {
		t.Fatalf("read with cookies %v", cookies)
	}
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 })
	if args := starter.proc(1).args; !slices.Contains(args, "--load-info-json") || !slices.Contains(args, "--cookies-from-browser") {
		t.Fatalf("args %v", args)
	}
	starter.proc(1).finish(0)
}

func TestPrefetchErrorLeavesJobWorking(t *testing.T) {
	reader := newReader(false)
	reader.result = func(string) (map[string]any, time.Time, error) {
		return nil, time.Time{}, &core.YtDlpError{Message: "ERROR: [youtube] abc: Video unavailable"}
	}
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1], videos[2])
	// Both jobs in the window are tried once each, and neither again
	waitFor(t, func() bool { return len(reader.recorded()) == 2 })
	settled()
	if n := len(reader.recorded()); n != 2 || len(held(q)) != 0 {
		t.Fatalf("%d reads, held %v", n, held(q))
	}
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 })
	starter.proc(1).finish(0)
	waitFor(t, func() bool { return status(t, q, ids[1]) == StatusComplete })
	if job := snapshot(t, q, ids[1]); job.Warning != "" || last(starter.proc(1).args) != watchURL(videos[1]) {
		t.Fatalf("warning %q, args %v", job.Warning, starter.proc(1).args)
	}
}

func TestBotCheckPausesPrefetch(t *testing.T) {
	reader := newReader(false)
	reader.result = func(string) (map[string]any, time.Time, error) {
		return nil, time.Time{}, &core.YtDlpError{Message: "Sign in to confirm you're not a bot"}
	}
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	queueVideos(t, q, defaults(), videos...)
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	settled()
	// The window moving on would read the next two, but read-ahead is backing off
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return starter.count() == 2 })
	settled()
	q.mu.Lock()
	until, wake := q.prefetchPausedUntil, q.prefetchWake != nil
	q.mu.Unlock()
	if n := len(reader.recorded()); n != 1 || time.Until(until) < PrefetchBackoff-time.Minute {
		t.Fatalf("%d reads, paused until %v", n, until)
	}
	// Read-ahead comes back by itself once the backoff ends
	if !wake {
		t.Fatal("no wake-up for the end of the backoff")
	}
	q.Shutdown()
	q.mu.Lock()
	wake = q.prefetchWake != nil
	q.mu.Unlock()
	if wake {
		t.Fatal("the wake-up outlived Shutdown")
	}
}

func TestThrottled(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"Sign in to confirm you’re not a bot. Use --cookies-from-browser or --cookies for the authentication.", true},
		{"Sign in to confirm you're not a bot. This helps protect our community. Learn more", true},
		{"Video unavailable. This content isn't available, try again later. The current session has been rate-limited by YouTube for up to an hour.", true},
		{"Unable to download webpage: HTTP Error 429: Too Many Requests (caused by <HTTPError 429: Too Many Requests>)", true},
		{"Video unavailable. YouTube is requiring a captcha challenge before playback", true},
		{"Unable to download API page: HTTP Error 403: Forbidden (caused by <HTTPError 403: Forbidden>)", false},
		{"This content isn't available, try again later.", false},
		{"Sign in to confirm your age. This video may be inappropriate for some users.", false},
		{"Private video. Sign in if you've been granted access to this video", false},
		{"Video unavailable. This video is not available", false},
	} {
		if got := throttled(&core.YtDlpError{Message: core.CleanError("ERROR: [youtube] dQw4w9WgXcQ: " + tc.text)}); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.text, got, tc.want)
		}
	}
	if !throttled(&core.YtDlpError{Message: "yt-dlp exited with code 1", Detail: "ERROR: HTTP Error 429: Too Many Requests"}) {
		t.Error("a 429 in the output's tail was missed")
	}
	if throttled(&core.YtDlpTimeout{YtDlpError: core.YtDlpError{Message: "YouTube took too long to answer"}}) {
		t.Error("a timeout counts as throttled")
	}
}

func TestNoPrefetchWithoutARunningDownload(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(0), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1], videos[2])
	settled()
	if n := len(reader.recorded()); n != 0 {
		t.Fatalf("%d reads with no download running", n)
	}
	q.SetConcurrency(1)
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	// With no run left the read in flight stops
	q.SetConcurrency(0)
	if _, err := q.Pause(ids[0]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return q.WaitIdle(0) && reader.wasCancelled(watchURL(videos[1])) && len(held(q)) == 0 })
}

func TestPrefetchDoesNotCountAsBusy(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	if _, err := q.Pause(ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Pause(ids[0]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return q.WaitIdle(0) })
	if q.Busy() || q.Running() {
		t.Fatal("paused jobs with read-ahead counted as busy")
	}
}

func TestHoldPausesPrefetchAndUpdateClearsIt(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(2), withReader(reader))))
	queueVideos(t, q, defaults(), videos...)
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	// Hold returns only once the read in flight it cancelled has stopped
	release := q.Hold()
	q.mu.Lock()
	running := len(q.readers) != 0
	q.mu.Unlock()
	if !reader.wasCancelled(watchURL(videos[2])) || len(held(q)) != 0 || running {
		t.Fatalf("cancelled %v, held %v, still reading %v", reader.cancelled, held(q), running)
	}
	release()
	waitFor(t, func() bool { return len(reader.recorded()) == 2 })
	reader.release <- struct{}{}
	waitFor(t, func() bool { return held(q)[watchURL(videos[2])] })
	// A hold with nothing updated (an update refused, or yt-dlp already current) keeps what was
	// read
	release = q.Hold()
	release()
	settled()
	if h := held(q); !h[watchURL(videos[2])] || reader.readsOf(watchURL(videos[2])) != 2 {
		t.Fatalf("held %v, reads %v after a hold", h, reader.recorded())
	}
	q.clearPrefetched()
	if h := held(q); h[watchURL(videos[2])] {
		t.Fatalf("held %v after a yt-dlp update", h)
	}
	waitFor(t, func() bool { return reader.readsOf(watchURL(videos[2])) == 3 })
	reader.release <- struct{}{}
}

func TestHoldDoesNotWaitForAReadItsRunTook(t *testing.T) {
	reader := newReader(true)
	starter := progressStarter()
	q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
	ids := queueVideos(t, q, defaults(), videos[0], videos[1])
	waitFor(t, func() bool { return len(reader.recorded()) == 1 })
	starter.proc(0).finish(0)
	waitFor(t, func() bool { return status(t, q, ids[1]) == StatusDownloading })
	returned := make(chan func())
	go func() { returned <- q.Hold() }()
	select {
	case release := <-returned:
		release()
	case <-time.After(time.Second):
		reader.release <- struct{}{}
		(<-returned)()
		t.Fatal("Hold waited for a read its run had taken")
	}
	reader.release <- struct{}{}
}

func TestPauseAllStartsNoReads(t *testing.T) {
	// The popup's Pause all pauses queued jobs in order, then the running one; with the
	// default PrefetchSettle the moving window starts nothing past the first reads
	const n = 30
	reader := &slowReader{delay: time.Hour}
	starter := progressStarter()
	q := makeQueue(t, t.TempDir(), starter, withConcurrency(1), func(c *QueueConfig) { c.PrefetchInfo = reader.read })
	var jobs []string
	for _, id := range fakeIDs(n) {
		jobs = append(jobs, create(t, q, watchURL(id), defaults()))
	}
	waitFor(t, func() bool { return reader.calls.Load() == PrefetchParallel })
	for _, id := range jobs[1:] {
		if _, err := q.Pause(id); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := q.Pause(jobs[0]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return q.WaitIdle(0) })
	time.Sleep(PrefetchSettle + 100*time.Millisecond)
	if reader.calls.Load() != PrefetchParallel {
		t.Fatalf("pause all started %d reads", reader.calls.Load())
	}
}

func TestSettlingRunKeepsTheNextJobsRead(t *testing.T) {
	// A pause elsewhere, between one run settling and the next starting, used to see no run and
	// free every read
	withChildTemp(t)
	for range 50 {
		func() {
			reader := newReader(false)
			starter := progressStarter()
			q := serial(noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(1), withReader(reader))))
			ids := queueVideos(t, q, defaults(), videos...)
			waitFor(t, func() bool { return len(held(q)) == 2 })
			stop, done := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				for {
					select {
					case <-stop:
						return
					default:
					}
					// The 4th job is outside the window; its status is put back by hand so no
					// scheduleLocked runs here
					_, _ = q.Pause(ids[3])
					q.mu.Lock()
					q.jobs[ids[3]].status = StatusQueued
					q.mu.Unlock()
				}
			}()
			starter.proc(0).finish(0)
			waitFor(t, func() bool { return starter.count() == 2 })
			close(stop)
			<-done
			if !slices.Contains(starter.proc(1).args, "--load-info-json") {
				t.Fatal("the next job lost its finished read while the last run settled")
			}
			starter.proc(1).finish(0)
		}()
	}
}

func TestPrefetchStress(t *testing.T) {
	// Random actions against a queue with fast reads, for the race detector and the holding's
	// invariants: within PrefetchKeep, only queued or waiting jobs, at most PrefetchParallel reads at once
	if testing.Short() {
		t.Skip("stress")
	}
	withChildTemp(t)
	reader := &slowReader{delay: 3 * time.Millisecond}
	starter := &fakeStarter{}
	starter.factory = func() *fakeProc {
		p := newFakeProc([]string{progressLine}, 0, true)
		code, wait := rand.Intn(2), time.Duration(5+rand.Intn(25))*time.Millisecond
		go func() {
			time.Sleep(wait)
			p.finish(code)
		}()
		return p
	}
	var fetches atomic.Int32
	q := noSettle(makeQueue(t, t.TempDir(), starter, withConcurrency(2), func(c *QueueConfig) { c.PrefetchInfo = reader.read },
		countVideoInfo(&fetches)))
	ids := fakeIDs(40)
	var mu sync.Mutex
	var jobs []string
	pick := func(r *rand.Rand) string {
		mu.Lock()
		defer mu.Unlock()
		if len(jobs) == 0 {
			return ""
		}
		return jobs[r.Intn(len(jobs))]
	}
	var violations atomic.Int32
	stop := make(chan struct{})
	var wg sync.WaitGroup
	worker := func(seed int64) {
		defer wg.Done()
		r := rand.New(rand.NewSource(seed))
		for {
			select {
			case <-stop:
				return
			default:
			}
			switch r.Intn(14) {
			case 0, 1, 2:
				opts := defaults()
				if r.Intn(3) == 0 {
					opts.FileExists = core.FileExistsAsk
				}
				if views, err := q.Create(watchURL(ids[r.Intn(len(ids))]), opts, nil); err == nil {
					mu.Lock()
					jobs = append(jobs, views[0].ID)
					mu.Unlock()
				}
			case 3, 4:
				_, _ = q.Pause(pick(r))
			case 5, 6:
				_, _ = q.Resume(pick(r))
			case 7:
				_, _ = q.Cancel(pick(r))
			case 8:
				_, _ = q.Retry(pick(r))
			case 9:
				release := q.Hold()
				if r.Intn(2) == 0 {
					q.clearPrefetched()
				}
				release()
			case 10:
				s := core.DefaultSettings()
				s.Concurrency = 1 + r.Intn(3)
				s.Cookies = r.Intn(4) == 0
				q.ApplySettings(s)
			case 11:
				_ = q.Remove(pick(r))
			case 12:
				q.ClearFinished(true)
			case 13:
				_, _ = q.Resolve(pick(r), core.FileExistsReplace)
			}
			q.mu.Lock()
			if len(q.prefetches) > q.prefetchKeep {
				violations.Add(1)
			}
			for j, p := range q.prefetches {
				if q.jobs[j.id] != j || (j.status != StatusQueued && j.status != StatusWaiting) || p.dropped {
					violations.Add(1)
				}
			}
			q.mu.Unlock()
			time.Sleep(time.Duration(r.Intn(300)) * time.Microsecond)
		}
	}
	for w := range 6 {
		wg.Add(1)
		go worker(int64(w) + 1)
	}
	time.Sleep(2 * time.Second)
	close(stop)
	wg.Wait()
	q.Shutdown()
	if !q.WaitIdle(5 * time.Second) {
		t.Fatal("queue not idle after Shutdown")
	}
	q.mu.Lock()
	left, exit, wake := len(q.prefetches), len(q.readers) != 0, q.prefetchWake
	q.mu.Unlock()
	if left != 0 || exit || wake != nil || reader.maxSeen.Load() > PrefetchParallel || violations.Load() != 0 || reader.inFlight.Load() != 0 {
		t.Fatalf("left %d, reading %v, wake %v, most at once %d, violations %d, in flight %d",
			left, exit, wake != nil, reader.maxSeen.Load(), violations.Load(), reader.inFlight.Load())
	}
}
