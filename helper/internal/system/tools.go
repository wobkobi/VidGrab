// yt-dlp, ffmpeg and Deno downloader: fetches them on first run, verifies their SHA-256 sums
// and reports progress for /health.

package system

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"vidgrab/internal/core"
)

// Tool installation states reported by ToolsStatus.State.
const (
	ToolsReady      = "ready"
	ToolsInstalling = "installing"
	ToolsError      = "error"
)

const (
	// DefaultGitHubAPI is the GitHub REST API base used for release lookups.
	DefaultGitHubAPI = "https://api.github.com"
	// IgnorePathFFmpegEnv set to "1" makes the helper download ffmpeg even when PATH has one.
	IgnorePathFFmpegEnv = "VIDGRAB_IGNORE_PATH_FFMPEG"

	userAgent      = "VidGrab-helper"
	ytdlpRepo      = "yt-dlp/yt-dlp"
	ffmpegRepo     = "yt-dlp/FFmpeg-Builds"
	denoRepo       = "denoland/deno"
	ytdlpSumsName  = "SHA2-256SUMS"
	ffmpegSumsName = "checksums.sha256"

	maxDownloadBytes = 1 << 30
	maxSmallBytes    = 1 << 20
	stallTimeout     = 60 * time.Second
	versionTimeout   = 60 * time.Second
)

// ToolsStatus is the observable state of the tool setup, reported under /health "tools".
// After a failure Error is a short message saying what went wrong (core.SetupErrorMessage)
// and Detail the raw error behind it.
type ToolsStatus struct {
	State   string  `json:"state"`
	Step    string  `json:"step"`
	Percent float64 `json:"percent"`
	Error   string  `json:"error"`
	Detail  string  `json:"detail,omitempty"`
}

// Tools makes sure yt-dlp, ffmpeg and Deno exist under Dir, downloading them when missing.
//
// Deno is the JavaScript runtime yt-dlp needs to solve YouTube's challenges: without one,
// YouTube serves a signed-in request (Use Firefox cookies) only images. It is fetched last
// and is not needed to start downloading, so an install that already has yt-dlp and ffmpeg
// keeps working while Deno arrives.
//
// The exported fields are read when a download starts; set them before calling Start.
type Tools struct {
	// Dir holds yt-dlp, Deno and the ffmpeg/ subfolder, normally DataDir()/tools.
	Dir string
	// GitHubAPI is the GitHub REST API base URL.
	GitHubAPI string
	// Client performs every HTTP request.
	Client *http.Client
	// GOARCH picks the Windows assets to download.
	GOARCH string
	// IgnorePathFFmpeg forces the ffmpeg download even when PATH has ffmpeg and ffprobe.
	IgnorePathFFmpeg bool
	// LookPath resolves commands on PATH.
	LookPath func(string) (string, error)

	opMu sync.Mutex // serialises downloads: first-run setup against Update

	mu      sync.Mutex
	status  ToolsStatus
	ready   bool
	running bool
	// coreReady is set once yt-dlp and ffmpeg are in place, while Deno may still be downloading
	// or have failed: Paths and FfmpegReady then serve them as if setup had finished
	coreReady bool
	ffmpegDir string
	version   versionCache
	// ytdlpOnly is set when setup failed with yt-dlp in place but not ffmpeg:
	// Paths then serves yt-dlp alone, so downloads that need no ffmpeg still work while the
	// status stays "error" and Start can retry the rest
	ytdlpOnly bool
}

// versionCache remembers the yt-dlp version for one exact file, so --version (a slow
// self-extracting start) runs only when the binary changes.
type versionCache struct {
	modTime time.Time
	size    int64
	version string
}

type release struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// httpsOnly refuses any request that is not HTTPS. It sits in the transport, so it also
// covers every redirect hop and the release asset URLs, which come from the API response.
type httpsOnly struct{ next http.RoundTripper }

func (h httpsOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, fmt.Errorf("refusing non-HTTPS download URL %s", r.URL.Redacted())
	}
	return h.next.RoundTrip(r)
}

