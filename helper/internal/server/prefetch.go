// Read-ahead of queued jobs' details. While downloads hold the slots, the next queued jobs
// have their -J JSON read one at a time, so a job that gets a slot loads it (see
// core.LoadInfoArgs) and starts at once instead of spending several seconds on yt-dlp's own
// extraction first.

package server

import (
	"context"
	"errors"
	"log"
	"regexp"
	"slices"
	"time"

	"vidgrab/internal/core"
)

// PrefetchDepth is how many of the next queued jobs are read ahead. Reads go one at a time and
// only this far ahead, since YouTube answers a burst of extractions from one address with its
// bot check ("Sign in to confirm you're not a bot") or HTTP 429, and that refuses the
// downloads themselves too. Two covers the next job of each of the usual two slots, and one at
// a time keeps the extra requests to about the pace a slot frees up at.
const PrefetchDepth = 2

// PrefetchKeep bounds the details held at once, read or being read. A read is kept when its
// job drops out of the next PrefetchDepth (an earlier job resumed, or one went waiting), so it
// is not read again, but each is 0.5-1.5 MB of JSON and several times that decoded.
const PrefetchKeep = 4

// PrefetchMaxAge is how long a job's details read ahead are kept for its run. Half of
// InfoMaxAge, so a job that starts just before the end still loads JSON well inside it.
const PrefetchMaxAge = 30 * time.Minute

// PrefetchBackoff is how long read-ahead stops after YouTube refused one with its bot check or
// a rate limit (see throttledRe), so the extra requests do not keep the address flagged while
// the queue's own downloads still need it.
const PrefetchBackoff = 5 * time.Minute

// PrefetchSettle is how long the next jobs must stay the same before a read starts. Pause all
// pauses queued jobs one by one, and each pause moves the window on; without the wait each
// step would start a yt-dlp only to cancel it at the next.
const PrefetchSettle = time.Second

// throttledRe matches YouTube refusing an extraction for coming too often, in the texts yt-dlp
// (2026.10-2026.11) reports: the bot check ("Sign in to confirm you're not a bot", either
// apostrophe), the captcha it sometimes asks for instead, "rate-limited by YouTube for up to an
// hour" and HTTP 429. "Sign in to confirm your age" is about the video, not the rate, so it is
// left out.
var throttledRe = regexp.MustCompile(`(?i)not a bot|captcha|HTTP Error 429|too many requests|rate[- ]limit`)

// prefetch is one job's details read ahead of its run, under the cookies setting of the time.
// info is set (under q.mu) before done closes, and stays nil when the read failed, was stopped
// or skipped, or gave JSON a download can't load. dropped marks an entry let go while still
// being read, so its result is thrown away.
type prefetch struct {
	cookies bool
	gen     uint64
	cancel  context.CancelFunc
	done    chan struct{}
	info    *videoJSON
	dropped bool
	// expiry frees a held entry PrefetchMaxAge after its fetch
	expiry *time.Timer
}

