// Package server is the helper's local HTTP API on 127.0.0.1: the request guard, CORS, the
// routes the extension calls, the download queue and the server's lifecycle (idle timeout,
// port-in-use handling, shutdown).
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"vidgrab/internal/auth"
	"vidgrab/internal/core"
	"vidgrab/internal/system"
)

const (
	// Host is the only interface the server listens on.
	Host = "127.0.0.1"
	// InfoCacheTTL is how long an /info summary is reused.
	InfoCacheTTL = 10 * time.Minute
	// InfoCacheMax bounds the number of cached /info summaries.
	InfoCacheMax = 200
	// VideoCacheTTL is how long a video's full JSON from /info or a job's fetch is kept for its
	// download to load (see Server.cachedVideo). A download from the panel or the three-dot menu
	// follows /info within moments, so a few minutes is plenty, and it stays far inside the
	// InfoMaxAge a download accepts.
	VideoCacheTTL = 5 * time.Minute
	// VideoCacheMax bounds the full JSON kept. A YouTube video's is often 0.5-1.5 MB of text
	// (automatic_captions lists every translated caption track) and several times that once
	// decoded, so only the last few videos are kept.
	VideoCacheMax = 3
	// ExpandTimeout bounds listing a playlist or channel when queueing it, which can take far
	// longer than the panel's /info call for a large channel.
	ExpandTimeout = 120 * time.Second
	// PickFolderTimeout bounds how long the folder dialog of POST /pick-folder stays open.
	PickFolderTimeout = 5 * time.Minute
	// ListEntryTime is the extra time /info allows per playlist or channel entry it lists, on
	// top of core.InfoTimeout. Listing 201 entries of a 5000-video channel took about 5s (25 ms
	// each), so 40 ms leaves room for a slow connection; see listTimeout.
	ListEntryTime = 40 * time.Millisecond
	// SettingsFile is the settings file name inside the data directory.
	SettingsFile = "settings.json"
	// SetupError is the 503 message while yt-dlp and ffmpeg are still being installed.
	SetupError = "Setting up yt-dlp and ffmpeg"
	// errNeedsFfmpeg and needsFfmpegDetail refuse (or fail) a download that cannot work
	// without ffmpeg.
	errNeedsFfmpeg    = "This download needs ffmpeg"
	needsFfmpegDetail = "ffmpeg is not set up yet; check the VidGrab popup for setup errors."

	maxBodyBytes  = 1 << 20
	maxDetailLen  = 500
	clientHeader  = "X-Ytdl-Client" // canonical form of auth.ClientHeader
	corsMaxAge    = "600"
	corsMethods   = "GET, POST, PUT, DELETE"
	corsHeaders   = "Accept, Accept-Language, Content-Language, Content-Type, X-YTDL-Client, X-YTDL-Token"
	shutdownGrace = 5 * time.Second
)

var (
	allowedHosts    = map[string]bool{"127.0.0.1": true, "localhost": true}
	extensionOrigin = regexp.MustCompile(`^moz-extension://[0-9a-fA-F-]+$`)
	// Request headers a preflight may ask for (lower case): the CORS-safelisted ones plus ours
	corsAllowedHeaders = map[string]bool{
		"accept": true, "accept-language": true, "content-language": true, "content-type": true,
		"x-ytdl-client": true, "x-ytdl-token": true,
	}
	corsAllowedMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true}
)

// ToolsState is the part of system.Tools the server needs: the setup state for /health and
// the 503 answer, the tool paths once ready, whether ffmpeg is among them, the JavaScript
// runtime for yt-dlp, and Start to retry a failed setup (POST /setup).
type ToolsState interface {
	Status() system.ToolsStatus
	Paths() (ytdlp string, ffmpegDir string, ok bool)
	FfmpegReady() bool
	JSRuntime() string
	Start()
}

// InfoFetcher returns raw yt-dlp JSON for a canonical URL (core.FetchRawInfo's contract: items
// limits a flat listing to a --playlist-items spec, "" lists every entry; a
// *core.YtDlpTimeout when ctx's deadline passes, a *core.YtDlpError for other failures).
type InfoFetcher func(ctx context.Context, url string, flat bool, items string, cookies bool) (map[string]any, error)

// Config holds everything a Server depends on; tests replace the functions with fakes. Nil
// fields get the real implementations unless noted.
type Config struct {
	// Version is the helper version reported by /health.
	Version string
	// Token is the install token every request except GET /health must carry; "" turns the
	// check off (tests only).
	Token string
	// SettingsPath is where settings persist; "" keeps them in memory only.
	SettingsPath string
	// Tools reports the yt-dlp/ffmpeg setup. Required.
	Tools ToolsState
	// Updater checks and installs yt-dlp updates. Required. New sets its Busy field and wraps
	// its Install so an update holds the queue (see New).
	Updater *system.Updater
	// FetchInfo runs yt-dlp -J; by default core.FetchRawInfo with the Tools paths.
	FetchInfo InfoFetcher
	// Ffmpeg reports whether ffmpeg is usable; by default Tools.FfmpegReady, which is false
	// when a failed setup left yt-dlp in place without ffmpeg.
	Ffmpeg func() bool
	// DownloadsDir returns the download folder; system.DownloadsDir by default.
	DownloadsDir func() string
	// StartProcess and KillProcess run yt-dlp for downloads and ffmpeg for size-limited
	// conversions; StartYtDlp and KillProcessTree by default.
	StartProcess StartFunc
	KillProcess  KillFunc
	// Encoder picks the H.264 encoder for size-limited conversions; a process-wide
	// core.EncoderProbe by default.
	Encoder func(ctx context.Context, ffmpeg string) string
	// OpenFile and Reveal open a finished download or show it in the file manager;
	// system.OpenFile and system.Reveal by default.
	OpenFile func(path string) error
	Reveal   func(path string) error
	// PickFolder shows the folder dialog for POST /pick-folder and returns the chosen folder, or
	// cancelled when the user closed it; system.PickFolder by default. ctx ends when the request
	// does or PickFolderTimeout passes, and the dialog closes with it.
	PickFolder func(ctx context.Context) (path string, cancelled bool, err error)
}

// apiError is an error answered as {"error", "detail"} with the given status.
type apiError struct {
	status int
	msg    string
	detail string
}

func (e *apiError) Error() string { return e.msg }

