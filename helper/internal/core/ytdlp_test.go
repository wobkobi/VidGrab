package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const testURL = "https://www.youtube.com/watch?v=jNQXAC9IVRw"

var (
	testOut   = filepath.Join(`C:\Users\me`, "Downloads")
	testTools = Tools{YtDlp: "/opt/yt-dlp"}
)

func valueAfter(t *testing.T, args []string, flag string) string {
	t.Helper()
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("%s missing from %v", flag, args)
	}
	return args[i+1]
}

func options(overrides map[string]string) JobOptions {
	opts := DefaultJobOptions()
	for key, value := range overrides {
		switch key {
		case "kind":
			opts.Kind = value
		case "quality":
			opts.Quality = value
		case "codec":
			opts.Codec = value
		case "container":
			opts.Container = value
		case "audio_format":
			opts.AudioFormat = value
		case "audio_bitrate":
			opts.AudioBitrate = value
		}
	}
	return opts
}

func TestVideoArgsEveryCombination(t *testing.T) {
	codecFields := map[string]string{"any": "", "h264": "vcodec:h264", "vp9": "vcodec:vp9", "av1": "vcodec:av01"}
	for _, quality := range Qualities {
		for _, codec := range Codecs {
			for _, container := range Containers {
				opts := options(map[string]string{"kind": "video", "quality": quality, "codec": codec, "container": container})
				args := BuildArgs(opts, testURL, testOut, false, 6, true, testTools)
				name := quality + "/" + codec + "/" + container

				if args[0] != testTools.YtDlp {
					t.Errorf("%s: argv[0] = %q", name, args[0])
				}
				if !reflect.DeepEqual(args[len(args)-2:], []string{"--", testURL}) {
					t.Errorf("%s: url not last", name)
				}
				if got := valueAfter(t, args, "-f"); got != "bv*+ba/b" {
					t.Errorf("%s: -f %q", name, got)
				}
				if got := valueAfter(t, args, "--merge-output-format"); got != container {
					t.Errorf("%s: merge format %q", name, got)
				}
				if got := valueAfter(t, args, "--concurrent-fragments"); got != "6" {
					t.Errorf("%s: fragments %q", name, got)
				}
				sortKeys := strings.Split(valueAfter(t, args, "-S"), ",")
				wantRes := "res:" + quality
				if quality == "best" {
					wantRes = "res"
				}
				if sortKeys[0] != wantRes {
					t.Errorf("%s: sort %v", name, sortKeys)
				}
				if field := codecFields[codec]; field != "" {
					if sortKeys[1] != field {
						t.Errorf("%s: sort %v", name, sortKeys)
					}
				} else if slices.ContainsFunc(sortKeys, func(s string) bool { return strings.HasPrefix(s, "vcodec") }) {
					t.Errorf("%s: unexpected codec sort %v", name, sortKeys)
				}
				if slices.Contains(sortKeys, "acodec:aac") != (container == "mp4") {
					t.Errorf("%s: acodec sort %v", name, sortKeys)
				}
				if slices.Contains(args, "-x") {
					t.Errorf("%s: -x present", name)
				}
				for _, flag := range []string{"--no-playlist", "--windows-filenames", "--no-mtime", "--newline", "--continue", "--ignore-config"} {
					if !slices.Contains(args, flag) {
						t.Errorf("%s: %s missing", name, flag)
					}
				}
				if slices.Contains(args, "--cookies-from-browser") || slices.Contains(args, "--ffmpeg-location") {
					t.Errorf("%s: unexpected cookies or ffmpeg-location", name)
				}
			}
		}
	}
}

func TestAudioArgsEveryCombination(t *testing.T) {
	for _, format := range AudioFormats {
		for _, bitrate := range AudioBitrates {
			opts := options(map[string]string{"kind": "audio", "audio_format": format, "audio_bitrate": bitrate})
			args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools)
			name := format + "/" + bitrate
			if !slices.Contains(args, "-x") || valueAfter(t, args, "--audio-format") != format {
				t.Errorf("%s: extract args wrong: %v", name, args)
			}
			if slices.Contains(args, "--merge-output-format") || slices.Contains(args, "-S") {
				t.Errorf("%s: video-only flags present", name)
			}
			// The job resolves "source" first; one that reaches BuildArgs takes the fallback
			want := bitrate
			if bitrate == BitrateSource {
				want = FallbackBitrate
			}
			if format == "mp3" {
				if valueAfter(t, args, "-f") != "ba/b" || valueAfter(t, args, "--audio-quality") != want+"K" {
					t.Errorf("%s: mp3 args wrong: %v", name, args)
				}
			} else if valueAfter(t, args, "-f") != "ba[ext=m4a][acodec^=mp4a]/ba[ext=m4a]/ba/b" || slices.Contains(args, "--audio-quality") {
				t.Errorf("%s: m4a args wrong: %v", name, args)
			}
		}
	}
}

func printsOf(args []string) []string {
	var prints []string
	for i, a := range args {
		if a == "--print" {
			prints = append(prints, args[i+1])
		}
	}
	return prints
}

func TestProgressAndFileTemplates(t *testing.T) {
	args := BuildArgs(DefaultJobOptions(), testURL, testOut, false, 4, true, testTools)
	if got := valueAfter(t, args, "--progress-template"); got != "download:YTDLP_PROGRESS %(progress)j" {
		t.Errorf("progress template %q", got)
	}
	prints := printsOf(args)
	if !slices.Contains(prints, "after_move:YTDLP_FILE %(filepath)s") || !slices.Contains(prints, "before_dl:YTDLP_TITLE %(title)s") ||
		!slices.Contains(prints, "before_dl:YTDLP_CHANNEL %(channel,uploader|)s") {
		t.Errorf("prints %v", prints)
	}
	if got := valueAfter(t, args, "-o"); got != titleField(testOut, "")+" [%(id)s].%(ext)s" {
		t.Errorf("-o %q", got)
	}
	if paths := pathsOf(args); paths["home"] != testOut || paths["temp"] != filepath.Join(testOut, PartsDirName) {
		t.Errorf("-P %v", paths)
	}
	if !slices.Contains(args, "--progress") || !slices.Contains(args, "--no-quiet") {
		t.Error("--progress/--no-quiet missing")
	}
}

func TestCookiesFlag(t *testing.T) {
	args := BuildArgs(DefaultJobOptions(), testURL, testOut, true, 4, true, testTools)
	if got := valueAfter(t, args, "--cookies-from-browser"); got != "firefox" {
		t.Fatalf("cookies %q", got)
	}
}

func TestFfmpegLocation(t *testing.T) {
	tools := Tools{YtDlp: "yt-dlp", FfmpegDir: `C:\VidGrab\tools\ffmpeg`}
	args := BuildArgs(DefaultJobOptions(), testURL, testOut, false, 4, true, tools)
	if got := valueAfter(t, args, "--ffmpeg-location"); got != tools.FfmpegDir {
		t.Fatalf("ffmpeg-location %q", got)
	}
}

func TestWithoutFfmpegRequestsSingleFileFormats(t *testing.T) {
	video := BuildArgs(options(map[string]string{"quality": "720"}), testURL, testOut, false, 4, false, testTools)
	if valueAfter(t, video, "-f") != "b" || slices.Contains(video, "--merge-output-format") {
		t.Errorf("video args %v", video)
	}
	m4a := BuildArgs(options(map[string]string{"kind": "audio", "audio_format": "m4a"}), testURL, testOut, false, 4, false, testTools)
	// AAC before YouTube's 5.1 AC-3 and E-AC-3 tracks, which also come as m4a
	if valueAfter(t, m4a, "-f") != "ba[ext=m4a][acodec^=mp4a]/ba[ext=m4a]" || slices.Contains(m4a, "-x") {
		t.Errorf("m4a args %v", m4a)
	}
}

// parsed returns the --parse-metadata arguments in args.
func parsed(args []string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--parse-metadata" {
			out = append(out, args[i+1])
		}
	}
	return out
}

func TestOnlySummaryByDefault(t *testing.T) {
	video := BuildArgs(DefaultJobOptions(), testURL, testOut, false, 4, true, testTools)
	for _, flag := range []string{"--embed-chapters", "--embed-thumbnail", "--embed-subs", "--write-subs"} {
		if slices.Contains(video, flag) {
			t.Errorf("%s in default args", flag)
		}
	}
	if !slices.Contains(video, "--embed-metadata") || !slices.Contains(video, "--no-embed-chapters") {
		t.Error("--embed-metadata or --no-embed-chapters missing")
	}
	// The summary goes in through --embed-metadata, so every field it would write is blanked
	got := parsed(video)
	if len(got) != 1+len(blankedTags) || !slices.Contains(got, ":(?P<meta_title>)") || !slices.Contains(got, ":(?P<meta_artist>)") {
		t.Errorf("parse-metadata %v", got)
	}
}