// prefetchLocked brings read-ahead in line with the queue. It runs after every change that can
// move the next jobs or allow a read: scheduleLocked calls it, as do Pause, Cancel, Hold,
// Shutdown, a run getting past its extraction, a finished read and prefetchWake.
//
// The window is the first PrefetchDepth queued jobs scheduleLocked would start next. Entries
// read under a cookies setting since changed are dropped. A read in flight is cancelled when
// its job leaves the window, or the queue is held (a yt-dlp update) or has no run left; a
// finished read stays until its job starts, leaves the queue or expires, or makes room (see
// makeRoomLocked).
//
// A new read starts for the first job in the window with no entry and no earlier attempt, but
// only when no read is in flight, the queue is not held, a run is past its extraction (so the
// read never competes with one; with a slot free the scheduler starts the job itself), the
// window has stayed the same for prefetchSettle and read-ahead is not backing off. Otherwise
// prefetchWake comes back when the wait is over. Each read's goroutine calls back here when
// done, which chains the reads one after another. The caller holds q.mu.
func (q *JobQueue) prefetchLocked() {
	if q.prefetchInfo == nil {
		return
	}
	if q.closed {
		for j := range q.prefetches {
			q.dropPrefetchLocked(j)
		}
		q.stopWakeLocked()
		return
	}
	window := q.windowLocked()
	now := time.Now()
	if !slices.Equal(window, q.prefetchWindow) {
		q.prefetchWindow, q.prefetchSince = window, now
	}
	for j, p := range q.prefetches {
		if p.cookies != q.cookies {
			q.dropPrefetchLocked(j)
		}
	}
	// runners rather than running jobs, so the moment a run settles and the next has not
	// started yet does not count as idle
	idle := q.holds > 0 || q.runners == 0
	if j := q.readingJob; j != nil && q.prefetches[j] == q.reading && (idle || !slices.Contains(window, j)) {
		q.dropPrefetchLocked(j)
	}
	if q.prefetchExit != nil || idle || !q.pastExtractionLocked() {
		return
	}
	var next *job
	for _, j := range window {
		if q.prefetches[j] == nil && !j.prefetchTried {
			next = j
			break
		}
	}
	if next == nil {
		return
	}
	at := q.prefetchSince.Add(q.prefetchSettle)
	if q.prefetchPausedUntil.After(at) {
		at = q.prefetchPausedUntil
	}
	if wait := at.Sub(now); wait > 0 {
		q.wakeLocked(wait)
		return
	}
	if q.makeRoomLocked(window) {
		q.startPrefetchLocked(next)
	}
}

// windowLocked returns the first PrefetchDepth jobs scheduleLocked would start once slots free:
// queued, not still exiting a run, not a size-limited job resuming its conversion (which
// downloads nothing), a single video, and not held back by a run of the same video and folder
// or a removal of its partials. The caller holds q.mu.
func (q *JobQueue) windowLocked() []*job {
	busy := map[cleanTarget]bool{}
	for _, j := range q.jobs {
		if j.running {
			busy[cleanTarget{j.videoID, j.outDir}] = true
		}
	}
	var window []*job
	for _, id := range q.order {
		if len(window) == PrefetchDepth {
			break
		}
		j := q.jobs[id]
		if j.status == StatusQueued && !j.running && j.sized == nil && core.IsVideoID(j.videoID) &&
			!busy[cleanTarget{j.videoID, j.outDir}] && !q.cleaningLocked(j) {
			window = append(window, j)
		}
	}
	return window
}

// pastExtractionLocked reports whether a run is past extracting its video: downloading,
// processing or converting. The caller holds q.mu.
func (q *JobQueue) pastExtractionLocked() bool {
	for _, j := range q.jobs {
		if j.running && (j.extracted || j.status == StatusProcessing || j.stage != "") {
			return true
		}
	}
	return false
}

// makeRoomLocked reports whether another entry fits under PrefetchKeep, freeing the oldest
// finished entries for jobs outside window to make room. The caller holds q.mu.
func (q *JobQueue) makeRoomLocked(window []*job) bool {
	for len(q.prefetches) >= PrefetchKeep {
		var oldest *job
		for j, p := range q.prefetches {
			if p.info != nil && !slices.Contains(window, j) && (oldest == nil || p.info.at.Before(q.prefetches[oldest].info.at)) {
				oldest = j
			}
		}
		if oldest == nil {
			return false
		}
		q.dropPrefetchLocked(oldest)
	}
	return true
}

// wakeLocked calls prefetchLocked again after d, replacing an earlier wake-up. The callback
// does nothing once the queue is closed, so a timer Shutdown could not stop in time is
// harmless. The caller holds q.mu.
func (q *JobQueue) wakeLocked(d time.Duration) {
	q.stopWakeLocked()
	var timer *time.Timer
	timer = time.AfterFunc(d, func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		// The caller's lock was held until timer was set, so this sees it
		if q.prefetchWake == timer {
			q.prefetchWake = nil
		}
		if !q.closed {
			q.prefetchLocked()
		}
	})
	q.prefetchWake = timer
}

// stopWakeLocked cancels a pending wakeLocked. The caller holds q.mu.
func (q *JobQueue) stopWakeLocked() {
	if q.prefetchWake != nil {
		q.prefetchWake.Stop()
		q.prefetchWake = nil
	}
}

