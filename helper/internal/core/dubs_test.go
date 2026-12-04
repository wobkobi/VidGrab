package core

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// loadInfo reads a trimmed yt-dlp -J fixture the way FetchRawInfo decodes it (numbers as
// json.Number). The fixtures keep only each format URL's xtags.
func loadInfo(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var info map[string]any
	if err := dec.Decode(&info); err != nil {
		t.Fatal(err)
	}
	return info
}

// Luisito Comunica: Spanish original and five recorded dubs
func TestDubbedAudioKeepsRecordedDubs(t *testing.T) {
	info := loadInfo(t, "dubs-recorded.json")
	for _, c := range []struct {
		container string
		itag      string
	}{{"mp4", "140-"}, {"mkv", "251-"}} {
		ids := DubbedAudio(info, c.container)
		if len(ids) != 6 {
			t.Fatalf("%s: %d tracks %v, want 6", c.container, len(ids), ids)
		}
		for _, id := range ids {
			if !strings.HasPrefix(id, c.itag) {
				t.Errorf("%s: %s is not the container's own codec (%s)", c.container, id, c.itag)
			}
		}
		if lang := languageOf(info, ids[0]); lang != "es" {
			t.Errorf("%s: first track is %q, want the Spanish original", c.container, lang)
		}
	}
}

// Technical Guruji: Hindi original and two AI dubs, which leaves nothing to add
func TestDubbedAudioSkipsAIDubs(t *testing.T) {
	info := loadInfo(t, "dubs-auto.json")
	if ids := DubbedAudio(info, "mp4"); ids != nil {
		t.Errorf("AI dubs kept: %v", ids)
	}
}

func TestDubbedAudioFilters(t *testing.T) {
	format := func(id, lang, acont, acodec string) map[string]any {
		return map[string]any{
			"format_id": id, "vcodec": "none", "acodec": acodec, "protocol": "https", "language": lang,
			"url": "https://x/videoplayback?xtags=" + "acont%3D" + acont + "%3Alang%3D" + lang,
		}
	}
	info := map[string]any{"formats": []any{
		format("140-0", "de", "dubbed", "mp4a.40.2"),
		format("140-1", "en", "original", "mp4a.40.2"),
		format("140-2", "fr", "dubbed-auto", "mp4a.40.2"),
		format("140-3", "en-desc", "descriptive", "mp4a.40.2"),
		format("140-4-drc", "it", "dubbed", "mp4a.40.2"),
		// The same German dub over HLS carries no xtags and must not be picked twice
		map[string]any{"format_id": "233-0", "vcodec": "none", "acodec": "mp4a.40.2", "protocol": "m3u8_native", "language": "de"},
	}}
	got := DubbedAudio(info, "mp4")
	if want := []string{"140-1", "140-0"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// Only the original, nothing to add
	info["formats"] = []any{format("140-1", "en", "original", "mp4a.40.2")}
	if got := DubbedAudio(info, "mp4"); got != nil {
		t.Errorf("single track gave %v", got)
	}
}

func TestBuildArgsWithDubs(t *testing.T) {
	opts := DefaultJobOptions()
	args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools, "140-5", "140-0")
	if !slices.Contains(args, "--audio-multistreams") {
		t.Error("no --audio-multistreams")
	}
	if i := slices.Index(args, "-f"); i < 0 || args[i+1] != "bv+140-5+140-0/bv*+ba/b" {
		t.Errorf("selector %v", args)
	}
	// Language tags need --embed-metadata even for an MKV without Tags
	opts.Container = "mkv"
	if args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools, "251-5", "251-0"); !slices.Contains(args, "--embed-metadata") {
		t.Error("MKV dubs without --embed-metadata")
	}
	// Without dubs nothing changes
	if args := BuildArgs(opts, testURL, testOut, false, 4, true, testTools); slices.Contains(args, "--audio-multistreams") {
		t.Error("--audio-multistreams without dubs")
	}
}

