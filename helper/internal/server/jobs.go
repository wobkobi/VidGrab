// In-memory download queue running yt-dlp processes with a concurrency limit.

package server

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"vidgrab/internal/core"
	"vidgrab/internal/system"
)

// Job statuses, as the API reports them.
const (
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	StatusProcessing  = "processing"
	StatusPaused      = "paused"
	StatusComplete    = "complete"
	StatusError       = "error"
	StatusCancelled   = "cancelled"
	// StatusWaiting is a job whose file already exists, waiting for the user to decide (see
	// Resolve). It holds no download slot and does not count as busy.
	StatusWaiting = "waiting"
)

// DefaultGroupLimit caps how many child jobs one playlist or channel may queue until the
// group_limit setting says otherwise.
var DefaultGroupLimit = core.DefaultSettings().GroupLimit

// DefaultKeepFinished caps how many complete jobs the queue remembers until the keep_finished
// setting says otherwise; the oldest successful downloads are forgotten first and their files
// are untouched. Failed and cancelled jobs stay until cleared, and with active jobs never
// count; see pruneFinishedLocked.
var DefaultKeepFinished = core.DefaultSettings().KeepFinished

// MaxRememberedJobs caps every job the queue remembers. Past it, the oldest finished downloads
// are forgotten even when failed or cancelled; active ones never are.
const MaxRememberedJobs = 5000

// alreadyDownloaded is the warning of a job skipped because its file already exists.
const alreadyDownloaded = "Already downloaded"

// StalePartsAge is how old a leftover partial file must be before the startup sweep deletes it
// (see SweepStaleParts).
const StalePartsAge = 24 * time.Hour

// maxLineBytes bounds one line of yt-dlp output; anything longer is cut, never buffered.
const maxLineBytes = 1 << 20

// InfoMaxAge is how old a video's -J JSON may be for its download to load it (see
// core.LoadInfoArgs) instead of extracting the video again. YouTube's format URLs stop working
// at their expire= time, about 6 hours after extraction, and a download keeps using them for as
// long as it runs, so loading only JSON under an hour old leaves 5 hours for the download
// itself. Older JSON is never loaded: the download extracts from the URL as it would without it.
const InfoMaxAge = time.Hour

var (
	// Leftovers of an interrupted download: .part/.ytdl files and per-format intermediates such
	// as "Title [id].f137.mp4" that only exist until the merge finishes. The classes spell out
	// a Unicode \w so non-ASCII extensions match too. A size-limited job adds
	// its working "Title [id].<tag>.source.mp4" and the "Title [id].<tag>.sized.mp4" being
	// encoded
	partialRe = regexp.MustCompile(`(\.part(-Frag\d+)?|\.ytdl|\.f\d+[\p{L}\p{N}_-]*\.[\p{L}\p{N}_]+|\.temp\.[\p{L}\p{N}_]+|\.source\.[\p{L}\p{N}_]+|\.sized\.mp4)$`)
	// "%" is unsafe too because the folder becomes part of yt-dlp's output template
	unsafeNameRe  = regexp.MustCompile(`[<>:"/\\|?*%\x00-\x1f]`)
	reservedNames = func() map[string]bool {
		names := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}
		for i := 1; i <= 9; i++ {
			names[fmt.Sprintf("COM%d", i)] = true
			names[fmt.Sprintf("LPT%d", i)] = true
		}
		return names
	}()
)

// JobError is a job action that cannot be applied; Status is the HTTP code to answer with.
type JobError struct {
	Status  int
	Message string
	Detail  string
}

// Error returns Message.
func (e *JobError) Error() string { return e.Message }

// Process is one started yt-dlp run, as the queue sees it.
type Process interface {
	// Output streams the combined stdout and stderr; it reaches EOF once the process (and
	// anything holding its pipe) has exited.
	Output() io.Reader
	// Wait blocks until the process has exited and returns its exit code. It is called once,
	// after Output reached EOF.
	Wait() int
	// Pid returns the operating-system process id.
	Pid() int
}

// StartFunc starts argv (argv[0] is the yt-dlp binary) and returns the running process.
type StartFunc func(argv []string) (Process, error)

// KillFunc stops a process and everything it started.
type KillFunc func(Process)