// NewTools returns a Tools for dir with the real network, architecture and PATH.
func NewTools(dir string) *Tools {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &Tools{
		Dir:              dir,
		GitHubAPI:        DefaultGitHubAPI,
		Client:           &http.Client{Transport: httpsOnly{transport}},
		GOARCH:           runtime.GOARCH,
		IgnorePathFFmpeg: os.Getenv(IgnorePathFFmpegEnv) == "1",
		LookPath:         exec.LookPath,
		status:           ToolsStatus{State: ToolsInstalling, Step: "Checking tools"},
	}
}

// Status returns the current setup state.
func (t *Tools) Status() ToolsStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// Paths returns the yt-dlp binary and the folder holding ffmpeg and ffprobe ("" when they
// come from PATH). ok is false until yt-dlp and ffmpeg are in place, or until a failed setup
// left yt-dlp in place without ffmpeg; FfmpegReady tells those two apart.
func (t *Tools) Paths() (ytdlp string, ffmpegDir string, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ready && !t.coreReady && !t.ytdlpOnly {
		return "", "", false
	}
	return t.YtdlpPath(), t.ffmpegDir, true
}

// FfmpegReady reports whether ffmpeg is in place.
func (t *Tools) FfmpegReady() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ready || t.coreReady
}

// JSRuntime returns the --js-runtimes value for the downloaded Deno ("deno:<path>"), or ""
// while it is missing.
func (t *Tools) JSRuntime() string {
	if !fileExists(t.DenoPath()) {
		return ""
	}
	return "deno:" + t.DenoPath()
}

// YtdlpPath returns where the yt-dlp binary lives (whether or not it exists yet).
func (t *Tools) YtdlpPath() string {
	return filepath.Join(t.Dir, "yt-dlp.exe")
}

// DenoPath returns where the Deno binary lives (whether or not it exists yet).
func (t *Tools) DenoPath() string {
	return filepath.Join(t.Dir, "deno.exe")
}

func (t *Tools) localFFmpegDir() string {
	return filepath.Join(t.Dir, "ffmpeg")
}

// setupPlan lists what Ensure still has to download and where ffmpeg comes from.
type setupPlan struct {
	ytdlp     bool
	ffmpeg    bool
	deno      bool
	ffmpegDir string
}

// core reports whether yt-dlp and ffmpeg are both in place.
func (p setupPlan) core() bool { return !p.ytdlp && !p.ffmpeg }

// done reports whether nothing is left to download.
func (p setupPlan) done() bool { return p.core() && !p.deno }

func (t *Tools) plan() setupPlan {
	var p setupPlan
	p.ytdlp = !fileExists(t.YtdlpPath())
	// An architecture without a Deno build (32-bit) goes without, as before
	if _, err := denoAssetName(t.GOARCH); err == nil {
		p.deno = !fileExists(t.DenoPath())
	}
	if !t.IgnorePathFFmpeg && ffmpegOnPath(t.LookPath) {
		return p
	}
	local := t.localFFmpegDir()
	p.ffmpegDir = local
	p.ffmpeg = !fileExists(filepath.Join(local, "ffmpeg.exe")) ||
		!fileExists(filepath.Join(local, "ffprobe.exe"))
	return p
}

// MissingTool is a tool Start would download, with its rough download size.
type MissingTool struct {
	Name string
	MB   int
}

// Missing lists the tools Start would download, in download order. It reads the folder and
// PATH only, so the installer can name them before anything changes.
func (t *Tools) Missing() []MissingTool {
	p := t.plan()
	var missing []MissingTool
	if p.ytdlp {
		missing = append(missing, MissingTool{"yt-dlp", ytdlpWeight})
	}
	if p.ffmpeg {
		missing = append(missing, MissingTool{"ffmpeg", ffmpegWeight})
	}
	if p.deno {
		missing = append(missing, MissingTool{"Deno", denoWeight})
	}
	return missing
}