func newAPIError(status int, msg, detail string) *apiError {
	return &apiError{status: status, msg: msg, detail: detail}
}

// settingsStore holds the backend settings, persisted as JSON so they survive restarts before
// the extension pushes them.
type settingsStore struct {
	path    string
	mu      sync.Mutex
	current core.Settings
}

func newSettingsStore(path string) *settingsStore {
	s := &settingsStore{path: path, current: core.DefaultSettings()}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if loaded, err := core.DecodeSettings(data); err == nil {
				s.current = loaded
			}
		}
	}
	return s
}

// get returns the current settings.
func (s *settingsStore) get() core.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// update merges the fields present in a PUT /settings body, persists the result and returns
// the full settings. A failed save is logged; the new settings still apply.
func (s *settingsStore) update(changes core.SettingsUpdate) core.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = s.current.Apply(changes)
	if s.path != "" {
		data, _ := json.Marshal(s.current)
		err := os.MkdirAll(filepath.Dir(s.path), 0o700)
		if err == nil {
			err = os.WriteFile(s.path, data, 0o600)
		}
		if err != nil {
			log.Printf("server: could not save settings: %v", err)
		}
	}
	return s.current
}

// cacheKey names an /info summary by the settings it was fetched under. The list limit is part
// of it, so a listing still running when list_limit changes is cached under the old limit and
// never answers for the new one.
type cacheKey struct {
	url       string
	cookies   bool
	listLimit int
}

// keyFor is the cache key for a canonical URL under the given settings.
func keyFor(canonical string, settings core.Settings) cacheKey {
	return cacheKey{canonical, settings.Cookies, settings.ListLimit}
}

type cacheEntry struct {
	at      time.Time
	summary core.Info
}

// videoKey names a video's full JSON by the cookies setting it was fetched under, since
// signing in can change the formats offered.
type videoKey struct {
	url     string
	cookies bool
}

// videoEntry is a video's full JSON and when its fetch started.
type videoEntry struct {
	at  time.Time
	raw map[string]any
}

// Server is the HTTP API: the routes share the queue, settings, updater, /info cache and the
// clock of the last accepted request.
type Server struct {
	cfg      Config
	queue    *JobQueue
	settings *settingsStore
	handler  http.Handler

	// cacheMu guards both caches: the /info summaries and the full JSON of the last few videos.
	// cacheGen counts clearInfoCache calls, so a fetch that started before one (an update of
	// yt-dlp) is not stored after it.
	cacheMu  sync.Mutex
	cache    map[cacheKey]cacheEntry
	videos   map[videoKey]videoEntry
	cacheGen uint64

	// lastRequest is nanoseconds since base (a monotonic reading) of the last request that
	// passed the guard
	base        time.Time
	lastRequest atomic.Int64

	stopOnce sync.Once
	stopped  chan struct{}

	// picking is set while a folder dialog is open, so a second POST /pick-folder gets 409
	picking atomic.Bool

	// life ends when serve returns; background work started by requests (the installed
	// version read) runs under it rather than under the request's context
	life    context.Context
	endLife context.CancelFunc
}

// New builds a Server from cfg.
//
// It also wires cfg.Updater to the queue: Busy reports running downloads, and Install is
// wrapped so queued jobs cannot start while yt-dlp is replaced (the automatic update included)
// and the /info caches and read-ahead are cleared after a successful update. Install refuses
// with system.ErrUpdateBusy when a download started between Busy's check and the hold.
func New(cfg Config) *Server {
	s := &Server{
		cfg:      cfg,
		settings: newSettingsStore(cfg.SettingsPath),
		cache:    map[cacheKey]cacheEntry{},
		videos:   map[videoKey]videoEntry{},
		base:     time.Now(),
		stopped:  make(chan struct{}),
	}
	s.life, s.endLife = context.WithCancel(context.Background())
	s.touch()
	if s.cfg.FetchInfo == nil {
		s.cfg.FetchInfo = s.fetchWithTools
	}
	if s.cfg.Ffmpeg == nil {
		s.cfg.Ffmpeg = s.cfg.Tools.FfmpegReady
	}
	if s.cfg.OpenFile == nil {
		s.cfg.OpenFile = system.OpenFile
	}
	if s.cfg.Reveal == nil {
		s.cfg.Reveal = system.Reveal
	}
	if s.cfg.PickFolder == nil {
		s.cfg.PickFolder = system.PickFolder
	}
	current := s.settings.get()
	s.queue = NewJobQueue(QueueConfig{
		Concurrency:  current.Concurrency,
		Fragments:    current.Fragments,
		Cookies:      current.Cookies,
		GroupLimit:   current.GroupLimit,
		KeepFinished: current.KeepFinished,
		DownloadsDir: cfg.DownloadsDir,
		Ffmpeg:       s.cfg.Ffmpeg,
		Tools:        s.coreTools,
		Start:        cfg.StartProcess,
		Kill:         cfg.KillProcess,
		// A complete listing /info already cached is reused, since selecting from it costs
		// no yt-dlp run. Otherwise only the items in range are listed, and that partial
		// listing stays out of the /info cache.
		FetchInfo: func(canonical string, items []core.ItemRange) (map[string]any, error) {
			parsed, err := core.Classify(canonical)
			if err != nil {
				return nil, err
			}
			// Reuse a cached listing only when it is complete and skipped no entry: the summary
			// keeps well-formed entries only, so a gap would shift every later position against
			// the ranged fetch, which numbers by yt-dlp's real list positions
			if summary, ok := s.cachedInfo(parsed.Canonical); ok && summary.EntryCount != nil && *summary.EntryCount == len(summary.Entries) {
				return listing(summary), nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), ExpandTimeout)
			defer cancel()
			return s.cfg.FetchInfo(ctx, parsed.Canonical, true, core.FormatItems(items), s.settings.get().Cookies)
		},
		TitleLookup: s.cachedTitle,
		// The full JSON /info or an earlier job fetched for the video in the last few minutes
		// answers without yt-dlp; a fetch here is kept the same way, for the next job of the
		// same video
		VideoInfo: func(ctx context.Context, canonical string, cookies bool) (map[string]any, time.Time, error) {
			return s.videoInfo(ctx, canonical, cookies, true)
		},
		CachedVideoInfo: s.cachedVideo,
		// The queue holds what it reads ahead itself, so those reads stay out of the few
		// entries kept for the panel and never push one out
		PrefetchInfo: func(ctx context.Context, canonical string, cookies bool) (map[string]any, time.Time, error) {
			return s.videoInfo(ctx, canonical, cookies, false)
		},
		Encoder: cfg.Encoder,
	})

	updater := cfg.Updater
	updater.Busy = s.queue.Running
	install := updater.Install
	updater.Install = func(ctx context.Context) error {
		release := s.queue.Hold()
		defer release()
		if s.queue.Running() {
			return system.ErrUpdateBusy
		}
		if err := install(ctx); err != nil {
			return err
		}
		s.clearInfoCache()
		return nil
	}

	s.handler = s.routes()
	return s
}