// JobView is the API representation of a job; nil pointers marshal as null.
type JobView struct {
	ID         string          `json:"id"`
	GroupID    *string         `json:"group_id"`
	GroupTitle *string         `json:"group_title"`
	URL        string          `json:"url"`
	Title      *string         `json:"title"`
	Channel    *string         `json:"channel"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Stage      string          `json:"stage"`
	Percent    float64         `json:"percent"`
	Speed      *string         `json:"speed"`
	Eta        *string         `json:"eta"`
	Filename   *string         `json:"filename"`
	Filepath   *string         `json:"filepath"`
	Error      *string         `json:"error"`
	Detail     *string         `json:"detail"`
	Options    core.JobOptions `json:"options"`
	CreatedAt  float64         `json:"created_at"`
	// Format is the format yt-dlp picked, null until it has picked one
	Format *core.StreamFormat `json:"format"`
	// Converted is set once a size-limited job has saved a re-encode, null otherwise
	Converted *Conversion `json:"converted"`
	// Embedded is what the download puts in the file besides its streams
	Embedded Embedded `json:"embedded"`
	// Warning names a fallback the download took instead of failing (one audio track when the
	// dubs could not be listed, Opus sound left in an MP4, the default folder in place of an
	// unusable download_dir), left out when there was none
	Warning string `json:"warning,omitempty"`
	// Existing is the file already there under the name a waiting job would save, left out for
	// any other status
	Existing string `json:"existing,omitempty"`
	// Skipped is set on a job completed without downloading because its file already existed;
	// Filepath is that file
	Skipped bool `json:"skipped,omitempty"`
	// Details is "reading" while a queued job's details are read ahead of its download and
	// "ready" once they are held, left out otherwise (see prefetchLocked)
	Details string `json:"details,omitempty"`
}

// Embedded lists the subtitles, audio languages and chapters a download embeds, for the
// popup's details. A null field is not known: not asked for, or yt-dlp hasn't said yet. An
// empty one means the video had none.
type Embedded struct {
	// Subtitles are language names ("English"), as yt-dlp prints them
	Subtitles []string `json:"subtitles"`
	// Dubs are the audio tracks' language codes ("en", "es-US"), original first; empty when a
	// dubbed download found no recorded dub and kept the one track
	Dubs []string `json:"dubs"`
	// Chapters is how many chapter markers go in
	Chapters *int `json:"chapters"`
}

// Conversion is how a size-limited job re-encoded its download, for the popup's details.
type Conversion struct {
	// Codec is core.CodecH264 or core.CodecAV1; Encoder the ffmpeg encoder that wrote it
	Codec   string `json:"codec"`
	Encoder string `json:"encoder"`
	// Height is the shorter side; FPS the frame rate ceiling, which a slower source stays under
	Height    int     `json:"height"`
	FPS       float64 `json:"fps"`
	VideoKbps int     `json:"video_kbps"`
	// AudioKbps and Channels are 0 for a silent video
	AudioKbps int `json:"audio_kbps"`
	Channels  int `json:"channels"`
}

// job is one download. Empty strings stand for null in the API. url, videoID, outDir, options
// and the group fields never change after creation, so runners read them without the lock.
type job struct {
	id         string
	url        string
	kind       string
	options    core.JobOptions
	outDir     string
	videoID    string
	groupID    string
	groupTitle string
	title      string
	channel    string
	status     string
	stage      string // StageConverting while a size-limited job re-encodes, else ""
	percent    float64
	speed      string
	eta        string
	filename   string
	filepath   string
	errMsg     string
	detail     string
	createdAt  float64
	// format and converted are replaced, never changed in place, so a view can share them
	format    *core.StreamFormat
	converted *Conversion
	// embedded's slices and pointer are replaced, never changed in place, like format
	embedded Embedded
	warning  string
	// dirWarning says the download_dir asked for could not be used; set at creation and kept
	// across retries, since outDir never changes
	dirWarning string
	// existing is the file a waiting job found under its name; resolved is the decision for it
	// (core.FileExistsReplace or core.FileExistsKeep) that a run follows instead of the job's
	// file_exists policy, and approved the file the user made it for, the only one an explicit
	// replace may overwrite (see moveToFinal); skipped marks a job completed with an existing file
	existing string
	resolved string
	approved string
	skipped  bool

	// Runner bookkeeping, never serialised. running is true from dispatch until the runner
	// has recorded the outcome; runID numbers each dispatch, and stoppedRun is the run a
	// pause or cancel claimed, so that run's late output and exit code are ignored.
	process    Process
	running    bool
	runID      int
	stoppedRun int
	// sized is set once a size-limited job has downloaded its source, so a resume after a
	// pause during conversion re-encodes that file instead of starting over.
	sized *sizedState
	// cancelRun cancels a size-limited run's context (its info fetch and encoder probe); set
	// only while that run is live.
	cancelRun context.CancelFunc
	// unrenamed is a finished "Title [id].ext" a stopped run left before moving it to its final
	// name; the next run renames it even though yt-dlp reports it as already downloaded.
	unrenamed string
	// prefetchTried is set once a read-ahead of the job's details started, so a failed or
	// skipped one is not tried again while the job stays queued; cleared when the job starts or
	// leaves the queue (see dropPrefetchLocked).
	prefetchTried bool
	// details is where reading the queued job's details ahead stands, for the popup:
	// DetailsReading, DetailsReady or "" (none held)
	details string
	// extracted is set once the current run's yt-dlp is past extracting the video (it printed
	// its format or progress, or loaded the details instead); read-ahead waits for it (see
	// prefetchLocked)
	extracted bool
	// bitrate is the kbps an MP3 job's last run encoded at, its audio_bitrate resolved against
	// the source (see resolveBitrate); the view shows it in place of the one asked for. options keeps
	// what was asked, so every run resolves it afresh.
	bitrate string
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// view returns the API representation; the caller holds the queue lock.
func (j *job) view() JobView {
	return JobView{
		ID:         j.id,
		GroupID:    optional(j.groupID),
		GroupTitle: optional(j.groupTitle),
		URL:        j.url,
		Title:      optional(j.title),
		Channel:    optional(j.channel),
		Kind:       j.kind,
		Status:     j.status,
		Stage:      j.stage,
		Percent:    j.percent,
		Speed:      optional(j.speed),
		Eta:        optional(j.eta),
		Filename:   optional(j.filename),
		Filepath:   optional(j.filepath),
		Error:      optional(j.errMsg),
		Detail:     optional(j.detail),
		Options:    j.viewOptions(),
		CreatedAt:  j.createdAt,
		Format:     j.format,
		Converted:  j.converted,
		Embedded:   j.embedded,
		Warning:    joinWarnings(j.dirWarning, j.warning),
		Existing:   j.waitingFile(),
		Skipped:    j.skipped && j.status == StatusComplete,
		Details:    j.queuedDetails(),
	}
}

// viewOptions is the job's options for its view, with the MP3 bitrate a run resolved in place
// of the one asked for, so the popup shows real kbps. The caller holds the queue lock.
func (j *job) viewOptions() core.JobOptions {
	opts := j.options
	if j.bitrate != "" {
		opts.AudioBitrate = j.bitrate
	}
	return opts
}

// joinWarnings joins the warnings that are set with "; ".
func joinWarnings(warnings ...string) string {
	var set []string
	for _, w := range warnings {
		if w != "" {
			set = append(set, w)
		}
	}
	return strings.Join(set, "; ")
}

// queuedDetails returns the job's read-ahead state for a queued job, "" for any other status.
func (j *job) queuedDetails() string {
	if j.status != StatusQueued {
		return ""
	}
	return j.details
}

// waitingFile returns the existing file a waiting job is waiting on, "" for any other status.
func (j *job) waitingFile() string {
	if j.status != StatusWaiting {
		return ""
	}
	return j.existing
}

// policy is what the job does about an existing file: the user's decision for it when it
// waited, else its file_exists option. The caller holds the queue lock.
func (j *job) policy() string {
	if j.resolved != "" {
		return j.resolved
	}
	return j.options.FileExists
}

func (j *job) isRunningStatus() bool {
	return j.status == StatusDownloading || j.status == StatusProcessing
}

func (j *job) isFinishedStatus() bool {
	return j.status == StatusComplete || j.status == StatusError || j.status == StatusCancelled
}

// SanitiseFolderName turns a playlist or channel title into a safe single folder name: no
// separators, reserved device names or trailing dots/spaces, at most 100 characters. "%" is
// removed too because the folder becomes part of yt-dlp's output template. fallback is used
// when nothing usable remains.
func SanitiseFolderName(title, fallback string) string {
	name := unsafeNameRe.ReplaceAllString(title, "_")
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	name = collapseSpace(name)
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	name = strings.TrimRight(name, ". ")
	if strings.Trim(name, "_.") == "" {
		return fallback
	}
	stem, _, _ := strings.Cut(name, ".")
	if reservedNames[strings.ToUpper(stem)] {
		name = "_" + name
	}
	return name
}

// collapseSpace replaces every run of whitespace with one space.
func collapseSpace(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

// newJobID returns a random uuid4 as 32 hex characters.
func newJobID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

// QueueConfig wires a JobQueue to its settings and to the outside world. Nil functions get
// the real implementations.
type QueueConfig struct {
	// Concurrency is the maximum number of parallel downloads (0 keeps every job queued).
	Concurrency int
	// Fragments is yt-dlp's --concurrent-fragments for jobs started from now on.
	Fragments int
	// Cookies makes jobs started from now on use Firefox cookies.
	Cookies bool
	// GroupLimit caps the videos one playlist or channel download queues (0 for
	// DefaultGroupLimit); KeepFinished is how many complete jobs are remembered (0 for
	// DefaultKeepFinished).
	GroupLimit   int
	KeepFinished int
	// DownloadsDir returns the folder downloads land in (playlists get a subfolder).
	DownloadsDir func() string
	// Ffmpeg reports whether ffmpeg is available when a job starts.
	Ffmpeg func() bool
	// Tools returns the yt-dlp binary and ffmpeg folder for a job's command line.
	Tools func() core.Tools
	// Start launches yt-dlp; StartYtDlp by default.
	Start StartFunc
	// Kill stops a process tree; KillProcessTree by default.
	Kill KillFunc
	// FetchInfo lists a playlist or channel (flat yt-dlp JSON) for expansion into jobs; nil
	// makes playlist downloads fail with 500. items, when not nil, are the only positions the
	// listing needs: it may hold just those entries with their positions in
	// "requested_entries" (what yt-dlp --playlist-items gives), or every entry.
	FetchInfo func(canonical string, items []core.ItemRange) (map[string]any, error)
	// TitleLookup returns a video title already known (from /info), or "".
	TitleLookup func(canonical string) string
	// VideoInfo returns full (not flat) yt-dlp JSON for one video, which a size-limited job
	// needs for its formats and duration, and when yt-dlp fetched it; nil makes those jobs
	// fail. ctx ends when the job is paused, cancelled or the queue shuts down. cookies is the
	// setting the run's download uses, so the JSON is fetched (or looked up) under the same
	// one. A download loads JSON younger than InfoMaxAge instead of extracting the video
	// again; a zero time means the age is unknown, and that JSON is never loaded.
	VideoInfo func(ctx context.Context, canonical string, cookies bool) (raw map[string]any, fetched time.Time, err error)
	// CachedVideoInfo returns what VideoInfo would without calling yt-dlp, when that is already
	// known (from /info), so a download that needs nothing else from it still loads it; ok is
	// false otherwise. Nil means nothing is cached.
	CachedVideoInfo func(canonical string, cookies bool) (raw map[string]any, fetched time.Time, ok bool)
	// PrefetchInfo is VideoInfo for reading a queued job's details ahead of its run while other
	// downloads hold the slots (see JobQueue.prefetchLocked), so it should not displace what
	// VideoInfo keeps for the panel. ctx ends when the job is paused, cancelled or starts
	// without it, or the queue shuts down or is held for a yt-dlp update. Nil turns read-ahead
	// off.
	PrefetchInfo func(ctx context.Context, canonical string, cookies bool) (raw map[string]any, fetched time.Time, err error)
	// Encoder returns the H.264 encoder to re-encode with for an ffmpeg executable; by
	// default a process-wide core.EncoderProbe. ctx ends like VideoInfo's.
	Encoder func(ctx context.Context, ffmpeg string) string
}

// defaultEncoders probes encoders once per server run, whichever queue asks first.
var defaultEncoders = core.NewEncoderProbe(nil)

// JobQueue is the thread-safe download queue.
//
// A dispatcher starts one runner goroutine per job while fewer than Concurrency jobs run,
// oldest queued job first, so the limit can change at runtime. One mutex guards all job state
// and is never held while a process is killed or output is read. Pausing or cancelling kills
// the yt-dlp process tree and leaves .part files for --continue; a job is only restarted once
// its previous process has fully exited, since Windows keeps the .part file locked until then.
type JobQueue struct {
	mu          sync.Mutex
	concurrency int
	fragments   int
	cookies     bool
	// groupLimit and keepFinished follow the group_limit and keep_finished settings
	groupLimit   int
	keepFinished int
	jobs         map[string]*job
	order        []string // job ids, oldest first
	closed       bool
	holds        int
	runners      int // runner goroutines still alive

	downloadsDir func() string
	ffmpeg       func() bool
	tools        func() core.Tools
	start        StartFunc
	kill         KillFunc
	fetchInfo    func(string, []core.ItemRange) (map[string]any, error)
	titleLookup  func(string) string
	videoInfo    func(context.Context, string, bool) (map[string]any, time.Time, error)
	cachedVideo  func(string, bool) (map[string]any, time.Time, bool)
	encoder      func(context.Context, string) string
	// failedEncoders holds hardware encoders whose real encode failed; they are not used again
	// while the process lives
	failedEncoders map[string]bool
	// rename moves a finished file to its final name; os.Rename outside tests
	rename func(from, to string) error
	// cleaning lists the video and folder of every partials removal in progress (see
	// claimCleanupLocked), one entry per claim; scheduleLocked holds back a job for either
	cleaning []cleanTarget
	// owners maps each final file written this session (ownerKey) to its video id, for volumes
	// without alternate data streams (see ownerLocked). Never pruned: a job can be forgotten
	// while its file stays.
	owners map[string]ownerRecord
	// swept holds the custom download folders whose stale partials were cleaned this session
	// (ownerKey), so each is swept once
	swept map[string]bool

	// Read-ahead of queued jobs' details (see prefetchLocked). prefetches holds at most
	// PrefetchKeep entries, read or being read. readers holds every read whose goroutine is
	// alive, at most prefetchParallel, including reads dropped or taken by a run that have not
	// ended yet. prefetchGen counts clearPrefetched calls, so a read that started before a yt-dlp
	// update is not used after it. prefetchPausedUntil holds new reads back after a bot check or
	// rate limit (see PrefetchBackoff). prefetchWindow is the window as last seen and
	// prefetchSince when it last changed (see prefetchSettle, PrefetchSettle by default).
	// prefetchWake calls prefetchLocked again once a read may start.
	prefetchInfo        func(context.Context, string, bool) (map[string]any, time.Time, error)
	prefetches          map[*job]*prefetch
	readers             map[*prefetch]bool
	prefetchGen         uint64
	prefetchPausedUntil time.Time
	prefetchWindow      []*job
	prefetchSince       time.Time
	prefetchSettle      time.Duration
	// prefetchDepth, prefetchParallel and prefetchKeep are PrefetchDepth, PrefetchParallel and
	// PrefetchKeep, kept on the queue so tests can set them
	prefetchDepth    int
	prefetchParallel int
	prefetchKeep     int
	prefetchWake     *time.Timer
}

// cleanTarget is one video's partial files in one download folder.
type cleanTarget struct{ videoID, outDir string }

// NewJobQueue returns an empty queue configured by cfg.
func NewJobQueue(cfg QueueConfig) *JobQueue {
	q := &JobQueue{
		concurrency:  cfg.Concurrency,
		fragments:    cfg.Fragments,
		cookies:      cfg.Cookies,
		groupLimit:   cfg.GroupLimit,
		keepFinished: cfg.KeepFinished,
		jobs:         map[string]*job{},
		downloadsDir: cfg.DownloadsDir,
		ffmpeg:       cfg.Ffmpeg,
		tools:        cfg.Tools,
		start:        cfg.Start,
		kill:         cfg.Kill,
		fetchInfo:    cfg.FetchInfo,
		titleLookup:  cfg.TitleLookup,
		videoInfo:    cfg.VideoInfo,
		cachedVideo:  cfg.CachedVideoInfo,
		encoder:      cfg.Encoder,

		failedEncoders:   map[string]bool{},
		rename:           os.Rename,
		owners:           map[string]ownerRecord{},
		swept:            map[string]bool{},
		prefetchInfo:     cfg.PrefetchInfo,
		prefetches:       map[*job]*prefetch{},
		readers:          map[*prefetch]bool{},
		prefetchSettle:   PrefetchSettle,
		prefetchDepth:    PrefetchDepth,
		prefetchParallel: PrefetchParallel,
		prefetchKeep:     PrefetchKeep,
	}
	if q.groupLimit <= 0 {
		q.groupLimit = DefaultGroupLimit
	}
	if q.keepFinished <= 0 {
		q.keepFinished = DefaultKeepFinished
	}
	if q.encoder == nil {
		q.encoder = defaultEncoders.Pick
	}
	if q.downloadsDir == nil {
		q.downloadsDir = system.DownloadsDir
	}
	if q.ffmpeg == nil {
		q.ffmpeg = system.FfmpegOnPath
	}
	if q.tools == nil {
		q.tools = func() core.Tools { return core.Tools{YtDlp: "yt-dlp"} }
	}
	if q.start == nil {
		q.start = StartYtDlp
	}
	if q.kill == nil {
		q.kill = KillProcessTree
	}
	return q
}

// Queries

// List returns every job, oldest first.
func (q *JobQueue) List() []JobView {
	q.mu.Lock()
	defer q.mu.Unlock()
	views := make([]JobView, 0, len(q.order))
	for _, id := range q.order {
		views = append(views, q.jobs[id].view())
	}
	return views
}

// lookup returns a job by id or a 404 JobError; the caller holds the lock.
func (q *JobQueue) lookup(id string) (*job, error) {
	j, ok := q.jobs[id]
	if !ok {
		return nil, &JobError{Status: 404, Message: "Download not found"}
	}
	return j, nil
}

// Snapshot returns the API representation of one job, or a 404 JobError.
func (q *JobQueue) Snapshot(id string) (JobView, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, err := q.lookup(id)
	if err != nil {
		return JobView{}, err
	}
	return j.view(), nil
}

// Busy reports whether any job is queued or running. Paused jobs and jobs waiting for a
// decision about an existing file do not count, so neither keeps the idle helper alive nor
// holds up an automatic yt-dlp update.
func (q *JobQueue) Busy() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.jobs {
		if j.status == StatusQueued || j.isRunningStatus() || j.running {
			return true
		}
	}
	return false
}

// Running reports whether any yt-dlp process is alive.
func (q *JobQueue) Running() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.jobs {
		if j.running {
			return true
		}
	}
	return false
}

// Creation

// Create queues a video, or one child job per selected entry of a playlist or channel.
//
// rawURL is validated again here; ranges are the parsed item ranges for a playlist or channel
// (nil selects every item). Errors are *core.InvalidUrl, a *JobError (400 when a list has no
// entries in range, 500 without FetchInfo) or the FetchInfo error (normally a
// *core.YtDlpError).
func (q *JobQueue) Create(rawURL string, options core.JobOptions, ranges []core.ItemRange) ([]JobView, error) {
	jobs, _, err := q.CreateCapped(rawURL, options, ranges)
	return jobs, err
}

// CreateCapped is Create that also reports, when a playlist or channel selection had more
// than the group limit and only that many were queued, the list position the rest starts at
// (0 when nothing was left out). The number queued is then the limit that applied.
func (q *JobQueue) CreateCapped(rawURL string, options core.JobOptions, ranges []core.ItemRange) ([]JobView, int, error) {
	parsed, err := core.Classify(rawURL)
	if err != nil {
		return nil, 0, err
	}
	root, dirWarning := q.downloadRoot(options.DownloadDir)
	var jobs []*job
	next := 0
	if parsed.Kind == core.KindVideo {
		title := ""
		if q.titleLookup != nil {
			title = q.titleLookup(parsed.Canonical)
		}
		jobs = []*job{newJob(parsed.Canonical, parsed.ID, options, root, title, "", "")}
	} else {
		q.mu.Lock()
		limit := q.groupLimit
		q.mu.Unlock()
		if q.fetchInfo == nil {
			return nil, 0, &JobError{Status: 500, Message: "Playlist downloads are not available"}
		}
		// One position past the cap is enough to tell a selection is too big, so a huge
		// channel is never listed in full
		info, err := q.fetchInfo(parsed.Canonical, core.LimitItems(ranges, limit+1))
		if err != nil {
			return nil, 0, err
		}
		jobs, next, err = expandEntries(info, parsed, options, ranges, root, limit)
		if err != nil {
			return nil, 0, err
		}
	}

	q.mu.Lock()
	result := make([]JobView, 0, len(jobs))
	for _, j := range jobs {
		j.dirWarning = dirWarning
		q.jobs[j.id] = j
		q.order = append(q.order, j.id)
		result = append(result, j.view())
	}
	log.Printf("jobs: queued %d job(s) for %s %s (%s)", len(jobs), parsed.Kind, parsed.ID, options.Kind)
	q.scheduleLocked()
	// The startup sweep covers only the default folder, so a custom one is swept the first time
	// a download goes there. Its jobs are queued by now, so their partials count as live.
	sweep := root != q.downloadsDir() && !q.swept[ownerKey(root)]
	if sweep {
		q.swept[ownerKey(root)] = true
	}
	q.mu.Unlock()
	if sweep {
		go q.sweepRoot(root, StalePartsAge)
	}
	return result, next, nil
}

// expandEntries turns flat playlist/channel JSON into one job per selected, well-formed entry,
// all sharing a group id and a subfolder named after the list. A selection over limit keeps
// its first limit entries and returns the position of the next one. With NumberPrefix each
// job's file name starts with its position, padded to the size of the whole list (see
// core.NumberPrefix).
//
// An entry's position is its place in the whole list. A listing limited by --playlist-items
// names each entry's position in "requested_entries"; a full listing has none, and its
// well-formed entries are numbered 1, 2, 3... in order.
func expandEntries(info map[string]any, parsed core.ParsedUrl, options core.JobOptions, ranges []core.ItemRange, root string, limit int) (jobs []*job, next int, err error) {
	type entry struct {
		id, title, channel string
		pos                int
	}
	list, _ := info["entries"].([]any)
	positions, limited, err := listPositions(info, len(list))
	if err != nil {
		return nil, 0, err
	}
	var selected []entry
	pos := 0
	for i, item := range list {
		e, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := ""
		if raw, ok := e["id"]; ok && raw != nil {
			id = fmt.Sprint(raw)
		}
		if !core.IsVideoID(id) {
			continue
		}
		pos++
		if limited {
			pos = positions[i]
		}
		if !core.InRanges(pos, ranges) {
			continue
		}
		title, _ := e["title"].(string)
		selected = append(selected, entry{id, title, core.ChannelOf(e), pos})
	}
	if len(selected) == 0 {
		return nil, 0, &JobError{Status: 400, Message: "No videos in that range"}
	}
	// Entries are in list order, so this keeps the lowest positions (a channel's newest videos)
	if len(selected) > limit {
		// The rest starts at the first left-out entry, wherever the selection began
		next = selected[limit].pos
		selected = selected[:limit]
	}
	groupTitle, _ := info["title"].(string)
	if groupTitle == "" {
		groupTitle = parsed.ID
	}
	outDir := filepath.Join(root, SanitiseFolderName(groupTitle, "Playlist"))
	groupID := newJobID()
	// The width follows playlist_count when yt-dlp knows it. Without it the largest position
	// listed stands in (padded to at least two digits by core.NumberPrefix), so the names of a
	// list under 100 stay "07 - " whichever part of it is downloaded.
	size := core.PlaylistCount(info)
	if size <= 0 {
		size = pos
	}
	for _, e := range selected {
		size = max(size, e.pos)
	}
	jobs = make([]*job, 0, len(selected))
	for _, e := range selected {
		watch, err := core.WatchUrl(e.id)
		if err != nil {
			return nil, 0, err
		}
		opts := options
		if options.NumberPrefix {
			opts.Prefix = core.NumberPrefix(e.pos, size)
		}
		j := newJob(watch, e.id, opts, outDir, e.title, groupID, groupTitle)
		j.channel = e.channel
		jobs = append(jobs, j)
	}
	return jobs, next, nil
}

// listPositions reads a listing's "requested_entries", the 1-based list position of each of
// its n entries. limited is false for a full listing, which has none. A value that does not
// give one whole positive number per entry is a *core.YtDlpError, since numbering such a
// listing 1, 2, 3... would queue the wrong videos.
func listPositions(info map[string]any, n int) (positions []int, limited bool, err error) {
	raw, ok := info["requested_entries"]
	if !ok || raw == nil {
		return nil, false, nil
	}
	unreadable := &core.YtDlpError{Message: "yt-dlp returned unreadable data", Detail: "requested_entries does not match the entries"}
	list, ok := raw.([]any)
	if !ok || len(list) != n {
		return nil, false, unreadable
	}
	positions = make([]int, n)
	for i, v := range list {
		var pos int64
		switch x := v.(type) {
		case json.Number:
			pos, err = x.Int64()
		case float64:
			pos = int64(x)
			if float64(pos) != x {
				err = unreadable
			}
		case int:
			pos = int64(x)
		default:
			err = unreadable
		}
		if err != nil || pos < 1 {
			return nil, false, unreadable
		}
		positions[i] = int(pos)
	}
	return positions, true, nil
}

// downloadRoot returns the folder a new download goes to: dir when it is set and usable, else
// the default folder, with a warning naming both when dir was set.
func (q *JobQueue) downloadRoot(dir string) (root, warning string) {
	fallback := q.downloadsDir()
	if dir == "" {
		return fallback, ""
	}
	// Clean first and refuse any ".." left over, so the folder checked and written to is exactly
	// the one named. Clean resolves every ".." step in an absolute path, so this only turns away
	// a relative path (refused anyway) or a folder name with two dots in a row
	clean := filepath.Clean(dir)
	err := errors.New(`contains ".."`)
	if !strings.Contains(clean, "..") {
		err = checkFolder(clean)
	}
	if err != nil {
		log.Printf("jobs: cannot use download folder %s, using %s: %v", dir, fallback, err)
		return fallback, fmt.Sprintf("Couldn't save to %s, so this was saved to %s instead", dir, fallback)
	}
	return clean, ""
}

// checkFolder returns why dir can't take downloads: it is not an absolute path, is a device
// path ("\\?\" or "\\.\", which skip Windows' own path checks; a "\\server\share" path is
// fine), not an existing folder, or a folder no file can be created in. A test file is created
// to tell; one that can't be removed again (an antivirus scan holding it) is only logged.
func checkFolder(dir string) error {
	if strings.HasPrefix(dir, `\\?\`) || strings.HasPrefix(dir, `\\.\`) || strings.HasPrefix(dir, `//?/`) || strings.HasPrefix(dir, `//./`) {
		return errors.New("a device path")
	}
	if !filepath.IsAbs(dir) {
		return errors.New("not an absolute path")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("not a folder")
	}
	probe, err := os.CreateTemp(dir, ".vidgrab-check-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	probe.Close()
	removeProbe(name)
	return nil
}