func TestSummaryPerKind(t *testing.T) {
	const suffix = ":(?P<meta_comment>.+)"
	cases := []struct {
		opts JobOptions
		want string
	}{
		{DefaultJobOptions(), VideoSummaryTemplate},
		{options(map[string]string{"kind": "audio", "audio_format": "mp3", "audio_bitrate": "320"}),
			"MP3, 320 kbps, %(asr|?)s Hz, %(audio_channels|?)s ch"},
		{options(map[string]string{"kind": "audio", "audio_format": "mp3", "audio_bitrate": "source"}),
			"MP3, " + FallbackBitrate + " kbps, %(asr|?)s Hz, %(audio_channels|?)s ch"},
		{options(map[string]string{"kind": "audio", "audio_format": "m4a"}), "M4A, %(abr|?).0f kbps, %(asr|?)s Hz, %(audio_channels|?)s ch"},
	}
	for _, c := range cases {
		c.opts.EmbedTags = true
		args := BuildArgs(c.opts, testURL, testOut, false, 4, true, testTools)
		// With tags on, the summary is parsed first and then only tagArgs' fields, nothing blanked
		got := parsed(args)
		if len(got) != 1+len(parsed(tagArgs(c.opts))) || got[0] != "before_dl:"+c.want+suffix {
			t.Errorf("%s: parse-metadata %v", c.opts.Kind, got)
		}
		// yt-dlp splits the argument on ":", so the template must not contain one
		if strings.Contains(c.want, ":") {
			t.Errorf("summary template contains ':': %q", c.want)
		}
	}
}

func TestSummaryText(t *testing.T) {
	if got := VideoSummary(1920, 1080, 29.97, "avc1.640028", "mp4a.40.2"); got != "1920x1080, 29.97 fps, avc1.640028, mp4a.40.2" {
		t.Errorf("VideoSummary = %q", got)
	}
	if got := VideoSummary(0, 0, 0, "", ""); got != "?x?, ? fps, unknown, none" {
		t.Errorf("empty VideoSummary = %q", got)
	}
	if got := ConvertedSummary(720, 30, CodecH264, 950, 96); got != "720p, up to 30 fps, h264 950 kbps, aac 96 kbps" {
		t.Errorf("ConvertedSummary = %q", got)
	}
	if got := ConvertedSummary(480, 0, CodecAV1, 300, 0); got != "480p, av1 300 kbps, no sound" {
		t.Errorf("silent ConvertedSummary = %q", got)
	}
}

func TestNoMetadataWithoutFfmpeg(t *testing.T) {
	for _, opts := range []JobOptions{options(map[string]string{"quality": "720"}), options(map[string]string{"kind": "audio", "audio_format": "m4a"})} {
		opts.EmbedTags, opts.EmbedThumbnail, opts.EmbedChapters = true, true, true
		args := BuildArgs(opts, testURL, testOut, false, 4, false, testTools)
		if slices.Contains(args, "--embed-metadata") || slices.Contains(args, "--parse-metadata") ||
			slices.Contains(args, "--embed-thumbnail") || slices.Contains(args, "--embed-chapters") {
			t.Errorf("%+v: metadata flags present", opts)
		}
	}
}

func TestUrlIsLastAfterSeparator(t *testing.T) {
	args := BuildArgs(DefaultJobOptions(), "-o/evil", testOut, false, 4, true, testTools)
	if !reflect.DeepEqual(args[len(args)-2:], []string{"--", "-o/evil"}) {
		t.Fatalf("tail %v", args[len(args)-2:])
	}
}

func TestExpectedStreams(t *testing.T) {
	cases := []struct {
		kind   string
		ffmpeg bool
		want   int
	}{{"video", true, 2}, {"video", false, 1}, {"audio", true, 1}}
	for _, c := range cases {
		if got := ExpectedStreams(options(map[string]string{"kind": c.kind}), c.ffmpeg); got != c.want {
			t.Errorf("ExpectedStreams(%s, %v) = %d", c.kind, c.ffmpeg, got)
		}
	}
}

func progress(fields map[string]any) string {
	data, _ := json.Marshal(fields)
	return "YTDLP_PROGRESS " + string(data)
}

func percentOf(t *testing.T, u *ParseUpdate) float64 {
	t.Helper()
	if u == nil || u.Percent == nil {
		t.Fatalf("update has no percent: %+v", u)
	}
	return *u.Percent
}

func TestParserChannel(t *testing.T) {
	var parser OutputParser
	if u := parser.Feed("YTDLP_CHANNEL  jawed "); u == nil || u.Channel != "jawed" || u.HasProgress() {
		t.Errorf("channel update %+v", u)
	}
	for _, line := range []string{"YTDLP_CHANNEL ", "YTDLP_CHANNEL NA"} {
		if u := parser.Feed(line); u != nil {
			t.Errorf("%q gave %+v", line, u)
		}
	}
}