// Start makes the tools ready: at once when everything is present, else by downloading in a
// background goroutine while Status reports progress. It does nothing while a setup runs or
// once ready, and retries after an error. Leftovers of an interrupted earlier run are swept
// first, unless a download holds opMu.
func (t *Tools) Start() {
	if t.opMu.TryLock() {
		t.sweepLeftovers()
		t.opMu.Unlock()
	}
	t.mu.Lock()
	if t.running || t.ready {
		t.mu.Unlock()
		return
	}
	p := t.plan()
	if p.done() {
		t.markReady(p.ffmpegDir)
		t.mu.Unlock()
		return
	}
	if p.core() {
		t.markCore(p.ffmpegDir)
	}
	t.running = true
	t.status = ToolsStatus{State: ToolsInstalling, Step: "Preparing"}
	t.mu.Unlock()
	go func() { _ = t.ensure(context.Background()) }()
}

// Ensure is the synchronous form of Start: it returns once the tools are ready or setup
// failed (the error is also kept in Status).
func (t *Tools) Ensure(ctx context.Context) error {
	t.mu.Lock()
	if t.ready {
		t.mu.Unlock()
		return nil
	}
	t.running = true
	t.status = ToolsStatus{State: ToolsInstalling, Step: "Preparing"}
	t.mu.Unlock()
	return t.ensure(ctx)
}

// markReady records a finished setup; the caller holds t.mu.
func (t *Tools) markReady(ffmpegDir string) {
	t.ready = true
	t.markCore(ffmpegDir)
	t.status = ToolsStatus{State: ToolsReady, Step: "", Percent: 100}
}

// markCore records yt-dlp and ffmpeg in place, so downloads can start while Deno is still
// to come; the caller holds t.mu.
func (t *Tools) markCore(ffmpegDir string) {
	t.coreReady = true
	t.ytdlpOnly = false
	t.ffmpegDir = ffmpegDir
}

// ensure plans under opMu, so a setup that waited for another one only downloads what is
// still missing.
func (t *Tools) ensure(ctx context.Context) error {
	t.opMu.Lock()
	defer t.opMu.Unlock()
	t.sweepLeftovers()
	p := t.plan()
	err := t.runPlan(ctx, p)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.running = false
	if err != nil {
		t.status.State = ToolsError
		t.status.Error = core.SetupErrorMessage(err.Error())
		t.status.Detail = err.Error()
		// Serve whatever got in before the failure: yt-dlp and ffmpeg when the Deno step failed,
		// yt-dlp alone when the ffmpeg step did
		if after := t.plan(); after.core() {
			t.markCore(after.ffmpegDir)
		} else {
			t.ytdlpOnly = !after.ytdlp
		}
		return err
	}
	t.markReady(p.ffmpegDir)
	return nil
}

// Rough download sizes in MB, which split the progress bar between the steps and add up to the
// size the installer shows
const (
	ytdlpWeight  = 18
	ffmpegWeight = 110
	denoWeight   = 45
)

// runPlan downloads what p lists, yt-dlp and ffmpeg before Deno. Progress is one 0-100 bar
// over the steps, each taking a slice the size of its download.
func (t *Tools) runPlan(ctx context.Context, p setupPlan) error {
	total := 0.0
	for _, step := range []struct {
		needed bool
		weight float64
	}{{p.ytdlp, ytdlpWeight}, {p.ffmpeg, ffmpegWeight}, {p.deno, denoWeight}} {
		if step.needed {
			total += step.weight
		}
	}
	base := 0.0
	share := func(weight float64) (float64, float64) {
		start := base
		base += weight / total
		return start, weight / total
	}
	if p.ytdlp {
		start, size := share(ytdlpWeight)
		t.setStep("Downloading yt-dlp", start*100)
		rel, err := t.fetchRelease(ctx, ytdlpRepo)
		if err != nil {
			return err
		}
		if err := t.installYtdlp(ctx, rel, t.progress(start, size)); err != nil {
			return err
		}
	}
	if p.ffmpeg {
		start, size := share(ffmpegWeight)
		t.setStep("Downloading ffmpeg", start*100)
		if err := t.installFFmpeg(ctx, t.progress(start, size)); err != nil {
			return err
		}
	}
	if !p.deno {
		return nil
	}
	// Downloads can start now; Deno only adds the challenge solving
	t.mu.Lock()
	t.markCore(p.ffmpegDir)
	t.mu.Unlock()
	start, size := share(denoWeight)
	t.setStep("Downloading Deno", start*100)
	return t.installDeno(ctx, t.progress(start, size))
}