// removeProbe deletes checkFolder's test file; a variable so tests can make it fail.
var removeProbe = removeWithRetry

func newJob(url, videoID string, options core.JobOptions, outDir, title, groupID, groupTitle string) *job {
	return &job{
		id:         newJobID(),
		url:        url,
		kind:       options.Kind,
		options:    options,
		outDir:     outDir,
		videoID:    videoID,
		title:      title,
		groupID:    groupID,
		groupTitle: groupTitle,
		status:     StatusQueued,
		createdAt:  float64(time.Now().UnixNano()) / 1e9,
		stoppedRun: -1,
	}
}

// Actions

// Pause stops a queued or running job, keeping its partial files. Errors are a *JobError: 404
// for an unknown id, 409 when the job cannot be paused.
func (q *JobQueue) Pause(id string) (JobView, error) {
	q.mu.Lock()
	j, err := q.lookup(id)
	if err != nil {
		q.mu.Unlock()
		return JobView{}, err
	}
	if j.status != StatusQueued && !j.isRunningStatus() {
		current := j.status
		q.mu.Unlock()
		return JobView{}, &JobError{Status: 409, Message: fmt.Sprintf("Cannot pause a %s download", current)}
	}
	proc := q.stopLocked(j, StatusPaused)
	q.prefetchLocked()
	view := j.view()
	q.mu.Unlock()
	if proc != nil {
		q.kill(proc)
	}
	return view, nil
}

