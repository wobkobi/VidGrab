package system

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"vidgrab/internal/core"
)

// fakeGitHub serves the yt-dlp, FFmpeg-Builds and Deno release APIs and their assets.
type fakeGitHub struct {
	srv       *httptest.Server
	mu        sync.Mutex
	ytdlpTag  string
	ytdlp     map[string][]byte // asset name > content
	ffmpeg    map[string][]byte
	deno      map[string][]byte
	badSums   map[string]bool // asset names whose listed checksum is wrong
	downloads map[string]int  // request path > count
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{
		ytdlpTag:  "2026.10.26",
		ytdlp:     map[string][]byte{},
		ffmpeg:    map[string][]byte{},
		deno:      map[string][]byte{},
		badSums:   map[string]bool{},
		downloads: map[string]int{},
	}
	// Every setup ends with Deno, so both architectures' builds are there by default
	for _, name := range []string{"deno-x86_64-pc-windows-msvc.zip", "deno-aarch64-pc-windows-msvc.zip"} {
		f.deno[name] = makeZip(t, []archiveEntry{{name: "deno.exe", body: "deno " + name}})
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// denoRelease lists each Deno asset with its own "<asset>.sha256sum", as the real release does.
func (f *fakeGitHub) denoRelease() []byte {
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int    `json:"size"`
	}
	var assets []asset
	for name, data := range f.deno {
		assets = append(assets,
			asset{Name: name, URL: f.srv.URL + "/dn/" + name, Size: len(data)},
			asset{Name: name + ".sha256sum", URL: f.srv.URL + "/dn/" + name + ".sha256sum", Size: 1})
	}
	body, _ := json.Marshal(map[string]any{"tag_name": "v2.9.9", "assets": assets})
	return body
}

// denoSum writes a checksum in Get-FileHash's layout, as Deno publishes it.
func (f *fakeGitHub) denoSum(name string) []byte {
	digest := strings.ToUpper(sha(f.deno[name]))
	if f.badSums[name] {
		digest = strings.Repeat("0", 64)
	}
	return []byte("\r\nAlgorithm : SHA256\r\nHash      : " + digest + "\r\nPath      : C:\\a\\" + name + "\r\n")
}

func (f *fakeGitHub) sums(files map[string][]byte) []byte {
	var names []string
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		digest := sha(files[name])
		if f.badSums[name] {
			digest = strings.Repeat("0", 64)
		}
		fmt.Fprintf(&b, "%s  %s\n", digest, name)
	}
	return []byte(b.String())
}

func (f *fakeGitHub) release(tag, prefix string, files map[string][]byte, sumsName string) []byte {
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int    `json:"size"`
	}
	assets := []asset{{Name: sumsName, URL: f.srv.URL + prefix + sumsName, Size: 1}}
	for name, data := range files {
		assets = append(assets, asset{Name: name, URL: f.srv.URL + prefix + name, Size: len(data)})
	}
	body, _ := json.Marshal(map[string]any{"tag_name": tag, "assets": assets})
	return body
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloads[r.URL.Path]++
	if r.Header.Get("User-Agent") != "VidGrab-helper" {
		http.Error(w, "missing user agent", http.StatusForbidden)
		return
	}
	path := r.URL.Path
	switch {
	case path == "/repos/yt-dlp/yt-dlp/releases/latest":
		_, _ = w.Write(f.release(f.ytdlpTag, "/yt/", f.ytdlp, "SHA2-256SUMS"))
	case path == "/repos/denoland/deno/releases/latest":
		_, _ = w.Write(f.denoRelease())
	case strings.HasPrefix(path, "/dn/") && strings.HasSuffix(path, ".sha256sum"):
		_, _ = w.Write(f.denoSum(strings.TrimSuffix(strings.TrimPrefix(path, "/dn/"), ".sha256sum")))
	case strings.HasPrefix(path, "/dn/"):
		_, _ = w.Write(f.deno[strings.TrimPrefix(path, "/dn/")])
	case path == "/repos/yt-dlp/FFmpeg-Builds/releases/latest":
		_, _ = w.Write(f.release("latest", "/ff/", f.ffmpeg, "checksums.sha256"))
	case path == "/yt/SHA2-256SUMS":
		_, _ = w.Write(f.sums(f.ytdlp))
	case path == "/ff/checksums.sha256":
		_, _ = w.Write(f.sums(f.ffmpeg))
	case strings.HasPrefix(path, "/yt/"):
		_, _ = w.Write(f.ytdlp[strings.TrimPrefix(path, "/yt/")])
	case strings.HasPrefix(path, "/ff/"):
		_, _ = w.Write(f.ffmpeg[strings.TrimPrefix(path, "/ff/")])
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeGitHub) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.downloads[path]
}