// startPrefetchLocked starts reading j's details ahead on a goroutine of its own. The job's
// title and existing-file policy are read here, under q.mu, for the goroutine's check (see
// endsAtExistingFile). The caller holds q.mu and has checked that no other read is running.
func (q *JobQueue) startPrefetchLocked(j *job) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &prefetch{cookies: q.cookies, gen: q.prefetchGen, cancel: cancel, done: make(chan struct{})}
	q.prefetches[j] = p
	q.reading, q.readingJob = p, j
	j.prefetchTried = true
	exit := make(chan struct{})
	q.prefetchExit = exit
	go q.prefetch(ctx, j, p, exit, j.policy(), j.title)
}

// prefetch reads j's details for p, keeps them when they are usable, and chains the next read
// (see prefetchLocked). exit closes once q.mu is released for the last time, so Hold can wait
// for yt-dlp to be gone.
//
// A job whose run will end at its existing file with no yt-dlp at all (see endsAtExistingFile)
// is not read: such jobs free their slot at once, so reading them would add an extraction per
// job at that pace, the very burst YouTube flags. A failed read is only logged: the job's run
// reads the details itself as it would without read-ahead. A bot check or rate limit backs
// read-ahead off for PrefetchBackoff.
func (q *JobQueue) prefetch(ctx context.Context, j *job, p *prefetch, exit chan struct{}, policy, title string) {
	defer close(exit)
	var raw map[string]any
	var at time.Time
	var err error
	skip := q.endsAtExistingFile(j, policy, title)
	if !skip {
		raw, at, err = q.prefetchInfo(ctx, j.url, p.cookies)
	}
	stopped := ctx.Err() != nil
	p.cancel()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prefetchExit = nil
	q.reading, q.readingJob = nil, nil
	age := time.Since(at)
	switch {
	case skip, p.dropped, stopped:
	case err != nil:
		log.Printf("jobs: could not read %s's details ahead of its download: %v", j.videoID, err)
		if throttled(err) {
			q.prefetchPausedUntil = time.Now().Add(PrefetchBackoff)
			log.Printf("jobs: YouTube is limiting requests, so details are not read ahead for %s", PrefetchBackoff)
		}
	case p.gen != q.prefetchGen:
		// yt-dlp was updated while this read ran
	case !core.LoadableInfo(raw):
		log.Printf("jobs: %s is not a finished video, so its details read ahead are not kept", j.videoID)
	case at.IsZero() || age >= PrefetchMaxAge:
	default:
		p.info = &videoJSON{raw: raw, at: at}
		// A job that started meanwhile has taken p already, and its run frees it
		if q.prefetches[j] == p {
			p.expiry = time.AfterFunc(PrefetchMaxAge-age, func() { q.expirePrefetch(j, p) })
		}
	}
	if p.info == nil && q.prefetches[j] == p {
		delete(q.prefetches, j)
	}
	close(p.done)
	q.prefetchLocked()
}

// endsAtExistingFile reports whether checkExisting will end j's run without yt-dlp: policy
// (ask or skip) needs a check, title is known, and the predicted file is there and not known to
// be another video's. The stat runs without q.mu.
func (q *JobQueue) endsAtExistingFile(j *job, policy, title string) bool {
	if (policy != core.FileExistsAsk && policy != core.FileExistsSkip) || title == "" {
		return false
	}
	path := core.PredictFinalPath(j.options, j.outDir, title, q.ffmpeg())
	if !isRegularFile(path) {
		return false
	}
	owner, known := q.fileOwner(path)
	return !known || owner == j.videoID
}

// throttled reports whether err, a failed read of a video's details, is YouTube's bot check or
// a rate limit (see throttledRe). yt-dlp's error line is checked along with its output's tail.
func throttled(err error) bool {
	if throttledRe.MatchString(err.Error()) {
		return true
	}
	var ytErr *core.YtDlpError
	return errors.As(err, &ytErr) && throttledRe.MatchString(ytErr.Detail)
}

// expirePrefetch frees p, j's details read ahead, once PrefetchMaxAge has passed since their
// fetch, unless j has taken or dropped it meanwhile. j stays marked as tried, so read-ahead
// does not read the same video again for a job that may wait much longer still.
func (q *JobQueue) expirePrefetch(j *job, p *prefetch) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.prefetches[j] == p {
		delete(q.prefetches, j)
		p.info = nil
		log.Printf("jobs: %s's details read ahead are over %s old, so its download reads them again", j.videoID, PrefetchMaxAge)
	}
}

