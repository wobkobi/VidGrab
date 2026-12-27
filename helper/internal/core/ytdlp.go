// yt-dlp wrapper: command building, metadata fetching and progress-output parsing.
package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Line prefixes yt-dlp is told to print, so OutputParser can pick them out.
const (
	ProgressPrefix = "YTDLP_PROGRESS "
	FilePrefix     = "YTDLP_FILE "
	TitlePrefix    = "YTDLP_TITLE "
	ChannelPrefix  = "YTDLP_CHANNEL "
	CodecsPrefix   = "YTDLP_CODECS "
	FormatPrefix   = "YTDLP_FORMAT "
	SubsPrefix     = "YTDLP_SUBS "
	ChaptersPrefix = "YTDLP_CHAPTERS "
)

// SubtitleLangs is the --sub-langs pattern EmbedSubs uses: every track the uploader added, minus
// live chat replays (which yt-dlp lists as a subtitle language). A "-" prefix removes matches.
const SubtitleLangs = "all,-live_chat"

// formatFields are the format fields the FormatPrefix print picks; yt-dlp leaves out any the
// format doesn't have.
const formatFields = "format_id,format_note,ext,vcodec,acodec,width,height,fps,dynamic_range," +
	"vbr,abr,asr,audio_channels,tbr,filesize,filesize_approx"

// OutputTemplate names downloaded files "Title [id].ext". The id keeps two videos with one
// title apart while yt-dlp works (and lets cleanup find a job's partial files by "[id]"); the
// queue moves the finished file to "Title.ext" afterwards (see StripID). Downloads cut the
// title to fit the path (see titleField).
const OutputTemplate = "%(title)s [%(id)s].%(ext)s"

// Path budget for titleField.
const (
	// maxPath is Windows' MAX_PATH less its terminating NUL: the longest path yt-dlp can open
	// without the long-path opt-in, counted in UTF-16 units.
	maxPath = 259
	// idReserve is " [id]" for an id of up to 40 characters: YouTube's are 11, but other sites
	// use longer ones, and the id is never cut because cleanup and renaming match on it.
	idReserve = len(" [") + 40 + len("]")
	// suffixReserve is room for what follows "[id]" in the deepest intermediate, such as
	// ".1a2b3c4d.source.f399-12.webm.part-Frag1234" (a size-limited job's tag, a format id with
	// its track number, the extension and a fragment number).
	suffixReserve = 50
	// maxTitleBytes keeps the whole name under NTFS's 255 characters per name, with a clip
	// label, idReserve and suffixReserve after the title.
	maxTitleBytes = 140
	// minTitleBytes is kept even when the folder alone nearly fills the path, so every file
	// still has a readable name (yt-dlp then reports the path as too long).
	minTitleBytes = 20
)

// titleField returns the template field for the title, cut so the deepest file yt-dlp writes
// for outDir stays under MAX_PATH: PartsDir(outDir), the title, extra (a playlist number
// prefix and a clip's label, which sit around the title), " [id]" and suffixReserve.
//
// The cut is in UTF-8 bytes ("%(title).NB", which never splits a character), because every
// UTF-16 unit Windows counts takes at least one UTF-8 byte, so N bytes never exceed N units.
// Cutting the title rather than passing --trim-filenames keeps " [id]" whole: that option
// trims the whole stem, so a long title would lose the marker cleanup and renaming rely on.
func titleField(outDir, extra string) string {
	return "%(title)." + strconv.Itoa(titleLimit(outDir, extra)) + "B"
}