// Queue returns the server's download queue.
func (s *Server) Queue() *JobQueue { return s.queue }

// Handler returns the guarded HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Stopped is closed once POST /shutdown has been answered.
func (s *Server) Stopped() <-chan struct{} { return s.stopped }

// touch records a request that passed the guard, for the idle timeout.
func (s *Server) touch() { s.lastRequest.Store(int64(time.Since(s.base))) }

// idleFor returns how long ago the last accepted request arrived.
func (s *Server) idleFor() time.Duration {
	return time.Since(s.base) - time.Duration(s.lastRequest.Load())
}

func (s *Server) coreTools() core.Tools {
	ytdlp, ffmpegDir, _ := s.cfg.Tools.Paths()
	return core.Tools{YtDlp: ytdlp, FfmpegDir: ffmpegDir, JSRuntime: s.cfg.Tools.JSRuntime()}
}

// fetchWithTools is the default InfoFetcher: core.FetchRawInfo with the downloaded tools.
func (s *Server) fetchWithTools(ctx context.Context, url string, flat bool, items string, cookies bool) (map[string]any, error) {
	ytdlp, ffmpegDir, ok := s.cfg.Tools.Paths()
	if !ok {
		return nil, &core.YtDlpError{Message: SetupError}
	}
	return core.FetchRawInfo(ctx, core.Tools{YtDlp: ytdlp, FfmpegDir: ffmpegDir, JSRuntime: s.cfg.Tools.JSRuntime()}, url, flat, items, cookies, nil)
}

// cachedInfo returns the unexpired /info summary for a canonical URL under the current cookies
// and list_limit settings, without calling yt-dlp.
func (s *Server) cachedInfo(canonical string) (core.Info, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	hit, ok := s.cache[keyFor(canonical, s.settings.get())]
	if !ok || time.Since(hit.at) >= InfoCacheTTL {
		return core.Info{}, false
	}
	return hit.summary, true
}

// info returns the /info summary for a URL, from the 10-minute cache when possible. Errors are
// the fetcher's (*core.YtDlpError or *core.YtDlpTimeout).
//
// A playlist or channel is listed only as far as entry limit+1, limit being the list_limit
// setting. When that extra entry comes back the list is longer than limit: the summary keeps
// the first limit entries and a nil EntryCount (null to the add-on, which then shows no
// count), and a nil EntryCount is what keeps job creation from treating the cached listing as
// complete. The cache key holds the limit, so a cached summary always matches the current one.
func (s *Server) info(ctx context.Context, parsed core.ParsedUrl) (core.Info, error) {
	if summary, ok := s.cachedInfo(parsed.Canonical); ok {
		return summary, nil
	}
	settings := s.settings.get()
	cookies, limit := settings.Cookies, settings.ListLimit
	key := keyFor(parsed.Canonical, settings)
	list := parsed.Kind != core.KindVideo
	items := ""
	if list {
		items = core.FormatItems([]core.ItemRange{{Start: 1, End: limit + 1}})
	}
	at, gen := time.Now(), s.generation()
	raw, err := s.cfg.FetchInfo(ctx, parsed.Canonical, list, items, cookies)
	if err != nil {
		return core.Info{}, err
	}
	// A video's JSON is the same -J a job fetches, so its download can load it rather than
	// extract the video a second time
	if !list {
		s.rememberVideo(parsed.Canonical, cookies, raw, at, gen)
	}
	summary := core.SummariseInfo(raw, parsed.Kind)
	// Count the raw entries: the summary drops malformed ones, which still took a place
	if entries, _ := raw["entries"].([]any); list && len(entries) > limit {
		summary.EntryCount = nil
		summary.Entries = summary.Entries[:min(len(summary.Entries), limit)]
	}
	now := time.Now()
	s.cacheMu.Lock()
	// A summary fetched by the yt-dlp an update replaced meanwhile is answered but not kept
	if gen == s.cacheGen {
		if len(s.cache) >= InfoCacheMax {
			s.evictLocked(now)
		}
		s.cache[key] = cacheEntry{at: now, summary: summary}
	}
	s.cacheMu.Unlock()
	return summary, nil
}

// listing turns an /info summary into the {title, entries: [{id, title}]} shape the queue
// expands, so queueing a playlist right after /info reuses the cached listing.
func listing(summary core.Info) map[string]any {
	entries := make([]any, len(summary.Entries))
	for i, e := range summary.Entries {
		entries[i] = map[string]any{"id": e.ID, "title": e.Title}
	}
	return map[string]any{"title": summary.Title, "entries": entries}
}

// evictLocked drops every expired entry, or the oldest one when none has expired; the caller
// holds cacheMu.
func (s *Server) evictLocked(now time.Time) {
	removed := false
	var oldestKey cacheKey
	var oldest time.Time
	first := true
	for k, e := range s.cache {
		if now.Sub(e.at) >= InfoCacheTTL {
			delete(s.cache, k)
			removed = true
			continue
		}
		if first || e.at.Before(oldest) {
			oldestKey, oldest, first = k, e.at, false
		}
	}
	if !removed && !first {
		delete(s.cache, oldestKey)
	}
}

// cachedTitle returns a video title already known from /info or a job's fetch of the full
// JSON, without calling yt-dlp.
func (s *Server) cachedTitle(canonical string) string {
	settings := s.settings.get()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if hit, ok := s.cache[keyFor(canonical, settings)]; ok {
		if title, _ := hit.summary.Title.(string); title != "" {
			return title
		}
	}
	s.dropOldVideosLocked(time.Now())
	title, _ := s.videos[videoKey{canonical, settings.Cookies}].raw["title"].(string)
	return title
}