func (t *Tools) setStep(step string, percent float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status = ToolsStatus{State: ToolsInstalling, Step: step, Percent: percent}
}

// progress maps a step's done/total bytes onto its slice [base, base+share] of the bar.
func (t *Tools) progress(base, share float64) func(done, total int64) {
	return func(done, total int64) {
		if total <= 0 {
			return
		}
		frac := math.Min(float64(done)/float64(total), 1)
		percent := math.Round((base+share*frac)*1000) / 10
		t.mu.Lock()
		t.status.Percent = percent
		t.mu.Unlock()
	}
}

// LatestYtdlpVersion returns the tag of the newest yt-dlp release on GitHub.
func (t *Tools) LatestYtdlpVersion(ctx context.Context) (string, error) {
	rel, err := t.fetchRelease(ctx, ytdlpRepo)
	if err != nil {
		return "", err
	}
	return rel.TagName, nil
}

// Version returns the installed yt-dlp version by running `yt-dlp --version`, cached until
// the binary changes.
func (t *Tools) Version(ctx context.Context) (string, error) {
	binary := t.YtdlpPath()
	info, err := os.Stat(binary)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	cached := t.version
	t.mu.Unlock()
	if cached.version != "" && cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() {
		return cached.version, nil
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = core.ChildEnv()
	PrepareChild(cmd)
	// Kill the whole tree on cancel: the self-extracting build runs as a bootloader plus a
	// child, and killing only the bootloader would leave the child holding its temp files
	cmd.Cancel = func() error { return KillTree(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	exited := core.TrackChild()
	out, err := cmd.Output()
	exited(ctx.Err() != nil)
	if err != nil {
		return "", fmt.Errorf("could not run yt-dlp --version: %w", err)
	}
	version := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if version == "" {
		return "", errors.New("yt-dlp --version printed nothing")
	}
	t.rememberVersion(binary, version)
	return version, nil
}

func (t *Tools) rememberVersion(binary, version string) {
	info, err := os.Stat(binary)
	if err != nil {
		return
	}
	t.mu.Lock()
	t.version = versionCache{modTime: info.ModTime(), size: info.Size(), version: version}
	t.mu.Unlock()
}

// Update downloads the latest yt-dlp release (checksum-verified) when its tag differs from
// the installed version, and returns the version installed afterwards. The caller must make
// sure yt-dlp is not running: Windows cannot replace a running executable. It returns
// ErrSetupBusy while the first-run setup or a setup retry is downloading.
func (t *Tools) Update(ctx context.Context) (string, error) {
	// Refuse rather than wait: a setup retry can spend minutes downloading ffmpeg, and the
	// caller holds the download queue for as long as Update runs
	if !t.opMu.TryLock() {
		return "", ErrSetupBusy
	}
	defer t.opMu.Unlock()
	if !fileExists(t.YtdlpPath()) {
		return "", errors.New("yt-dlp is still being set up")
	}
	rel, err := t.fetchRelease(ctx, ytdlpRepo)
	if err != nil {
		return "", err
	}
	if current, err := t.Version(ctx); err == nil && current == rel.TagName {
		return current, nil
	}
	if err := t.installYtdlp(ctx, rel, nil); err != nil {
		return "", err
	}
	return rel.TagName, nil
}

// ytdlpAssetName returns the standalone Windows yt-dlp release asset for goarch.
func ytdlpAssetName(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "yt-dlp.exe", nil
	case "arm64":
		return "yt-dlp_arm64.exe", nil
	case "386":
		return "yt-dlp_x86.exe", nil
	}
	return "", fmt.Errorf("no yt-dlp build for windows/%s", goarch)
}

// ffmpegAssetName returns the Windows yt-dlp/FFmpeg-Builds asset for goarch. The static
// "gpl" builds are used: the "-shared" ones need their DLLs next to the binaries. There is
// no 32-bit build.
func ffmpegAssetName(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "ffmpeg-master-latest-win64-gpl.zip", nil
	case "arm64":
		return "ffmpeg-master-latest-winarm64-gpl.zip", nil
	}
	return "", fmt.Errorf("no ffmpeg build for windows/%s", goarch)
}

// denoAssetName returns the Windows Deno release asset for goarch. There is no 32-bit build.
func denoAssetName(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "deno-x86_64-pc-windows-msvc.zip", nil
	case "arm64":
		return "deno-aarch64-pc-windows-msvc.zip", nil
	}
	return "", fmt.Errorf("no Deno build for windows/%s", goarch)
}