// Resume re-queues a paused job; yt-dlp picks up its .part files via --continue, and a
// size-limited job paused while converting restarts the conversion from its downloaded source.
// Errors are a *JobError: 404 for an unknown id, 409 when the job is not paused.
func (q *JobQueue) Resume(id string) (JobView, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, err := q.lookup(id)
	if err != nil {
		return JobView{}, err
	}
	if j.status != StatusPaused {
		return JobView{}, &JobError{Status: 409, Message: fmt.Sprintf("Cannot resume a %s download", j.status)}
	}
	j.status = StatusQueued
	view := j.view()
	q.scheduleLocked()
	return view, nil
}

// Cancel stops a job and removes its partial files. Errors are a *JobError: 404 for an
// unknown id, 409 when the job already finished.
func (q *JobQueue) Cancel(id string) (JobView, error) {
	q.mu.Lock()
	j, err := q.lookup(id)
	if err != nil {
		q.mu.Unlock()
		return JobView{}, err
	}
	if j.isFinishedStatus() {
		current := j.status
		q.mu.Unlock()
		return JobView{}, &JobError{Status: 409, Message: fmt.Sprintf("Cannot cancel a %s download", current)}
	}
	proc := q.stopLocked(j, StatusCancelled)
	q.prefetchLocked()
	j.sized = nil
	// A running job's runner removes the partials once its process has exited
	cleanupNow := !j.running && q.claimCleanupLocked(j)
	view := j.view()
	q.mu.Unlock()
	if proc != nil {
		q.kill(proc)
	}
	if cleanupNow {
		q.removePartials(j)
	}
	return view, nil
}

// Retry re-queues a failed or cancelled job from scratch. Errors are a *JobError: 404 for an
// unknown id, 409 when the job is not failed or cancelled.
func (q *JobQueue) Retry(id string) (JobView, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, err := q.lookup(id)
	if err != nil {
		return JobView{}, err
	}
	if j.status != StatusError && j.status != StatusCancelled {
		return JobView{}, &JobError{Status: 409, Message: fmt.Sprintf("Cannot retry a %s download", j.status)}
	}
	j.status = StatusQueued
	j.percent = 0
	j.speed, j.eta, j.errMsg, j.detail, j.stage, j.warning = "", "", "", "", "", ""
	j.sized = nil
	j.format, j.converted = nil, nil
	// A retry checks for an existing file again rather than following an old decision
	j.existing, j.resolved, j.approved, j.skipped = "", "", "", false
	view := j.view()
	q.scheduleLocked()
	return view, nil
}

// Resolve applies the user's decision to a job waiting because its file already exists:
// core.FileExistsSkip completes it with that file (or downloads as normal when the file has gone
// since), core.FileExistsReplace and core.FileExistsKeep queue it to download and then replace
// the file or save beside it. The file the user was shown is kept as approved: an explicit
// replace overwrites only that file (see moveToFinal).
// Errors are a *JobError: 404 for an unknown id, 400 for an unknown action, 409 when the job
// is not waiting.
func (q *JobQueue) Resolve(id, action string) (JobView, error) {
	// A skip checks its file is still there; the stat runs before taking the lock for good, and
	// counts only if the job still waits on that same file then
	checked, present := "", false
	if action == core.FileExistsSkip {
		q.mu.Lock()
		if j, err := q.lookup(id); err == nil && j.status == StatusWaiting {
			checked = j.existing
		}
		q.mu.Unlock()
		present = isRegularFile(checked)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	j, err := q.lookup(id)
	if err != nil {
		return JobView{}, err
	}
	if !slices.Contains(core.ResolveActions, action) {
		return JobView{}, &JobError{Status: 400, Message: "Unknown decision"}
	}
	if j.status != StatusWaiting {
		return JobView{}, &JobError{Status: 409, Message: fmt.Sprintf("Cannot resolve a %s download", j.status)}
	}
	if action == core.FileExistsSkip {
		// The job moved on to another file meanwhile (rare), so check that one here
		if j.existing != checked {
			present = isRegularFile(j.existing)
		}
		if present {
			cleanup := q.completeSkippedLocked(j, j.existing)
			view := j.view()
			q.pruneFinishedLocked()
			if cleanup {
				go q.removePartials(j)
			}
			return view, nil
		}
		log.Printf("jobs: %s was to be skipped, but %s is gone, so it downloads", j.videoID, filepath.Base(j.existing))
		action = core.FileExistsKeep
	}
	log.Printf("jobs: %s exists, user chose %s", j.videoID, action)
	j.resolved = action
	j.approved = j.existing
	j.existing = ""
	j.status = StatusQueued
	view := j.view()
	q.scheduleLocked()
	return view, nil
}

// isRegularFile reports whether path names an existing regular file.
func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// completeSkippedLocked marks j complete with the file already there instead of a download. The
// file is not tagged as this video's (see ownership.go), and is left untouched. It reports whether j's partial files (from an earlier paused
// run) should go: when true the caller must run removePartials once q.mu is released, as for
// claimCleanupLocked. Callers hold q.mu.
func (q *JobQueue) completeSkippedLocked(j *job, path string) (cleanup bool) {
	j.status = StatusComplete
	j.percent = 100
	j.speed, j.eta, j.stage = "", "", ""
	j.filepath, j.filename = path, filepath.Base(path)
	j.existing = ""
	j.skipped = true
	j.warning = alreadyDownloaded
	q.dropPrefetchLocked(j)
	log.Printf("jobs: skipped %s, already downloaded as %s", j.videoID, j.filename)
	return q.claimCleanupLocked(j)
}

// FinishedFile returns the recorded file of a completed job, for open/reveal. Errors are a
// *JobError: 404 for an unknown id, 409 when the job is not complete or the file is gone.
func (q *JobQueue) FinishedFile(id string) (string, error) {
	q.mu.Lock()
	j, err := q.lookup(id)
	if err != nil {
		q.mu.Unlock()
		return "", err
	}
	if j.status != StatusComplete || j.filepath == "" {
		q.mu.Unlock()
		return "", &JobError{Status: 409, Message: "The download has not finished"}
	}
	path := j.filepath
	q.mu.Unlock()
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", &JobError{Status: 409, Message: "The file was moved or deleted"}
	}
	return path, nil
}

// download is one card in the popup: a single video, or every job of a playlist or channel
// group. Clearing and pruning work on whole downloads, so a card never loses part of its count.
type download struct {
	ids []string
	// Every job is complete, failed or cancelled, and none is still exiting
	finished bool
	// Every job is complete
	complete bool
	// At least one job failed
	failed bool
}

// downloadsLocked groups q.order into downloads, oldest first by their first job. Callers hold
// q.mu.
func (q *JobQueue) downloadsLocked() []*download {
	var list []*download
	byGroup := map[string]*download{}
	for _, id := range q.order {
		j := q.jobs[id]
		d := byGroup[j.groupID]
		if d == nil || j.groupID == "" {
			d = &download{finished: true, complete: true}
			list = append(list, d)
			if j.groupID != "" {
				byGroup[j.groupID] = d
			}
		}
		d.ids = append(d.ids, id)
		done := j.isFinishedStatus() && !j.running
		d.finished = d.finished && done
		d.complete = d.complete && done && j.status == StatusComplete
		d.failed = d.failed || j.status == StatusError
	}
	return list
}

// forgetLocked drops the given downloads' jobs from the queue and returns how many it dropped.
// Callers hold q.mu.
func (q *JobQueue) forgetLocked(list []*download) int {
	forget := map[string]bool{}
	for _, d := range list {
		for _, id := range d.ids {
			forget[id] = true
			if j := q.jobs[id]; j != nil {
				q.dropPrefetchLocked(j)
			}
			delete(q.jobs, id)
		}
	}
	kept := q.order[:0]
	for _, id := range q.order {
		if !forget[id] {
			kept = append(kept, id)
		}
	}
	q.order = kept
	return len(forget)
}

// ClearFinished forgets every finished download and returns how many jobs it removed. One
// with a failed job stays unless failed is set, so an error is not cleared away along with the
// successes before it was read. A download with any job still active or exiting stays whole.
//
// Finished files are untouched. The partial files a failed or cancelled job left are
// deleted (see removePartials) in the background once the jobs are forgotten, since nothing
// can resume them then and a large failed playlist must not hold up the request.
func (q *JobQueue) ClearFinished(failed bool) int {
	q.mu.Lock()
	var clear []*download
	var unfinished []*job
	for _, d := range q.downloadsLocked() {
		if !d.finished || (!failed && d.failed) {
			continue
		}
		clear = append(clear, d)
		for _, id := range d.ids {
			if j := q.jobs[id]; (j.status == StatusError || j.status == StatusCancelled) && q.claimCleanupLocked(j) {
				unfinished = append(unfinished, j)
			}
		}
	}
	removed := q.forgetLocked(clear)
	q.mu.Unlock()
	if len(unfinished) > 0 {
		go func() {
			for _, j := range unfinished {
				q.removePartials(j)
			}
		}()
	}
	return removed
}

// Remove forgets one finished job, even one inside a playlist or channel group. A failed or
// cancelled job's partial files are deleted in the background afterwards, as in
// ClearFinished. Errors are a *JobError: 404 for an unknown id, 409 while the job is active
// or its process is still exiting.
func (q *JobQueue) Remove(id string) error {
	q.mu.Lock()
	j, err := q.lookup(id)
	if err != nil {
		q.mu.Unlock()
		return err
	}
	if !j.isFinishedStatus() {
		current := j.status
		q.mu.Unlock()
		return &JobError{Status: 409, Message: fmt.Sprintf("Cannot remove a %s download", current)}
	}
	// Cancelled (or failed) moments ago, its process has not exited yet
	if j.running {
		q.mu.Unlock()
		return &JobError{Status: 409, Message: "The download is still stopping, try again in a moment"}
	}
	q.forgetLocked([]*download{{ids: []string{id}}})
	unfinished := (j.status == StatusError || j.status == StatusCancelled) && q.claimCleanupLocked(j)
	q.mu.Unlock()
	if unfinished {
		go q.removePartials(j)
	}
	return nil
}