// videoInfo returns a video's full JSON and when its fetch started: the cached copy while
// there is one (see cachedVideo), else a fetch bounded by core.InfoTimeout, kept in the cache
// when remember is set.
func (s *Server) videoInfo(ctx context.Context, canonical string, cookies, remember bool) (map[string]any, time.Time, error) {
	if raw, at, ok := s.cachedVideo(canonical, cookies); ok {
		return raw, at, nil
	}
	ctx, cancel := context.WithTimeout(ctx, core.InfoTimeout)
	defer cancel()
	// The format URLs' lifetime counts from the extraction, so the age runs from the start of
	// the fetch
	at, gen := time.Now(), s.generation()
	raw, err := s.cfg.FetchInfo(ctx, canonical, false, "", cookies)
	if err != nil {
		return nil, time.Time{}, err
	}
	if remember {
		s.rememberVideo(canonical, cookies, raw, at, gen)
	}
	return raw, at, nil
}

// generation returns the cache generation a fetch starting now belongs to (see cacheGen).
func (s *Server) generation() uint64 {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.cacheGen
}

// cachedVideo returns a video's full JSON and when its fetch started, while it is younger
// than VideoCacheTTL, fetched under the given cookies setting. The map is shared and must not
// be changed.
func (s *Server) cachedVideo(canonical string, cookies bool) (map[string]any, time.Time, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.dropOldVideosLocked(time.Now())
	hit, ok := s.videos[videoKey{canonical, cookies}]
	if !ok {
		return nil, time.Time{}, false
	}
	return hit.raw, hit.at, true
}

// rememberVideo keeps a video's full JSON, fetched from at, for cachedVideo. A fetch from an
// older generation than the cache's (one that started before clearInfoCache) is dropped.
// Past VideoCacheMax the oldest entry makes room.
func (s *Server) rememberVideo(canonical string, cookies bool, raw map[string]any, at time.Time, gen uint64) {
	key := videoKey{canonical, cookies}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if gen != s.cacheGen {
		return
	}
	s.dropOldVideosLocked(time.Now())
	if _, ok := s.videos[key]; !ok && len(s.videos) >= VideoCacheMax {
		var oldestKey videoKey
		var oldest time.Time
		first := true
		for k, e := range s.videos {
			if first || e.at.Before(oldest) {
				oldestKey, oldest, first = k, e.at, false
			}
		}
		delete(s.videos, oldestKey)
	}
	s.videos[key] = videoEntry{at: at, raw: raw}
}

// dropOldVideosLocked forgets the full JSON older than VideoCacheTTL, so it is not held in
// memory past its use. Every read and write of the cache calls it, and the panel and the
// queue read it often, so an expired entry rarely outlives its TTL by much. The caller holds
// cacheMu.
func (s *Server) dropOldVideosLocked(now time.Time) {
	for k, e := range s.videos {
		if now.Sub(e.at) >= VideoCacheTTL {
			delete(s.videos, k)
		}
	}
}

// clearInfoCache forgets what the yt-dlp an update replaced has read: the /info caches and the
// queue's read-ahead.
func (s *Server) clearInfoCache() {
	s.cacheMu.Lock()
	s.cache = map[cacheKey]cacheEntry{}
	s.videos = map[videoKey]videoEntry{}
	s.cacheGen++
	s.cacheMu.Unlock()
	s.queue.clearPrefetched()
}

// Responses

// writeJSON writes body as JSON with the given status. HTML escaping is off so "<", ">" and "&"
// in titles and errors arrive as written.
func writeJSON(w http.ResponseWriter, status int, body any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":"Internal Server Error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// writeError writes the standard {"error", "detail"} body; detail is left out when empty.
func writeError(w http.ResponseWriter, status int, msg, detail string) {
	body := map[string]string{"error": msg}
	if detail != "" {
		body["detail"] = detail
	}
	writeJSON(w, status, body)
}

// invalidRequest is the 400 answer for a body or query that fails validation, with the problem
// list cut to 500 characters.
func invalidRequest(detail string) *apiError {
	if utf8.RuneCountInString(detail) > maxDetailLen {
		detail = string([]rune(detail)[:maxDetailLen])
	}
	return newAPIError(http.StatusBadRequest, "Invalid request", detail)
}

// fromError maps a queue, URL, yt-dlp or update error to its API answer.
func fromError(err error) *apiError {
	var api *apiError
	var invalidURL *core.InvalidUrl
	var invalidItems *core.InvalidItems
	var jobErr *JobError
	var timeout *core.YtDlpTimeout
	var ytErr *core.YtDlpError
	var updateErr *system.UpdateError
	switch {
	case errors.As(err, &api):
		return api
	case errors.As(err, &invalidURL):
		return newAPIError(http.StatusBadRequest, invalidURL.Message, "")
	case errors.As(err, &invalidItems):
		return newAPIError(http.StatusBadRequest, invalidItems.Message, "")
	case errors.As(err, &jobErr):
		return newAPIError(jobErr.Status, jobErr.Message, jobErr.Detail)
	// The timeout first: errors.As also matches it as *core.YtDlpError
	case errors.As(err, &timeout):
		return newAPIError(http.StatusGatewayTimeout, timeout.Message, timeout.Detail)
	case errors.As(err, &ytErr):
		return newAPIError(http.StatusBadGateway, ytErr.Message, ytErr.Detail)
	case errors.Is(err, system.ErrUpdateBusy):
		return newAPIError(http.StatusConflict, err.Error(), "")
	case errors.As(err, &updateErr):
		return newAPIError(http.StatusBadGateway, updateErr.Message, updateErr.Detail)
	}
	log.Printf("server: unexpected error: %v", err)
	return newAPIError(http.StatusInternalServerError, "Internal Server Error", "")
}

// handlerFunc is a route that returns its body or an error.
type handlerFunc func(r *http.Request) (status int, body any, err error)

func (h handlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status, body, err := h(r)
	if err != nil {
		api := fromError(err)
		writeError(w, api.status, api.msg, api.detail)
		return
	}
	writeJSON(w, status, body)
}

// Query parameters

// queryValue returns the last value of a query parameter (as Starlette reads repeated ones),
// checking its length in characters. present is false when the parameter is absent.
func queryValue(r *http.Request, name string, maxLen int) (value string, present bool, err error) {
	values, ok := r.URL.Query()[name]
	if !ok || len(values) == 0 {
		return "", false, nil
	}
	value = values[len(values)-1]
	if maxLen > 0 && utf8.RuneCountInString(value) > maxLen {
		return "", true, invalidRequest(fmt.Sprintf("query.%s: String should have at most %d characters", name, maxLen))
	}
	return value, true, nil
}

// queryBool parses a boolean query parameter (1/0, true/false, t/f, yes/no, y/n, on/off, any
// case); absent means false.
func queryBool(r *http.Request, name string) (bool, error) {
	value, present, _ := queryValue(r, name, 0)
	if !present {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "on", "t", "true", "y", "yes":
		return true, nil
	case "0", "off", "f", "false", "n", "no":
		return false, nil
	}
	return false, invalidRequest(fmt.Sprintf("query.%s: Input should be a valid boolean, unable to interpret input", name))
}

// readBody reads a request body of at most maxBodyBytes.
func readBody(r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, invalidRequest("body: " + err.Error())
	}
	if len(data) > maxBodyBytes {
		return nil, newAPIError(http.StatusRequestEntityTooLarge, "Request body too large", "")
	}
	return data, nil
}