// archiveEntry is one zip entry; a symlink entry stores body as its link target.
type archiveEntry struct {
	name    string
	body    string
	symlink bool
}

func makeZip(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.symlink {
			hdr.SetMode(os.ModeSymlink | 0o777)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func notFound(string) (string, error) { return "", errors.New("not found") }

func onPath(name string) (string, error) { return `C:\ffmpeg\bin\` + name + ".exe", nil }

func (f *fakeGitHub) tools(t *testing.T, goarch string) *Tools {
	t.Helper()
	tools := NewTools(filepath.Join(t.TempDir(), "tools"))
	tools.GitHubAPI = f.srv.URL
	tools.Client = f.srv.Client()
	tools.GOARCH = goarch
	tools.IgnorePathFFmpeg = false
	tools.LookPath = notFound
	// Registered after t.TempDir, so it runs first: a setup still downloading in the background
	// (Deno after a test has checked yt-dlp and ffmpeg) would otherwise be writing into the
	// folder while it is removed, which Windows refuses
	t.Cleanup(func() {
		waitFor(10*time.Second, func() bool {
			tools.mu.Lock()
			defer tools.mu.Unlock()
			return !tools.running
		})
	})
	return tools
}

// leftovers lists temp files left in dir and its subfolders.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(path, ".tmp") {
			found = append(found, path)
		}
		return nil
	})
	return found
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAssetSelection(t *testing.T) {
	cases := []struct{ goarch, ytdlp, ffmpeg string }{
		{"amd64", "yt-dlp.exe", "ffmpeg-master-latest-win64-gpl.zip"},
		{"arm64", "yt-dlp_arm64.exe", "ffmpeg-master-latest-winarm64-gpl.zip"},
		{"386", "yt-dlp_x86.exe", ""},
	}
	for _, c := range cases {
		got, err := ytdlpAssetName(c.goarch)
		if err != nil || got != c.ytdlp {
			t.Errorf("yt-dlp %s = %q, %v; want %q", c.goarch, got, err, c.ytdlp)
		}
		got, err = ffmpegAssetName(c.goarch)
		if c.ffmpeg == "" {
			if err == nil {
				t.Errorf("ffmpeg %s = %q; want an error, there is no build", c.goarch, got)
			}
			continue
		}
		if err != nil || got != c.ffmpeg {
			t.Errorf("ffmpeg %s = %q, %v; want %q", c.goarch, got, err, c.ffmpeg)
		}
	}
	if _, err := ytdlpAssetName("riscv64"); err == nil {
		t.Error("unsupported architecture should be an error")
	}
}

func TestParseChecksums(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	sums, err := parseChecksums(strings.NewReader(digest + "  yt-dlp.exe\r\n" + strings.ToUpper(digest) + " *ffmpeg.zip\nnot a line\nshort  x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if sums["yt-dlp.exe"] != digest || sums["ffmpeg.zip"] != digest {
		t.Fatalf("got %v", sums)
	}
	if _, ok := sums["x"]; ok {
		t.Fatal("a malformed digest must be ignored")
	}
}

func TestMissingMatchesWhatSetupDownloads(t *testing.T) {
	tools := newFakeGitHub(t).tools(t, "amd64")
	names := func() string {
		var out []string
		for _, tool := range tools.Missing() {
			if tool.MB <= 0 {
				t.Errorf("%s has no size", tool.Name)
			}
			out = append(out, tool.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(); got != "yt-dlp,ffmpeg,Deno" {
		t.Fatalf("empty folder: %q", got)
	}
	tools.LookPath = onPath
	if got := names(); got != "yt-dlp,Deno" {
		t.Fatalf("ffmpeg on PATH: %q", got)
	}
	if err := os.MkdirAll(tools.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{tools.YtdlpPath(), tools.DenoPath()} {
		if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(); got != "" {
		t.Fatalf("everything in place: %q", got)
	}
}

func TestPathFFmpegDownloadsOnlyYtdlp(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("windows yt-dlp")
	f.ytdlp["yt-dlp_arm64.exe"] = []byte("arm yt-dlp")
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath

	if _, _, ok := tools.Paths(); ok {
		t.Fatal("Paths must not be ok before setup")
	}
	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	ytdlp, ffmpegDir, ok := tools.Paths()
	if !ok || ffmpegDir != "" {
		t.Fatalf("Paths() = %q, %q, %v; want PATH ffmpeg", ytdlp, ffmpegDir, ok)
	}
	if got := readFile(t, ytdlp); got != "windows yt-dlp" {
		t.Fatalf("installed %q", got)
	}
	if filepath.Base(ytdlp) != "yt-dlp.exe" {
		t.Fatalf("binary name %q", filepath.Base(ytdlp))
	}
	if f.count("/repos/yt-dlp/FFmpeg-Builds/releases/latest") != 0 {
		t.Fatal("ffmpeg must not be downloaded when PATH has it")
	}
	if status := tools.Status(); status.State != ToolsReady || status.Percent != 100 {
		t.Fatalf("status %+v", status)
	}
	if v, err := tools.Version(context.Background()); err != nil || v != "2026.10.26" {
		t.Fatalf("Version() = %q, %v; want the release tag without running the fake binary", v, err)
	}
}

func TestForcedFFmpegDownloadFromZip(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("yt-dlp")
	f.ffmpeg["ffmpeg-master-latest-win64-gpl.zip"] = makeZip(t, []archiveEntry{
		{name: "ffmpeg-master-latest-win64-gpl/LICENSE.txt", body: "GPL"},
		{name: "ffmpeg-master-latest-win64-gpl/bin/ffplay.exe", body: "ffplay"},
		{name: "ffmpeg-master-latest-win64-gpl/bin/ffmpeg.exe", body: "ffmpeg binary"},
		{name: "ffmpeg-master-latest-win64-gpl/bin/ffprobe.exe", body: "ffprobe binary"},
		{name: "../../escape.exe", body: "zip-slip"},
		{name: "ffmpeg-master-latest-win64-gpl/doc/ffmpeg.html", body: "docs"},
	})
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	tools.IgnorePathFFmpeg = true

	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, ffmpegDir, ok := tools.Paths()
	if !ok || ffmpegDir != filepath.Join(tools.Dir, "ffmpeg") {
		t.Fatalf("ffmpegDir = %q, ok %v", ffmpegDir, ok)
	}
	entries, _ := os.ReadDir(ffmpegDir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "ffmpeg.exe,ffprobe.exe" {
		t.Fatalf("extracted %v, want only ffmpeg.exe and ffprobe.exe", names)
	}
	if readFile(t, filepath.Join(ffmpegDir, "ffmpeg.exe")) != "ffmpeg binary" {
		t.Fatal("wrong ffmpeg content")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(tools.Dir), "escape.exe")); err == nil {
		t.Fatal("zip-slip entry was written outside the tools folder")
	}
	if left := leftovers(t, tools.Dir); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	topEntries, _ := os.ReadDir(tools.Dir)
	var top []string
	for _, e := range topEntries {
		top = append(top, e.Name())
	}
	if strings.Join(top, ",") != "deno.exe,ffmpeg,yt-dlp.exe" {
		t.Fatalf("tools dir should hold deno.exe, ffmpeg/ and yt-dlp.exe only, got %v", top)
	}
}

func TestArm64FFmpegSkipsLinks(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp_arm64.exe"] = []byte("arm yt-dlp")
	f.ffmpeg["ffmpeg-master-latest-winarm64-gpl.zip"] = makeZip(t, []archiveEntry{
		{name: "ffmpeg-master-latest-winarm64-gpl/bin/ffprobe.exe", body: `C:\Windows\System32\cmd.exe`, symlink: true},
		{name: "ffmpeg-master-latest-winarm64-gpl/bin/ffmpeg.exe", body: "arm ffmpeg"},
		{name: "ffmpeg-master-latest-winarm64-gpl/bin/ffprobe.exe", body: "arm ffprobe"},
		{name: "ffmpeg-master-latest-winarm64-gpl/doc/ffmpeg.html", body: "docs"},
	})
	tools := f.tools(t, "arm64")

	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	ytdlp, ffmpegDir, ok := tools.Paths()
	if !ok || readFile(t, ytdlp) != "arm yt-dlp" {
		t.Fatalf("Paths() = %q, %q, %v", ytdlp, ffmpegDir, ok)
	}
	if readFile(t, filepath.Join(ffmpegDir, "ffprobe.exe")) != "arm ffprobe" {
		t.Fatal("the symlink entry must be skipped in favour of the regular file")
	}
	if readFile(t, filepath.Join(ffmpegDir, "ffmpeg.exe")) != "arm ffmpeg" {
		t.Fatal("wrong ffmpeg content")
	}
}

func TestFFmpegChecksumMismatchRejected(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("yt-dlp")
	f.ffmpeg["ffmpeg-master-latest-win64-gpl.zip"] = makeZip(t, []archiveEntry{
		{name: "bin/ffmpeg.exe", body: "ffmpeg"},
		{name: "bin/ffprobe.exe", body: "ffprobe"},
	})
	f.badSums["ffmpeg-master-latest-win64-gpl.zip"] = true
	tools := f.tools(t, "amd64")

	if err := tools.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
	if fileExists(filepath.Join(tools.Dir, "ffmpeg", "ffmpeg.exe")) {
		t.Fatal("an archive with the wrong checksum must not be unpacked")
	}
	if left := leftovers(t, tools.Dir); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	// yt-dlp got in before the ffmpeg step failed, so it serves downloads that need no ffmpeg
	ytdlp, ffmpegDir, ok := tools.Paths()
	if !ok || ytdlp != tools.YtdlpPath() || ffmpegDir != "" || tools.FfmpegReady() {
		t.Fatalf("Paths() = %q, %q, %v, FfmpegReady %v; want yt-dlp alone", ytdlp, ffmpegDir, ok, tools.FfmpegReady())
	}
	if status := tools.Status(); status.State != ToolsError {
		t.Fatalf("status %+v; want the error kept for the retry", status)
	}

	// Start retries only the missing ffmpeg once the release is fixed
	f.mu.Lock()
	delete(f.badSums, "ffmpeg-master-latest-win64-gpl.zip")
	f.mu.Unlock()
	tools.Start()
	if !waitFor(10*time.Second, func() bool { return tools.Status().State == ToolsReady }) {
		t.Fatalf("retry never finished: %+v", tools.Status())
	}
	if !tools.FfmpegReady() || f.count("/repos/yt-dlp/yt-dlp/releases/latest") != 1 {
		t.Fatalf("FfmpegReady %v, yt-dlp release fetched %d times", tools.FfmpegReady(), f.count("/repos/yt-dlp/yt-dlp/releases/latest"))
	}
}

func TestArchiveMissingBinaryIsAnError(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	if err := os.WriteFile(archive, makeZip(t, []archiveEntry{{name: "bin/ffmpeg.exe", body: "x"}}), 0o600); err != nil {
		t.Fatal(err)
	}
	err := extractTools(archive, dir, []string{"ffmpeg.exe", "ffprobe.exe"})
	if err == nil || !strings.Contains(err.Error(), "ffprobe.exe") {
		t.Fatalf("want a missing ffprobe error, got %v", err)
	}
}

func TestChecksumMismatchRejected(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("tampered")
	f.badSums["yt-dlp.exe"] = true
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath

	err := tools.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
	if _, err := os.Stat(tools.YtdlpPath()); err == nil {
		t.Fatal("a binary with the wrong checksum must not be installed")
	}
	if left := leftovers(t, tools.Dir); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	status := tools.Status()
	if status.State != ToolsError || status.Error != "The download was corrupted; try again" ||
		!strings.Contains(status.Detail, "checksum mismatch") {
		t.Fatalf("status %+v", status)
	}
	if _, _, ok := tools.Paths(); ok {
		t.Fatal("Paths must not be ok after a failed setup")
	}

	// A retry after the release is fixed succeeds
	f.mu.Lock()
	f.ytdlp["yt-dlp.exe"] = []byte("good")
	delete(f.badSums, "yt-dlp.exe")
	f.mu.Unlock()
	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestMissingChecksumEntryRejected(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp_arm64.exe"] = []byte("only arm64")
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	if err := tools.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "yt-dlp.exe") {
		t.Fatalf("want an error naming the missing asset, got %v", err)
	}
}

func TestStartRunsInBackgroundAndSkipsWhenPresent(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("windows yt-dlp")
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath

	tools.Start()
	if !waitFor(10*time.Second, func() bool { return tools.Status().State == ToolsReady }) {
		t.Fatalf("setup never finished: %+v", tools.Status())
	}
	calls := f.count("/repos/yt-dlp/yt-dlp/releases/latest")

	// A second Tools over the same folder finds everything present and stays offline
	again := f.tools(t, "amd64")
	again.Dir = tools.Dir
	again.LookPath = onPath
	again.Start()
	if _, _, ok := again.Paths(); !ok {
		t.Fatal("present tools should be ready at once")
	}
	if f.count("/repos/yt-dlp/yt-dlp/releases/latest") != calls {
		t.Fatal("present tools must not hit the network")
	}
}

func TestUpdateRedownloadsOnlyNewTag(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("old")
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}

	version, err := tools.Update(context.Background())
	if err != nil || version != "2026.10.26" {
		t.Fatalf("Update() = %q, %v", version, err)
	}
	if f.count("/yt/yt-dlp.exe") != 1 {
		t.Fatal("same tag must not download again")
	}

	f.mu.Lock()
	f.ytdlpTag = "2026.11.15"
	f.ytdlp["yt-dlp.exe"] = []byte("new")
	f.mu.Unlock()
	version, err = tools.Update(context.Background())
	if err != nil || version != "2026.11.15" {
		t.Fatalf("Update() = %q, %v", version, err)
	}
	if readFile(t, tools.YtdlpPath()) != "new" {
		t.Fatal("yt-dlp was not replaced")
	}
	if v, _ := tools.Version(context.Background()); v != "2026.11.15" {
		t.Fatalf("Version() = %q after update", v)
	}
}

func TestUpdateBeforeSetupIsAnError(t *testing.T) {
	f := newFakeGitHub(t)
	tools := f.tools(t, "amd64")
	if _, err := tools.Update(context.Background()); err == nil {
		t.Fatal("Update must refuse while yt-dlp is missing")
	}
}

// A setup download holds opMu for minutes; Update must refuse at once rather than wait, as
// its caller holds the download queue meanwhile.
func TestUpdateRefusedDuringSetup(t *testing.T) {
	f := newFakeGitHub(t)
	tools := f.tools(t, "amd64")
	tools.opMu.Lock()
	defer tools.opMu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := tools.Update(context.Background())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSetupBusy) || !errors.Is(err, ErrUpdateBusy) {
			t.Fatalf("want ErrSetupBusy matching ErrUpdateBusy, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Update waited for the setup")
	}
}

func TestStatusJSONShape(t *testing.T) {
	data, err := json.Marshal(ToolsStatus{State: ToolsInstalling, Step: "Downloading ffmpeg", Percent: 42.5})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"state":"installing","step":"Downloading ffmpeg","percent":42.5,"error":""}`
	if string(data) != want {
		t.Fatalf("got %s, want %s", data, want)
	}
	data, err = json.Marshal(ToolsStatus{State: ToolsError, Error: core.SetupFailed, Detail: "the archive has no ffprobe.exe"})
	if err != nil {
		t.Fatal(err)
	}
	want = `{"state":"error","step":"","percent":0,"error":"Setting up yt-dlp and ffmpeg failed","detail":"the archive has no ffprobe.exe"}`
	if string(data) != want {
		t.Fatalf("got %s, want %s", data, want)
	}
}

func TestStartSweepsLeftovers(t *testing.T) {
	f := newFakeGitHub(t)
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	ffmpegDir := filepath.Join(tools.Dir, "ffmpeg")
	if err := os.MkdirAll(ffmpegDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := []string{
		filepath.Join(tools.Dir, ".download-123.tmp"),
		filepath.Join(tools.Dir, "yt-dlp.exe.old"),
		filepath.Join(ffmpegDir, ".extract-456.tmp"),
		filepath.Join(ffmpegDir, "ffmpeg.exe.old"),
	}
	kept := []string{tools.YtdlpPath(), filepath.Join(tools.Dir, "notes.tmp"), filepath.Join(ffmpegDir, "ffmpeg.exe")}
	for _, path := range append(append([]string{}, stale...), kept...) {
		if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools.Start()
	if _, _, ok := tools.Paths(); !ok {
		t.Fatal("present tools should be ready at once")
	}
	for _, path := range stale {
		if fileExists(path) {
			t.Errorf("%s was not swept", path)
		}
	}
	for _, path := range kept {
		if !fileExists(path) {
			t.Errorf("%s was removed", path)
		}
	}
}

// copyTestBinary copies this test binary to path, so it can stand in for yt-dlp.
func copyTestBinary(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestVersionRunsWithPrivateTemp(t *testing.T) {
	tools := NewTools(filepath.Join(t.TempDir(), "tools"))
	copyTestBinary(t, tools.YtdlpPath())
	temp := t.TempDir()
	core.SetChildTempDir(temp)
	defer core.SetChildTempDir("")
	t.Setenv(helperEnv, "printtemp")
	version, err := tools.Version(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if version != temp {
		t.Fatalf("yt-dlp saw TEMP %q, want %q", version, temp)
	}
}

func TestSetupInstallsDenoForYtdlp(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("yt-dlp")
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	if got := tools.JSRuntime(); got != "" {
		t.Fatalf("JSRuntime() = %q before setup; want none", got)
	}
	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if readFile(t, tools.DenoPath()) != "deno deno-x86_64-pc-windows-msvc.zip" {
		t.Fatal("wrong deno.exe installed")
	}
	if got, want := tools.JSRuntime(), "deno:"+tools.DenoPath(); got != want {
		t.Fatalf("JSRuntime() = %q, want %q", got, want)
	}
	if left := leftovers(t, tools.Dir); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestDenoFailureKeepsYtdlpAndFFmpeg(t *testing.T) {
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp.exe"] = []byte("yt-dlp")
	f.badSums["deno-x86_64-pc-windows-msvc.zip"] = true
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath

	if err := tools.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
	if fileExists(tools.DenoPath()) || tools.JSRuntime() != "" {
		t.Fatal("a Deno archive with the wrong checksum must not be unpacked")
	}
	// yt-dlp and ffmpeg got in first, so downloads still run, without the challenge solving
	if _, _, ok := tools.Paths(); !ok || !tools.FfmpegReady() {
		t.Fatalf("Paths ok %v, FfmpegReady %v; want yt-dlp and ffmpeg served", ok, tools.FfmpegReady())
	}
	if status := tools.Status(); status.State != ToolsError || status.Error != "The download was corrupted; try again" {
		t.Fatalf("status %+v; want the error kept for the retry", status)
	}

	f.mu.Lock()
	delete(f.badSums, "deno-x86_64-pc-windows-msvc.zip")
	f.mu.Unlock()
	tools.Start()
	if !waitFor(10*time.Second, func() bool { return tools.Status().State == ToolsReady }) {
		t.Fatalf("retry never finished: %+v", tools.Status())
	}
	if tools.JSRuntime() == "" || f.count("/yt/yt-dlp.exe") != 1 {
		t.Fatalf("JSRuntime %q, yt-dlp downloaded %d times; want only Deno fetched again", tools.JSRuntime(), f.count("/yt/yt-dlp.exe"))
	}
}

// An install from before Deno has yt-dlp and ffmpeg: they serve downloads at once while Deno
// downloads in the background.
func TestExistingInstallGetsDenoWithoutWaiting(t *testing.T) {
	f := newFakeGitHub(t)
	tools := f.tools(t, "amd64")
	tools.LookPath = onPath
	copyTestBinary(t, tools.YtdlpPath())
	release := make(chan struct{})
	inner := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/repos/denoland/") {
			<-release
		}
		inner.ServeHTTP(w, r)
	})

	tools.Start()
	if _, _, ok := tools.Paths(); !ok || !tools.FfmpegReady() {
		t.Fatal("yt-dlp and ffmpeg must serve downloads while Deno is still to come")
	}
	if !waitFor(5*time.Second, func() bool { return tools.Status().Step == "Downloading Deno" }) {
		t.Fatalf("status %+v; want Deno downloading", tools.Status())
	}
	close(release)
	if !waitFor(10*time.Second, func() bool { return tools.Status().State == ToolsReady }) {
		t.Fatalf("setup never finished: %+v", tools.Status())
	}
	if tools.JSRuntime() == "" || f.count("/repos/yt-dlp/yt-dlp/releases/latest") != 0 {
		t.Fatal("only Deno should have been downloaded")
	}
}

func TestDenoAssetSelection(t *testing.T) {
	for goarch, want := range map[string]string{"amd64": "deno-x86_64-pc-windows-msvc.zip", "arm64": "deno-aarch64-pc-windows-msvc.zip"} {
		if got, err := denoAssetName(goarch); err != nil || got != want {
			t.Errorf("Deno %s = %q, %v; want %q", goarch, got, err, want)
		}
	}
	// 32-bit has no Deno build, so setup goes without rather than failing
	f := newFakeGitHub(t)
	f.ytdlp["yt-dlp_x86.exe"] = []byte("x86 yt-dlp")
	tools := f.tools(t, "386")
	tools.LookPath = onPath
	if err := tools.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tools.JSRuntime() != "" || f.count("/repos/denoland/deno/releases/latest") != 0 {
		t.Fatal("a 32-bit setup must not look for Deno")
	}
}

func TestParseSingleChecksum(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	cases := []string{
		"\r\nAlgorithm : SHA256\r\nHash      : " + strings.ToUpper(digest) + "\r\nPath      : C:\\deno.zip\r\n",
		digest + "  deno.zip\n",
	}
	for _, c := range cases {
		if got, err := parseSingleChecksum(strings.NewReader(c)); err != nil || got != digest {
			t.Errorf("parseSingleChecksum(%q) = %q, %v", c, got, err)
		}
	}
	if _, err := parseSingleChecksum(strings.NewReader("Algorithm : SHA256\nHash : abc\n")); err == nil {
		t.Error("a file without a digest must be an error")
	}
}