func TestChannelOf(t *testing.T) {
	cases := []struct {
		raw  map[string]any
		want string
	}{
		{map[string]any{"channel": "Jawed", "uploader": "jawed"}, "Jawed"},
		{map[string]any{"channel": " ", "uploader": "jawed"}, "jawed"},
		{map[string]any{"channel": nil, "uploader": 5}, ""},
		{map[string]any{}, ""},
	}
	for _, c := range cases {
		if got := ChannelOf(c.raw); got != c.want {
			t.Errorf("ChannelOf(%v) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestParserMergeRunIsMonotonic(t *testing.T) {
	parser := NewOutputParser(2)
	lines := []string{
		"[youtube] Extracting URL: x",
		"YTDLP_TITLE Me at the zoo",
		`[download] Destination: C:\D\Me at the zoo [jNQXAC9IVRw].f134.mp4`,
		progress(map[string]any{"status": "downloading", "_percent": 50.0, "speed": 2_621_440, "eta": 65}),
		progress(map[string]any{"status": "finished", "_percent": 100.0}),
		`[download] Destination: C:\D\Me at the zoo [jNQXAC9IVRw].f140.m4a`,
		progress(map[string]any{"status": "downloading", "_percent": 10.0, "speed": 1024, "eta": 3}),
		progress(map[string]any{"status": "downloading", "downloaded_bytes": 50, "total_bytes": 100}),
		`[Merger] Merging formats into "C:\D\Me at the zoo [jNQXAC9IVRw].mp4"`,
		`YTDLP_FILE C:\D\Me at the zoo [jNQXAC9IVRw].mp4`,
	}
	updates := make([]*ParseUpdate, len(lines))
	for i, line := range lines {
		updates[i] = parser.Feed(line)
	}

	if updates[1] == nil || updates[1].Title != "Me at the zoo" {
		t.Errorf("title update %+v", updates[1])
	}
	if percentOf(t, updates[3]) != 45.0 || updates[3].Speed != "2.5 MB/s" || updates[3].Eta != "1:05" {
		t.Errorf("first progress %+v", updates[3])
	}
	if percentOf(t, updates[4]) != 90.0 || updates[4].Speed != "" {
		t.Errorf("finished %+v", updates[4])
	}
	if percentOf(t, updates[6]) != 91.0 {
		t.Errorf("second stream %v", *updates[6].Percent)
	}
	if percentOf(t, updates[7]) != 95.0 {
		t.Errorf("bytes progress %v", *updates[7].Percent)
	}
	if updates[8] == nil || !updates[8].Processing {
		t.Errorf("merger %+v", updates[8])
	}
	want := `C:\D\Me at the zoo [jNQXAC9IVRw].mp4`
	if updates[9] == nil || updates[9].Filepath != want {
		t.Errorf("file %+v", updates[9])
	}
	var percents []float64
	for _, u := range updates {
		if u != nil && u.Percent != nil {
			percents = append(percents, *u.Percent)
		}
	}
	if !sort.Float64sAreSorted(percents) {
		t.Errorf("percents not monotonic: %v", percents)
	}
	if parser.Filepath != want {
		t.Errorf("parser filepath %q", parser.Filepath)
	}
}

// Subtitles download before the streams; counted as streams they pinned the bar at 100
func TestParserSkipsSubtitleDownloads(t *testing.T) {
	parser := NewOutputParser(2)
	var lines []string
	for _, lang := range []string{"en", "de"} {
		sub := `C:\D\Film [abc].` + lang + `.vtt`
		lines = append(lines,
			`[info] Writing video subtitles to: `+sub,
			`[download] Destination: `+sub,
			progress(map[string]any{"status": "downloading", "_percent": 50.0, "speed": 1024, "eta": 1}),
			progress(map[string]any{"status": "finished", "_percent": 100.0}),
		)
	}
	lines = append(lines,
		`[download] Destination: C:\D\Film [abc].f401.mp4`,
		progress(map[string]any{"status": "downloading", "_percent": 50.0, "speed": 2_621_440, "eta": 65}),
		progress(map[string]any{"status": "finished", "_percent": 100.0}),
		`[download] Destination: C:\D\Film [abc].f251.webm`,
		progress(map[string]any{"status": "downloading", "_percent": 50.0}),
	)
	updates := make([]*ParseUpdate, len(lines))
	for i, line := range lines {
		updates[i] = parser.Feed(line)
	}
	for i := range 8 {
		if updates[i] != nil {
			t.Errorf("subtitle line %d gave %+v", i, updates[i])
		}
	}
	if percentOf(t, updates[9]) != 45.0 || updates[9].Speed != "2.5 MB/s" {
		t.Errorf("video stream %+v", updates[9])
	}
	if percentOf(t, updates[10]) != 90.0 {
		t.Errorf("video finished %v", *updates[10].Percent)
	}
	if percentOf(t, updates[12]) != 95.0 {
		t.Errorf("audio stream %v", *updates[12].Percent)
	}
	if want := `C:\D\Film [abc].f401.mp4`; parser.Filepath != want {
		t.Errorf("parser filepath %q, want %q", parser.Filepath, want)
	}
}

func TestParserResumedMergeCountsFinishedStream(t *testing.T) {
	parser := NewOutputParser(2)
	if got := percentOf(t, parser.Feed(`[download] C:\D\Clip [jNQXAC9IVRw].f137.mp4 has already been downloaded`)); got != 90.0 {
		t.Errorf("already downloaded = %v", got)
	}
	parser.Feed(`[download] Destination: C:\D\Clip [jNQXAC9IVRw].f140.m4a`)
	if got := percentOf(t, parser.Feed(progress(map[string]any{"status": "downloading", "_percent": 50.0}))); got != 95.0 {
		t.Errorf("second stream = %v", got)
	}
	// A finished stream reported as already downloaded is not the final file
	parser.Feed(`[Merger] Merging formats into "C:\D\Clip [jNQXAC9IVRw].mp4"`)
	parser.Feed(`YTDLP_FILE C:\D\Clip [jNQXAC9IVRw].mp4`)
	if parser.PreExisting() {
		t.Error("resumed merge reported as pre-existing")
	}
}

func TestParserPreExistingFinalFile(t *testing.T) {
	path := filepath.Join("D", "Clip [jNQXAC9IVRw].mp3")
	parser := NewOutputParser(1)
	parser.Feed("[download] " + path + " has already been downloaded")
	parser.Feed("YTDLP_FILE " + path)
	if !parser.PreExisting() {
		t.Error("already downloaded final file not reported")
	}
	if NewOutputParser(1).PreExisting() {
		t.Error("empty run reported as pre-existing")
	}
}

func TestStripID(t *testing.T) {
	dir := filepath.Join("out", "List")
	cases := []struct {
		base, want string
		ok         bool
	}{
		{"Clip [jNQXAC9IVRw]", "Clip", true},
		{"Song [Live] [jNQXAC9IVRw]", "Song [Live]", true},
		{"Echo [jNQXAC9IVRw] [jNQXAC9IVRw]", "Echo [jNQXAC9IVRw]", true},
		{"Clip [jNQXAC9IVRw] (20 MB)", "Clip [jNQXAC9IVRw] (20 MB)", false},
		{"Clip [dQw4w9WgXcQ]", "Clip [dQw4w9WgXcQ]", false},
		{"Clip[jNQXAC9IVRw]", "Clip[jNQXAC9IVRw]", false},
		{" [jNQXAC9IVRw]", " [jNQXAC9IVRw]", false},
		{". [jNQXAC9IVRw]", ". [jNQXAC9IVRw]", false},
		{"...and then they die. [jNQXAC9IVRw]", "...and then they die", true},
		{"Wait for it . .  [jNQXAC9IVRw]", "Wait for it", true},
		{"v1.2 [jNQXAC9IVRw]", "v1.2", true},
	}
	for _, c := range cases {
		got, ok := StripID(filepath.Join(dir, c.base), "jNQXAC9IVRw")
		if got != filepath.Join(dir, c.want) || ok != c.ok {
			t.Errorf("%q: %q %v", c.base, got, ok)
		}
	}
}

func TestSamePath(t *testing.T) {
	a := filepath.Join("D", "Clip.mp4")
	if !SamePath(a, filepath.Join("D", ".", "Clip.mp4")) || SamePath(a, filepath.Join("D", "Other.mp4")) || SamePath("", "") {
		t.Error("SamePath")
	}
}

func TestParserAudioExtractMarksProcessing(t *testing.T) {
	parser := NewOutputParser(1)
	parser.Feed("[download] Destination: a [x].webm")
	if got := percentOf(t, parser.Feed(progress(map[string]any{"status": "downloading", "_percent": 40.0}))); got != 40.0 {
		t.Errorf("percent = %v", got)
	}
	if u := parser.Feed("[ExtractAudio] Destination: a [x].mp3"); u == nil || !u.Processing {
		t.Errorf("extract update %+v", u)
	}
}

func TestParserFallbackRegexAndFragments(t *testing.T) {
	var parser OutputParser
	if got := percentOf(t, parser.Feed("[download]  12.5% of 10.00MiB at 1.00MiB/s ETA 00:09")); got != 12.5 {
		t.Errorf("fallback = %v", got)
	}
	if got := percentOf(t, parser.Feed(progress(map[string]any{"status": "downloading", "fragment_index": 3, "fragment_count": 4}))); got != 75.0 {
		t.Errorf("fragments = %v", got)
	}
	// Lower values never move progress backwards
	if got := percentOf(t, parser.Feed("[download]   5.0% of 10.00MiB")); got != 75.0 {
		t.Errorf("backwards = %v", got)
	}
}

func TestParserErrorsAndDetail(t *testing.T) {
	var parser OutputParser
	for i := 0; i < 30; i++ {
		parser.Feed(fmt.Sprintf("line %d", i))
	}
	parser.Feed("ERROR: [youtube] jNQXAC9IVRw: Sign in to confirm your age")
	if parser.LastError != "Sign in to confirm your age" {
		t.Errorf("last error %q", parser.LastError)
	}
	detail := strings.Split(parser.Detail(), "\n")
	if len(detail) != 20 || !strings.HasPrefix(detail[len(detail)-1], "ERROR:") {
		t.Errorf("detail %v", detail)
	}
}

func TestParserIgnoresGarbageProgress(t *testing.T) {
	var parser OutputParser
	for _, line := range []string{"YTDLP_PROGRESS not json", "YTDLP_PROGRESS [1, 2]", "YTDLP_PROGRESS null", ""} {
		if u := parser.Feed(line); u != nil {
			t.Errorf("Feed(%q) = %+v, want nil", line, u)
		}
	}
}

func TestCleanError(t *testing.T) {
	cases := []struct{ line, want string }{
		{"ERROR: unable to download video data: HTTP Error 403: Forbidden", "unable to download video data: HTTP Error 403: Forbidden"},
		{"ERROR: [youtube:tab] PLx: The playlist does not exist", "The playlist does not exist"},
		{"ERROR: " + strings.Repeat("é", 400), strings.Repeat("é", 300)},
	}
	for _, c := range cases {
		if got := CleanError(c.line); got != c.want {
			t.Errorf("CleanError(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestLastErrorAndTail(t *testing.T) {
	text := "ERROR: first\r\nWARNING: x\r\nERROR: [youtube] abc: second\r\n"
	if got := LastError(text); got != "second" {
		t.Errorf("LastError = %q", got)
	}
	if got := LastError("all fine\n"); got != "" {
		t.Errorf("LastError = %q", got)
	}
	if got := Tail("\n a\nb\nc\n\n", 2); got != "b\nc" {
		t.Errorf("Tail = %q", got)
	}
}

func TestFormatSpeed(t *testing.T) {
	cases := []struct {
		value any
		want  string
	}{{nil, ""}, {0, ""}, {512, "512 B/s"}, {2048, "2.0 KB/s"}, {5 * 1024 * 1024 * 1024, "5.0 GB/s"}}
	for _, c := range cases {
		if got := formatSpeedValue(c.value); got != c.want {
			t.Errorf("format speed %v = %q, want %q", c.value, got, c.want)
		}
	}
}

func TestFormatEta(t *testing.T) {
	cases := []struct {
		value any
		want  string
	}{{nil, ""}, {-1, ""}, {5, "0:05"}, {3725, "1:02:05"}}
	for _, c := range cases {
		if got := formatEtaValue(c.value); got != c.want {
			t.Errorf("format eta %v = %q, want %q", c.value, got, c.want)
		}
	}
}

// decodeRaw decodes a JSON fixture the way FetchRawInfo does.
func decodeRaw(t *testing.T, text string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

const videoRaw = `{
	"id": "jNQXAC9IVRw", "title": "Me at the zoo", "uploader": "jawed", "duration": 19,
	"formats": [
		{"format_id": "sb0", "vcodec": "none", "acodec": "none", "ext": "mhtml"},
		{"format_id": "140", "vcodec": "none", "acodec": "mp4a.40.2", "filesize": 300, "abr": 129.5},
		{"format_id": "251", "vcodec": "none", "acodec": "opus", "filesize_approx": 250, "abr": 135.25},
		{"format_id": "18", "vcodec": "avc1.42001E", "acodec": "mp4a.40.2", "height": 360, "filesize": 900, "abr": 160},
		{"format_id": "134", "vcodec": "avc1.4d401e", "acodec": "none", "height": 360, "filesize": 700},
		{"format_id": "243", "vcodec": "vp9", "acodec": "none", "height": 360},
		{"format_id": "160", "vcodec": "avc1.4d400c", "acodec": "none", "height": 144, "filesize": 100},
		{"format_id": "394", "vcodec": "av01.0.00M.08", "acodec": "none", "height": 144, "filesize_approx": 80}
	]
}`

func TestSummariseVideo(t *testing.T) {
	summary := SummariseInfo(decodeRaw(t, videoRaw), KindVideo)
	if summary.Kind != "video" || summary.Title != "Me at the zoo" || summary.Entries != nil || summary.EntryCount != nil {
		t.Errorf("summary %+v", summary)
	}
	data, _ := json.Marshal(summary.Qualities)
	want := `[{"height":360,"codecs":["h264","vp9"],"filesize_est":1000},{"height":144,"codecs":["av1","h264"],"filesize_est":400}]`
	if string(data) != want {
		t.Errorf("qualities %s\nwant %s", data, want)
	}
	full, _ := json.Marshal(summary)
	if !strings.Contains(string(full), `"duration":19,`) || !strings.Contains(string(full), `"entry_count":null,"entries":null`) {
		t.Errorf("json %s", full)
	}
	// Only audio-only streams count: the progressive 160 kbps one is left out
	if !strings.Contains(string(full), `"audio_abr":135.25,`) {
		t.Errorf("audio_abr missing from %s", full)
	}
}

func TestSummariseAudioABRUnknown(t *testing.T) {
	raw := decodeRaw(t, `{"id": "abcdefghijk", "formats": [
		{"vcodec": "none", "acodec": "opus"},
		{"vcodec": "none", "acodec": "none", "abr": 300},
		{"vcodec": "avc1.42001E", "acodec": "mp4a.40.2", "height": 360, "abr": 96}
	]}`)
	summary := SummariseInfo(raw, KindVideo)
	full, _ := json.Marshal(summary)
	if summary.AudioABR != nil || strings.Contains(string(full), "audio_abr") {
		t.Fatalf("audio_abr set without a known audio bitrate: %s", full)
	}
	if got := SourceAudioABR(raw); got != 0 {
		t.Fatalf("SourceAudioABR = %v", got)
	}
}

// A dub with a higher rate than the original track doesn't lift the source rate.
func TestSourceAudioABROriginalTrack(t *testing.T) {
	raw := decodeRaw(t, `{"id": "abcdefghijk", "formats": [
		{"vcodec": "none", "acodec": "opus", "abr": 145.2, "language_preference": -1},
		{"vcodec": "none", "acodec": "opus", "abr": 135.1, "language_preference": 10},
		{"vcodec": "none", "acodec": "mp4a.40.2", "abr": 129.5, "language_preference": 10}
	]}`)
	if got := SourceAudioABR(raw); got != 135.1 {
		t.Fatalf("SourceAudioABR = %v, want 135.1", got)
	}
}

// A height's size estimate adds the original track's audio, not a bigger dub's.
func TestQualitiesSizeUsesOriginalAudio(t *testing.T) {
	raw := decodeRaw(t, `{"id": "abcdefghijk", "formats": [
		{"vcodec": "avc1.640028", "acodec": "none", "width": 1920, "height": 1080, "filesize": 1000},
		{"vcodec": "none", "acodec": "opus", "filesize": 900, "language_preference": -1},
		{"vcodec": "none", "acodec": "opus", "filesize": 500, "language_preference": 10}
	]}`)
	formats, _ := raw["formats"].([]any)
	rows := qualities(formats)
	if len(rows) != 1 || rows[0].FilesizeEst == nil || *rows[0].FilesizeEst != 1500 {
		t.Fatalf("qualities = %+v, want one 1080p row of 1500", rows)
	}
}

func TestBitrateCappable(t *testing.T) {
	for requested, want := range map[string]bool{BitrateSource: true, "320": true, "128": true, "96": true, "64": false, "abc": false} {
		if got := BitrateCappable(requested); got != want {
			t.Errorf("BitrateCappable(%q) = %v, want %v", requested, got, want)
		}
	}
}

func TestCapBitrate(t *testing.T) {
	cases := []struct {
		requested string
		source    float64
		want      string
	}{
		{"source", 135, "160"},
		{"source", 160, "160"},
		// YouTube's 128 kbps AAC reports a little over 128 and still counts as 128
		{"source", 129.5, "128"},
		{"source", 168, "160"},
		{"source", 169, "192"},
		{"source", 256, "256"},
		{"source", 400, "320"},
		// YouTube's low Opus tiers (about 50 and 70 kbps)
		{"source", 48, "64"},
		{"source", 70, "96"},
		{"96", 50, "64"},
		{"64", 400, "64"},
		{"320", 135, "160"},
		{"256", 129.5, "128"},
		{"128", 135, "128"},
		{"160", 135, "160"},
		{"96", 400, "96"},
		{"320", 400, "320"},
		// Unknown source: "source" takes the fallback, a number stays as asked
		{"source", 0, FallbackBitrate},
		{"source", -1, FallbackBitrate},
		{"320", 0, "320"},
		{"96", 0, "96"},
	}
	for _, c := range cases {
		if got := CapBitrate(c.requested, c.source); got != c.want {
			t.Errorf("CapBitrate(%q, %v) = %q, want %q", c.requested, c.source, got, c.want)
		}
	}
}

// A height /info reported that is not one of the usual steps reaches the sort key as is.
func TestVideoArgsAnyHeight(t *testing.T) {
	for _, quality := range []string{"1072", "800", "4320", "144"} {
		args := BuildArgs(options(map[string]string{"quality": quality}), testURL, testOut, false, 4, true, testTools)
		if got := strings.Split(valueAfter(t, args, "-S"), ",")[0]; got != "res:"+quality {
			t.Errorf("%s: sort key %q", quality, got)
		}
	}
	if !NeedsFfmpeg(options(map[string]string{"quality": "1072"})) || NeedsFfmpeg(options(map[string]string{"quality": "700"})) {
		t.Error("NeedsFfmpeg wrong for an in-between height")
	}
	if QualityCap("1072") != 1072 {
		t.Error("QualityCap wrong for an in-between height")
	}
}

func TestSummariseVerticalVideoUsesShorterSide(t *testing.T) {
	raw := decodeRaw(t, `{"id": "abcdefghijk", "formats": [
		{"vcodec": "avc1.640028", "acodec": "none", "width": 1080, "height": 1920},
		{"vcodec": "vp09.00.40.08", "acodec": "none", "width": 720, "height": 1280},
		{"vcodec": "avc1.42001E", "acodec": "mp4a.40.2", "width": 360, "height": 640},
		{"vcodec": "avc1.4d401e", "acodec": "none", "height": 480}
	]}`)
	var heights []int
	for _, q := range SummariseInfo(raw, KindVideo).Qualities {
		heights = append(heights, q.Height)
	}
	if !reflect.DeepEqual(heights, []int{1080, 720, 480, 360}) {
		t.Fatalf("heights %v", heights)
	}
}

func TestSummarisePlaylist(t *testing.T) {
	raw := decodeRaw(t, `{"id": "PL1", "title": "List", "channel": "Chan", "duration": 99,
		"entries": [{"id": "jNQXAC9IVRw", "title": "A"}, {"id": "dQw4w9WgXcQ", "title": "B"}, null, {"title": "no id"}]}`)
	summary := SummariseInfo(raw, KindPlaylist)
	if summary.Uploader != "Chan" || summary.EntryCount == nil || *summary.EntryCount != 2 || summary.Duration != nil {
		t.Errorf("summary %+v", summary)
	}
	want := []InfoEntry{{ID: "jNQXAC9IVRw", Title: "A"}, {ID: "dQw4w9WgXcQ", Title: "B"}}
	if !reflect.DeepEqual(summary.Entries, want) {
		t.Errorf("entries %+v", summary.Entries)
	}
	data, _ := json.Marshal(summary)
	if !strings.Contains(string(data), `"qualities":[]`) {
		t.Errorf("json %s", data)
	}
}

func TestFetchRawInfoSuccessAndFlags(t *testing.T) {
	var calls [][]string
	runner := func(_ context.Context, argv []string) (string, string, int, error) {
		calls = append(calls, argv)
		return `{"id": "x"}`, "", 0, nil
	}
	tools := Tools{YtDlp: "yt-dlp.exe", FfmpegDir: `C:\ff`}
	raw, err := FetchRawInfo(context.Background(), tools, testURL, true, "", true, runner)
	if err != nil || !reflect.DeepEqual(raw, map[string]any{"id": "x"}) {
		t.Fatalf("raw %v, %v", raw, err)
	}
	first := calls[0]
	if first[0] != "yt-dlp.exe" || !slices.Contains(first, "--flat-playlist") || !slices.Contains(first, "-J") || !slices.Contains(first, "--cookies-from-browser") {
		t.Errorf("argv %v", first)
	}
	if slices.Contains(first, "--playlist-items") {
		t.Errorf("full listing limited: %v", first)
	}
	if valueAfter(t, first, "--ffmpeg-location") != `C:\ff` || !reflect.DeepEqual(first[len(first)-2:], []string{"--", testURL}) {
		t.Errorf("argv %v", first)
	}
	if _, err := FetchRawInfo(context.Background(), testTools, testURL, false, "1-4", false, runner); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(calls[1], "--no-playlist") || slices.Contains(calls[1], "--ffmpeg-location") || slices.Contains(calls[1], "--playlist-items") {
		t.Errorf("argv %v", calls[1])
	}
	if _, err := FetchRawInfo(context.Background(), testTools, testURL, true, "1-10,15", false, runner); err != nil {
		t.Fatal(err)
	}
	if valueAfter(t, calls[2], "--playlist-items") != "1-10,15" || !reflect.DeepEqual(calls[2][len(calls[2])-2:], []string{"--", testURL}) {
		t.Errorf("argv %v", calls[2])
	}
}

func TestFetchRawInfoErrors(t *testing.T) {
	failing := func(context.Context, []string) (string, string, int, error) {
		return "", "WARNING: x\nERROR: [youtube] abc: Private video", 1, nil
	}
	_, err := FetchRawInfo(context.Background(), testTools, testURL, false, "", false, failing)
	var ytErr *YtDlpError
	var timeout *YtDlpTimeout
	if !errors.As(err, &ytErr) || ytErr.Message != "Private video" || ytErr.Detail != "WARNING: x\nERROR: [youtube] abc: Private video" || errors.As(err, &timeout) {
		t.Errorf("failing: %#v", err)
	}

	silent := func(context.Context, []string) (string, string, int, error) { return "", "", 2, nil }
	if _, err := FetchRawInfo(context.Background(), testTools, testURL, false, "", false, silent); err == nil || err.Error() != "yt-dlp failed" {
		t.Errorf("silent: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	slow := func(ctx context.Context, _ []string) (string, string, int, error) {
		<-ctx.Done()
		return "", "", -1, ctx.Err()
	}
	_, err = FetchRawInfo(ctx, testTools, testURL, false, "", false, slow)
	if !errors.As(err, &timeout) || timeout.Message != "YouTube took too long to answer" || !errors.As(err, &ytErr) {
		t.Errorf("slow: %#v", err)
	}

	missing := func(context.Context, []string) (string, string, int, error) {
		return "", "", -1, errors.New("exec: not found")
	}
	if _, err := FetchRawInfo(context.Background(), testTools, testURL, false, "", false, missing); !errors.As(err, &ytErr) || ytErr.Message != "Could not run yt-dlp" || ytErr.Detail != "exec: not found" {
		t.Errorf("missing: %#v", err)
	}

	for _, out := range []string{"not json", "[1]", "null", `{"id": 1} trailing`} {
		garbage := func(context.Context, []string) (string, string, int, error) { return out, "", 0, nil }
		if _, err := FetchRawInfo(context.Background(), testTools, testURL, false, "", false, garbage); err == nil || err.Error() != "yt-dlp returned unreadable data" {
			t.Errorf("garbage %q: %v", out, err)
		}
	}
}

// TestHelperProcess is the child DefaultRunner starts in TestDefaultRunner; it does nothing in
// a normal test run.
func TestHelperProcess(t *testing.T) {
	switch os.Getenv("CORE_HELPER_MODE") {
	case "":
		return
	case "exit3":
		fmt.Fprint(os.Stdout, "out "+os.Getenv("PYTHONUTF8"))
		fmt.Fprint(os.Stderr, "ERROR: boom")
		os.Exit(3)
	case "hang":
		time.Sleep(time.Minute)
	}
}

func TestDefaultRunner(t *testing.T) {
	argv := []string{os.Args[0], "-test.run=^TestHelperProcess$"}
	t.Setenv("CORE_HELPER_MODE", "exit3")
	stdout, stderr, code, err := DefaultRunner(context.Background(), argv)
	if err != nil || code != 3 || stdout != "out 1" || stderr != "ERROR: boom" {
		t.Errorf("exit3: %q %q %d %v", stdout, stderr, code, err)
	}

	t.Setenv("CORE_HELPER_MODE", "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, _, err := DefaultRunner(ctx, argv); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("hang: %v", err)
	}

	if _, _, _, err := DefaultRunner(context.Background(), []string{filepath.Join(t.TempDir(), "missing-yt-dlp")}); err == nil {
		t.Error("missing binary: no error")
	}
}

func TestBuildArgsEscapesPercentInFolder(t *testing.T) {
	out := filepath.Join(t.TempDir(), "100% Hits")
	args := BuildArgs(DefaultJobOptions(), testURL, out, false, 4, true, testTools)
	escaped := filepath.Join(filepath.Dir(out), "100%% Hits")
	paths := pathsOf(args)
	if paths["home"] != escaped || paths["temp"] != filepath.Join(escaped, PartsDirName) {
		t.Fatalf("-P %v, want home %q", paths, escaped)
	}
	if want := titleField(out, "") + " [%(id)s].%(ext)s"; valueAfter(t, args, "-o") != want {
		t.Fatalf("-o %q, want %q", valueAfter(t, args, "-o"), want)
	}
}

func TestTitleFieldFitsPath(t *testing.T) {
	// The deepest intermediate: the parts folder, the cut title, " [id]" with the longest id
	// reserved for and the longest suffix
	id := strings.Repeat("i", 40)
	deepest := func(outDir, label string, titleBytes int) (path, name int) {
		file := strings.Repeat("a", titleBytes) + label + " [" + id + "].1a2b3c4d.source.f399-12.webm.part-Frag1234"
		return utf16Len(filepath.Join(PartsDir(outDir), file)), utf16Len(file)
	}
	limitOf := func(field string) int {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(field, "%(title)."), "B"))
		if err != nil {
			t.Fatalf("field %q", field)
		}
		return n
	}
	downloads := `C:\Users\someone\Downloads`
	group := filepath.Join(downloads, strings.Repeat("g", 70))
	for _, c := range []struct{ outDir, label string }{
		{downloads, ""},
		{group, ""},
		{group, " (1h02m05s-1h04m10s)"},
	} {
		limit := limitOf(titleField(c.outDir, c.label))
		path, name := deepest(c.outDir, c.label, limit)
		if path > maxPath || name > 255 {
			t.Errorf("outDir %d chars, label %q: limit %d gives a %d-unit path, %d-unit name", len(c.outDir), c.label, limit, path, name)
		}
	}
	if got := limitOf(titleField("out", "")); got != maxTitleBytes {
		t.Errorf("short folder limit %d, want %d", got, maxTitleBytes)
	}
	if got := limitOf(titleField(strings.Repeat("d", 300), "")); got != minTitleBytes {
		t.Errorf("overlong folder limit %d, want %d", got, minTitleBytes)
	}
	// A folder outside the BMP counts two units per character
	if utf16Len("\U0001F600") != 2 {
		t.Error("utf16Len miscounts a surrogate pair")
	}
}

// pathsOf collects the -P TYPE:PATH flags of args by type.
func pathsOf(args []string) map[string]string {
	paths := map[string]string{}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-P" {
			kind, path, _ := strings.Cut(args[i+1], ":")
			paths[kind] = path
		}
	}
	return paths
}

func TestChildEnvForcesUTF8(t *testing.T) {
	t.Setenv("PYTHONUTF8", "0")
	env := ChildEnv()
	count := 0
	for _, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), "PYTHONUTF8=") {
			count++
			if entry != "PYTHONUTF8=1" {
				t.Errorf("entry %q", entry)
			}
		}
	}
	if count != 1 || !slices.Contains(env, "PYTHONIOENCODING=utf-8") || !slices.Contains(env, "PYTHONUNBUFFERED=1") {
		t.Errorf("env overrides wrong (count %d)", count)
	}
}

func TestSizedDownloadArgs(t *testing.T) {
	tools := Tools{YtDlp: "yt-dlp"}
	fit := BuildFitArgs(JobOptions{Kind: "video", MaxSizeMB: 10}, "https://www.youtube.com/watch?v=jNQXAC9IVRw", "out", false, 4, tools, "1a2b3c4d", "133+140")
	source := BuildSourceArgs(DefaultJobOptions(), "https://www.youtube.com/watch?v=jNQXAC9IVRw", "out", false, 4, tools, "1a2b3c4d", 480)
	for _, args := range [][]string{fit, source} {
		out := args[slices.Index(args, "-o")+1]
		if out != titleField("out", "")+" [%(id)s].1a2b3c4d.source.%(ext)s" || pathsOf(args)["home"] != "out" {
			t.Errorf("output template %q", out)
		}
		if !slices.Contains(args, "after_move:YTDLP_CODECS %(vcodec)s %(acodec)s %(abr)s %(audio_channels)s") {
			t.Errorf("no codecs print in %v", args)
		}
	}
	if fit[slices.Index(fit, "-f")+1] != "133+140" || source[slices.Index(source, "-S")+1] != "res:480,vcodec:h264,acodec:aac" {
		t.Errorf("format args %v / %v", fit, source)
	}
}

func TestLoadInfoArgs(t *testing.T) {
	opts := DefaultJobOptions()
	opts.ClipStart, opts.ClipEnd = 5, 10
	tools := Tools{YtDlp: "yt-dlp", FfmpegDir: `C:\ffmpeg`}
	const path = `C:\Temp\vidgrab-info-1.json`
	for name, args := range map[string][]string{
		"download": BuildArgs(opts, testURL, "out", true, 4, true, tools, "251-0", "251-1"),
		"fit":      BuildFitArgs(JobOptions{Kind: "video", MaxSizeMB: 10}, testURL, "out", true, 4, tools, "1a2b3c4d", "133+140"),
		"source":   BuildSourceArgs(opts, testURL, "out", true, 4, tools, "1a2b3c4d", 480),
	} {
		loaded := LoadInfoArgs(args, path)
		// Every flag stays as it was; only the "--" URL ending becomes the info file
		want := append(slices.Clone(args[:len(args)-2]), "--load-info-json", path)
		if !slices.Equal(loaded, want) || slices.Contains(loaded, testURL) || slices.Contains(loaded, "--") {
			t.Errorf("%s: %v", name, loaded)
		}
		if !slices.Equal(args[len(args)-2:], []string{"--", testURL}) {
			t.Errorf("%s: the URL command changed to %v", name, args)
		}
	}
	odd := []string{"yt-dlp", "-J"}
	if got := LoadInfoArgs(odd, path); !slices.Equal(got, odd) {
		t.Errorf("a command without the URL ending became %v", got)
	}
}

func TestLoadableInfo(t *testing.T) {
	formats := []any{map[string]any{"format_id": "18"}}
	for _, tc := range []struct {
		name string
		raw  map[string]any
		want bool
	}{
		{"video", map[string]any{"_type": "video", "live_status": "not_live", "formats": formats}, true},
		{"ended stream", map[string]any{"live_status": "was_live", "formats": formats}, true},
		{"no type", map[string]any{"formats": formats}, true},
		{"nil", nil, false},
		{"no formats", map[string]any{"_type": "video"}, false},
		{"playlist", map[string]any{"_type": "playlist", "formats": formats}, false},
		{"live", map[string]any{"live_status": "is_live", "formats": formats}, false},
		{"is_live flag", map[string]any{"is_live": true, "formats": formats}, false},
		{"upcoming", map[string]any{"live_status": "is_upcoming", "formats": formats}, false},
		{"just ended", map[string]any{"live_status": "post_live", "formats": formats}, false},
	} {
		if got := LoadableInfo(tc.raw); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestParserCodecs(t *testing.T) {
	parser := NewOutputParser(2)
	if u := parser.Feed("YTDLP_CODECS avc1.4d401f mp4a.40.2"); u != nil {
		t.Errorf("codecs line gave an update %+v", u)
	}
	if parser.VCodec != "avc1.4d401f" || parser.ACodec != "mp4a.40.2" || parser.ABR != 0 || parser.AudioChannels != 0 {
		t.Fatalf("codecs %q %q %v %d", parser.VCodec, parser.ACodec, parser.ABR, parser.AudioChannels)
	}
	parser.Feed("YTDLP_CODECS avc1.4d401f mp4a.40.5 48.01 1")
	if parser.ACodec != "mp4a.40.5" || parser.ABR != 48.01 || parser.AudioChannels != 1 {
		t.Fatalf("audio %q %v %d", parser.ACodec, parser.ABR, parser.AudioChannels)
	}
	parser.Feed("YTDLP_CODECS vp9 opus NA NA")
	if parser.ACodec != "opus" || parser.ABR != 0 || parser.AudioChannels != 0 {
		t.Fatalf("unknown audio %q %v %d", parser.ACodec, parser.ABR, parser.AudioChannels)
	}
}

func TestClipArgs(t *testing.T) {
	opts := DefaultJobOptions()
	opts.ClipStart, opts.ClipEnd = 90, 270
	args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools)
	if !slices.Contains(args, "*90-270") || !slices.Contains(args, "--force-keyframes-at-cuts") {
		t.Fatalf("clip flags missing: %v", args)
	}
	want := titleField(testOut, " (1m30s-4m30s)") + " (1m30s-4m30s) [%(id)s].%(ext)s"
	if !slices.Contains(args, want) {
		t.Fatalf("template %s missing: %v", want, args)
	}
	opts.ClipEnd = 0
	if args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools); !slices.Contains(args, "*90-inf") {
		t.Fatalf("open end missing: %v", args)
	}
	source := BuildSourceArgs(opts, testURL, testOut, false, 4, testTools, "1a2b3c4d", 480)
	if !slices.Contains(source, "*90-inf") || !slices.Contains(source, titleField(testOut, " (1m30s-end)")+" (1m30s-end) [%(id)s].1a2b3c4d.source.%(ext)s") {
		t.Fatalf("sized clip args: %v", source)
	}
	if args := BuildArgs(DefaultJobOptions(), testURL, testOut, false, 4, true, testTools); slices.Contains(args, "--download-sections") {
		t.Fatalf("whole video should not be cut: %v", args)
	}
	if got := ExpectedStreams(opts, true); got != 1 {
		t.Fatalf("ExpectedStreams for a clip = %d, want 1", got)
	}
}

func TestParserClipProgress(t *testing.T) {
	p := NewOutputParser(1)
	p.ClipSeconds = 20
	u := p.Feed("frame=  159 fps=144 q=28.0 size=     768kB time=00:00:05.00 bitrate= 525.2kbits/s speed=6.62x")
	if u == nil || u.Percent == nil || *u.Percent != 25 {
		t.Fatalf("update = %+v", u)
	}
	if u := p.Feed("size=     256kB time=00:00:15.00 bitrate= 140kbits/s speed=9x"); u == nil || *u.Percent != 75 {
		t.Fatalf("audio update = %+v", u)
	}
	if p.Detail() != "" {
		t.Fatalf("status lines should stay out of the detail: %q", p.Detail())
	}
	unknown := NewOutputParser(1)
	if u := unknown.Feed("frame=  1 fps=0 time=00:00:01.00 bitrate=N/A"); u != nil {
		t.Fatalf("no clip length should give no update: %+v", u)
	}
}

func TestParserEmbeds(t *testing.T) {
	p := NewOutputParser(1)
	u := p.Feed(SubsPrefix + `[{"name": "English", "ext": "vtt"}, {"name": "German", "ext": "vtt"}, {"ext": "srt"}]`)
	if u == nil || !slices.Equal(u.Subtitles, []string{"English", "German", "Unnamed"}) {
		t.Fatalf("subtitles update = %+v", u)
	}
	// A video with none prints NA, which still says what was embedded: nothing
	if u := p.Feed(SubsPrefix + "NA"); u == nil || u.Subtitles == nil || len(u.Subtitles) != 0 {
		t.Fatalf("no subtitles update = %+v", u)
	}
	if u := p.Feed(ChaptersPrefix + `["Intro", "The cool thing", "End"]`); u == nil || u.Chapters == nil || *u.Chapters != 3 {
		t.Fatalf("chapters update = %+v", u)
	}
	if u := p.Feed(ChaptersPrefix + "NA"); u == nil || u.Chapters == nil || *u.Chapters != 0 {
		t.Fatalf("no chapters update = %+v", u)
	}
	if u := p.Feed(TitlePrefix + "A title"); u.Subtitles != nil || u.Chapters != nil {
		t.Fatalf("other lines should leave the embeds unset: %+v", u)
	}
}

func TestExtrasOf(t *testing.T) {
	raw := loadInfo(t, "dubs-recorded.json")
	raw["subtitles"] = map[string]any{
		"en":        []any{map[string]any{"ext": "vtt", "name": "English"}},
		"de":        []any{map[string]any{"ext": "vtt", "name": "German"}},
		"tlh":       []any{map[string]any{"ext": "vtt"}},
		"live_chat": []any{map[string]any{"ext": "json"}},
	}
	raw["chapters"] = []any{map[string]any{"title": "Intro"}, map[string]any{"title": "End"}}
	extras := ExtrasOf(raw)
	if !slices.Equal(extras.Subtitles, []string{"English", "German", "tlh"}) || extras.Chapters != 2 {
		t.Fatalf("extras = %+v", extras)
	}
	if !slices.Equal(extras.Dubs, TrackLanguages(raw, DubbedAudio(raw, "mp4"))) || len(extras.Dubs) != 6 || extras.Dubs[0] != "es" {
		t.Fatalf("dubs = %v", extras.Dubs)
	}
	// Nothing to add still gives empty lists, so the panel can tell "none" from "not known"
	empty := ExtrasOf(map[string]any{})
	if empty.Subtitles == nil || empty.Dubs == nil || len(empty.Subtitles)+len(empty.Dubs)+empty.Chapters != 0 {
		t.Fatalf("empty extras = %+v", empty)
	}
	if info := SummariseInfo(raw, KindVideo); info.Extras == nil {
		t.Fatal("a video's /info should carry its extras")
	}
	if info := SummariseInfo(map[string]any{"entries": []any{}}, KindPlaylist); info.Extras != nil {
		t.Fatal("a playlist's /info has no extras")
	}
}

func TestMetadataArgs(t *testing.T) {
	// The flags after the summary, any blanked fields and the prints (checked below), less the
	// ffmpeg arguments and thumbnail conversion (TestMP3Tags)
	flags := func(args []string) []string {
		var out []string
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--parse-metadata", "--print", "--postprocessor-args", "--convert-thumbnails":
				i++
				continue
			}
			out = append(out, args[i])
		}
		return out
	}
	all := func(change func(*JobOptions)) JobOptions {
		opts := DefaultJobOptions()
		opts.EmbedTags, opts.EmbedThumbnail, opts.EmbedChapters, opts.EmbedSubs = true, true, true, true
		change(&opts)
		return opts
	}
	subs := []string{"--sub-langs", SubtitleLangs, "--sleep-subtitles", "1", "--embed-subs"}
	cases := []struct {
		name string
		opts JobOptions
		want []string
	}{
		{"none", DefaultJobOptions(), []string{"--embed-metadata", "--no-embed-chapters"}},
		{"all", all(func(*JobOptions) {}), append([]string{"--embed-metadata", "--embed-thumbnail"}, subs...)},
		// --embed-metadata embeds chapters unless told not to
		{"chapters only", func() JobOptions { o := DefaultJobOptions(); o.EmbedChapters = true; return o }(), []string{"--embed-metadata"}},
		// Audio has nowhere to show subtitles
		{"audio", all(func(o *JobOptions) { o.Kind = "audio" }), []string{"--embed-metadata", "--embed-thumbnail"}},
		// A clip's chapters and subtitles would be timed from the whole video's start
		{"clip", all(func(o *JobOptions) { o.ClipStart = 30 }), []string{"--embed-metadata", "--no-embed-chapters", "--embed-thumbnail"}},
		// The size-limited re-encode keeps one video and one audio stream
		{"sized", all(func(o *JobOptions) { o.MaxSizeMB = 10 }), []string{"--embed-metadata"}},
		// An MKV gets no stream summary, but --embed-metadata still writes the source URL
		{"mkv none", mkv(DefaultJobOptions()), []string{"--embed-metadata", "--no-embed-chapters"}},
		{"mkv chapters only", func() JobOptions { o := mkv(DefaultJobOptions()); o.EmbedChapters = true; return o }(), []string{"--embed-metadata"}},
		{"mkv all", all(func(o *JobOptions) { o.Container = "mkv" }), append([]string{"--embed-metadata", "--embed-thumbnail"}, subs...)},
		{"mkv tags no chapters", func() JobOptions { o := mkv(DefaultJobOptions()); o.EmbedTags = true; return o }(), []string{"--embed-metadata", "--no-embed-chapters"}},
	}
	for _, c := range cases {
		args := MetadataArgs(c.opts)
		if got := flags(args); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		// The chapter and subtitle prints go with the flags that embed them
		printed := func(prefix string) bool {
			return slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "before_dl:"+prefix) })
		}
		embedsChapters := slices.Contains(args, "--embed-chapters") ||
			slices.Contains(args, "--embed-metadata") && !slices.Contains(args, "--no-embed-chapters")
		if printed(ChaptersPrefix) != embedsChapters {
			t.Errorf("%s: chapters print %v, want %v", c.name, printed(ChaptersPrefix), embedsChapters)
		}
		if printed(SubsPrefix) != slices.Contains(args, "--embed-subs") {
			t.Errorf("%s: subtitles print %v", c.name, printed(SubsPrefix))
		}
		summary := slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "meta_comment>.+") })
		if want := !strings.HasPrefix(c.name, "mkv"); summary != want {
			t.Errorf("%s: stream summary %v, want %v", c.name, summary, want)
		}
	}
	// A size-limited video is MP4 whatever Container says, so it keeps the summary
	sized := mkv(DefaultJobOptions())
	sized.MaxSizeMB = 10
	if !slices.ContainsFunc(MetadataArgs(sized), func(a string) bool { return strings.Contains(a, "meta_comment") }) {
		t.Error("sized MKV lost its stream summary")
	}
}