// pruneFinishedLocked forgets the oldest successful downloads while more than q.keepFinished
// complete jobs are remembered. Only a download whose jobs all completed goes, and only in
// full. One with a failed or cancelled job doesn't count and stays until the user clears or
// retries it, so a cancelled 1000-video channel can't push other downloads out or vanish
// itself; only the MaxRememberedJobs hard limit forgets it. The newest download is always
// kept. Callers hold q.mu.
func (q *JobQueue) pruneFinishedLocked() {
	list := q.downloadsLocked()
	complete := 0
	for _, d := range list {
		if d.complete {
			complete += len(d.ids)
		}
	}
	// Past MaxRememberedJobs in all, the oldest finished downloads go whatever their outcome,
	// so failed and cancelled ones the user never clears can't grow the queue without bound
	total := len(q.order)
	var prune []*download
	for _, d := range list[:max(len(list)-1, 0)] {
		if complete <= q.keepFinished && total <= MaxRememberedJobs {
			break
		}
		if d.complete || (d.finished && total > MaxRememberedJobs) {
			prune = append(prune, d)
			total -= len(d.ids)
			if d.complete {
				complete -= len(d.ids)
			}
		}
	}
	q.forgetLocked(prune)
}

// ApplySettings updates the queue settings. A higher concurrency starts waiting jobs straight
// away and a lower keep_finished forgets the extra complete downloads now; fragments, cookies
// and the group limit apply to jobs started or queued from now on.
func (q *JobQueue) ApplySettings(s core.Settings) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.concurrency = s.Concurrency
	q.fragments = s.Fragments
	q.cookies = s.Cookies
	if s.GroupLimit > 0 {
		q.groupLimit = s.GroupLimit
	}
	if s.KeepFinished > 0 {
		q.keepFinished = s.KeepFinished
	}
	q.pruneFinishedLocked()
	q.scheduleLocked()
}

// SetConcurrency changes only the parallel download limit.
func (q *JobQueue) SetConcurrency(concurrency int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.concurrency = concurrency
	q.scheduleLocked()
}

// Hold keeps queued jobs from starting until the returned release function is called (used
// while yt-dlp is replaced). Holds nest; calling one release function twice is harmless.
//
// No new read-ahead starts while held, and details already read are kept. Reads in flight for
// queued jobs are cancelled, and Hold returns only once their yt-dlp has exited, along with any
// read dropped earlier that is still ending, so an update never meets a yt-dlp.exe in use. A read a starting job has already taken belongs to that run
// and is not waited for: the update is refused anyway while a download runs.
func (q *JobQueue) Hold() (release func()) {
	q.mu.Lock()
	q.holds++
	q.prefetchLocked()
	var exits []chan struct{}
	for p := range q.readers {
		if p.dropped {
			exits = append(exits, p.exit)
		}
	}
	q.mu.Unlock()
	for _, exit := range exits {
		<-exit
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.holds--
			q.scheduleLocked()
		})
	}
}

// Shutdown stops dispatching and kills every running process; used when the server stops.
//
// Jobs live only in memory, so nothing can resume a size-limited job after the helper exits.
// Its working files (a full-size source can be hundreds of MB) are removed: here for paused
// and queued jobs, and by settle for running ones once their process has exited.
func (q *JobQueue) Shutdown() {
	q.mu.Lock()
	q.closed = true
	var procs []Process
	var idle []*job
	for _, j := range q.jobs {
		if j.process != nil {
			procs = append(procs, j.process)
		}
		switch {
		case j.running:
			j.stoppedRun = j.runID
			if j.cancelRun != nil {
				j.cancelRun()
			}
		case j.options.SizeLimited() && (j.status == StatusPaused || j.status == StatusQueued):
			idle = append(idle, j)
		}
	}
	// closed stops read-ahead and frees what it held
	q.prefetchLocked()
	q.mu.Unlock()
	for _, proc := range procs {
		q.kill(proc)
	}
	for _, j := range idle {
		q.removeWork(j, "")
	}
}

// WaitIdle waits until no runner or read-ahead goroutine is alive and reports whether that
// happened within timeout (used by tests and shutdown).
func (q *JobQueue) WaitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		q.mu.Lock()
		idle := q.runners == 0 && len(q.readers) == 0
		q.mu.Unlock()
		if idle {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Internals

// stopLocked marks a job paused or cancelled and returns the process to kill, if any. The
// caller holds the lock and kills the process after releasing it.
func (q *JobQueue) stopLocked(j *job, status string) Process {
	j.status = status
	j.speed, j.eta, j.stage = "", "", ""
	q.dropPrefetchLocked(j)
	if j.running {
		j.stoppedRun = j.runID
		if j.cancelRun != nil {
			j.cancelRun()
		}
		return j.process
	}
	return nil
}

// scheduleLocked starts queued jobs, oldest first, while below the concurrency limit, then
// brings read-ahead in line with what is left (see prefetchLocked). A job takes its details
// read ahead with it. The caller holds the lock.
func (q *JobQueue) scheduleLocked() {
	defer q.prefetchLocked()
	if q.closed || q.holds > 0 {
		return
	}
	type target struct{ videoID, outDir string }
	active := 0
	// Two runs of one video into one folder would write the same .part and .fNNN files, so a
	// duplicate waits in the queue until the earlier run has exited
	busyTargets := map[target]bool{}
	for _, j := range q.jobs {
		if j.running {
			active++
			busyTargets[target{j.videoID, j.outDir}] = true
		}
	}
	for _, id := range q.order {
		if active >= q.concurrency {
			break
		}
		j := q.jobs[id]
		if j.status != StatusQueued || j.running {
			continue
		}
		t := target{j.videoID, j.outDir}
		if busyTargets[t] || q.cleaningLocked(j) {
			continue
		}
		busyTargets[t] = true
		j.running = true
		j.extracted = false
		j.runID++
		j.status = StatusDownloading
		active++
		q.runners++
		go q.run(j, j.runID, q.takePrefetchLocked(j))
	}
}

// run executes yt-dlp for one job and records the outcome; it runs on its own goroutine. ahead
// is the job's details read ahead of the run, or nil.
func (q *JobQueue) run(j *job, runID int, ahead *prefetch) {
	defer func() {
		q.mu.Lock()
		q.runners--
		// The last run gone leaves read-ahead nothing to overlap (see prefetchLocked)
		if q.runners == 0 {
			q.prefetchLocked()
		}
		q.mu.Unlock()
	}()
	ffmpeg := q.ffmpeg()
	tools := q.tools()
	// Read once, so the info fetched or looked up and the download's command line always
	// agree on cookies even when the setting changes mid-run
	q.mu.Lock()
	cookies, fragments, title := q.cookies, q.fragments, j.title
	q.mu.Unlock()
	// A job without a title takes it from the read ahead for its existing-file check. One with
	// a title checks first, so a job that ends there (skipped or waiting, no yt-dlp needed)
	// never waits on a read.
	var info *videoJSON
	if title == "" && ahead != nil {
		info = q.awaitPrefetch(j, runID, ahead, cookies)
		ahead = nil
		// A pause while waiting for the read ahead ends the run here
		if q.stopped(j, runID) {
			q.settle(j, runID, outcome{})
			return
		}
	}
	info, done := q.checkExisting(j, runID, ffmpeg, cookies, info)
	if done {
		if ahead != nil {
			ahead.cancel()
		}
		return
	}
	if ahead != nil {
		info = q.awaitPrefetch(j, runID, ahead, cookies)
		if q.stopped(j, runID) {
			q.settle(j, runID, outcome{})
			return
		}
	}
	// Details /info already fetched cost nothing here, and loading them spares the download
	// its own extraction
	if info == nil {
		info = q.cachedInfo(j, cookies)
	}
	if err := os.MkdirAll(core.PartsDir(j.outDir), 0o755); err != nil {
		log.Printf("jobs: could not create %s for %s: %v", j.outDir, j.videoID, err)
		q.settle(j, runID, outcome{errMsg: core.FolderErrorMessage(j.outDir), detail: err.Error()})
		return
	}
	hideDir(core.PartsDir(j.outDir))
	if j.options.SizeLimited() {
		// ffmpeg was there when the job was created but may have gone since; a plain
		// download would silently ignore the limit
		if !ffmpeg {
			q.settle(j, runID, outcome{errMsg: errNeedsFfmpeg, detail: needsFfmpegDetail})
			return
		}
		q.settle(j, runID, q.runSized(j, runID, tools, info, cookies, fragments))
		return
	}
	opts := j.options
	if opts.Kind == "audio" && opts.AudioFormat == "mp3" {
		opts.AudioBitrate, info = q.resolveBitrate(j, runID, cookies, info)
		if q.stopped(j, runID) {
			q.settle(j, runID, outcome{})
			return
		}
	}
	var dubs []string
	var sound *core.StreamFormat
	var dubsCodec string
	if ffmpeg && j.options.EmbedDubs && j.options.Kind == "video" {
		if info == nil {
			info = q.fetchDetails(j, runID, cookies, "list audio tracks for",
				"Couldn't list the dubbed audio tracks, so only the original sound was downloaded")
		}
		// langs stays nil when the fetch failed, since the video's dubs are then unknown
		var langs []string
		if info != nil {
			dubs, sound, dubsCodec, langs = dubbedAudio(j, info.raw)
		}
		q.mu.Lock()
		j.embedded.Dubs = langs
		q.mu.Unlock()
		if q.stopped(j, runID) {
			q.settle(j, runID, outcome{})
			return
		}
	}
	args := core.BuildArgs(opts, j.url, j.outDir, cookies, fragments, ffmpeg, tools, dubs...)
	streams := core.ExpectedStreams(j.options, ffmpeg)
	// A clip is one ffmpeg run whatever it holds, so only a full download counts every track
	if len(dubs) > 0 && !j.options.Clipped() {
		streams = 1 + len(dubs)
	}
	newParser := func() *core.OutputParser {
		parser := core.NewOutputParser(streams)
		parser.Sound = sound
		// Without the video's length only a clip with a set end has a known length
		parser.ClipSeconds, _ = j.options.ClipLength(0)
		return parser
	}
	res, parser := q.downloadFrom(j, runID, args, info, newParser, true)
	// yt-dlp reports a merge of several audio tracks as acodec "none", so a dubbed download
	// checks the codecs it picked: one language with no AAC puts Opus in the MP4
	acodec, channels := parser.ACodec, parser.AudioChannels
	if len(dubs) > 0 {
		acodec, channels = dubsCodec, sound.AudioChannels
	}
	if res.errMsg == "" && res.filepath != "" && !q.stopped(j, runID) &&
		j.options.Kind == "video" && j.options.Container == "mp4" && core.MP4AudioNeedsFix(acodec) {
		res = q.fixMP4Audio(j, runID, tools, res.filepath, acodec, channels)
	}
	// A file yt-dlp found already there was finished by an earlier run, cover and all, unless
	// that run was this job's and stopped before its rename (the crop is a no-op when done)
	q.mu.Lock()
	own := core.SamePath(j.unrenamed, res.filepath)
	q.mu.Unlock()
	if res.errMsg == "" && res.filepath != "" && !q.stopped(j, runID) && ffmpeg && j.options.Kind == "audio" &&
		j.options.EmbedThumbnail && !j.options.SizeLimited() && (!parser.PreExisting() || own) {
		q.squareCover(j, runID, tools, res.filepath)
	}
	// A stop during the steps after yt-dlp leaves the finished file under its yt-dlp name;
	// the next run finds it "already downloaded" and still renames it (see finishDownload)
	if res.errMsg == "" && res.filepath != "" && q.stopped(j, runID) {
		q.mu.Lock()
		j.unrenamed = res.filepath
		q.mu.Unlock()
	}
	// The after_move print is the path after every post-processor (audio extraction, metadata),
	// so the rename moves the file as it will stay
	if res.errMsg == "" && res.filepath != "" && !q.stopped(j, runID) {
		res = q.finishDownload(j, runID, res.filepath, parser.PreExisting())
	}
	q.settle(j, runID, res)
}

// checkExisting applies the job's file_exists policy before its download starts. With "ask"
// or "skip" it predicts the finished file's path (core.PredictFinalPath) and, when a file is
// already there, completes the job with it (skip) or leaves it waiting for a decision (ask);
// done is then true and the run is over. Every other case downloads as normal, and a clash
// the prediction missed is numbered at the rename.
//
// The title comes from /info, the playlist listing or info, the details read ahead (nil when
// there are none); without one the full video info is fetched for it. info, or what was
// fetched, is returned so the run does not fetch it again. A size-limited job resuming its
// conversion has already downloaded, so it is not checked.
func (q *JobQueue) checkExisting(j *job, runID int, ffmpeg, cookies bool, info *videoJSON) (*videoJSON, bool) {
	q.mu.Lock()
	policy, title, resuming := j.policy(), j.title, j.sized != nil
	q.mu.Unlock()
	if (policy != core.FileExistsAsk && policy != core.FileExistsSkip) || resuming {
		return info, false
	}
	if title == "" && info == nil && q.videoInfo != nil {
		fetched, err := q.runInfo(j, runID, cookies)
		if q.stopped(j, runID) {
			q.settle(j, runID, outcome{})
			return nil, true
		}
		if err != nil {
			// The download reports the real error, if there is one
			log.Printf("jobs: could not read the title of %s to check for its file: %v", j.videoID, err)
			return nil, false
		}
		info = fetched
		title, _ = info.raw["title"].(string)
		q.mu.Lock()
		if j.title == "" {
			j.title = title
		}
		if j.channel == "" {
			j.channel = core.ChannelOf(info.raw)
		}
		q.mu.Unlock()
	}
	if title == "" {
		return info, false
	}
	path := core.PredictFinalPath(j.options, j.outDir, title, ffmpeg)
	if !isRegularFile(path) {
		return info, false
	}
	q.mu.Lock()
	if j.stoppedRun == runID {
		q.mu.Unlock()
		q.settle(j, runID, outcome{})
		return nil, true
	}
	// Another video's file under the same name (two titles alike, or cut alike) is not this
	// one's: download as if the name were free, and the rename numbers it
	if owner, known := q.ownerLocked(path); known && owner != j.videoID {
		q.mu.Unlock()
		log.Printf("jobs: %s belongs to %s, not %s, so it downloads beside it", filepath.Base(path), owner, j.videoID)
		return info, false
	}
	cleanup := false
	if policy == core.FileExistsSkip {
		cleanup = q.completeSkippedLocked(j, path)
	} else {
		j.status = StatusWaiting
		j.existing = path
		j.speed, j.eta = "", ""
		// The details read for this run serve the run after the user's decision
		q.keepDetailsLocked(j, info, cookies)
		log.Printf("jobs: %s already exists as %s, waiting for a decision", j.videoID, filepath.Base(path))
	}
	j.running = false
	j.process = nil
	q.pruneFinishedLocked()
	q.scheduleLocked()
	q.mu.Unlock()
	if cleanup {
		q.removePartials(j)
	}
	return nil, true
}

// videoJSON is one video's full yt-dlp JSON (-J) and when yt-dlp fetched it; at is zero when
// that is unknown.
type videoJSON struct {
	raw map[string]any
	at  time.Time
}

// runInfo fetches the full video info for j under a context that a pause, cancel or shutdown of
// the run ends at once (see stopLocked). The error is context.Canceled when the run was already
// stopped.
func (q *JobQueue) runInfo(j *job, runID int, cookies bool) (*videoJSON, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q.mu.Lock()
	if j.stoppedRun == runID {
		q.mu.Unlock()
		return nil, context.Canceled
	}
	j.cancelRun = cancel
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		j.cancelRun = nil
		q.mu.Unlock()
	}()
	raw, at, err := q.videoInfo(ctx, j.url, cookies)
	if err != nil {
		return nil, err
	}
	return &videoJSON{raw: raw, at: at}, nil
}