// decodeError turns a core.Decode* failure into the 400 "Invalid request" answer.
func decodeError(err error) error {
	return invalidRequest(err.Error())
}

// Guard, CORS and routing

// hostAllowed accepts only loopback Host headers, which blocks DNS-rebinding pages.
func hostAllowed(hostHeader string) bool {
	host := hostHeader
	if !strings.HasPrefix(hostHeader, "[") {
		if i := strings.LastIndex(hostHeader, ":"); i >= 0 {
			host = hostHeader[:i]
			// A port, when present, must be all digits ("127.0.0.1:x.evil.com" is not a host)
			port := hostHeader[i+1:]
			if port == "" || strings.Trim(port, "0123456789") != "" {
				return false
			}
		}
	}
	return allowedHosts[strings.ToLower(host)]
}

// ServeHTTP runs the guard, then CORS, then the routes.
//
// The guard rejects anything a web page could send. The custom X-YTDL-Client header forces a
// CORS preflight that only moz-extension:// origins pass, and any other Origin is refused
// outright. Preflights themselves carry no custom header, so they go through to CORS once the
// Origin has been checked. Every other extension shares the moz-extension:// scheme, and local
// programs send no Origin at all, so the install token is what limits the API to this
// extension. GET /health is exempt: the extension checks the server's proof there before it
// sends the token. Guard rejections carry no CORS headers.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !hostAllowed(r.Host) {
		writeError(w, http.StatusForbidden, "Forbidden host", "")
		return
	}
	origins, hasOrigin := r.Header["Origin"]
	origin := ""
	if hasOrigin && len(origins) > 0 {
		origin = origins[0]
	}
	if hasOrigin && !strings.HasPrefix(origin, "moz-extension://") {
		writeError(w, http.StatusForbidden, "Forbidden origin", "")
		return
	}
	if r.Method != http.MethodOptions && r.Header.Get(clientHeader) != "1" {
		writeError(w, http.StatusForbidden, "Missing X-YTDL-Client header", "")
		return
	}
	if s.cfg.Token != "" && r.Method != http.MethodOptions && r.URL.Path != "/health" &&
		!auth.TokenMatches(s.cfg.Token, r.Header.Get(auth.TokenHeader)) {
		writeError(w, http.StatusUnauthorized, "Backend key rejected", "Reload the extension so it fetches the key again.")
		return
	}
	s.touch()

	// CORS, following Starlette's CORSMiddleware: a preflight is answered here for any path
	if _, isPreflight := r.Header["Access-Control-Request-Method"]; isPreflight && r.Method == http.MethodOptions {
		s.preflight(w, r, origin)
		return
	}
	if hasOrigin {
		w.Header().Add("Vary", "Origin")
		if extensionOrigin.MatchString(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
	}
	s.handler.ServeHTTP(w, r)
}

// preflight answers a CORS preflight: 200 "OK" when the origin, method and requested headers
// are all allowed, else 400 naming what was not.
func (s *Server) preflight(w http.ResponseWriter, r *http.Request, origin string) {
	h := w.Header()
	h.Set("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", corsMethods)
	h.Set("Access-Control-Max-Age", corsMaxAge)
	h.Set("Access-Control-Allow-Headers", corsHeaders)
	var failures []string
	if extensionOrigin.MatchString(origin) {
		h.Set("Access-Control-Allow-Origin", origin)
	} else {
		failures = append(failures, "origin")
	}
	if !corsAllowedMethods[r.Header.Get("Access-Control-Request-Method")] {
		failures = append(failures, "method")
	}
	if requested, ok := r.Header["Access-Control-Request-Headers"]; ok && len(requested) > 0 {
		for _, name := range strings.Split(requested[0], ",") {
			if !corsAllowedHeaders[strings.ToLower(strings.TrimSpace(name))] {
				failures = append(failures, "headers")
				break
			}
		}
	}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	if len(failures) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "Disallowed CORS "+strings.Join(failures, ", "))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "OK")
}

// statusRecorder captures the status an unmatched-route handler would send, discarding its
// plain-text body so the JSON error shape can be written instead.
type statusRecorder struct {
	header http.Header
	status int
}

func (s *statusRecorder) Header() http.Header         { return s.header }
func (s *statusRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (s *statusRecorder) WriteHeader(status int)      { s.status = status }

// routes builds the API mux, answering unknown paths (404) and wrong methods (405) in the
// {"error"} shape.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", handlerFunc(s.handleHealth))
	mux.Handle("GET /info", handlerFunc(s.handleInfo))
	mux.Handle("POST /jobs", handlerFunc(s.handleCreateJobs))
	mux.Handle("GET /jobs", handlerFunc(s.handleListJobs))
	mux.Handle("DELETE /jobs", handlerFunc(s.handleClearJobs))
	mux.Handle("DELETE /jobs/{id}", handlerFunc(s.handleRemoveJob))
	mux.Handle("POST /jobs/{id}/{action}", handlerFunc(s.handleJobAction))
	mux.Handle("PUT /settings", handlerFunc(s.handlePutSettings))
	mux.Handle("POST /pick-folder", handlerFunc(s.handlePickFolder))
	mux.Handle("POST /update", handlerFunc(s.handleUpdate))
	mux.Handle("POST /setup", handlerFunc(s.handleSetup))
	mux.Handle("POST /shutdown", handlerFunc(s.handleShutdown))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{header: http.Header{}, status: http.StatusOK}
		mux.ServeHTTP(rec, r)
		switch rec.status {
		case http.StatusMethodNotAllowed:
			if allow := rec.header.Get("Allow"); allow != "" {
				w.Header().Set("Allow", allow)
			}
			writeError(w, http.StatusMethodNotAllowed, "Method Not Allowed", "")
		case http.StatusNotFound:
			writeError(w, http.StatusNotFound, "Not Found", "")
		default:
			// A redirect for an uncleaned path: replay it for real
			mux.ServeHTTP(w, r)
		}
	})
}