// mkv returns opts saving to MKV.
func mkv(opts JobOptions) JobOptions {
	opts.Container = "mkv"
	return opts
}

// ppas returns the --postprocessor-args values in args.
func ppas(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "--postprocessor-args" && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

func TestMP3Tags(t *testing.T) {
	const (
		thumbV24 = "EmbedThumbnail+ffmpeg_o:-id3v2_version 4"
		crop     = `ThumbnailsConvertor+ffmpeg_o:-vf "crop='min(iw,ih)':'min(iw,ih)'"`
		split    = "%(artist,creator|)s/%(title)s:^/(?P<meta_artist>.+?) - (?P<meta_title>.+)$"
		genre    = "%(genre|)s:(?P<meta_genre>.*)"
		synopsis = ":(?P<meta_synopsis>)"
	)
	audio := func(format string) JobOptions {
		opts := options(map[string]string{"kind": "audio", "audio_format": format, "audio_bitrate": "320"})
		opts.EmbedTags, opts.EmbedThumbnail = true, true
		return opts
	}
	video := DefaultJobOptions()
	video.EmbedTags, video.EmbedThumbnail = true, true

	mp3 := MetadataArgs(audio("mp3"))
	if got := ppas(mp3); !slices.Equal(got, []string{crop, thumbV24}) {
		t.Errorf("MP3 postprocessor args %q", got)
	}
	if i := slices.Index(mp3, "--convert-thumbnails"); i < 0 || mp3[i+1] != "webp>jpg/png>jpg/jpg>png" {
		t.Error("MP3 cover not converted to JPEG")
	}
	if got := parsed(mp3); !slices.Contains(got, split) || !slices.Contains(got, genre) || !slices.Contains(got, synopsis) {
		t.Errorf("MP3 parse-metadata %v", got)
	}
	// yt-dlp splits a --parse-metadata argument on its first ":", which must end the FROM
	for _, arg := range parsed(tagArgs(audio("mp3"))) {
		if from, _, _ := strings.Cut(arg, ":"); strings.Contains(from, ")s") != strings.HasPrefix(from, "%(") {
			t.Errorf("FROM of %q is cut short", arg)
		}
	}

	// The ID3 option is an mp3-muxer one; M4A still gets the square cover
	if got := ppas(MetadataArgs(audio("m4a"))); !slices.Equal(got, []string{crop}) {
		t.Errorf("M4A postprocessor args %q", got)
	}

	// A video keeps its 16:9 thumbnail, its description twice and its whole title
	v := MetadataArgs(video)
	if len(ppas(v)) > 0 || slices.Contains(v, "--convert-thumbnails") {
		t.Errorf("video got audio-only args %q", v)
	}
	if got := parsed(v); slices.Contains(got, split) || slices.Contains(got, synopsis) || !slices.Contains(got, genre) {
		t.Errorf("video parse-metadata %v", got)
	}

	// Without a thumbnail there is nothing to convert or embed, and ffmpeg writes ID3v2.4 itself
	bare := audio("mp3")
	bare.EmbedThumbnail = false
	if got := ppas(MetadataArgs(bare)); len(got) > 0 {
		t.Errorf("MP3 without cover postprocessor args %q", got)
	}
}

func TestSourceURLAlwaysKept(t *testing.T) {
	for _, opts := range []JobOptions{DefaultJobOptions(), mkv(DefaultJobOptions()),
		options(map[string]string{"kind": "audio", "audio_format": "mp3"})} {
		args := MetadataArgs(opts)
		if !slices.Contains(args, "--embed-metadata") {
			t.Errorf("%s %s: no --embed-metadata to write purl", opts.Kind, opts.Container)
		}
		if got := parsed(args); slices.Contains(got, ":(?P<meta_purl>)") || !slices.Contains(got, ":(?P<meta_title>)") {
			t.Errorf("%s %s: parse-metadata %v", opts.Kind, opts.Container, got)
		}
	}
}

func TestParserReadsFormat(t *testing.T) {
	p := NewOutputParser(2)
	update := p.Feed(FormatPrefix + `{"format_id": "401+251", "ext": "mkv", "vcodec": "av01.0.12M.10", "acodec": "opus", ` +
		`"width": 3840, "height": 2160, "fps": 60, "dynamic_range": "HDR10", "vbr": 17000.5, "abr": 130, "asr": 48000, ` +
		`"audio_channels": 2, "tbr": 17130.5, "filesize_approx": 1234567, "format_note": null}`)
	if update == nil || update.Format == nil {
		t.Fatal("no format update")
	}
	want := StreamFormat{FormatID: "401+251", Ext: "mkv", VCodec: "av01.0.12M.10", ACodec: "opus", Width: 3840, Height: 2160,
		FPS: 60, DynamicRange: "HDR10", VBR: 17000.5, ABR: 130, TBR: 17130.5, ASR: 48000, AudioChannels: 2,
		Filesize: 1234567, SizeApprox: true}
	if *update.Format != want {
		t.Errorf("format %+v", *update.Format)
	}
	// An exact size wins over the estimate
	if f := p.Feed(FormatPrefix + `{"format_id": "18", "filesize": 10, "filesize_approx": 12}`).Format; f.Filesize != 10 || f.SizeApprox {
		t.Errorf("size %+v", *f)
	}
	if p.Feed(FormatPrefix+"not json") != nil {
		t.Error("bad payload gave an update")
	}
}

func TestNumberPrefix(t *testing.T) {
	cases := []struct {
		pos, size int
		want      string
	}{
		{1, 5, "01 - "},
		{7, 99, "07 - "},
		{7, 100, "007 - "},
		{12, 1500, "0012 - "},
		// A position past the size it was given still gets all its digits
		{120, 50, "120 - "},
	}
	for _, c := range cases {
		if got := NumberPrefix(c.pos, c.size); got != c.want {
			t.Errorf("NumberPrefix(%d, %d) = %q, want %q", c.pos, c.size, got, c.want)
		}
	}
}

func TestNumberPrefixInTemplatesCountsAgainstTitle(t *testing.T) {
	opts := DefaultJobOptions()
	opts.Prefix = "007 - "
	args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools)
	want := "007 - " + titleField(testOut, "007 - ") + " [%(id)s].%(ext)s"
	if got := valueAfter(t, args, "-o"); got != want {
		t.Fatalf("-o %q, want %q", got, want)
	}
	if titleLimit(testOut, "007 - ") != titleLimit(testOut, "")-len("007 - ") && titleLimit(testOut, "") != maxTitleBytes {
		t.Fatal("the prefix does not count against the title")
	}
	long := filepath.Join(testOut, strings.Repeat("g", 90))
	if titleLimit(long, "007 - ") != titleLimit(long, "")-len("007 - ") {
		t.Fatalf("limit with prefix %d, without %d", titleLimit(long, "007 - "), titleLimit(long, ""))
	}
	// Size-limited downloads carry it too, a fit included (which drops only the clip)
	sized := opts
	sized.MaxSizeMB = 20
	sized.ClipStart = 30
	fit := BuildFitArgs(sized, testURL, testOut, false, 4, testTools, "1a2b3c4d", "18")
	if got := valueAfter(t, fit, "-o"); !strings.HasPrefix(got, "007 - %(title).") || strings.Contains(got, "0m30s") {
		t.Fatalf("fit -o %q", got)
	}
	source := BuildSourceArgs(sized, testURL, testOut, false, 4, testTools, "1a2b3c4d", 720)
	if got := valueAfter(t, source, "-o"); !strings.HasPrefix(got, "007 - %(title).") || !strings.Contains(got, "(0m30s-end) [") {
		t.Fatalf("source -o %q", got)
	}
}

func TestSanitiseTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Plain title", "Plain title"},
		{"What? Yes: no", "What\uff1f Yes\uff1a no"},
		{`AC/DC \ "Live" <1> | *`, "AC\u29f8DC \u29f9 \uff02Live\uff02 \uff1c1\uff1e \uff5c \uff0a"},
		{"Live at 10:30 and 1:02:03", "Live at 10_30 and 1_02_03"},
		{"Line one\nLine two", "Line one Line two"},
		{"Many\n\n\nbreaks", "Many breaks"},
		{"\n - Edge -\n", "Edge"},
		{"Tab\there\x7f", "Tabhere"},
		{"\x01\x02", "_"},
		{"", ""},
	}
	for _, c := range cases {
		if got := SanitiseTitle(c.in); got != c.want {
			t.Errorf("SanitiseTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPredictFinalPath(t *testing.T) {
	video := DefaultJobOptions()
	mkv := video
	mkv.Container = "mkv"
	audio := DefaultJobOptions()
	audio.Kind, audio.AudioFormat = "audio", "m4a"
	sized := video
	sized.MaxSizeMB = 20
	clip := video
	clip.ClipStart, clip.ClipEnd = 90, 245
	numbered := video
	numbered.Prefix = "03 - "
	cases := []struct {
		name   string
		opts   JobOptions
		title  string
		ffmpeg bool
		want   string
	}{
		{"video", video, "Clip", true, "Clip.mp4"},
		{"mkv", mkv, "Clip", true, "Clip.mkv"},
		{"no ffmpeg", mkv, "Clip", false, "Clip.mp4"},
		{"audio", audio, "Song", true, "Song.m4a"},
		{"sized", sized, "Clip", true, "Clip (20 MB).mp4"},
		{"clip", clip, "Clip", true, "Clip (1m30s-4m05s).mp4"},
		{"prefix", numbered, "Clip", true, "03 - Clip.mp4"},
		{"sanitised", video, "Why? 10:30", true, "Why\uff1f 10_30.mp4"},
		{"trailing dots", video, "Wait...", true, "Wait.mp4"},
	}
	for _, c := range cases {
		if got := PredictFinalPath(c.opts, testOut, c.title, c.ffmpeg); got != filepath.Join(testOut, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, filepath.Join(testOut, c.want))
		}
	}
	// A long title is cut where the template cuts it, never inside a character
	long := strings.Repeat("é", 100)
	got := filepath.Base(PredictFinalPath(numbered, testOut, long, true))
	title := strings.TrimSuffix(strings.TrimPrefix(got, "03 - "), ".mp4")
	if len(title) != titleLimit(testOut, "03 - ") || !utf8.ValidString(title) {
		t.Errorf("cut title %d bytes (limit %d), valid %v", len(title), titleLimit(testOut, "03 - "), utf8.ValidString(title))
	}
	if odd := cutUTF8("aé", 2); odd != "a" {
		t.Errorf("cutUTF8 split a character: %q", odd)
	}
}

func TestPlaylistCount(t *testing.T) {
	for _, c := range []struct {
		value any
		want  int
	}{{json.Number("250"), 250}, {float64(12), 12}, {nil, 0}, {"12", 0}, {json.Number("-1"), 0}} {
		if got := PlaylistCount(map[string]any{"playlist_count": c.value}); got != c.want {
			t.Errorf("PlaylistCount(%v) = %d, want %d", c.value, got, c.want)
		}
	}
}

func TestCommonFlagsPassJSRuntime(t *testing.T) {
	if flags := CommonFlags(false, Tools{YtDlp: "yt-dlp"}); slices.Contains(flags, "--js-runtimes") {
		t.Fatalf("flags %v; want no runtime when none is set", flags)
	}
	flags := CommonFlags(true, Tools{YtDlp: "yt-dlp", JSRuntime: `deno:C:\VidGrab\data\tools\deno.exe`})
	i := slices.Index(flags, "--js-runtimes")
	if i < 0 || i+1 >= len(flags) || flags[i+1] != `deno:C:\VidGrab\data\tools\deno.exe` {
		t.Fatalf("flags %v; want --js-runtimes with the Deno path", flags)
	}
}