func (t *Tools) installYtdlp(ctx context.Context, rel *release, progress func(int64, int64)) error {
	name, err := ytdlpAssetName(t.GOARCH)
	if err != nil {
		return err
	}
	want, file, err := t.verifiedAsset(ctx, rel, name, ytdlpSumsName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return err
	}
	tmp, err := t.download(ctx, file.URL, file.Size, want, progress)
	if err != nil {
		return fmt.Errorf("yt-dlp download failed: %w", err)
	}
	if err := replaceFile(tmp, t.YtdlpPath()); err != nil {
		return fmt.Errorf("could not install yt-dlp: %w", err)
	}
	t.rememberVersion(t.YtdlpPath(), rel.TagName)
	return nil
}

// verifiedAsset finds asset name in rel and its expected SHA-256 from the release's
// checksum file sumsName.
func (t *Tools) verifiedAsset(ctx context.Context, rel *release, name, sumsName string) (string, releaseAsset, error) {
	var file, sums *releaseAsset
	for i := range rel.Assets {
		switch rel.Assets[i].Name {
		case name:
			file = &rel.Assets[i]
		case sumsName:
			sums = &rel.Assets[i]
		}
	}
	if file == nil {
		return "", releaseAsset{}, fmt.Errorf("release %s has no %s", rel.TagName, name)
	}
	if sums == nil {
		return "", releaseAsset{}, fmt.Errorf("release %s has no %s", rel.TagName, sumsName)
	}
	sumsMap, err := t.fetchChecksums(ctx, sums.URL)
	if err != nil {
		return "", releaseAsset{}, err
	}
	want, ok := sumsMap[name]
	if !ok {
		return "", releaseAsset{}, fmt.Errorf("%s lists no checksum for %s", sumsName, name)
	}
	return want, *file, nil
}

func (t *Tools) installFFmpeg(ctx context.Context, progress func(int64, int64)) error {
	dest := t.localFFmpegDir()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	name, err := ffmpegAssetName(t.GOARCH)
	if err != nil {
		return err
	}
	rel, err := t.fetchRelease(ctx, ffmpegRepo)
	if err != nil {
		return err
	}
	want, file, err := t.verifiedAsset(ctx, rel, name, ffmpegSumsName)
	if err != nil {
		return err
	}
	tmp, err := t.download(ctx, file.URL, file.Size, want, progress)
	if err != nil {
		return fmt.Errorf("ffmpeg download failed: %w", err)
	}
	defer os.Remove(tmp)
	t.setStep("Unpacking ffmpeg", t.Status().Percent)
	return extractTools(tmp, dest, []string{"ffmpeg.exe", "ffprobe.exe"})
}