// cachedInfo returns j's video info when it is already known without a yt-dlp run (see
// QueueConfig.CachedVideoInfo), else nil.
func (q *JobQueue) cachedInfo(j *job, cookies bool) *videoJSON {
	if q.cachedVideo == nil {
		return nil
	}
	raw, at, ok := q.cachedVideo(j.url, cookies)
	if !ok {
		return nil
	}
	return &videoJSON{raw: raw, at: at}
}

// fetchDetails fetches the video info a run needs when none was loaded (a dubbed download's
// audio tracks, an MP3's source bitrate), or returns nil when it can't, so the job takes its
// fallback. Unless the run was stopped, a failure is logged as "could not <purpose> <id>" and
// warning, when not empty, is shown on the job. Like runSized, the fetch gets its own context that a pause,
// cancel or shutdown ends at once (see runInfo).
func (q *JobQueue) fetchDetails(j *job, runID int, cookies bool, purpose, warning string) *videoJSON {
	if q.videoInfo == nil {
		return nil
	}
	info, err := q.runInfo(j, runID, cookies)
	if err != nil {
		if !q.stopped(j, runID) {
			log.Printf("jobs: could not %s %s: %v", purpose, j.videoID, err)
			if warning != "" {
				q.warn(j, runID, warning)
			}
		}
		return nil
	}
	return info
}

// resolveBitrate returns the kbps an MP3 job encodes at, its audio_bitrate capped at the
// source's audio (core.CapBitrate), and records it for the view. A job without loaded details
// fetches them, whatever it asked for, so a saved 320 from the one-click button is capped like
// one from the panel; the download then loads them, so the fetch costs no extra extraction. When
// the fetch fails "source" encodes at core.FallbackBitrate and a number is used as given. info,
// or what was fetched, is returned so the run does not fetch it again. A run stopped during the
// fetch records nothing, so a paused job doesn't show the fallback.
func (q *JobQueue) resolveBitrate(j *job, runID int, cookies bool, info *videoJSON) (string, *videoJSON) {
	requested := j.options.AudioBitrate
	if info == nil {
		// Only worth a warning when the source's rate could have lowered the request
		warning := ""
		if core.BitrateCappable(requested) {
			warning = "Couldn't read the source's audio bitrate, so the MP3 was encoded at " + core.CapBitrate(requested, 0) + " kbps"
		}
		info = q.fetchDetails(j, runID, cookies, "read the source audio bitrate of", warning)
	}
	abr := 0.0
	if info != nil {
		abr = core.SourceAudioABR(info.raw)
	}
	bitrate := core.CapBitrate(requested, abr)
	q.mu.Lock()
	if j.stoppedRun != runID {
		j.bitrate = bitrate
	}
	q.mu.Unlock()
	return bitrate, info
}

// dubbedAudio returns the audio ids in raw, the video's full info, for a download that keeps
// every recorded dub (core.DubbedAudio), with the original track's details for the popup and
// the codec the MP4 audio fix checks (core.TracksCodec), or nil when it has none, so the job
// falls back to its normal single-track download. The last result is the tracks' languages for
// the popup, empty when the video has no recorded dub.
func dubbedAudio(j *job, raw map[string]any) ([]string, *core.StreamFormat, string, []string) {
	dubs := core.DubbedAudio(raw, j.options.Container)
	if len(dubs) == 0 {
		return nil, nil, "", []string{}
	}
	sound := core.SoundOf(raw, dubs[0])
	if sound == nil {
		return nil, nil, "", []string{}
	}
	log.Printf("jobs: %s keeps %d audio tracks: %s", j.videoID, len(dubs), strings.Join(dubs, ", "))
	return dubs, sound, core.TracksCodec(raw, dubs), core.TrackLanguages(raw, dubs)
}

// fixMP4Audio re-encodes the sound of the MP4 at path to AAC, copying every other stream, for
// sound yt-dlp merged in a codec MP4 players handle badly (Opus when a site offers no AAC; see
// core.MP4AudioNeedsFix). The new file replaces the old one under the same name. A failed or
// stopped fix leaves the download as it was, since it still holds everything.
func (q *JobQueue) fixMP4Audio(j *job, runID int, tools core.Tools, path, acodec string, channels int) outcome {
	kept := outcome{filepath: path}
	const warning = "Couldn't convert the sound to AAC, so some players may not play this MP4's sound"
	// yt-dlp is done with the parts folder, so make sure it is there for ffmpeg's output
	parts := core.PartsDir(j.outDir)
	if err := os.MkdirAll(parts, 0o755); err != nil {
		log.Printf("jobs: could not create %s for %s: %v", parts, j.videoID, err)
		q.warn(j, runID, warning)
		return kept
	}
	hideDir(parts)
	base := filepath.Base(path)
	temp := filepath.Join(parts, strings.TrimSuffix(base, filepath.Ext(base))+".audio.mp4")
	log.Printf("jobs: %s has %s sound in MP4, re-encoding it to AAC %dk", j.videoID, acodec, core.FixAudioKbps(channels))
	// The comment's stream summary names the sound yt-dlp picked, so it is rewritten for AAC
	var comment string
	q.mu.Lock()
	if f := j.format; f != nil {
		comment = core.VideoSummary(f.Width, f.Height, f.FPS, f.VCodec, "mp4a.40.2")
	}
	q.mu.Unlock()
	argv := core.MP4AudioFixArgs(core.FfmpegPath(tools), path, temp, channels, comment)
	code, err := q.runProcess(j, runID, argv, func(string) {})
	if err != nil || code != 0 || q.stopped(j, runID) {
		log.Printf("jobs: could not re-encode the sound of %s (exit %d, %v), keeping it as it is", j.videoID, code, err)
		removeWithRetry(temp)
		q.warn(j, runID, warning)
		return kept
	}
	if err := os.Rename(temp, path); err != nil {
		log.Printf("jobs: could not replace %s with its AAC copy: %v", j.videoID, err)
		removeWithRetry(temp)
		q.warn(j, runID, warning)
		return kept
	}
	// The details show the sound the file now has, not the one yt-dlp picked
	q.mu.Lock()
	if j.format != nil {
		fixed := *j.format
		fixed.ACodec, fixed.ABR = "mp4a.40.2", float64(core.FixAudioKbps(channels))
		j.format = &fixed
	}
	q.mu.Unlock()
	return kept
}