func TestParserSpreadsAudioTracks(t *testing.T) {
	parser := NewOutputParser(5)
	var percents []float64
	feed := func(line string) {
		if u := parser.Feed(line); u != nil && u.Percent != nil {
			percents = append(percents, *u.Percent)
		}
	}
	feed(`[download] Destination: v.f137.mp4`)
	feed(progress(map[string]any{"status": "finished", "_percent": 100.0}))
	for i := range 4 {
		feed(`[download] Destination: a.f140-` + string(rune('0'+i)) + `.m4a`)
		feed(progress(map[string]any{"status": "downloading", "_percent": 50.0}))
		feed(progress(map[string]any{"status": "finished", "_percent": 100.0}))
	}
	want := []float64{90, 91.2, 92.5, 93.8, 95, 96.2, 97.5, 98.8, 100}
	if !slices.Equal(percents, want) {
		t.Errorf("percents %v, want %v", percents, want)
	}
}

// languageOf returns the language of the format with id in info.
func languageOf(info map[string]any, id string) string {
	formats, _ := info["formats"].([]any)
	for _, raw := range formats {
		if f, _ := raw.(map[string]any); f["format_id"] == id {
			lang, _ := f["language"].(string)
			return lang
		}
	}
	return ""
}

func TestMetadataArgsWithDubs(t *testing.T) {
	opts := DefaultJobOptions()
	opts.EmbedTags = false
	// MKV without Tags: no summary, so the comment is blanked rather than left as the URL
	opts.Container = "mkv"
	args := metadataArgs(opts, true)
	if !slices.Contains(args, ":(?P<meta_comment>)") {
		t.Errorf("MKV dubs keep the comment: %v", args)
	}
	if i := slices.Index(args, "--postprocessor-args"); i < 0 || args[i+1] != "Merger+ffmpeg_o:-disposition:a 0 -disposition:a:0 default" {
		t.Errorf("no default-track args: %v", args)
	}
	// MP4: the summary takes its audio codec from the first audio stream
	opts.Container = "mp4"
	args = metadataArgs(opts, true)
	if !slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "requested_formats.1.acodec") }) {
		t.Errorf("MP4 dubs summary without the first audio codec: %v", args)
	}
	if slices.Contains(args, ":(?P<meta_comment>)") {
		t.Error("MP4 summary blanked")
	}
	// Without dubs neither change applies
	if args := metadataArgs(opts, false); slices.Contains(args, "--postprocessor-args") {
		t.Errorf("default-track args without dubs: %v", args)
	}
}

func TestParserTakesSoundForDubs(t *testing.T) {
	info := loadInfo(t, "dubs-recorded.json")
	ids := DubbedAudio(info, "mp4")
	parser := NewOutputParser(1 + len(ids))
	parser.Sound = SoundOf(info, ids[0])
	if parser.Sound == nil || !strings.HasPrefix(parser.Sound.ACodec, "mp4a") {
		t.Fatalf("SoundOf gave %+v", parser.Sound)
	}
	u := parser.Feed(FormatPrefix + `{"format_id":"137+140-0+140-1","vcodec":"avc1.640028","acodec":"none","height":1080}`)
	if u == nil || u.Format == nil || u.Format.ACodec != parser.Sound.ACodec || u.Format.ASR != parser.Sound.ASR {
		t.Errorf("format %+v, want the sound of %+v", u, parser.Sound)
	}
}

func TestTracksCodec(t *testing.T) {
	format := func(id, acodec string) map[string]any {
		return map[string]any{"format_id": id, "vcodec": "none", "acodec": acodec}
	}
	info := map[string]any{"formats": []any{format("140-0", "mp4a.40.2"), format("140-1", "mp4a.40.2"), format("251-2", "opus")}}
	if got := TracksCodec(info, []string{"140-0", "140-1"}); got != "mp4a.40.2" {
		t.Errorf("all AAC gave %q", got)
	}
	// One language with no AAC puts Opus in the MP4, which the audio fix must catch
	if got := TracksCodec(info, []string{"140-0", "251-2"}); got != "opus" {
		t.Errorf("AAC plus Opus gave %q", got)
	}
}