// Routes

// healthBody is the GET /health response.
type healthBody struct {
	Status          string             `json:"status"`
	Version         string             `json:"version"`
	Ffmpeg          bool               `json:"ffmpeg"`
	YtDlpVersion    string             `json:"yt_dlp_version"`
	YtDlpLatest     *string            `json:"yt_dlp_latest"`
	UpdateAvailable bool               `json:"update_available"`
	Concurrency     int                `json:"concurrency"`
	Fragments       int                `json:"fragments"`
	Cookies         bool               `json:"cookies"`
	AutoUpdate      bool               `json:"auto_update"`
	Tools           system.ToolsStatus `json:"tools"`
	// SetupRetry tells the add-on POST /setup exists, so it can offer to retry a failed setup
	SetupRetry bool `json:"setup_retry"`
	// RemoveJob tells the add-on DELETE /jobs/{id} exists, so it can show a row's remove button
	RemoveJob bool `json:"remove_job"`
	// FileHandling tells the add-on jobs take file_exists, number_prefix and download_dir and
	// POST /jobs/{id}/resolve exists, so it can show those settings
	FileHandling bool `json:"file_handling"`
	// PickFolder tells the add-on POST /pick-folder exists, so it can show the Browse button
	PickFolder bool   `json:"pick_folder"`
	Proof      string `json:"proof,omitempty"`
}

func (s *Server) handleHealth(r *http.Request) (int, any, error) {
	nonce, _, err := queryValue(r, "nonce", auth.MaxNonceLength)
	if err != nil {
		return 0, nil, err
	}
	settings := s.settings.get()
	updater := s.cfg.Updater
	// Only the cached version is read here: `yt-dlp --version` can outlast the callers'
	// timeouts. Until it is known, a background read is (re)started under the server's life
	if updater.CachedInstalled() == "" {
		if _, _, ok := s.cfg.Tools.Paths(); ok {
			updater.WarmInstalled(s.life)
		}
	}
	body := healthBody{
		Status:          "ok",
		Version:         s.cfg.Version,
		Ffmpeg:          s.cfg.Ffmpeg(),
		YtDlpVersion:    updater.InstalledVersion(),
		YtDlpLatest:     optional(updater.Latest()),
		UpdateAvailable: updater.UpdateAvailable(),
		Concurrency:     settings.Concurrency,
		Fragments:       settings.Fragments,
		Cookies:         settings.Cookies,
		AutoUpdate:      settings.AutoUpdate,
		Tools:           s.cfg.Tools.Status(),
		SetupRetry:      true,
		RemoveJob:       true,
		FileHandling:    true,
		PickFolder:      true,
	}
	if s.cfg.Token != "" && nonce != "" {
		body.Proof = auth.Proof(s.cfg.Token, nonce)
	}
	return http.StatusOK, body, nil
}

// requireTools answers 503 while yt-dlp and ffmpeg are being set up, with the current step (or
// the setup error) as the detail. Once yt-dlp is in place it passes even when the ffmpeg step
// failed: a download that needs ffmpeg is then refused by the 422 check instead.
func (s *Server) requireTools() error {
	if _, _, ok := s.cfg.Tools.Paths(); ok {
		return nil
	}
	status := s.cfg.Tools.Status()
	detail := status.Step
	if status.State == system.ToolsError && status.Error != "" {
		detail = status.Error
	}
	return newAPIError(http.StatusServiceUnavailable, SetupError, detail)
}

func (s *Server) handleInfo(r *http.Request) (int, any, error) {
	if err := s.requireTools(); err != nil {
		return 0, nil, err
	}
	raw, present, err := queryValue(r, "url", core.MaxURLLength)
	if err != nil {
		return 0, nil, err
	}
	if !present {
		return 0, nil, invalidRequest("query.url: Field required")
	}
	parsed, err := core.Classify(raw)
	if err != nil {
		return 0, nil, err
	}
	timeout := core.InfoTimeout
	if parsed.Kind != core.KindVideo {
		timeout = listTimeout(s.settings.get().ListLimit)
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	summary, err := s.info(ctx, parsed)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, summary, nil
}

func (s *Server) handleCreateJobs(r *http.Request) (int, any, error) {
	if err := s.requireTools(); err != nil {
		return 0, nil, err
	}
	data, err := readBody(r)
	if err != nil {
		return 0, nil, err
	}
	body, err := core.DecodeJobRequest(data)
	if err != nil {
		return 0, nil, decodeError(err)
	}
	parsed, err := core.Classify(body.URL)
	if err != nil {
		return 0, nil, err
	}
	if parsed.Kind != core.KindVideo && body.Options.Clipped() {
		return 0, nil, newAPIError(http.StatusBadRequest, "Clips work on single videos only", "")
	}
	if core.NeedsFfmpeg(body.Options) && !s.cfg.Ffmpeg() {
		return 0, nil, newAPIError(http.StatusUnprocessableEntity, errNeedsFfmpeg, needsFfmpegDetail)
	}
	var ranges []core.ItemRange
	if parsed.Kind != core.KindVideo && body.Items != nil {
		if ranges, err = core.ParseItems(*body.Items); err != nil {
			return 0, nil, err
		}
	}
	jobs, next, err := s.queue.CreateCapped(parsed.Canonical, body.Options, ranges)
	if err != nil {
		return 0, nil, err
	}
	resp := map[string]any{"jobs": jobs}
	// Only the first group_limit videos of a bigger selection were queued; the panel says so
	if next > 0 {
		resp["capped"] = len(jobs)
		resp["next"] = next
	}
	return http.StatusAccepted, resp, nil
}

func (s *Server) handleListJobs(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"jobs": s.queue.List()}, nil
}