// installDeno downloads the latest Deno release and unpacks deno.exe into Dir. Each Deno
// asset has its own checksum file, "<asset>.sha256sum", in PowerShell's Get-FileHash layout
// rather than sha256sum's, so it is read with parseSingleChecksum.
func (t *Tools) installDeno(ctx context.Context, progress func(int64, int64)) error {
	name, err := denoAssetName(t.GOARCH)
	if err != nil {
		return err
	}
	rel, err := t.fetchRelease(ctx, denoRepo)
	if err != nil {
		return err
	}
	var file, sums *releaseAsset
	for i := range rel.Assets {
		switch rel.Assets[i].Name {
		case name:
			file = &rel.Assets[i]
		case name + ".sha256sum":
			sums = &rel.Assets[i]
		}
	}
	if file == nil || sums == nil {
		return fmt.Errorf("the Deno release %s has no %s or its checksum", rel.TagName, name)
	}
	want, err := t.fetchSingleChecksum(ctx, sums.URL)
	if err != nil {
		return err
	}
	tmp, err := t.download(ctx, file.URL, file.Size, want, progress)
	if err != nil {
		return fmt.Errorf("downloading Deno failed: %w", err)
	}
	defer os.Remove(tmp)
	t.setStep("Unpacking Deno", t.Status().Percent)
	return extractTools(tmp, t.Dir, []string{"deno.exe"})
}

// fetchSingleChecksum downloads a checksum file for one asset and returns its digest.
func (t *Tools) fetchSingleChecksum(ctx context.Context, url string) (string, error) {
	req, err := t.newRequest(ctx, url)
	if err != nil {
		return "", err
	}
	resp, err := t.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("could not fetch checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksum file answered HTTP %d", resp.StatusCode)
	}
	return parseSingleChecksum(io.LimitReader(resp.Body, maxSmallBytes))
}

// parseSingleChecksum returns the one SHA-256 digest in a checksum file, lower-cased: the
// first whitespace-separated word that is 64 hex digits. That reads Get-FileHash's
// "Hash      : EFDE..." line as well as a sha256sum line.
func parseSingleChecksum(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		for _, word := range strings.Fields(scanner.Text()) {
			if len(word) != sha256.Size*2 {
				continue
			}
			if _, err := hex.DecodeString(word); err == nil {
				return strings.ToLower(word), nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", errors.New("the checksum file has no SHA-256 digest")
}

func (t *Tools) client() *http.Client {
	if t.Client != nil {
		return t.Client
	}
	return http.DefaultClient
}

func (t *Tools) newRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	return req, nil
}

// fetchRelease reads the latest release of repo ("owner/name") from the GitHub API.
func (t *Tools) fetchRelease(ctx context.Context, repo string) (*release, error) {
	url := strings.TrimRight(t.GitHubAPI, "/") + "/repos/" + repo + "/releases/latest"
	req, err := t.newRequest(ctx, url)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := t.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("GitHub refused the request for %s (HTTP %d, rate limit?)", repo, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered HTTP %d for %s", resp.StatusCode, repo)
	}
	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8*maxSmallBytes)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("unreadable release data for %s: %w", repo, err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("release data for %s has no tag", repo)
	}
	return &rel, nil
}

// fetchChecksums downloads a sha256sum-style file ("<hex>  <name>" per line, with an
// optional "*" binary marker before the name) and maps names to lower-case hex digests.
func (t *Tools) fetchChecksums(ctx context.Context, url string) (map[string]string, error) {
	req, err := t.newRequest(ctx, url)
	if err != nil {
		return nil, err
	}
	resp, err := t.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not fetch checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checksum file answered HTTP %d", resp.StatusCode)
	}
	return parseChecksums(io.LimitReader(resp.Body, maxSmallBytes))
}

func parseChecksums(r io.Reader) (map[string]string, error) {
	sums := map[string]string{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		sums[strings.TrimPrefix(fields[1], "*")] = digest
	}
	return sums, scanner.Err()
}