// titleLimit is the byte budget titleField gives the title.
func titleLimit(outDir, extra string) int {
	used := utf16Len(PartsDir(outDir)) + len(`\`) + utf16Len(extra) + idReserve + suffixReserve
	return min(max(maxPath-used, minTitleBytes), maxTitleBytes)
}

// utf16Len is the length of s in UTF-16 units, as Windows measures paths.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// outputTemplate returns OutputTemplate for outDir, with the title cut to fit (titleField)
// and a clip's label after it, "Title (1m30s-4m05s) [id].ext", so a clip never collides with
// (or is skipped as "already downloaded" because of) the whole video or another clip of it. A
// playlist number prefix goes before the title, "07 - Title [id].ext".
func outputTemplate(opts JobOptions, outDir string) string {
	label := opts.ClipLabel()
	return templateText(opts.Prefix) + titleField(outDir, opts.Prefix+label) + label + " [%(id)s].%(ext)s"
}

// templateText escapes literal text for an output template, where "%" starts a field.
func templateText(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// NumberPrefix returns the "07 - " a playlist video's file name starts with: its position in
// the list, zero-padded to the digits of the list's size and to at least two.
func NumberPrefix(position, size int) string {
	width := max(len(strconv.Itoa(max(size, position))), 2)
	return fmt.Sprintf("%0*d - ", width, position)
}

// PredictFinalPath returns the path the finished file of opts gets in outDir for a video
// titled title, before any " (2)" numbering: what the queue checks for an existing file before
// it downloads. It follows outputTemplate, the yt-dlp file name rules (SanitiseTitle) and the
// rename that drops " [id]" (StripID), plus " (N MB)" for a size-limited video.
//
// The extension is the one opts asks for: the container for a merged video, MP4 for a video
// without ffmpeg (YouTube's single-file formats are MP4) and the audio format for audio. A
// title yt-dlp names differently (a rule not mirrored here) gives a path that does not exist,
// so the download goes ahead and a clash at the rename is numbered as before.
func PredictFinalPath(opts JobOptions, outDir, title string, ffmpeg bool) string {
	label := opts.ClipLabel()
	title = SanitiseTitle(cutUTF8(title, titleLimit(outDir, opts.Prefix+label)))
	stem := strings.TrimRight(opts.Prefix+title+label, " .")
	ext := "." + opts.Container
	switch {
	case opts.Kind == "audio":
		ext = "." + opts.AudioFormat
	case opts.SizeLimited():
		stem += fmt.Sprintf(" (%d MB)", opts.MaxSizeMB)
		ext = ".mp4"
	case !ffmpeg:
		ext = ".mp4"
	}
	return filepath.Join(outDir, stem+ext)
}

// cutUTF8 returns at most n bytes of s without splitting a character, as yt-dlp's
// "%(title).NB" does.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 {
		if r, size := utf8.DecodeLastRuneInString(s); r != utf8.RuneError || size > 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

var (
	// "12:30" or "1:02:03" in a title, whose colons yt-dlp turns into "_"
	timestampRe = regexp.MustCompile(`[0-9]+(?::[0-9]+)+`)
	// fullWidth is what yt-dlp puts in place of each character Windows forbids in a file name
	fullWidth = strings.NewReplacer(`"`, "\uff02", "*", "\uff0a", ":", "\uff1a", "<", "\uff1c", ">", "\uff1e",
		"?", "\uff1f", "|", "\uff5c", "/", "\u29f8", `\`, "\u29f9")
)

// breakMark stands for a line break while SanitiseTitle works, as yt-dlp's "\x00 " does, so
// the rules for breaks can tell one from a plain space.
const breakMark = "\x00 "

// SanitiseTitle mirrors yt-dlp's sanitize_filename for a title field (not restricted, not an
// id): colons in timestamps become "_", the characters Windows forbids become their full-width
// look-alikes ("?" > "\uff1f", "/" > "\u29f8"), a line break becomes one space (a run of them
// becomes one, and none is kept at either end, along with the spaces, "_" and "-" next to it),
// other control characters go, and an empty result is "_".
func SanitiseTitle(title string) string {
	if title == "" {
		return ""
	}
	title = timestampRe.ReplaceAllStringFunc(title, func(m string) string { return strings.ReplaceAll(m, ":", "_") })
	title = fullWidth.Replace(title)
	var b strings.Builder
	for _, r := range title {
		switch {
		case r == '\n':
			b.WriteString(breakMark)
		case r < 32 || r == 127:
		default:
			b.WriteRune(r)
		}
	}
	result := b.String()
	for strings.Contains(result, breakMark+breakMark) {
		result = strings.ReplaceAll(result, breakMark+breakMark, breakMark)
	}
	if strings.HasPrefix(result, breakMark) {
		result = strings.TrimLeft(result, "\x00 _-")
	}
	if strings.HasSuffix(result, breakMark) {
		result = strings.TrimRight(result, "\x00 _-")
	}
	result = strings.ReplaceAll(result, "\x00", "")
	if result == "" {
		return "_"
	}
	return result
}

// clipArgs returns the flags that cut a clip, or nil for the whole video. yt-dlp then fetches
// only that range through ffmpeg; --force-keyframes-at-cuts re-encodes the cut so it starts on
// the exact second rather than the keyframe before it, which can be several seconds early.
func clipArgs(opts JobOptions) []string {
	if !opts.Clipped() {
		return nil
	}
	end := "inf"
	if opts.ClipEnd > 0 {
		end = strconv.Itoa(opts.ClipEnd)
	}
	return []string{"--download-sections", "*" + strconv.Itoa(opts.ClipStart) + "-" + end, "--force-keyframes-at-cuts"}
}

// StripID returns base, a file path without its extension, minus the " [id]" that
// OutputTemplate and WorkTemplate put after the title, and whether that marker was there. Only
// the last " [id]" is removed, so a title with brackets of its own (even its own id in them)
// keeps them. ok is false, and base comes back unchanged, when the marker is missing or no
// usable title would be left.
//
// Trailing dots and spaces of the title go too: a title ending in "." would otherwise give
// "Title..mp4" once the extension follows, and Windows drops them from a name's end anyway.
func StripID(base, id string) (stem string, ok bool) {
	marker := " [" + id + "]"
	if id == "" || !strings.HasSuffix(base, marker) {
		return base, false
	}
	stem = strings.TrimSuffix(base, marker)
	// The name keeps at least one other character, so trimming never reaches the folder
	if _, name := filepath.Split(stem); strings.Trim(name, " .") == "" {
		return base, false
	}
	return strings.TrimRight(stem, " ."), true
}

// SamePath reports whether two paths name the same file as yt-dlp prints them: equal once
// cleaned, ignoring case because Windows file names are case-insensitive.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// VideoSummaryTemplate is the stream summary written to a video's comment tag, such as
// "1920x1080, 30 fps, avc1.640028, mp4a.40.2"; "|" fallbacks keep it readable when a field is
// missing. It must not contain ":" (see summaryArgs). VideoSummary writes the same text in Go.
const VideoSummaryTemplate = "%(width|?)sx%(height|?)s, %(fps|?)s fps, %(vcodec|unknown)s, %(acodec|none)s"

// VideoSummary formats the stream summary like VideoSummaryTemplate, for files the helper
// changes after yt-dlp wrote the comment (an MP4 whose sound is re-encoded to AAC).
func VideoSummary(width, height int, fps float64, vcodec, acodec string) string {
	dim := func(n int) string {
		if n <= 0 {
			return "?"
		}
		return strconv.Itoa(n)
	}
	rate := "?"
	if fps > 0 {
		rate = strconv.FormatFloat(fps, 'f', -1, 64)
	}
	if vcodec == "" {
		vcodec = "unknown"
	}
	if acodec == "" {
		acodec = "none"
	}
	return dim(width) + "x" + dim(height) + ", " + rate + " fps, " + vcodec + ", " + acodec
}

// ConvertedSummary is the stream summary of a size-limited re-encode, such as
// "720p, up to 30 fps, h264 950 kbps, aac 96 kbps" ("no sound" when audioKbps is 0). fps is
// the plan's cap, which a slower source stays under, hence "up to".
func ConvertedSummary(height int, fps float64, codec string, videoKbps, audioKbps int) string {
	parts := []string{strconv.Itoa(height) + "p"}
	if fps > 0 {
		parts = append(parts, "up to "+strconv.FormatFloat(math.Round(fps*100)/100, 'f', -1, 64)+" fps")
	}
	parts = append(parts, codec+" "+strconv.Itoa(videoKbps)+" kbps")
	if audioKbps > 0 {
		parts = append(parts, "aac "+strconv.Itoa(audioKbps)+" kbps")
	} else {
		parts = append(parts, "no sound")
	}
	return strings.Join(parts, ", ")
}

// summaryTemplate is the stream summary for the file opts saves. Audio names the output
// format, plus the MP3 bitrate it is encoded at (an M4A keeps the source's own), then the
// source's sample rate and channels, which the conversion keeps.
func summaryTemplate(opts JobOptions) string {
	if opts.Kind != "audio" {
		return VideoSummaryTemplate
	}
	if opts.AudioFormat == "mp3" {
		return "MP3, " + mp3Bitrate(opts) + " kbps, %(asr|?)s Hz, %(audio_channels|?)s ch"
	}
	return "M4A, %(abr|?).0f kbps, %(asr|?)s Hz, %(audio_channels|?)s ch"
}

// FallbackBitrate is the MP3 bitrate "source" encodes at when the source's own is unknown: the
// highest cap a regular YouTube track reaches (its Opus tops out around 150 kbps), so the file
// is never bigger than Match source would have made it on such a video.
const FallbackBitrate = "160"

// bitrateSteps are the MP3 bitrates CapBitrate rounds a source up to, lowest first.
var bitrateSteps = []int{64, 96, 128, 160, 192, 256, 320}

// bitrateSlack is how far over a step a source may be and still count as that step. YouTube's
// 128 kbps AAC reports about 129.5, which would otherwise cap at 160 and inflate the MP3.
const bitrateSlack = 1.05

// CapBitrate returns the MP3 bitrate, in kbps, to encode at for requested (an AudioBitrates
// value) given sourceABR, the source audio's bitrate in kbps (0 or less when unknown).
//
// The cap is the smallest step of bitrateSteps the source fits under, allowing bitrateSlack
// over it, or 320 above that: a 129.5 kbps source caps at 128, a 135 one at 160. Encoding
// above the cap only makes a bigger file with nothing more in it. "source" becomes the cap
// and a number above it drops to it. With the source unknown, "source" becomes
// FallbackBitrate and a number stays as asked.
func CapBitrate(requested string, sourceABR float64) string {
	if !(sourceABR > 0) {
		if requested == BitrateSource {
			return FallbackBitrate
		}
		return requested
	}
	limit := bitrateSteps[len(bitrateSteps)-1]
	for _, step := range bitrateSteps {
		if float64(step)*bitrateSlack >= sourceABR {
			limit = step
			break
		}
	}
	if kbps, err := strconv.Atoi(requested); err == nil && kbps <= limit {
		return requested
	}
	return strconv.Itoa(limit)
}

// BitrateCappable reports whether CapBitrate could lower requested for some source: "source"
// or any number above the lowest step. A request at the lowest step is never capped.
func BitrateCappable(requested string) bool {
	if requested == BitrateSource {
		return true
	}
	kbps, err := strconv.Atoi(requested)
	return err == nil && kbps > bitrateSteps[0]
}

// mp3Bitrate is opts' MP3 bitrate for yt-dlp. The job resolves "source" first (CapBitrate);
// one left unresolved encodes at FallbackBitrate rather than reaching --audio-quality.
func mp3Bitrate(opts JobOptions) string {
	if _, err := strconv.Atoi(opts.AudioBitrate); err != nil {
		return FallbackBitrate
	}
	return opts.AudioBitrate
}

const (
	// InfoTimeout is how long callers let FetchRawInfo run.
	InfoTimeout = 20 * time.Second
	// TailLines is how many output lines are kept for error details.
	TailLines = 20
)

var (
	// Fallback for plain "[download]  45.2% of 12.34MiB at 1.23MiB/s ETA 00:30" lines
	progressRe    = regexp.MustCompile(`^\[download\]\s+(\d+(?:\.\d+)?)%`)
	destinationRe = regexp.MustCompile(`^\[download\] Destination: (.+)$`)
	// --embed-subs fetches each subtitle file before the streams, announcing it with this line
	// and then a Destination line of its own
	subtitleRe = regexp.MustCompile(`^\[info\] Writing video subtitles to: (.+)$`)
	// A resumed merge download prints this instead of a Destination line for a finished stream
	alreadyDownloadedRe = regexp.MustCompile(`^\[download\] (.+) has already been downloaded`)
	mergerRe            = regexp.MustCompile(`^\[Merger\] Merging formats into "(.+)"$`)
	// ffmpeg's status line while yt-dlp cuts a clip ("frame=  284 fps=175 ... time=00:00:13.63
	// bitrate=..."; audio-only lines start at "size="); yt-dlp itself reports no progress then
	ffmpegTimeRe = regexp.MustCompile(`^(?:frame|size)=.*\btime=(\d+):(\d{2}):(\d{2}(?:\.\d+)?)`)
	// Strips the "[youtube] abc123: " or "[youtube:tab] PLx: " extractor prefix; the classes
	// spell out a Unicode \w (letters, marks, digits, underscore)
	extractorPrefixRe  = regexp.MustCompile(`^\[[\p{L}\p{M}\p{N}_:]+\]\s+[\p{L}\p{M}\p{N}_-]+:\s*`)
	processingPrefixes = []string{"[Merger]", "[ExtractAudio]", "[VideoRemuxer]", "[VideoConvertor]"}
	codecSort          = map[string]string{"h264": "vcodec:h264", "vp9": "vcodec:vp9", "av1": "vcodec:av01"}
)

const errYtDlpUnreadable = "yt-dlp returned unreadable data"

// Tools locates the external programs. YtDlp is the yt-dlp executable; FfmpegDir is the folder
// holding ffmpeg and ffprobe, or "" to let yt-dlp find them on PATH. JSRuntime is a
// --js-runtimes value such as "deno:C:\...\deno.exe", or "" for none.
type Tools struct {
	YtDlp     string
	FfmpegDir string
	JSRuntime string
}

// YtDlpError means yt-dlp failed; Message is the last ERROR: line (or a fixed summary) and
// Detail, when not empty, is the output tail for the error's "detail" field.
type YtDlpError struct {
	Message string
	Detail  string
}

// Error returns Message.
func (e *YtDlpError) Error() string { return e.Message }

// YtDlpTimeout means yt-dlp did not answer in time. errors.As also matches it as *YtDlpError,
// so check for the timeout first.
type YtDlpTimeout struct{ YtDlpError }

// Unwrap exposes the embedded *YtDlpError to errors.As.
func (e *YtDlpTimeout) Unwrap() error { return &e.YtDlpError }

// Runner runs argv to completion and returns its output. A non-zero exit is reported through
// exitCode with a nil err; err is for failures to start or a cancelled ctx.
type Runner func(ctx context.Context, argv []string) (stdout, stderr string, exitCode int, err error)

// PrepareCommand is called on every yt-dlp command before it starts. The platform package sets
// it to hide console windows, lower priority and kill the whole process tree on cancel.
var PrepareCommand = func(cmd *exec.Cmd) {}

// AfterStartCommand runs once a yt-dlp command has started, and the func it returns runs after
// Wait returns (so after any ctx-driven cancel). The platform package sets it to hold the
// process id until the cancel can no longer fire.
var AfterStartCommand = func(cmd *exec.Cmd) (release func()) { return func() {} }

// DefaultRunner runs argv with no stdin and ChildEnv, capturing both output streams. When ctx
// ends first it returns ctx.Err().
func DefaultRunner(ctx context.Context, argv []string) (string, string, int, error) {
	if len(argv) == 0 {
		return "", "", -1, errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = nil
	cmd.Env = ChildEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// A grandchild that inherited the pipes would otherwise keep Wait blocked after a kill
	cmd.WaitDelay = 2 * time.Second
	PrepareCommand(cmd)
	exited := TrackChild()
	err := cmd.Start()
	if err == nil {
		release := AfterStartCommand(cmd)
		err = cmd.Wait()
		release()
	}
	exited(ctx.Err() != nil)
	// Invalid UTF-8 in the output becomes U+FFFD instead of failing
	out := strings.ToValidUTF8(stdout.String(), "�")
	errOut := strings.ToValidUTF8(stderr.String(), "�")
	if ctx.Err() != nil {
		return out, errOut, -1, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, errOut, exitErr.ExitCode(), nil
	}
	if err != nil {
		return out, errOut, -1, err
	}
	return out, errOut, 0, nil
}

// CommonFlags returns the flags shared by downloads and metadata calls.
//
// --ignore-config keeps a user's own yt-dlp config from changing output the parser relies on.
// --encoding utf-8 is needed because the standalone yt-dlp.exe ignores PYTHONIOENCODING and
// prints in the console code page, which silently drops characters such as Korean or "⧸" from
// printed file paths, so the helper could not find the file it had just downloaded.
//
// --js-runtimes names the JavaScript runtime that solves YouTube's challenges. Without one a
// signed-in request gets only images, and every download fails with "Requested format is not
// available".
func CommonFlags(cookies bool, tools Tools) []string {
	flags := []string{"--ignore-config", "--no-update", "--color", "never", "--encoding", "utf-8"}
	if cookies {
		flags = append(flags, "--cookies-from-browser", "firefox")
	}
	if tools.FfmpegDir != "" {
		flags = append(flags, "--ffmpeg-location", tools.FfmpegDir)
	}
	if tools.JSRuntime != "" {
		flags = append(flags, "--js-runtimes", tools.JSRuntime)
	}
	return flags
}

// m4aAudio selects the sound an M4A download keeps: the best AAC track (YouTube's 128 kbps 140,
// or 256 kbps 141 with Premium), else any m4a track.
const m4aAudio = "ba[ext=m4a][acodec^=mp4a]/ba[ext=m4a]"

// BuildArgs builds the full yt-dlp command line for one download, starting with tools.YtDlp and
// ending with "--" and the URL.
//
// Video sorts by resolution first (capped at the chosen quality) and then by codec, so a codec
// preference never lowers the resolution. MP4 also prefers AAC audio, so the merge is a plain
// remux. Without ffmpeg only single-file formats are requested, since nothing could merge them.
// With ffmpeg the file gets its stream summary and the metadata opts asks for (see
// MetadataArgs). fragments is the number of
// DASH/HLS fragments fetched concurrently (1-8).
//
// dubs, when given, are the audio format ids from DubbedAudio (original first). With ffmpeg
// they replace the single best audio stream, each kept as its own track, after a video-only
// stream; if those ids can't be fetched the selector falls back to the normal one.
func BuildArgs(opts JobOptions, url, outDir string, cookies bool, fragments int, ffmpeg bool, tools Tools, dubs ...string) []string {
	args := downloadPrefix(outDir, outputTemplate(opts, outDir), cookies, fragments, tools)
	args = append(args, clipArgs(opts)...)

	if opts.Kind == "audio" {
		switch {
		case opts.AudioFormat == "mp3":
			args = append(args, "-f", "ba/b", "-x", "--audio-format", "mp3", "--audio-quality", mp3Bitrate(opts)+"K")
		case ffmpeg:
			// No --audio-quality here: a quality setting would force a re-encode of m4a sources.
			// AAC first: YouTube also ships 5.1 AC-3 and E-AC-3 as m4a, which music players
			// mostly can't play
			args = append(args, "-f", m4aAudio+"/ba/b", "-x", "--audio-format", "m4a")
		default:
			args = append(args, "-f", m4aAudio)
		}
	} else {
		sortKeys := []string{"res"}
		if opts.Quality != "best" {
			sortKeys[0] = "res:" + opts.Quality
		}
		if field, ok := codecSort[opts.Codec]; ok {
			sortKeys = append(sortKeys, field)
		}
		if opts.Container == "mp4" {
			sortKeys = append(sortKeys, "acodec:aac")
		}
		switch {
		case ffmpeg && len(dubs) > 0:
			// "bv", not "bv*": a format that already carries sound would add a stray track
			args = append(args, "-f", "bv+"+strings.Join(dubs, "+")+"/bv*+ba/b", "--audio-multistreams",
				"--merge-output-format", opts.Container)
		case ffmpeg:
			args = append(args, "-f", "bv*+ba/b", "--merge-output-format", opts.Container)
		default:
			args = append(args, "-f", "b")
		}
		args = append(args, "-S", strings.Join(sortKeys, ","))
		if ffmpeg && opts.Container == "mp4" {
			// The sound's codec, so sound MP4 players handle badly can be re-encoded
			args = append(args, codecsPrint()...)
		}
	}

	if ffmpeg {
		args = append(args, metadataArgs(opts, opts.Kind == "video" && len(dubs) > 0)...)
	}
	return append(args, "--", url)
}

// MetadataArgs returns the flags that embed what opts asks for. Each is a yt-dlp
// post-processor that needs ffmpeg, so callers add them only when it is there.
//
//   - Source URL: --embed-metadata always runs, so the purl tag records where the file came
//     from even without Tags (the vidgrab.id stream is lost when the file is copied off NTFS
//     or retagged).
//   - Stream summary: written to the comment tag (see summaryTemplate), except in an MKV
//     video (see wantsSummary). Without Tags every other field that --embed-metadata writes
//     is blanked (see blankedTags): an empty meta_ field overrides the real one and yt-dlp
//     skips empty values.
//   - Tags: --embed-metadata writes title, channel (as artist), upload date, description and
//     URL; see tagArgs for what is trimmed or reshaped. It would add chapters too, so
//     --no-embed-chapters keeps that a choice of its own.
//   - MP3: yt-dlp's thumbnail step rewrites the tag as ID3v2.3 (UTF-16 text); it is kept at
//     ffmpeg's UTF-8 ID3v2.4, which Explorer reads too (a step's --postprocessor-args go after
//     its own options). The ID3v1 tag yt-dlp adds stays: Explorer shows the comment, and so
//     the stream summary, only from v1, and v1's Latin-1 copy of other text is read only by
//     players that know nothing newer.
//   - Chapters: left out of a clip, whose chapter times would still count from the start of
//     the whole video.
//   - Thumbnail and subtitles: left out of a size-limited video, whose re-encode keeps only
//     one video and one audio stream (and a cover would eat into the limit). An audio file's
//     cover is cropped to a square JPEG, the shape players show (see coverArgs). Subtitles are
//     video only, since an audio file has nowhere to show them, and not for a clip, whose
//     cues would be off by the clip's start. Only the uploader's own tracks are fetched, not
//     YouTube's automatic captions, a second apart since YouTube answers a burst of subtitle
//     requests with 429 (which fails the download). --embed-subs fetches the tracks itself;
//     adding --write-subs would tell yt-dlp to keep the .vtt files beside the video.
func MetadataArgs(opts JobOptions) []string {
	return metadataArgs(opts, false)
}

// metadataArgs is MetadataArgs, plus langTags for a download with several audio tracks:
// each track's language tag is written by --embed-metadata, with the other fields blanked
// as for a download without Tags.
func metadataArgs(opts JobOptions, langTags bool) []string {
	var args []string
	chapters := opts.EmbedChapters && !opts.Clipped()
	summary := wantsSummary(opts)
	switch {
	case summary && langTags:
		args = []string{"--parse-metadata", "before_dl:" + dubsSummaryTemplate + ":(?P<meta_comment>.+)"}
	case summary:
		args = summaryArgs(opts)
	}
	if opts.EmbedTags {
		args = append(args, tagArgs(opts)...)
	} else {
		blank := blankedTags
		if !summary {
			// Nothing else fills the comment, which --embed-metadata would set to the URL
			blank = append(slices.Clone(blankedTags), "comment")
		}
		for _, field := range blank {
			args = append(args, "--parse-metadata", ":(?P<meta_"+field+">)")
		}
	}
	args = append(args, "--embed-metadata")
	if !chapters {
		args = append(args, "--no-embed-chapters")
	}
	if chapters {
		// The chapter titles, so the popup can say how many went in
		args = append(args, "--print", "before_dl:"+ChaptersPrefix+"%(chapters.:.title)j")
	}
	if langTags {
		// yt-dlp marks every merged audio track as default, so players could start on any
		// language; only the first, the original, keeps it
		args = append(args, "--postprocessor-args", "Merger+ffmpeg_o:-disposition:a 0 -disposition:a:0 default")
	}
	if opts.SizeLimited() {
		return args
	}
	if opts.EmbedThumbnail {
		if opts.Kind == "audio" {
			args = append(args, coverArgs...)
		}
		args = append(args, "--embed-thumbnail")
		if opts.Kind == "audio" && opts.AudioFormat == "mp3" {
			args = append(args, "--postprocessor-args", "EmbedThumbnail+ffmpeg_o:-id3v2_version 4")
		}
	}
	if opts.EmbedSubs && opts.Kind == "video" && !opts.Clipped() {
		args = append(args, "--sub-langs", SubtitleLangs, "--sleep-subtitles", "1", "--embed-subs",
			// The languages fetched, for the popup's details. One object per track, since a plain
			// ".name" would drop a track without a name and undercount
			"--print", "before_dl:"+SubsPrefix+"%(requested_subtitles.:.{name,ext})j")
	}
	return args
}

// tagArgs trims what --embed-metadata writes with Tags on to fields that mean something.
//
//   - Genre: yt-dlp falls back to the YouTube category or the whole keyword list when the
//     source has no genre. %(genre|)s is empty then, and an empty meta_genre deletes the tag.
//   - Audio: the description goes in once, not again as synopsis. A title shaped
//     "Artist - Title" with no artist from the source (an upload rather than a YouTube Music
//     track) is split across the two tags; the filename keeps the whole title. The FROM is
//     "<artist>/<title>", so the regex, anchored on a leading "/", only matches when the
//     artist is empty. yt-dlp splits the argument on its first ":", so FROM has none.
func tagArgs(opts JobOptions) []string {
	args := []string{"--parse-metadata", "%(genre|)s:(?P<meta_genre>.*)"}
	if opts.Kind == "audio" {
		args = append(args,
			"--parse-metadata", ":(?P<meta_synopsis>)",
			"--parse-metadata", "%(artist,creator|)s/%(title)s:^/(?P<meta_artist>.+?) - (?P<meta_title>.+)$")
	}
	return args
}

// coverArgs make an audio file's cover a square JPEG: YouTube's thumbnail is 16:9, which
// players crop or letterbox, and EmbedThumbnail would store it as a large PNG. The crop runs
// in ThumbnailsConvertor, which skips a thumbnail already in its target format, so a JPEG
// source goes to PNG to still be cropped (YouTube's thumbnails are almost always webp). The
// filter is double-quoted for yt-dlp's shlex split and single-quoted for ffmpeg's filter
// parser, whose "," would otherwise end the filter inside min().
var coverArgs = []string{
	"--convert-thumbnails", "webp>jpg/png>jpg/jpg>png",
	"--postprocessor-args", `ThumbnailsConvertor+ffmpeg_o:-vf "crop='min(iw,ih)':'min(iw,ih)'"`,
}

// WorkTemplate names the file a size-limited job downloads into outDir,
// "Title [id].<tag>.source.<ext>", where tag is unique to the job and the title is cut, a
// clip's label goes after it and a number prefix before it as in outputTemplate. The ".source"
// marker keeps it apart from finished downloads until the job has checked its size (and
// re-encoded it when needed), and the tag stops two jobs for one video sharing it.
func WorkTemplate(tag string, opts JobOptions, outDir string) string {
	label := opts.ClipLabel()
	return templateText(opts.Prefix) + titleField(outDir, opts.Prefix+label) + label + " [%(id)s]." + tag + ".source.%(ext)s"
}

// codecsPrint reports the codecs of the file yt-dlp moved into place, so a size-limited job
// can tell whether the download plays as it is.
func codecsPrint() []string {
	return []string{"--print", "after_move:" + CodecsPrefix + "%(vcodec)s %(acodec)s %(abr)s %(audio_channels)s"}
}

// BuildFitArgs builds the yt-dlp command for a size-limited video whose streams already fit:
// format is an exact selector from FitChoice.Selector, merged into MP4 without re-encoding
// under WorkTemplate. It is never used for a clip, whose size is unknown until it is cut.
// ffmpeg is required (NeedsFfmpeg), so the file gets the same metadata as BuildArgs gives it.
func BuildFitArgs(opts JobOptions, url, outDir string, cookies bool, fragments int, tools Tools, tag, format string) []string {
	// A fit is never a clip, so only the number prefix carries over
	args := downloadPrefix(outDir, WorkTemplate(tag, JobOptions{Prefix: opts.Prefix}, outDir), cookies, fragments, tools)
	args = append(args, "-f", format, "--merge-output-format", "mp4")
	args = append(args, codecsPrint()...)
	args = append(args, MetadataArgs(opts)...)
	return append(args, "--", url)
}

// BuildSourceArgs builds the yt-dlp command that fetches the source a size-limited job will
// re-encode: at most height (the shorter side, as -S res measures it), H.264 and AAC preferred
// so the encoder decodes the cheapest codec (and the download can be kept as it is if it
// fits), merged into MP4 under WorkTemplate. Only the clip is fetched when opts has one. The
// re-encode copies tags and chapters across and replaces the stream summary with its own
// (ConvertedSummary); a source kept as it is keeps the one yt-dlp wrote.
func BuildSourceArgs(opts JobOptions, url, outDir string, cookies bool, fragments int, tools Tools, tag string, height int) []string {
	args := downloadPrefix(outDir, WorkTemplate(tag, opts, outDir), cookies, fragments, tools)
	args = append(args, clipArgs(opts)...)
	args = append(args,
		"-f", "bv*+ba/b", "--merge-output-format", "mp4",
		"-S", "res:"+strconv.Itoa(height)+",vcodec:h264,acodec:aac",
	)
	args = append(args, codecsPrint()...)
	args = append(args, MetadataArgs(opts)...)
	return append(args, "--", url)
}

// LoadInfoArgs turns a download command from BuildArgs, BuildFitArgs or BuildSourceArgs into
// one that reads the video's -J JSON from path (--load-info-json) instead of extracting it
// from the URL again, which saves yt-dlp's whole extraction (about 5 s for a YouTube video).
// The "--" and URL ending is dropped, since yt-dlp ignores URLs next to --load-info-json and
// warns about them. args without that ending come back unchanged.
//
// Every other flag works on the loaded JSON as on an extracted one: format selection and -S
// run again over its "formats" (YouTube's sort order travels in it as _format_sort_fields),
// --download-sections, the prints, --parse-metadata and the embeds read its fields, and
// subtitles and thumbnails are fetched from the URLs it holds. Cookies and --ffmpeg-location
// still come from the command. The format URLs in it expire (see LoadableInfo), so callers
// load only JSON fetched shortly before.
func LoadInfoArgs(args []string, path string) []string {
	n := len(args)
	if n < 2 || args[n-2] != "--" {
		return args
	}
	return append(slices.Clone(args[:n-2]), "--load-info-json", path)
}

// LoadableInfo reports whether raw, a video's -J JSON, can be downloaded from with
// LoadInfoArgs: a single video that has finished airing. A live, upcoming or just-ended
// stream is left to the URL, since its formats can be generated while downloading (a
// callable that -J cannot write out) and its manifests change as the stream goes on.
func LoadableInfo(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	if kind, ok := raw["_type"].(string); ok && kind != "video" {
		return false
	}
	if truthy(raw["is_live"]) {
		return false
	}
	switch raw["live_status"] {
	case "is_live", "is_upcoming", "post_live":
		return false
	}
	formats, _ := raw["formats"].([]any)
	return len(formats) > 0
}

// summaryArgs writes a readable stream summary to the comment tag, which Explorer's Details tab
// shows. before_dl runs after format selection, so the picked format's fields are known. The
// argument is WHEN:FROM:TO and yt-dlp splits it on ":", so the FROM template must not contain
// one; the TO regex captures the whole formatted string as meta_comment.
func summaryArgs(opts JobOptions) []string {
	return []string{"--parse-metadata", "before_dl:" + summaryTemplate(opts) + ":(?P<meta_comment>.+)"}
}

// dubsSummaryTemplate is VideoSummaryTemplate for a download with several audio tracks, whose
// merged acodec yt-dlp leaves as "none": the sound comes from the first audio stream, the
// original (requested_formats.0 is the video).
var dubsSummaryTemplate = strings.Replace(VideoSummaryTemplate, "%(acodec|none)s", "%(requested_formats.1.acodec|none)s", 1)

// wantsSummary reports whether the saved file gets the stream summary: every file but an MKV
// video, whose comment tag is left to --embed-metadata (or empty). A size-limited video is
// always MP4, whatever Container says, so it keeps the summary.
func wantsSummary(opts JobOptions) bool {
	return opts.Kind != "video" || opts.Container != "mkv" || opts.SizeLimited()
}

// blankedTags are the fields --embed-metadata would write from the video's info, emptied when
// Tags is off so only the stream summary and the source URL go in. "comment" is left out (the
// summary sets it) and so is "purl", the URL, which is always kept.
var blankedTags = []string{"title", "date", "description", "synopsis", "artist", "genre",
	"album", "album_artist", "composer", "track", "disc", "show", "season_number", "episode_id", "episode_sort"}

// PartsDirName is the folder inside each output folder that holds yt-dlp's intermediates
// (.part streams, per-fragment pieces, .ytdl resume state, merge temps), so only finished
// files appear beside the user's downloads.
const PartsDirName = ".vidgrab-parts"

// PartsDir returns the intermediates folder for outDir.
func PartsDir(outDir string) string {
	return filepath.Join(outDir, PartsDirName)
}

// downloadPrefix returns the flags every download shares, up to and including the output
// template. Finished files land in outDir and intermediates in PartsDir(outDir), which sits
// on the same drive so the final move is a rename. The template stays relative: yt-dlp joins
// home, temp and the template, so an absolute -o would silently drop the temp folder.
func downloadPrefix(outDir, template string, cookies bool, fragments int, tools Tools) []string {
	// A "%" in a folder would otherwise start a template field
	escape := func(path string) string { return strings.ReplaceAll(path, "%", "%%") }
	args := append([]string{tools.YtDlp}, CommonFlags(cookies, tools)...)
	return append(args,
		"--no-playlist",
		"--windows-filenames",
		"--no-mtime",
		"--newline",
		"--continue",
		"--progress",
		"--no-quiet",
		"--progress-delta", "0.5",
		"--concurrent-fragments", strconv.Itoa(fragments),
		"--progress-template", "download:"+ProgressPrefix+"%(progress)j",
		"--print", "before_dl:"+TitlePrefix+"%(title)s",
		// The channel name, else the uploader; "|" makes a video with neither print nothing, not "NA"
		"--print", "before_dl:"+ChannelPrefix+"%(channel,uploader|)s",
		// The format picked, for the popup's details; a merge prints the combined one
		// ("137+140", with the video's codec and the audio's)
		"--print", "before_dl:"+FormatPrefix+"%(.{"+formatFields+"})j",
		"--print", "after_move:"+FilePrefix+"%(filepath)s",
		"-P", "home:"+escape(outDir),
		"-P", "temp:"+escape(PartsDir(outDir)),
		"-o", template,
	)
}

// FetchRawInfo runs yt-dlp -J and returns the parsed JSON object. flat lists playlist/channel
// entries without resolving each video. Numbers are decoded as json.Number so integer fields
// stay distinguishable from floats.
//
// items, when not "", is a --playlist-items spec ("1-4,15", see FormatItems) for a flat
// listing: yt-dlp then pages through the list only as far as the highest item instead of
// listing all of it, which on a channel with thousands of videos is the difference between
// seconds and minutes. The JSON then holds only the entries in range, in list order, and
// "requested_entries" gives each one's 1-based position in the whole list (the flat entries
// carry no playlist_index of their own). An item past the end of the list is left out, so a
// spec entirely past it gives no entries.
//
// Callers bound ctx (normally with InfoTimeout). When ctx's deadline passes the error is a
// *YtDlpTimeout; every other failure is a *YtDlpError.
func FetchRawInfo(ctx context.Context, tools Tools, url string, flat bool, items string, cookies bool, run Runner) (map[string]any, error) {
	if run == nil {
		run = DefaultRunner
	}
	args := append([]string{tools.YtDlp}, CommonFlags(cookies, tools)...)
	args = append(args, "-J", "--no-warnings")
	if flat {
		args = append(args, "--flat-playlist")
		if items != "" {
			args = append(args, "--playlist-items", items)
		}
	} else {
		args = append(args, "--no-playlist")
	}
	args = append(args, "--", url)

	stdout, stderr, code, err := run(ctx, args)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, &YtDlpTimeout{YtDlpError{Message: "YouTube took too long to answer"}}
	}
	if err != nil {
		return nil, &YtDlpError{Message: "Could not run yt-dlp", Detail: err.Error()}
	}
	if code != 0 {
		message := LastError(stderr)
		if message == "" {
			message = "yt-dlp failed"
		}
		return nil, &YtDlpError{Message: message, Detail: Tail(stderr, TailLines)}
	}
	var data any
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil || dec.More() {
		return nil, &YtDlpError{Message: errYtDlpUnreadable}
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return nil, &YtDlpError{Message: errYtDlpUnreadable}
	}
	return obj, nil
}

// ChildEnv returns the environment for yt-dlp children. The standalone yt-dlp build is a frozen
// Python program, so the PYTHON* variables still force UTF-8, unbuffered output and keep
// non-ASCII titles intact. Once SetChildTempDir has named a folder, TEMP and TMP point there,
// so leftovers of killed runs can be swept (see TrackChild), and so does DENO_DIR, Deno's
// cache, which would otherwise land in %LOCALAPPDATA%\deno and outlive an uninstall.
func ChildEnv() []string {
	overrides := [][2]string{{"PYTHONIOENCODING", "utf-8"}, {"PYTHONUTF8", "1"}, {"PYTHONUNBUFFERED", "1"}}
	if dir := ChildTempDir(); dir != "" {
		overrides = append(overrides, [2]string{"TEMP", dir}, [2]string{"TMP", dir}, [2]string{"DENO_DIR", filepath.Join(dir, "deno")})
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		replaced := false
		for _, o := range overrides {
			// Windows environment names are case-insensitive
			if strings.EqualFold(key, o[0]) {
				replaced = true
				break
			}
		}
		if !replaced {
			env = append(env, entry)
		}
	}
	for _, o := range overrides {
		env = append(env, o[0]+"="+o[1])
	}
	return env
}

// splitLines breaks on \n, \r, \r\n and the other Unicode
// line boundaries, and drops the trailing empty piece.
func splitLines(text string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		switch r {
		case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			lines = append(lines, text[start:i])
			if r == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				size++
			}
			i += size
			start = i
		default:
			i += size
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

// LastError returns the last "ERROR:" line from yt-dlp output, cleaned by CleanError, or ""
// when there is none.
func LastError(text string) string {
	lines := splitLines(text)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "ERROR:") {
			return CleanError(line)
		}
	}
	return ""
}

// CleanError strips the "ERROR:" and "[extractor] id:" prefixes yt-dlp puts on error lines and
// caps the message at 300 characters.
func CleanError(line string) string {
	var message string
	if strings.HasPrefix(line, "ERROR:") {
		message = strings.TrimSpace(line[len("ERROR:"):])
	} else {
		message = strings.TrimSpace(line)
	}
	message = extractorPrefixRe.ReplaceAllString(message, "")
	if runes := []rune(message); len(runes) > 300 {
		message = string(runes[:300])
	}
	return message
}

// Tail returns the last n lines of output as one string.
func Tail(text string, n int) string {
	lines := splitLines(strings.TrimSpace(text))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// normaliseCodec maps yt-dlp codec strings (avc1.64001F, vp09.00..., av01...) to h264/vp9/av1.
func normaliseCodec(vcodec string) string {
	codec := strings.ToLower(vcodec)
	switch {
	case strings.HasPrefix(codec, "avc"), strings.HasPrefix(codec, "h264"):
		return "h264"
	case strings.HasPrefix(codec, "vp9"), strings.HasPrefix(codec, "vp09"):
		return "vp9"
	case strings.HasPrefix(codec, "av01"), strings.HasPrefix(codec, "av1"):
		return "av1"
	}
	head, _, _ := strings.Cut(codec, ".")
	return head
}

// Quality is one row of /info's qualities list. Height is the shorter side of the frame.
type Quality struct {
	Height      int      `json:"height"`
	Codecs      []string `json:"codecs"`
	FilesizeEst *float64 `json:"filesize_est"`
}

// InfoEntry is one playlist or channel entry in /info.
type InfoEntry struct {
	ID    string `json:"id"`
	Title any    `json:"title"`
}

// Info is the /info response. ID, Title, Uploader and Duration pass yt-dlp's values through
// unchanged (nil marshals as null). EntryCount and Entries are nil for a video.
type Info struct {
	Kind      string    `json:"kind"`
	ID        any       `json:"id"`
	Title     any       `json:"title"`
	Uploader  any       `json:"uploader"`
	Duration  any       `json:"duration"`
	Qualities []Quality `json:"qualities"`
	// AudioABR is a video's best audio-only stream bitrate in kbps (SourceAudioABR), what an MP3
	// at "source" is encoded at; nil when unknown and for a playlist
	AudioABR   *float64    `json:"audio_abr,omitempty"`
	EntryCount *int        `json:"entry_count"`
	Entries    []InfoEntry `json:"entries"`
	// Extras is what a video has to embed besides its streams; nil for a playlist
	Extras *Extras `json:"extras,omitempty"`
}

// Extras lists a video's subtitles, dubs and chapters, so the panel can grey out the boxes
// that would add nothing.
type Extras struct {
	// Subtitles are the uploader's subtitle languages by name, sorted, without live chat
	Subtitles []string `json:"subtitles"`
	// Dubs are the audio languages a dubbed download keeps (see DubbedAudio), original
	// first; empty when there is no recorded dub
	Dubs []string `json:"dubs"`
	// Chapters is how many chapters the video has
	Chapters int `json:"chapters"`
}

// ExtrasOf reads a video's Extras from raw yt-dlp JSON. Subtitles are what --sub-langs
// SubtitleLangs fetches: the "subtitles" map, keyed by language code, never the automatic
// captions. A track without a name shows its code.
func ExtrasOf(raw map[string]any) *Extras {
	extras := &Extras{Subtitles: []string{}, Dubs: TrackLanguages(raw, DubbedAudio(raw, "mp4"))}
	subs, _ := raw["subtitles"].(map[string]any)
	for code, tracks := range subs {
		if code == "live_chat" {
			continue
		}
		name := code
		if list, _ := tracks.([]any); len(list) > 0 {
			if first, _ := list[0].(map[string]any); first != nil {
				if n, _ := first["name"].(string); strings.TrimSpace(n) != "" {
					name = strings.TrimSpace(n)
				}
			}
		}
		extras.Subtitles = append(extras.Subtitles, name)
	}
	slices.Sort(extras.Subtitles)
	chapters, _ := raw["chapters"].([]any)
	extras.Chapters = len(chapters)
	return extras
}

// truthy reports whether a decoded JSON value is set: false, null, 0, "" and empty arrays or
// objects are not.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// asNumber reads a JSON number from a json.Number, float64 or int.
func asNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// asInt reads a JSON integer: a json.Number must be written without a fraction
// or exponent, while a float64 (from a plain json.Unmarshal) counts when it is whole.
func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	case float64:
		return int(x), x == math.Trunc(x) && !math.IsInf(x, 0)
	case int:
		return x, true
	case int64:
		return int(x), true
	}
	return 0, false
}

// PlaylistCount returns the "playlist_count" of a playlist or channel listing, the size of the
// whole list however few entries were fetched, or 0 when yt-dlp gave none.
func PlaylistCount(info map[string]any) int {
	n, ok := asInt(info["playlist_count"])
	if !ok || n < 0 {
		return 0
	}
	return n
}

// sizeOf returns `fmt.get("filesize") or fmt.get("filesize_approx") or 0`.
func sizeOf(format map[string]any) float64 {
	for _, key := range []string{"filesize", "filesize_approx"} {
		if v := format[key]; truthy(v) {
			if n, ok := asNumber(v); ok {
				return n
			}
		}
	}
	return 0
}

// isNoneCodec reports whether a codec field is missing, null or "none".
func isNoneCodec(v any) bool { return v == nil || v == "none" }

// ChannelOf returns the channel name from yt-dlp JSON for a video or a flat playlist entry,
// falling back to the uploader, or "" when neither is a non-empty string.
func ChannelOf(raw map[string]any) string {
	for _, key := range []string{"channel", "uploader"} {
		if name, _ := raw[key].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

// SummariseInfo reduces raw yt-dlp JSON from FetchRawInfo to the /info response. kind is the
// ParsedUrl kind.
//
// Size estimates add the largest audio stream to each video height's largest stream, since a
// download at that height merges the two.
func SummariseInfo(raw map[string]any, kind string) Info {
	uploader := raw["uploader"]
	if !truthy(uploader) {
		uploader = raw["channel"]
	}
	summary := Info{
		Kind:      kind,
		ID:        raw["id"],
		Title:     raw["title"],
		Uploader:  uploader,
		Duration:  raw["duration"],
		Qualities: []Quality{},
	}
	if kind == KindVideo {
		formats, _ := raw["formats"].([]any)
		summary.Qualities = qualities(formats)
		if abr := SourceAudioABR(raw); abr > 0 {
			summary.AudioABR = &abr
		}
		summary.Extras = ExtrasOf(raw)
		return summary
	}

	entries := []InfoEntry{}
	list, _ := raw["entries"].([]any)
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok || !truthy(entry["id"]) {
			continue
		}
		id, ok := entry["id"].(string)
		if !ok {
			id = fmt.Sprint(entry["id"])
		}
		entries = append(entries, InfoEntry{ID: id, Title: entry["title"]})
	}
	count := len(entries)
	summary.Entries = entries
	summary.EntryCount = &count
	summary.Duration = nil
	return summary
}

// isAudioOnly reports whether a format is a sound-only stream: no video, a real audio codec.
func isAudioOnly(format map[string]any) bool {
	return format["vcodec"] == "none" && !isNoneCodec(format["acodec"])
}

// originalAudio returns the audio-only formats a download takes its sound from. When yt-dlp
// marks an original-language track (language_preference above 0; dubs get -1), only those
// count, so a dub's higher rate or bigger file doesn't stand in for the original.
func originalAudio(formats []any) []map[string]any {
	var all, originals []map[string]any
	for _, f := range formats {
		format, ok := f.(map[string]any)
		if !ok || !isAudioOnly(format) {
			continue
		}
		all = append(all, format)
		if pref, ok := asNumber(format["language_preference"]); ok && pref > 0 {
			originals = append(originals, format)
		}
	}
	if len(originals) > 0 {
		return originals
	}
	return all
}

// SourceAudioABR returns the highest "abr" (kbps) among raw's originalAudio formats, raw being
// a video's full yt-dlp JSON, or 0 when none reports one.
func SourceAudioABR(raw map[string]any) float64 {
	formats, _ := raw["formats"].([]any)
	best := 0.0
	for _, format := range originalAudio(formats) {
		if abr, ok := asNumber(format["abr"]); ok {
			best = math.Max(best, abr)
		}
	}
	return best
}

// qualities groups video formats by resolution into Quality rows, highest first.
//
// The height is the shorter side, the same measure yt-dlp's -S res:N sorts by, so a vertical
// 1080x1920 Short reports 1080 and matches the 1080p preset the download will use.
func qualities(formats []any) []Quality {
	var maps []map[string]any
	for _, f := range formats {
		if m, ok := f.(map[string]any); ok {
			maps = append(maps, m)
		}
	}
	audioSize := 0.0
	for _, f := range originalAudio(formats) {
		audioSize = math.Max(audioSize, sizeOf(f))
	}
	type group struct {
		codecs []string
		size   float64
	}
	byHeight := map[int]*group{}
	for _, f := range maps {
		vcodec, _ := f["vcodec"].(string)
		height, ok := asInt(f["height"])
		if vcodec == "" || vcodec == "none" || !ok || height <= 0 {
			continue
		}
		if width, ok := asInt(f["width"]); ok && width > 0 {
			height = min(width, height)
		}
		g := byHeight[height]
		if g == nil {
			g = &group{}
			byHeight[height] = g
		}
		codec := normaliseCodec(vcodec)
		if !contains(g.codecs, codec) {
			g.codecs = append(g.codecs, codec)
		}
		size := sizeOf(f)
		// Progressive formats already include audio; video-only ones get the audio added
		if isNoneCodec(f["acodec"]) && size != 0 {
			size += audioSize
		}
		g.size = math.Max(g.size, size)
	}
	result := make([]Quality, 0, len(byHeight))
	for height, g := range byHeight {
		sort.Strings(g.codecs)
		q := Quality{Height: height, Codecs: g.codecs}
		if g.size != 0 {
			size := g.size
			q.FilesizeEst = &size
		}
		result = append(result, q)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Height > result[j].Height })
	return result
}

// FormatSpeed formats bytes/second as "2.5 MB/s"; it returns "" when the speed is unknown (0 or
// negative).
func FormatSpeed(speed float64) string {
	if !(speed > 0) {
		return ""
	}
	value := speed
	for _, unit := range []string{"B/s", "KB/s", "MB/s", "GB/s"} {
		if value < 1024 || unit == "GB/s" {
			if unit == "B/s" {
				return fmt.Sprintf("%.0f %s", value, unit)
			}
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= 1024
	}
	return ""
}

// FormatEta formats seconds as "m:ss" or "h:mm:ss"; it returns "" when eta is negative.
func FormatEta(eta float64) string {
	if eta < 0 || math.IsNaN(eta) {
		return ""
	}
	seconds := int(eta)
	hours, rest := seconds/3600, seconds%3600
	minutes, secs := rest/60, rest%60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("%d:%02d", minutes, secs)
}

// formatSpeedValue and formatEtaValue take a raw JSON value, where null or a non-number means
// unknown.
func formatSpeedValue(v any) string {
	n, ok := asNumber(v)
	if !ok {
		return ""
	}
	return FormatSpeed(n)
}

func formatEtaValue(v any) string {
	n, ok := asNumber(v)
	if !ok {
		return ""
	}
	return FormatEta(n)
}

// ParseUpdate holds the changes to apply to a job after one line of output. Percent is nil when
// the line says nothing about progress; empty strings mean unknown or unchanged.
type ParseUpdate struct {
	Percent    *float64
	Speed      string
	Eta        string
	Processing bool
	Title      string
	Channel    string
	Filepath   string
	// Format is the format yt-dlp picked, from the FormatPrefix print; nil on other lines
	Format *StreamFormat
	// Subtitles are the subtitle languages being embedded, from the SubsPrefix print: nil on
	// other lines, empty when the video has none
	Subtitles []string
	// Chapters is how many chapters are being embedded, from the ChaptersPrefix print; nil on
	// other lines
	Chapters *int
}

// StreamFormat is the format yt-dlp picked for a download, as the popup's details show it.
// A merged download is one format with an id like "137+140", the video stream's codec, size
// and frame rate and the audio stream's codec and rate. Zero values and empty strings mean
// yt-dlp did not know; codecs are as yt-dlp names them ("avc1.640028", "opus", "none").
type StreamFormat struct {
	FormatID     string  `json:"format_id,omitempty"`
	FormatNote   string  `json:"format_note,omitempty"`
	Ext          string  `json:"ext,omitempty"`
	VCodec       string  `json:"vcodec,omitempty"`
	ACodec       string  `json:"acodec,omitempty"`
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
	FPS          float64 `json:"fps,omitempty"`
	DynamicRange string  `json:"dynamic_range,omitempty"`
	// VBR, ABR and TBR are the video, audio and total bitrates in kbps
	VBR float64 `json:"vbr,omitempty"`
	ABR float64 `json:"abr,omitempty"`
	TBR float64 `json:"tbr,omitempty"`
	// ASR is the audio sample rate in Hz
	ASR           int `json:"asr,omitempty"`
	AudioChannels int `json:"audio_channels,omitempty"`
	// Filesize is in bytes; SizeApprox is set when it is yt-dlp's estimate from the bitrate
	Filesize   int64 `json:"filesize,omitempty"`
	SizeApprox bool  `json:"size_approx,omitempty"`
}

// parseStreamFormat reads a FormatPrefix payload. Fields of the wrong type (yt-dlp prints null
// for some unknown values) are skipped rather than failing the whole format; nil means the
// payload was not a JSON object.
func parseStreamFormat(payload string) *StreamFormat {
	var data map[string]any
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	if dec.Decode(&data) != nil || data == nil || dec.More() {
		return nil
	}
	text := func(key string) string {
		s, _ := data[key].(string)
		if s == "none" && key != "vcodec" && key != "acodec" {
			return ""
		}
		return strings.TrimSpace(s)
	}
	number := func(key string) float64 {
		n, ok := asNumber(data[key])
		if !ok || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return n
	}
	f := &StreamFormat{
		FormatID:      text("format_id"),
		FormatNote:    text("format_note"),
		Ext:           text("ext"),
		VCodec:        text("vcodec"),
		ACodec:        text("acodec"),
		Width:         int(number("width")),
		Height:        int(number("height")),
		FPS:           number("fps"),
		DynamicRange:  text("dynamic_range"),
		VBR:           number("vbr"),
		ABR:           number("abr"),
		TBR:           number("tbr"),
		ASR:           int(number("asr")),
		AudioChannels: int(number("audio_channels")),
		Filesize:      int64(number("filesize")),
	}
	if f.Filesize == 0 {
		f.Filesize = int64(number("filesize_approx"))
		f.SizeApprox = f.Filesize > 0
	}
	return f
}

// textList reads a SubsPrefix or ChaptersPrefix payload as a non-nil slice of names: a JSON
// list of strings (chapter titles) or of objects with a "name" (subtitle tracks). yt-dlp
// prints "[]" or "NA" when the video has none, which read as empty. An entry with no name is
// kept as "Unnamed", so the count stays right.
func textList(payload string) []string {
	names := []string{}
	var list []any
	if json.Unmarshal([]byte(strings.TrimSpace(payload)), &list) != nil {
		return names
	}
	for _, item := range list {
		name, _ := item.(string)
		if track, ok := item.(map[string]any); ok {
			name, _ = track["name"].(string)
		}
		if name = strings.TrimSpace(name); name == "" {
			name = "Unnamed"
		}
		names = append(names, name)
	}
	return names
}

// HasProgress reports whether the update carries percent, speed or ETA, in which case the job's
// speed and ETA are replaced (cleared when empty).
func (u *ParseUpdate) HasProgress() bool {
	return u.Percent != nil || u.Speed != "" || u.Eta != ""
}

// OutputParser is a stateful parser for one yt-dlp run's combined stdout/stderr. The zero value
// is ready to use for a single-stream download; it is not safe for concurrent use.
//
// Progress stays monotonic across separate streams: with ExpectedStreams=2 (video plus audio to
// merge) the first stream fills 0-90% and the second 90-100%, matching their usual size ratio.
// A third stream (rare) is folded into the last slot, and percentages never go back.
type OutputParser struct {
	// ExpectedStreams is how many files yt-dlp downloads before post-processing.
	ExpectedStreams int
	// ClipSeconds is the length of the clip being cut, so ffmpeg's time= position can be read
	// as progress; 0 when the download is not a clip or its length is unknown.
	ClipSeconds float64
	// Percent is overall progress so far, 0-100.
	Percent float64
	// Filepath is the final path from the after_move print, or the merge/destination path as
	// a fallback.
	Filepath string
	// LastError is the last ERROR: message seen.
	LastError string
	// VCodec and ACodec are the finished file's codecs as yt-dlp names them ("avc1.4d401f",
	// "mp4a.40.2", "none"), from the CodecsPrefix print; empty when it was not printed.
	VCodec string
	ACodec string
	// ABR and AudioChannels are the finished file's audio bitrate (kbps) and channel count
	// from the same print, 0 when yt-dlp does not know them ("NA").
	ABR           float64
	AudioChannels int
	// Destinations lists every stream file announced so far.
	Destinations []string

	streams  int      // Destination or "already downloaded" lines seen
	existing []string // paths reported as already downloaded
	tail     []string // last TailLines non-progress lines
	// Subtitle files announced so far, and whether the current download is one. Counted as
	// streams they would take the 0-90 and 90-100 slots and pin the bar at 100 before the
	// video starts, so their Destination and progress lines are skipped.
	subtitles  map[string]bool
	inSubtitle bool

	// Sound is the original audio track of a download with several (see SoundOf). yt-dlp
	// reports a merge of many audio streams with acodec "none", so the format details take
	// the sound from here instead; nil for a normal download.
	Sound *StreamFormat
}

// NewOutputParser returns a parser for a download of expectedStreams files.
func NewOutputParser(expectedStreams int) *OutputParser {
	return &OutputParser{ExpectedStreams: expectedStreams}
}

// PreExisting reports whether the final file was on disk before this run: yt-dlp said it "has
// already been downloaded" rather than writing it. A resumed merge reports its finished
// streams ("Title [id].f137.mp4") the same way, but those never match the final file.
func (p *OutputParser) PreExisting() bool {
	for _, path := range p.existing {
		if SamePath(path, p.Filepath) {
			return true
		}
	}
	return false
}

// Detail returns the last 20 non-progress lines for error details.
func (p *OutputParser) Detail() string { return strings.Join(p.tail, "\n") }

// Feed parses one output line, with or without its newline, and returns the changes it implies,
// or nil when the line carries nothing useful.
func (p *OutputParser) Feed(rawLine string) *ParseUpdate {
	line := strings.TrimRight(rawLine, "\r\n")
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if strings.HasPrefix(line, ProgressPrefix) {
		if p.inSubtitle {
			return nil
		}
		return p.progressJSON(line[len(ProgressPrefix):])
	}
	if m := ffmpegTimeRe.FindStringSubmatch(line); m != nil {
		if p.ClipSeconds <= 0 {
			return nil
		}
		h, _ := strconv.ParseFloat(m[1], 64)
		mins, _ := strconv.ParseFloat(m[2], 64)
		s, _ := strconv.ParseFloat(m[3], 64)
		return &ParseUpdate{Percent: p.overall((h*3600 + mins*60 + s) / p.ClipSeconds * 100)}
	}

	p.tail = append(p.tail, line)
	if len(p.tail) > TailLines {
		p.tail = p.tail[len(p.tail)-TailLines:]
	}

	if strings.HasPrefix(line, FilePrefix) {
		p.Filepath = strings.TrimSpace(line[len(FilePrefix):])
		return &ParseUpdate{Filepath: p.Filepath}
	}
	if strings.HasPrefix(line, CodecsPrefix) {
		fields := strings.Fields(line[len(CodecsPrefix):])
		for len(fields) < 4 {
			fields = append(fields, "")
		}
		p.VCodec, p.ACodec = fields[0], fields[1]
		p.ABR, _ = strconv.ParseFloat(fields[2], 64)
		p.AudioChannels, _ = strconv.Atoi(fields[3])
		if p.ABR < 0 || math.IsNaN(p.ABR) || math.IsInf(p.ABR, 0) {
			p.ABR = 0
		}
		return nil
	}
	if strings.HasPrefix(line, TitlePrefix) {
		return &ParseUpdate{Title: strings.TrimSpace(line[len(TitlePrefix):])}
	}
	if strings.HasPrefix(line, FormatPrefix) {
		if format := parseStreamFormat(line[len(FormatPrefix):]); format != nil {
			if format.ACodec == "none" && p.Sound != nil {
				format.ACodec, format.ABR = p.Sound.ACodec, p.Sound.ABR
				format.ASR, format.AudioChannels = p.Sound.ASR, p.Sound.AudioChannels
			}
			return &ParseUpdate{Format: format}
		}
		return nil
	}
	if strings.HasPrefix(line, SubsPrefix) {
		return &ParseUpdate{Subtitles: textList(line[len(SubsPrefix):])}
	}
	if strings.HasPrefix(line, ChaptersPrefix) {
		count := len(textList(line[len(ChaptersPrefix):]))
		return &ParseUpdate{Chapters: &count}
	}
	if strings.HasPrefix(line, ChannelPrefix) {
		if channel := strings.TrimSpace(line[len(ChannelPrefix):]); channel != "" && channel != "NA" {
			return &ParseUpdate{Channel: channel}
		}
		return nil
	}
	if strings.HasPrefix(line, "ERROR:") {
		p.LastError = CleanError(line)
		return nil
	}
	if m := subtitleRe.FindStringSubmatch(line); m != nil {
		if p.subtitles == nil {
			p.subtitles = map[string]bool{}
		}
		p.subtitles[strings.TrimSpace(m[1])] = true
		return nil
	}
	if m := destinationRe.FindStringSubmatch(line); m != nil {
		p.inSubtitle = p.subtitles[strings.TrimSpace(m[1])]
		if !p.inSubtitle {
			p.addStream(m[1])
		}
		return nil
	}
	if m := alreadyDownloadedRe.FindStringSubmatch(line); m != nil {
		// Count the finished stream so the next one maps onto its own slot
		p.addStream(m[1])
		p.existing = append(p.existing, strings.TrimSpace(m[1]))
		return &ParseUpdate{Percent: p.overall(100)}
	}
	if m := mergerRe.FindStringSubmatch(line); m != nil {
		p.Filepath = strings.TrimSpace(m[1])
		return &ParseUpdate{Processing: true, Filepath: p.Filepath}
	}
	for _, prefix := range processingPrefixes {
		if strings.HasPrefix(line, prefix) {
			return &ParseUpdate{Processing: true}
		}
	}
	if m := progressRe.FindStringSubmatch(line); m != nil && !p.inSubtitle {
		percent, _ := strconv.ParseFloat(m[1], 64)
		return &ParseUpdate{Percent: p.overall(percent)}
	}
	return nil
}

func (p *OutputParser) addStream(path string) {
	path = strings.TrimSpace(path)
	p.streams++
	p.Destinations = append(p.Destinations, path)
	if p.Filepath == "" {
		p.Filepath = path
	}
}

// progressJSON turns one --progress-template JSON payload into an update. The stream's percent
// comes from _percent, else downloaded/total bytes, else fragment index/count; a "finished"
// status forces 100 and clears speed and ETA.
func (p *OutputParser) progressJSON(payload string) *ParseUpdate {
	var data map[string]any
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	if dec.Decode(&data) != nil || data == nil || dec.More() {
		return nil
	}
	streamPercent, known := asNumber(data["_percent"])
	if !known {
		done, doneOK := asNumber(data["downloaded_bytes"])
		totalRaw := data["total_bytes"]
		if !truthy(totalRaw) {
			totalRaw = data["total_bytes_estimate"]
		}
		total, totalOK := asNumber(totalRaw)
		count, countOK := asNumber(data["fragment_count"])
		switch {
		case doneOK && totalOK && total > 0:
			streamPercent, known = done/total*100, true
		case countOK && count != 0:
			index, _ := asNumber(data["fragment_index"])
			streamPercent, known = index/count*100, true
		}
	}
	finished := data["status"] == "finished"
	if finished {
		streamPercent, known = 100, true
	}
	update := &ParseUpdate{}
	if !finished {
		update.Speed = formatSpeedValue(data["speed"])
		update.Eta = formatEtaValue(data["eta"])
	}
	if known {
		update.Percent = p.overall(streamPercent)
	}
	return update
}

// overall maps one stream's percentage onto overall progress, never moving backwards.
//
// With two or more expected streams the first maps to 0-90 (percent * 0.9) and every later one
// to 90-100 (90 + percent * 0.1). The result is rounded to one decimal place with strconv's 'f'
// formatting (correctly rounded, ties to even).
func (p *OutputParser) overall(streamPercent float64) *float64 {
	streamPercent = math.Min(math.Max(streamPercent, 0), 100)
	index := max(p.streams-1, 0)
	overall := streamPercent
	if p.ExpectedStreams >= 2 {
		if index == 0 {
			overall = streamPercent * 0.9
		} else {
			// The video takes 0-90 and the audio tracks share 90-100 evenly, so a download
			// with many dubbed tracks keeps moving instead of sitting at 100 after the first
			audio := float64(p.ExpectedStreams - 1)
			slot := math.Min(float64(index-1), audio-1)
			overall = 90 + (slot+streamPercent/100)*10/audio
		}
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(math.Max(p.Percent, math.Min(overall, 100)), 'f', 1, 64), 64)
	p.Percent = rounded
	percent := p.Percent
	return &percent
}

// ExpectedStreams returns how many files a download fetches before post-processing: 2 when a
// video is merged from separate streams, otherwise 1.
func ExpectedStreams(opts JobOptions, ffmpeg bool) int {
	// A clip's streams are cut and merged by one ffmpeg run that reports a single position
	if opts.Kind == "video" && ffmpeg && !opts.Clipped() {
		return 2
	}
	return 1
}