func (s *Server) handleClearJobs(r *http.Request) (int, any, error) {
	finished, err := queryBool(r, "finished")
	if err != nil {
		return 0, nil, err
	}
	if !finished {
		return 0, nil, newAPIError(http.StatusBadRequest, "Only finished=true is supported", "")
	}
	// failed=true also clears downloads with a failed job; without it they stay
	failed, err := queryBool(r, "failed")
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"removed": s.queue.ClearFinished(failed)}, nil
}

func (s *Server) handleRemoveJob(r *http.Request) (int, any, error) {
	if err := s.queue.Remove(r.PathValue("id")); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"removed": 1}, nil
}

func (s *Server) handleJobAction(r *http.Request) (int, any, error) {
	id, action := r.PathValue("id"), r.PathValue("action")
	actions := map[string]func(string) (JobView, error){
		"pause":  s.queue.Pause,
		"resume": s.queue.Resume,
		"cancel": s.queue.Cancel,
		"retry":  s.queue.Retry,
	}
	if run, ok := actions[action]; ok {
		job, err := run(id)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, map[string]any{"job": job}, nil
	}
	if action == "resolve" {
		return s.resolveJob(r, id)
	}
	if action != "open" && action != "reveal" {
		return 0, nil, newAPIError(http.StatusNotFound, "Unknown action", "")
	}
	path, err := s.queue.FinishedFile(id)
	if err != nil {
		return 0, nil, err
	}
	opener := s.cfg.OpenFile
	if action == "reveal" {
		opener = s.cfg.Reveal
	}
	if err := opener(path); err != nil {
		return 0, nil, newAPIError(http.StatusConflict, "Could not open the file", err.Error())
	}
	job, err := s.queue.Snapshot(id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"job": job}, nil
}

// resolveJob answers POST /jobs/{id}/resolve: the decision for a job waiting because its file
// already exists, {"action": "replace"|"skip"|"keep"}.
func (s *Server) resolveJob(r *http.Request, id string) (int, any, error) {
	data, err := readBody(r)
	if err != nil {
		return 0, nil, err
	}
	action, err := core.DecodeResolveRequest(data)
	if err != nil {
		return 0, nil, decodeError(err)
	}
	job, err := s.queue.Resolve(id, action)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"job": job}, nil
}

// handlePickFolder shows the folder dialog and answers {"path": ...}, or {"cancelled": true}
// when the user closed it, it timed out or the helper is stopping. Only one dialog is open at a time; another request
// meanwhile gets 409.
func (s *Server) handlePickFolder(r *http.Request) (int, any, error) {
	if !s.picking.CompareAndSwap(false, true) {
		return 0, nil, newAPIError(http.StatusConflict, "A folder window is already open", "")
	}
	defer s.picking.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), PickFolderTimeout)
	defer cancel()
	// A shutdown or restart closes the window too: serve ends s.life before it waits for
	// requests to finish, so PowerShell never holds the helper open
	defer context.AfterFunc(s.life, cancel)()
	path, cancelled, err := s.cfg.PickFolder(ctx)
	switch {
	case ctx.Err() != nil:
		log.Printf("server: the folder window was closed: %v", ctx.Err())
		return http.StatusOK, map[string]any{"cancelled": true}, nil
	case err != nil:
		log.Printf("server: could not show the folder window: %v", err)
		return 0, nil, newAPIError(http.StatusInternalServerError, "Could not open the folder window", err.Error())
	case cancelled || path == "":
		return http.StatusOK, map[string]any{"cancelled": true}, nil
	}
	return http.StatusOK, map[string]any{"path": path}, nil
}

func (s *Server) handlePutSettings(r *http.Request) (int, any, error) {
	data, err := readBody(r)
	if err != nil {
		return 0, nil, err
	}
	changes, err := core.DecodeSettingsUpdate(data)
	if err != nil {
		return 0, nil, decodeError(err)
	}
	settings := s.settings.update(changes)
	s.queue.ApplySettings(settings)
	return http.StatusOK, settings, nil
}

func (s *Server) handleUpdate(r *http.Request) (int, any, error) {
	result, err := s.runUpdate(r.Context())
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}

// runUpdate updates yt-dlp with the queue held, so no download starts against a
// half-replaced binary. Errors are system.ErrUpdateBusy (409) or a *system.UpdateError (502).
func (s *Server) runUpdate(ctx context.Context) (system.UpdateResult, error) {
	release := s.queue.Hold()
	defer release()
	return s.cfg.Updater.Update(ctx)
}

// handleSetup retries a failed tool setup and answers {"tools": status}. Any other state is
// answered as it is: a setup already running or finished needs no retry.
func (s *Server) handleSetup(*http.Request) (int, any, error) {
	if s.cfg.Tools.Status().State == system.ToolsError {
		log.Printf("server: retrying the tool setup")
		s.cfg.Tools.Start()
	}
	return http.StatusOK, map[string]any{"tools": s.cfg.Tools.Status()}, nil
}

func (s *Server) handleShutdown(*http.Request) (int, any, error) {
	log.Printf("server: shutdown requested")
	s.stop()
	return http.StatusOK, map[string]string{"status": "stopping"}, nil
}

// stop asks Run to shut the server down; the reply in flight is still delivered, since
// http.Server.Shutdown waits for active requests.
func (s *Server) stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

// Lifecycle

// IdleExpired reports whether the server should exit for being idle: idle is the time since
// the last accepted request, timeout <= 0 disables the check, and busy (jobs queued or
// running) always keeps it alive.
func IdleExpired(idle, timeout time.Duration, busy bool) bool {
	return timeout > 0 && !busy && idle >= timeout
}

// watchIdle calls stop once no request arrived for timeout and nothing is downloading, and
// returns then or when ctx ends. It checks every timeout/4, clamped to 0.1-5 seconds.
func watchIdle(ctx context.Context, timeout time.Duration, idleFor func() time.Duration, busy func() bool, stop func()) {
	interval := min(5*time.Second, max(timeout/4, 100*time.Millisecond))
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if IdleExpired(idleFor(), timeout, busy()) {
				log.Printf("server: no requests for %s and no active downloads; exiting", timeout)
				stop()
				return
			}
		}
	}
}