// dropPrefetchLocked frees j's details read ahead, cancelling the read when it is still
// running, and lets j be read ahead again later. Called when j is paused, cancelled, skipped
// or forgotten, for a read prefetchLocked stops, and to make room. The caller holds q.mu.
func (q *JobQueue) dropPrefetchLocked(j *job) {
	j.prefetchTried = false
	p := q.prefetches[j]
	if p == nil {
		return
	}
	delete(q.prefetches, j)
	p.dropped = true
	p.info = nil
	p.cancel()
	if p.expiry != nil {
		p.expiry.Stop()
	}
}

// takePrefetchLocked hands j's details read ahead, or nil, to the run starting now (see
// awaitPrefetch). The entry leaves the queue's holding, so the next job can be read ahead
// while this one downloads. The caller holds q.mu.
func (q *JobQueue) takePrefetchLocked(j *job) *prefetch {
	j.prefetchTried = false
	p := q.prefetches[j]
	if p == nil {
		return nil
	}
	delete(q.prefetches, j)
	if p.expiry != nil {
		p.expiry.Stop()
	}
	return p
}

// keepDetailsLocked holds info, details a run read under cookies, as j's entry when the run
// ended waiting for the user's decision, so the run after it (Resolve) loads them rather than
// reading the video again. The usual limits apply: fresh, loadable, current cookies and room
// under PrefetchKeep. The caller holds q.mu.
func (q *JobQueue) keepDetailsLocked(j *job, info *videoJSON, cookies bool) {
	if q.prefetchInfo == nil || q.closed || info == nil || info.at.IsZero() || cookies != q.cookies ||
		q.prefetches[j] != nil || !core.LoadableInfo(info.raw) {
		return
	}
	age := time.Since(info.at)
	if age >= PrefetchMaxAge || !q.makeRoomLocked(q.prefetchWindow) {
		return
	}
	p := &prefetch{cookies: cookies, gen: q.prefetchGen, cancel: func() {}, done: make(chan struct{}), info: info}
	close(p.done)
	p.expiry = time.AfterFunc(PrefetchMaxAge-age, func() { q.expirePrefetch(j, p) })
	q.prefetches[j] = p
	j.prefetchTried = true
}

// awaitPrefetch returns the details p read ahead for j's run, or nil when there are none the
// run can use: the read failed, was read under other cookies than the run's (cookies), before
// a yt-dlp update, or PrefetchMaxAge or more ago. A title and channel the job lacks are taken
// from them.
//
// A read the run could not use is cancelled at once rather than waited for. One still running
// when the job started is waited for rather than cancelled and started again: it has done part
// of the work, and a second extraction of the same video is one more request towards YouTube's
// limits. The wait is bounded by the read's own timeout (InfoTimeout in the server), and a
// pause, cancel or shutdown cancels the read through cancelRun, which ends it at once.
func (q *JobQueue) awaitPrefetch(j *job, runID int, p *prefetch, cookies bool) *videoJSON {
	if p == nil {
		return nil
	}
	q.mu.Lock()
	if j.stoppedRun == runID || p.cookies != cookies || p.gen != q.prefetchGen {
		q.mu.Unlock()
		p.cancel()
		return nil
	}
	j.cancelRun = p.cancel
	q.mu.Unlock()
	<-p.done
	q.mu.Lock()
	defer q.mu.Unlock()
	j.cancelRun = nil
	info := p.info
	if info == nil || p.gen != q.prefetchGen || time.Since(info.at) >= PrefetchMaxAge {
		return nil
	}
	if j.title == "" {
		j.title, _ = info.raw["title"].(string)
	}
	if j.channel == "" {
		j.channel = core.ChannelOf(info.raw)
	}
	return info
}

// clearPrefetched drops every job's details read ahead and any read still running, for after a
// yt-dlp update: a read that started before it returns into a newer prefetchGen and is thrown
// away.
func (q *JobQueue) clearPrefetched() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prefetchGen++
	for j := range q.prefetches {
		q.dropPrefetchLocked(j)
	}
}