// download runs one yt-dlp command for j, applying its progress to the job, and returns the
// outcome (a complete outcome carries the file yt-dlp reported). showFile records the file
// yt-dlp reports on the job as it goes; a size-limited job passes false because its download
// is only a working file until it is committed.
func (q *JobQueue) download(j *job, runID int, args []string, parser *core.OutputParser, showFile bool) outcome {
	log.Printf("jobs: starting yt-dlp for %s (%s)", j.videoID, j.options.Kind)
	code, err := q.runProcess(j, runID, args, func(line string) {
		update := parser.Feed(line)
		if update == nil {
			return
		}
		q.mu.Lock()
		defer q.mu.Unlock()
		if j.stoppedRun == runID {
			return
		}
		if update.Percent != nil {
			j.percent = max(j.percent, *update.Percent)
		}
		// The format print comes after yt-dlp's extraction, as does any progress
		if !j.extracted && (update.Format != nil || update.Percent != nil || update.Processing) {
			j.extracted = true
			q.prefetchLocked()
		}
		if update.HasProgress() {
			j.speed, j.eta = update.Speed, update.Eta
		}
		if update.Processing && j.status == StatusDownloading {
			j.status = StatusProcessing
			j.speed, j.eta = "", ""
		}
		if update.Title != "" && j.title == "" {
			j.title = update.Title
		}
		if update.Channel != "" && j.channel == "" {
			j.channel = update.Channel
		}
		if update.Format != nil {
			j.format = update.Format
		}
		if update.Subtitles != nil {
			j.embedded.Subtitles = update.Subtitles
		}
		if update.Chapters != nil {
			j.embedded.Chapters = update.Chapters
		}
		if update.Filepath != "" && showFile {
			j.filepath = update.Filepath
			j.filename = filepath.Base(update.Filepath)
		}
	})
	switch {
	case err != nil:
		log.Printf("jobs: could not start yt-dlp for %s: %v", j.videoID, err)
		return outcome{errMsg: "Could not start yt-dlp", detail: err.Error()}
	case code == 0:
		return outcome{filepath: parser.Filepath}
	}
	raw := parser.LastError
	if raw == "" {
		raw = fmt.Sprintf("yt-dlp exited with code %d", code)
	}
	result := outcome{errMsg: core.JobErrorMessage(raw), detail: parser.Detail()}
	// The detail is the output's tail, which normally ends with the error line; keep yt-dlp's
	// own error there when a plain message replaced it and the tail does not hold it
	if parser.LastError != "" && result.errMsg != raw && !strings.Contains(result.detail, raw) {
		result.detail = strings.TrimSpace(raw + "\n" + result.detail)
	}
	return result
}

// downloadFrom is download that has yt-dlp load info, the video's full JSON, instead of
// extracting the video again, when info is fresh enough (see writeInfo); args is the command
// for the URL, used as it is otherwise. newParser makes each attempt's output parser, and the
// one of the attempt that decided the outcome is returned with it.
//
// A download from loaded JSON that fails before any progress in a way that looks like a
// refused or expired format URL (see expiredFormat) runs once more from the URL, since a fresh
// extraction gets new URLs. What the failed attempt's before_dl prints put on the job (format,
// embeds, and a title or channel the job lacked) is put back first, so a retry that fails
// early never shows the loaded attempt's choices. yt-dlp has a fallback of its own to the
// video page for a failed --load-info-json download, but it does not run for a refused format:
// yt-dlp 2026.11.23 just reports the 403 and exits 1.
func (q *JobQueue) downloadFrom(j *job, runID int, args []string, info *videoJSON, newParser func() *core.OutputParser,
	showFile bool) (outcome, *core.OutputParser) {
	parser := newParser()
	path, release := writeInfo(j, info)
	if path == "" {
		return q.download(j, runID, args, parser, showFile), parser
	}
	// yt-dlp reads the file once at the start; it goes when this returns, whichever way
	defer release()
	q.mu.Lock()
	title, channel, format, embedded := j.title, j.channel, j.format, j.embedded
	// Loaded details leave yt-dlp nothing to extract
	if !j.extracted && j.stoppedRun != runID {
		j.extracted = true
		q.prefetchLocked()
	}
	q.mu.Unlock()
	res := q.download(j, runID, core.LoadInfoArgs(args, path), parser, showFile)
	if res.errMsg == "" || parser.Percent > 0 || !expiredFormat(parser) || q.stopped(j, runID) {
		return res, parser
	}
	log.Printf("jobs: %s failed from its saved details (%s), downloading from the URL instead", j.videoID, parser.LastError)
	q.mu.Lock()
	j.title, j.channel, j.format, j.embedded = title, channel, format, embedded
	q.mu.Unlock()
	parser = newParser()
	return q.download(j, runID, args, parser, showFile), parser
}

// writeInfo writes info's JSON to a temp file for --load-info-json and returns its path, with
// release to remove it once yt-dlp has exited. path is "" (and release nil) when there is no
// info, its age is unknown or InfoMaxAge or more, it is not a finished video
// (core.LoadableInfo), no children's temp folder is set, or the file can't be written; the
// download then extracts from the URL.
//
// The file goes only in the children's temp folder (core.ChildTempDir), which the server
// sweeps at startup, so one a crash left behind never stays. It counts as a live child until
// released, so a killed run elsewhere never has the folder emptied under it.
func writeInfo(j *job, info *videoJSON) (path string, release func()) {
	dir := core.ChildTempDir()
	if dir == "" || info == nil || info.at.IsZero() || !core.LoadableInfo(info.raw) {
		return "", nil
	}
	if age := time.Since(info.at); age >= InfoMaxAge {
		log.Printf("jobs: %s's details are %s old, so the download reads them again", j.videoID, age.Round(time.Second))
		return "", nil
	}
	data, err := json.Marshal(withoutCookies(info.raw))
	if err != nil {
		log.Printf("jobs: could not encode %s's details, so the download reads them again: %v", j.videoID, err)
		return "", nil
	}
	exited := core.TrackChild()
	file, err := os.CreateTemp(dir, "vidgrab-info-*.json")
	if err == nil {
		_, err = file.Write(data)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			removeWithRetry(file.Name())
		}
	}
	if err != nil {
		exited(false)
		log.Printf("jobs: could not save %s's details, so the download reads them again: %v", j.videoID, err)
		return "", nil
	}
	path = file.Name()
	return path, func() {
		removeWithRetry(path)
		exited(false)
	}
}

// withoutCookies returns raw without the "cookies" fields -J writes into the video and its
// formats when cookies are on, so no session cookie lands in a temp file. A loaded download
// does not need them: yt-dlp adds them to its cookie jar for --load-info-json, but with
// --cookies-from-browser the jar already holds Firefox's cookies, applied by domain. raw is
// shared with the info cache, so only copies are changed.
func withoutCookies(raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	delete(out, "cookies")
	for _, key := range []string{"formats", "requested_formats"} {
		list, ok := raw[key].([]any)
		if !ok {
			continue
		}
		formats := make([]any, len(list))
		for i, item := range list {
			format, _ := item.(map[string]any)
			if _, has := format["cookies"]; !has {
				formats[i] = item
				continue
			}
			copied := make(map[string]any, len(format))
			for k, v := range format {
				if k != "cookies" {
					copied[k] = v
				}
			}
			formats[i] = copied
		}
		out[key] = formats
	}
	return out
}

// staleFailureRe matches how a refused format URL ends a download when the 403 is not in
// yt-dlp's error line: a fragmented (DASH/HLS) download gives up on its first fragment or
// after its retries, and a clip, which ffmpeg fetches, ends with ffmpeg's exit code while the
// 403 is only in ffmpeg's own output.
var staleFailureRe = regexp.MustCompile(`(?i)fragment \d+ not found|giving up after \d+ fragment retries|ffmpeg exited with code`)

// expiredFormat reports whether a failed download looks like it was refused a format URL that
// no longer works. YouTube answers one past its expire= time (or one it has otherwise
// withdrawn) with HTTP 403 Forbidden, sometimes 410 Gone, so those (or an error naming an
// expired link) anywhere in yt-dlp's error or the output's tail count, as do the failures
// staleFailureRe matches. Callers only ask before any progress, when a wrong guess costs one
// extra extraction.
func expiredFormat(parser *core.OutputParser) bool {
	for _, text := range []string{parser.LastError, parser.Detail()} {
		lower := strings.ToLower(text)
		if strings.Contains(lower, "http error 403") || strings.Contains(lower, "403 forbidden") ||
			strings.Contains(lower, "http error 410") || strings.Contains(lower, "expired") {
			return true
		}
	}
	return staleFailureRe.MatchString(parser.LastError)
}

// warn records a fallback the run took on the job, unless a pause, cancel or shutdown claimed
// the run (a stopped fix is not a failure worth a note).
func (q *JobQueue) warn(j *job, runID int, warning string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if j.stoppedRun != runID {
		j.warning = warning
	}
}

// runProcess starts argv as j's current process, calls onLine for every output line and
// returns the exit code once the process has exited; err is set only when it never started.
// onLine runs without the lock and must itself skip updates once the run was stopped.
func (q *JobQueue) runProcess(j *job, runID int, argv []string, onLine func(string)) (int, error) {
	proc, err := q.start(argv)
	if err != nil {
		return 0, err
	}
	// A pause or cancel that arrived while the process was starting (or between two processes
	// of one run) found no process to kill, so kill it here instead
	q.mu.Lock()
	j.process = proc
	killNow := j.stoppedRun == runID
	q.mu.Unlock()
	if killNow {
		q.kill(proc)
	}
	readLines(proc.Output(), onLine)
	code := proc.Wait()
	q.mu.Lock()
	j.process = nil
	q.mu.Unlock()
	return code, nil
}

// outcome is how a run ended: complete when errMsg is empty, with filepath the finished file
// ("" keeps whatever the progress output recorded).
type outcome struct {
	filepath string
	errMsg   string
	detail   string
	// keep is a working file a failed size-limited job must leave in place (a finished
	// encode that could not be renamed); every other working file is removed on failure
	keep string
}

// stopped reports whether a pause, cancel or shutdown claimed the run.
func (q *JobQueue) stopped(j *job, runID int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return j.stoppedRun == runID
}