// download streams url into a temp file in t.Dir while hashing it, and returns the temp
// path once the SHA-256 matches want. On any failure the temp file is removed. A body that
// delivers nothing for stallTimeout is abandoned, so setup cannot hang forever.
func (t *Tools) download(ctx context.Context, url string, sizeHint int64, want string, progress func(int64, int64)) (path string, err error) {
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()

	req, err := t.newRequest(ctx, url)
	if err != nil {
		return "", err
	}
	resp, err := t.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = sizeHint
	}

	out, err := os.CreateTemp(t.Dir, ".download-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	hash := sha256.New()
	body := &watchedReader{r: io.LimitReader(resp.Body, maxDownloadBytes+1), onRead: func(n int64) {
		stall.Reset(stallTimeout)
		if progress != nil {
			progress(n, total)
		}
	}}
	written, err := io.Copy(io.MultiWriter(out, hash), body)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return "", errors.New("download stalled or was cancelled")
		}
		return "", err
	}
	if written > maxDownloadBytes {
		return "", errors.New("download is larger than expected")
	}
	if err = out.Close(); err != nil {
		return "", err
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if got != want {
		err = fmt.Errorf("checksum mismatch (expected %s, got %s)", want, got)
		return "", err
	}
	return out.Name(), nil
}

// watchedReader reports the running byte count after every read.
type watchedReader struct {
	r      io.Reader
	n      int64
	onRead func(total int64)
}

func (w *watchedReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.n += int64(n)
		w.onRead(w.n)
	}
	return n, err
}

// extractTools copies the regular files whose base name is in names out of a zip archive
// into dest. Entry paths are never used to build the output path, only the fixed base
// names, so a hostile archive cannot write outside dest (zip-slip). Every name must be
// found.
func extractTools(archive, dest string, names []string) error {
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[name] = true
	}
	found := map[string]bool{}
	take := func(entryName string, r io.Reader) error {
		base := path.Base(strings.ReplaceAll(entryName, `\`, "/"))
		if !wanted[base] || found[base] {
			return nil
		}
		if err := writeExecutable(r, dest, base); err != nil {
			return err
		}
		found[base] = true
		return nil
	}

	if err := extractZip(archive, take); err != nil {
		return err
	}
	for _, name := range names {
		if !found[name] {
			return fmt.Errorf("the archive has no %s", name)
		}
	}
	return nil
}

func extractZip(archive string, take func(string, io.Reader) error) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !f.Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = take(f.Name, rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// writeExecutable writes r to dest/name through a temp file and an atomic rename.
func writeExecutable(r io.Reader, dest, name string) (err error) {
	out, err := os.CreateTemp(dest, ".extract-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	n, err := io.Copy(out, io.LimitReader(r, maxDownloadBytes+1))
	if err != nil {
		return err
	}
	if n > maxDownloadBytes {
		return fmt.Errorf("%s is larger than expected", name)
	}
	if err = out.Close(); err != nil {
		return err
	}
	return replaceFile(out.Name(), filepath.Join(dest, name))
}

// replaceFile renames tmp over target, removing tmp on failure.
//
// Windows refuses to overwrite an executable that is running (yt-dlp serving an /info call)
// but does allow renaming it, so the old file is first moved aside to "<target>.old". That
// file is deleted best-effort straight away, or by sweepLeftovers on a later start once the
// process holding it has exited. A failed swap puts the old file back.
func replaceFile(tmp, target string) error {
	old := ""
	if fileExists(target) {
		old = target + ".old"
		_ = os.Remove(old)
		if err := os.Rename(target, old); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		if old != "" {
			_ = os.Rename(old, target)
		}
		return err
	}
	if old != "" {
		_ = os.Remove(old)
	}
	return nil
}

// sweepLeftovers deletes what an interrupted download, extraction or replacement left in
// Dir and its ffmpeg folder: ".download-*.tmp", ".extract-*.tmp" and "*.old" (Deno unpacks
// into Dir itself, so its leftovers are covered too). The caller
// holds opMu, so no download of this Tools is in flight. Errors are ignored: an ".old"
// executable that is still running is retried on the next start.
func (t *Tools) sweepLeftovers() {
	// Names are matched rather than globbing the full path, which would misread "[" in Dir
	patterns := []string{".download-*.tmp", ".extract-*.tmp", "*.old"}
	for _, dir := range []string{t.Dir, t.localFFmpegDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				continue
			}
			for _, pattern := range patterns {
				if ok, _ := filepath.Match(pattern, entry.Name()); ok {
					_ = os.Remove(filepath.Join(dir, entry.Name()))
					break
				}
			}
		}
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