// RunOptions configure Run.
type RunOptions struct {
	// Version is reported by /health.
	Version string
	// Port is the loopback port to listen on.
	Port int
	// IdleTimeout makes the server exit after this long without requests or active
	// downloads; 0 means never.
	IdleTimeout time.Duration
	// DataDir holds the token, settings, update state and tools.
	DataDir string
	// DownloadsDir overrides the download folder; "" uses the user's Downloads.
	DownloadsDir string
}

// probeBackend checks who holds the port; tests replace it.
var probeBackend = auth.Probe

// Listen binds the server's socket on 127.0.0.1:port exclusively, so no other process can
// bind the same port alongside it.
func Listen(port int) (net.Listener, error) {
	lc := net.ListenConfig{Control: exclusiveControl}
	return lc.Listen(context.Background(), "tcp", fmt.Sprintf("%s:%d", Host, port))
}

// Run serves the API until ctx ends, POST /shutdown arrives or the idle timeout passes, and
// returns the process exit code.
//
// A port already in use is not an error: when the owner proves it knows the token another
// helper is running, and otherwise the extension refuses that program, so both exit 0
// quietly. Once the port is bound, yt-dlp's private temp folder is emptied (no yt-dlp of
// this data directory can be running then), tool setup starts, and stale leftovers of
// downloads an earlier run never finished are swept from the download folders. Once the tools
// are ready the installed version is read and the automatic yt-dlp update runs, again each day
// while the server lives. On the way out every download is killed.
func Run(ctx context.Context, opts RunOptions) int {
	token, err := auth.LoadToken(filepath.Join(opts.DataDir, auth.TokenFile))
	if err != nil {
		log.Printf("server: could not read or create the backend key: %v", err)
		return 1
	}
	listener, err := Listen(opts.Port)
	if err != nil {
		running, probeErr := probeBackend(opts.Port, token, 1500*time.Millisecond)
		switch {
		case probeErr != nil:
			log.Printf("server: %v; the extension will refuse it until that program stops", probeErr)
		case running != nil:
			log.Printf("server: port %d is already in use by another helper", opts.Port)
		default:
			log.Printf("server: port %d is in use but nothing answered as the helper", opts.Port)
		}
		return 0
	}

	prepareChildTemp(opts.DataDir)
	tools := system.NewTools(filepath.Join(opts.DataDir, "tools"))
	tools.Start()
	updater := system.NewUpdater(filepath.Join(opts.DataDir, system.UpdateStateFile), tools)
	cfg := Config{
		Version:      opts.Version,
		Token:        token,
		SettingsPath: filepath.Join(opts.DataDir, SettingsFile),
		Tools:        tools,
		Updater:      updater,
	}
	if opts.DownloadsDir != "" {
		dir := opts.DownloadsDir
		cfg.DownloadsDir = func() string { return dir }
	}
	srv := New(cfg)
	// Sweep before serving, so no job can start writing partials the sweep then judges stale
	srv.queue.SweepStaleParts(StalePartsAge)
	return srv.serve(ctx, listener, opts.IdleTimeout, func(ctx context.Context) {
		enabled := func() bool { return srv.settings.get().AutoUpdate }
		idle := func() bool { return !srv.queue.Busy() }
		autoUpdate(ctx, tools, updater, enabled, idle)
	})
}

// prepareChildTemp points yt-dlp's TEMP at dataDir/tmp and empties it. Call it only once
// the port is bound: then no other helper on this data directory can be running yt-dlp.
// When the folder cannot be created, yt-dlp keeps the system temp folder.
func prepareChildTemp(dataDir string) {
	dir := filepath.Join(dataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("server: could not create %s, yt-dlp keeps the system temp folder: %v", dir, err)
		return
	}
	core.SetChildTempDir(dir)
	core.SweepChildTemp()
}

// serve runs the HTTP server on listener with the idle watchdog and the background task until
// a stop is requested, then shuts down: downloads are killed and in-flight replies delivered.
func (s *Server) serve(ctx context.Context, listener net.Listener, idleTimeout time.Duration, background func(context.Context)) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	httpServer := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(listener) }()
	if idleTimeout > 0 {
		// First-run setup counts as busy: the installer starts the server before any add-on
		// talks to it, and a slow connection can take longer than the timeout to fetch the tools.
		// So does an open folder window, which can stay up as long as the timeout.
		busy := func() bool {
			return s.queue.Busy() || s.cfg.Tools.Status().State == system.ToolsInstalling || s.picking.Load()
		}
		go watchIdle(ctx, idleTimeout, s.idleFor, busy, s.stop)
	}
	if background != nil {
		go background(ctx)
	}
	log.Printf("server: VidGrab helper %s on http://%s (idle timeout %s)", s.cfg.Version, listener.Addr(), idleTimeout)

	code := 0
	select {
	case <-ctx.Done():
	case <-s.stopped:
	case err := <-serveErr:
		log.Printf("server: %v", err)
		code = 1
	}
	cancel()
	s.endLife()
	s.queue.Shutdown()
	shutdownCtx, done := context.WithTimeout(context.Background(), shutdownGrace)
	defer done()
	_ = httpServer.Shutdown(shutdownCtx)
	if !s.queue.WaitIdle(shutdownGrace) {
		log.Printf("server: downloads did not stop in time")
	}
	log.Printf("server: stopped")
	return code
}

// autoUpdate waits for the first-run tool setup, then runs system.Updater.RunAutoUpdates until
// ctx ends: it reads the installed yt-dlp version into the cache /health serves (whatever the
// auto-update setting), runs the daily yt-dlp check and, when enabled, the update (which holds
// the queue through the wrapped Install, see New). idle reports an empty queue, for retrying
// an update that downloads postponed.
func autoUpdate(ctx context.Context, tools ToolsState, updater *system.Updater, enabled, idle func() bool) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if _, _, ok := tools.Paths(); ok {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	updater.RunAutoUpdates(ctx, enabled, idle)
}

// listTimeout bounds an /info call for a playlist or channel under the given list_limit,
// however long the list really is.
func listTimeout(limit int) time.Duration {
	return core.InfoTimeout + time.Duration(limit)*ListEntryTime
}