// settle records a finished run and starts the next queued job. A run that was paused or
// cancelled keeps the status the action set, whatever res says. A size-limited run stopped by
// Shutdown has its working files removed, since nothing can resume it.
func (q *JobQueue) settle(j *job, runID int, res outcome) {
	q.mu.Lock()
	cleanup := false
	// A failed size-limited job clears its sized state, so Retry starts over and its working
	// files would otherwise be orphaned
	failed := j.stoppedRun != runID && res.errMsg != ""
	dropWork := j.options.SizeLimited() && (failed || (j.stoppedRun == runID && q.closed))
	j.running = false
	j.process = nil
	j.stage = ""
	switch {
	case j.stoppedRun == runID:
		cleanup = j.status == StatusCancelled && q.claimCleanupLocked(j)
		log.Printf("jobs: stopped %s (%s)", j.videoID, j.status)
	case res.errMsg == "":
		j.status = StatusComplete
		j.percent = 100
		j.speed, j.eta = "", ""
		j.sized = nil
		j.unrenamed = ""
		if res.filepath != "" {
			j.filepath = res.filepath
			j.filename = filepath.Base(res.filepath)
		}
		log.Printf("jobs: completed %s", j.videoID)
	default:
		j.status = StatusError
		j.speed, j.eta = "", ""
		j.sized = nil
		j.errMsg, j.detail = res.errMsg, res.detail
		log.Printf("jobs: failed %s: %s", j.videoID, j.errMsg)
	}
	q.mu.Unlock()
	if cleanup {
		q.removePartials(j)
	}
	if dropWork {
		q.removeWork(j, res.keep)
	}
	q.removePartsDirIfIdle(j.outDir)
	q.mu.Lock()
	q.pruneFinishedLocked()
	q.scheduleLocked()
	q.mu.Unlock()
}

// claimCleanupLocked marks a cancelled, failed or skipped job's video and folder as being cleaned and
// reports whether its partials should go. It is false when the job has no video or folder, or
// when another live job of the same video and folder can still resume from those files.
//
// The claim is made under q.mu in the same step that cancels, settles or forgets the job, and
// scheduleLocked holds back any job for a claimed video and folder. Without it a fresh
// download of the same video (remove, then download again) could start between that check
// and the deletion, and lose its new .part files. Each true result must be followed by
// exactly one removePartials, which drops the claim. Callers hold q.mu.
func (q *JobQueue) claimCleanupLocked(j *job) bool {
	if j.videoID == "" || j.outDir == "" {
		return false
	}
	for _, other := range q.jobs {
		if other != j && other.videoID == j.videoID && core.SamePath(other.outDir, j.outDir) &&
			(other.running || other.status == StatusQueued || other.status == StatusPaused || other.status == StatusWaiting) {
			return false
		}
	}
	q.cleaning = append(q.cleaning, cleanTarget{j.videoID, j.outDir})
	return true
}

// cleaningLocked reports whether j's video and folder have a partials removal in progress.
// Callers hold q.mu.
func (q *JobQueue) cleaningLocked(j *job) bool {
	for _, c := range q.cleaning {
		if c.videoID == j.videoID && core.SamePath(c.outDir, j.outDir) {
			return true
		}
	}
	return false
}

// removePartials deletes a cancelled or failed job's leftover partial files, then drops the
// claim claimCleanupLocked made and starts any job that waited for it.
//
// Only files of the job's video (see fileVideoID) in its output folder are touched.
func (q *JobQueue) removePartials(j *job) {
	// The output folder still gets checked for partials left by helpers that wrote them there
	for _, dir := range []string{core.PartsDir(j.outDir), j.outDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if fileVideoID(name) == j.videoID && partialRe.MatchString(name) {
				removeWithRetry(filepath.Join(dir, name))
			}
		}
	}
	q.mu.Lock()
	for i, c := range q.cleaning {
		if c.videoID == j.videoID && c.outDir == j.outDir {
			q.cleaning = slices.Delete(q.cleaning, i, i+1)
			break
		}
	}
	q.scheduleLocked()
	q.mu.Unlock()
	q.removePartsDirIfIdle(j.outDir)
}

// fileVideoID returns the video id in a name yt-dlp wrote from the output template,
// "Title [id].<suffix>", or "" when it has none. The id is the last " [...]" followed by a
// dot, so a title with brackets of its own ("Part [123]") never passes for another video's
// file; ids have no spaces or brackets, so the suffix cannot hold one.
func fileVideoID(name string) string {
	i := strings.LastIndex(name, " [")
	if i < 0 {
		return ""
	}
	id, _, ok := strings.Cut(name[i+len(" ["):], "].")
	if !ok || strings.ContainsAny(id, "[] ") {
		return ""
	}
	return id
}

// removePartsDirIfIdle deletes outDir's intermediates folder when it is empty and no job is
// running into outDir. A running job may not have written its first .part yet, and yt-dlp
// creates the folder only once before opening it, so removing it then would fail that job. A
// paused download keeps its pieces there, so a non-empty folder stays.
//
// The check and the removal both happen under q.mu, and run() creates the folder after
// scheduleLocked has marked the job running, so a job starting now is either seen as running
// or recreates the folder itself.
func (q *JobQueue) removePartsDirIfIdle(outDir string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, other := range q.jobs {
		if other.running && core.SamePath(other.outDir, outDir) {
			return
		}
	}
	_ = os.Remove(core.PartsDir(outDir))
}

// SweepStaleParts deletes leftovers older than maxAge from the intermediates folders of the
// download folder and its group subfolders, and returns how many files it removed. They are
// what a helper that exited mid-download (or a failed job never cleared) left behind: jobs
// live only in memory, so nothing can resume them.
//
// Only files in a PartsDirName folder that match partialRe (or the MP4 audio fix's
// ".audio.mp4" temp) go, never anything in the download folders themselves, so a finished
// download is never touched. A file whose job is still in the queue is kept whatever its age.
// The server runs it once at startup.
func (q *JobQueue) SweepStaleParts(maxAge time.Duration) int {
	return q.sweepRoot(q.downloadsDir(), maxAge)
}

// sweepRoot is SweepStaleParts for one download folder, root, and its group subfolders.
func (q *JobQueue) sweepRoot(root string, maxAge time.Duration) int {
	dirs := []string{root}
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() != core.PartsDirName {
				dirs = append(dirs, filepath.Join(root, entry.Name()))
			}
		}
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, outDir := range dirs {
		parts := core.PartsDir(outDir)
		entries, err := os.ReadDir(parts)
		if err != nil {
			continue
		}
		live := q.liveVideos(outDir)
		for _, entry := range entries {
			name := entry.Name()
			if !entry.Type().IsRegular() || !(partialRe.MatchString(name) || strings.HasSuffix(name, ".audio.mp4")) {
				continue
			}
			if info, err := entry.Info(); err != nil || info.ModTime().After(cutoff) {
				continue
			}
			if live[fileVideoID(name)] {
				continue
			}
			if os.Remove(filepath.Join(parts, name)) == nil {
				removed++
			}
		}
		q.removePartsDirIfIdle(outDir)
	}
	if removed > 0 {
		log.Printf("jobs: removed %d stale partial files from %s", removed, root)
	}
	return removed
}

// liveVideos returns the video ids of the jobs the queue holds for outDir that are not
// complete (a paused or failed one can still resume or retry), whose partial files stay.
func (q *JobQueue) liveVideos(outDir string) map[string]bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	live := map[string]bool{}
	for _, j := range q.jobs {
		if (j.status != StatusComplete || j.running) && core.SamePath(j.outDir, outDir) {
			live[j.videoID] = true
		}
	}
	return live
}

// readLines calls fn for every line of r until EOF, decoding invalid UTF-8 as U+FFFD.
//
// "\n", "\r\n" and a lone "\r" all end a line. A line longer
// than maxLineBytes is cut there and the rest of it dropped, so the reader keeps draining the
// pipe (a full pipe would block yt-dlp) without unbounded memory.
func readLines(r io.Reader, fn func(string)) {
	br := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	afterCR := false
	emit := func() {
		fn(strings.ToValidUTF8(string(line), "�"))
		line = line[:0]
	}
	for {
		b, err := br.ReadByte()
		if err != nil {
			if len(line) > 0 {
				emit()
			}
			return
		}
		switch {
		case b == '\n' && afterCR:
			afterCR = false
		case b == '\n' || b == '\r':
			afterCR = b == '\r'
			emit()
		default:
			afterCR = false
			if len(line) < maxLineBytes {
				line = append(line, b)
			}
		}
	}
}

// execProcess is a real yt-dlp process whose stdout and stderr share one pipe.
//
// kill and Wait share mu so a kill can never reach a reused process id. The id stays
// reserved until cmd.Wait reaps the process (Windows keeps it while cmd.Process holds its
// handle), and Wait sets waited under mu before calling
// cmd.Wait. So a signal sent under mu while !waited still reaches this process tree, and
// once waited is set nothing is sent. Wait is only called after Output reached EOF, which
// means the tree has closed the pipe and is exiting anyway.
type execProcess struct {
	cmd    *exec.Cmd
	output *os.File
	exited func(killed bool) // core.TrackChild's exit callback

	mu     sync.Mutex
	waited bool
	killed bool
}

func (p *execProcess) Output() io.Reader { return p.output }

func (p *execProcess) Pid() int { return p.cmd.Process.Pid }

// kill stops the process tree the way system.KillTree does (terminate, wait out
// system.KillGrace, force), except that each signal is sent under mu only while Wait has not
// started, and the grace period ends as soon as Wait starts rather than polling the group.
func (p *execProcess) kill() error {
	sent, err := p.signal(system.TerminateTree)
	if !sent || err != nil || system.KillGrace == 0 {
		return err
	}
	deadline := time.Now().Add(system.KillGrace)
	for time.Now().Before(deadline) {
		if p.isWaited() {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, err = p.signal(system.ForceKillTree)
	return err
}

// signal runs send on the process id under mu unless Wait has started, and reports whether
// it ran.
func (p *execProcess) signal(send func(pid int) error) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waited {
		return false, nil
	}
	p.killed = true
	return true, send(p.cmd.Process.Pid)
}

func (p *execProcess) isWaited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waited
}

func (p *execProcess) Wait() int {
	p.mu.Lock()
	p.waited = true
	killed := p.killed
	p.mu.Unlock()
	err := p.cmd.Wait()
	p.output.Close()
	p.exited(killed)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		return exitErr.ExitCode()
	}
	return -1
}

// StartYtDlp starts argv (yt-dlp, or ffmpeg for a size-limited conversion) with no stdin,
// core.ChildEnv and both output streams on one pipe,
// hidden and at low priority in its own process group (system.PrepareChild), so
// KillProcessTree takes ffmpeg down with it.
//
// The parent's copy of the pipe's write end is closed once the child has started, so Output
// reaches EOF when the child and everything it spawned have exited.
func StartYtDlp(argv []string) (Process, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = writer
	cmd.Stderr = writer
	cmd.Env = core.ChildEnv()
	system.PrepareChild(cmd)
	exited := core.TrackChild()
	err = cmd.Start()
	writer.Close()
	if err != nil {
		reader.Close()
		exited(false)
		return nil, err
	}
	system.AfterStart(cmd)
	return &execProcess{cmd: cmd, output: reader, exited: exited}, nil
}

// KillProcessTree kills a process and everything it started (system.KillTree), logging a
// failure rather than returning it, since a caller could do nothing more. A process from
// StartYtDlp is killed only while it has not been reaped (see execProcess).
func KillProcessTree(p Process) {
	var err error
	if ep, ok := p.(*execProcess); ok {
		err = ep.kill()
	} else {
		err = system.KillTree(p.Pid())
	}
	if err != nil {
		log.Printf("jobs: could not kill process %d: %v", p.Pid(), err)
	}
}
