package core

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

// Qualities are the add-on's usual quality steps, every one of which ValidQuality must accept.
var Qualities = []string{"best", "4320", "2160", "1440", "1080", "720", "480", "360", "240", "144"}

// The expected details pin the exact 400 "Invalid request" text the add-on shows for each body.
func TestDecodeJobRequestErrors(t *testing.T) {
	cases := []struct{ body, detail string }{
		{`{"options":null}`, "body.url: Field required; body.options: Input should be a valid dictionary or object to extract fields from"},
		{`[1]`, "body: Input should be a valid dictionary or object to extract fields from"},
		{`"str"`, "body: Input should be a valid dictionary or object to extract fields from"},
		{``, "body: Field required"},
		{`null`, "body: Field required"},
		{`{bad`, "body.1: JSON decode error"},
		{`{"url":"x"} x`, "body.12: JSON decode error"},
		{`{"url":"x","options":{"quality":1080.0,"kind":true}}`, "body.options.kind: Input should be 'video' or 'audio'; body.options.quality: Input should be 'best' or a whole number from 144 to 4320"},
		{`{"url":"x","options":[]}`, "body.options: Input should be a valid dictionary or object to extract fields from"},
		{`{"url":5,"options":{"kind":"gif","quality":"4321"},"items":3}`, "body.url: Input should be a valid string; body.options.kind: Input should be 'video' or 'audio'; body.options.quality: Input should be 'best' or a whole number from 144 to 4320; body.items: Input should be a valid string"},
		{`{"url":"x","options":{"audio_bitrate":"48"}}`, "body.options.audio_bitrate: Input should be 'source', '320', '256', '192', '160', '128', '96' or '64'"},
		{`{"options":{}}`, "body.url: Field required"},
	}
	for _, c := range cases {
		_, err := DecodeJobRequest([]byte(c.body))
		var verr *ValidationError
		if !errors.As(err, &verr) || err.Error() != c.detail {
			t.Errorf("DecodeJobRequest(%s) error = %v\nwant %s", c.body, err, c.detail)
		}
	}
}

// The add-on sends whatever heights /info reported, so any whole height in range passes, as a
// JSON number or a string; anything else gets the range message.
func TestQualityAcceptsAnyHeightInRange(t *testing.T) {
	for _, quality := range []string{`"best"`, `144`, `"144"`, `"240"`, `800`, `"1072"`, `"4320"`, `4320`} {
		req, err := DecodeJobRequest([]byte(`{"url":"x","options":{"quality":` + quality + `}}`))
		if err != nil || req.Options.Quality != strings.Trim(quality, `"`) {
			t.Errorf("quality %s: %+v, %v", quality, req.Options, err)
		}
	}
	for _, quality := range []string{`99`, `143`, `"4321"`, `"abc"`, `"0720"`, `"+720"`, `" 720"`, `720.5`, `"720.0"`, `""`, `true`, `null`} {
		_, err := DecodeJobRequest([]byte(`{"url":"x","options":{"quality":` + quality + `}}`))
		if err == nil || err.Error() != "body.options.quality: Input should be 'best' or a whole number from 144 to 4320" {
			t.Errorf("quality %s: error %v", quality, err)
		}
	}
	for _, quality := range Qualities {
		opts := DefaultJobOptions()
		opts.Quality = quality
		if err := opts.Validate(); err != nil {
			t.Errorf("Validate(%s) = %v", quality, err)
		}
	}
	bad := DefaultJobOptions()
	bad.Quality = "4321"
	if err := bad.Validate(); err == nil || err.Error() != "quality: Input should be 'best' or a whole number from 144 to 4320" {
		t.Fatalf("Validate = %v", err)
	}
}

// Older add-ons send 320, 192 or 128, so those stay valid beside the new steps and "source".
func TestAudioBitrateChoices(t *testing.T) {
	if DefaultJobOptions().AudioBitrate != BitrateSource {
		t.Fatalf("default bitrate %q", DefaultJobOptions().AudioBitrate)
	}
	for _, bitrate := range []string{`"source"`, `320`, `"256"`, `192`, `"160"`, `128`, `"96"`, `64`} {
		req, err := DecodeJobRequest([]byte(`{"url":"x","options":{"audio_bitrate":` + bitrate + `}}`))
		if err != nil || req.Options.AudioBitrate != strings.Trim(bitrate, `"`) {
			t.Errorf("bitrate %s: %+v, %v", bitrate, req.Options, err)
		}
	}
	for _, bitrate := range []string{`48`, `"224"`, `"Source"`, `""`} {
		if _, err := DecodeJobRequest([]byte(`{"url":"x","options":{"audio_bitrate":` + bitrate + `}}`)); err == nil {
			t.Errorf("bitrate %s accepted", bitrate)
		}
	}
}

func TestDecodeJobRequestLengthLimits(t *testing.T) {
	long := `{"url":"` + strings.Repeat("a", MaxURLLength+1) + `"}`
	if _, err := DecodeJobRequest([]byte(long)); err == nil || err.Error() != "body.url: String should have at most 2048 characters" {
		t.Errorf("long url error = %v", err)
	}
	items := `{"url":"x","items":"` + strings.Repeat("1", MaxItemsLength+1) + `"}`
	if _, err := DecodeJobRequest([]byte(items)); err == nil || err.Error() != "body.items: String should have at most 200 characters" {
		t.Errorf("long items error = %v", err)
	}
}

func TestDecodeJobRequestDefaultsAndCoercion(t *testing.T) {
	req, err := DecodeJobRequest([]byte(`{"url":"x","options":{"quality":1080,"audio_bitrate":320,"zzz":1},"unknown":true}`))
	if err != nil {
		t.Fatal(err)
	}
	want := DefaultJobOptions()
	want.Quality, want.AudioBitrate = "1080", "320"
	if req.URL != "x" || req.Options != want || req.Items != nil {
		t.Fatalf("got %+v", req)
	}

	req, err = DecodeJobRequest([]byte(`{"url":"x","items":null}`))
	if err != nil || req.Items != nil || req.Options != DefaultJobOptions() {
		t.Fatalf("got %+v, %v", req, err)
	}
	req, err = DecodeJobRequest([]byte(`{"url":"x","items":"1,3"}`))
	if err != nil || req.Items == nil || *req.Items != "1,3" {
		t.Fatalf("got %+v, %v", req, err)
	}
}

func TestDecodeSettingsUpdate(t *testing.T) {
	valid := []struct {
		body string
		want SettingsUpdate
	}{
		{`{"concurrency":true,"fragments":"3","cookies":"yes","auto_update":1}`, SettingsUpdate{Concurrency: ptr(1), Fragments: ptr(3), Cookies: ptr(true), AutoUpdate: ptr(true)}},
		{`{"concurrency":3.0,"fragments":" 4 ","cookies":0.0,"auto_update":"0"}`, SettingsUpdate{Concurrency: ptr(3), Fragments: ptr(4), Cookies: ptr(false), AutoUpdate: ptr(false)}},
		{`{"list_limit":"500","group_limit":1,"keep_finished":2000}`, SettingsUpdate{ListLimit: ptr(500), GroupLimit: ptr(1), KeepFinished: ptr(2000)}},
		{`{"concurrency":"3.0","cookies":0.0,"auto_update":"YES"}`, SettingsUpdate{Concurrency: ptr(3), Cookies: ptr(false), AutoUpdate: ptr(true)}},
		{`{}`, SettingsUpdate{}},
		{`{"concurrency":null,"cookies":null}`, SettingsUpdate{}},
	}
	for _, c := range valid {
		got, err := DecodeSettingsUpdate([]byte(c.body))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("DecodeSettingsUpdate(%s) = %+v, %v", c.body, got, err)
		}
	}

	invalid := []struct{ body, detail string }{
		{`{"concurrency":9,"fragments":0,"cookies":"maybe","auto_update":2}`, "body.concurrency: Input should be less than or equal to 5; body.fragments: Input should be greater than or equal to 1; body.cookies: Input should be a valid boolean, unable to interpret input; body.auto_update: Input should be a valid boolean, unable to interpret input"},
		{`{"concurrency":2.5,"fragments":"x","cookies":[]}`, "body.concurrency: Input should be a valid integer, got a number with a fractional part; body.fragments: Input should be a valid integer, unable to parse string as an integer; body.cookies: Input should be a valid boolean"},
		{`{"concurrency":1e30,"fragments":"99999999999999999999999"}`, "body.concurrency: Unable to parse input string as an integer, exceeded maximum size; body.fragments: Input should be less than or equal to 8"},
		{`{"cookies":2.5}`, "body.cookies: Input should be a valid boolean"},
		{`{"list_limit":10,"group_limit":3000,"keep_finished":"x"}`, "body.list_limit: Input should be greater than or equal to 50; body.group_limit: Input should be less than or equal to 2000; body.keep_finished: Input should be a valid integer, unable to parse string as an integer"},
		{``, "body: Field required"},
	}
	for _, c := range invalid {
		_, err := DecodeSettingsUpdate([]byte(c.body))
		if err == nil || err.Error() != c.detail {
			t.Errorf("DecodeSettingsUpdate(%s) error = %v\nwant %s", c.body, err, c.detail)
		}
	}
}

func TestDecodeSettings(t *testing.T) {
	got, err := DecodeSettings([]byte(`{"concurrency":3,"cookies":true}`))
	want := DefaultSettings()
	want.Concurrency, want.Cookies = 3, true
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, body := range []string{`{"concurrency":null}`, `{"fragments":99}`, `{"list_limit":null}`, `{"group_limit":0}`, `[]`, `garbage`} {
		got, err := DecodeSettings([]byte(body))
		if err == nil || got != DefaultSettings() {
			t.Errorf("DecodeSettings(%s) = %+v, %v; want defaults and an error", body, got, err)
		}
	}
}

func TestSettingsApplyAndJSON(t *testing.T) {
	merged := DefaultSettings().Apply(SettingsUpdate{Fragments: ptr(8), AutoUpdate: ptr(false), GroupLimit: ptr(50)})
	data, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"concurrency":2,"fragments":8,"cookies":false,"auto_update":false,"list_limit":200,"group_limit":50,"keep_finished":500}` {
		t.Fatalf("json = %s", data)
	}
	if merged.Validate() != nil {
		t.Fatal("merged settings should be valid")
	}
	bad := DefaultSettings()
	bad.Concurrency, bad.Fragments, bad.KeepFinished = 0, 9, 10
	if err := bad.Validate(); err == nil || err.Error() != "concurrency: Input should be greater than or equal to 1; fragments: Input should be less than or equal to 8; keep_finished: Input should be greater than or equal to 50" {
		t.Fatalf("Validate = %v", err)
	}
}

func TestJobOptionsJSONAndValidate(t *testing.T) {
	data, _ := json.Marshal(DefaultJobOptions())
	if string(data) != `{"kind":"video","quality":"best","codec":"any","container":"mp4","audio_format":"mp3","audio_bitrate":"source","max_size_mb":0,"clip_start":0,"clip_end":0,"embed_tags":false,"embed_thumbnail":false,"embed_chapters":false,"embed_subs":false,"embed_dubs":false,"file_exists":"keep","number_prefix":false,"download_dir":""}` {
		t.Fatalf("json = %s", data)
	}
	if DefaultJobOptions().Validate() != nil {
		t.Fatal("defaults should be valid")
	}
	bad := DefaultJobOptions()
	bad.Codec = "mpeg"
	if err := bad.Validate(); err == nil || err.Error() != "codec: Input should be 'any', 'h264', 'vp9' or 'av1'" {
		t.Fatalf("Validate = %v", err)
	}
	opts, err := DecodeJobOptions([]byte(`{"kind":"audio"}`))
	if err != nil || opts.Kind != "audio" || opts.AudioFormat != "mp3" {
		t.Fatalf("DecodeJobOptions = %+v, %v", opts, err)
	}
	bad = DefaultJobOptions()
	bad.MaxSizeMB = MaxSizeLimitMB + 1
	if err := bad.Validate(); err == nil || err.Error() != "max_size_mb: Input should be less than or equal to 4000" {
		t.Fatalf("Validate = %v", err)
	}
}

func TestDecodeMaxSize(t *testing.T) {
	cases := []struct {
		body   string
		want   int
		detail string
	}{
		{`{"url":"x"}`, 0, ""},
		{`{"url":"x","options":{"max_size_mb":10}}`, 10, ""},
		{`{"url":"x","options":{"max_size_mb":"25"}}`, 25, ""},
		{`{"url":"x","options":{"max_size_mb":null}}`, 0, ""},
		{`{"url":"x","options":{"max_size_mb":0}}`, 0, ""},
		{`{"url":"x","options":{"max_size_mb":4000}}`, 4000, ""},
		{`{"url":"x","options":{"max_size_mb":4001}}`, 0, "body.options.max_size_mb: Input should be less than or equal to 4000"},
		{`{"url":"x","options":{"max_size_mb":-1}}`, 0, "body.options.max_size_mb: Input should be greater than or equal to 0"},
		{`{"url":"x","options":{"max_size_mb":9.5}}`, 0, "body.options.max_size_mb: Input should be a valid integer, got a number with a fractional part"},
		{`{"url":"x","options":{"max_size_mb":"ten"}}`, 0, "body.options.max_size_mb: Input should be a valid integer, unable to parse string as an integer"},
	}
	for _, c := range cases {
		req, err := DecodeJobRequest([]byte(c.body))
		if c.detail != "" {
			if err == nil || err.Error() != c.detail {
				t.Errorf("%s: error %v, want %s", c.body, err, c.detail)
			}
			continue
		}
		if err != nil || req.Options.MaxSizeMB != c.want {
			t.Errorf("%s: got %d, %v", c.body, req.Options.MaxSizeMB, err)
		}
	}
}

func TestNeedsFfmpeg(t *testing.T) {
	cases := []struct {
		opts JobOptions
		want bool
	}{
		{JobOptions{Kind: "audio", AudioFormat: "mp3"}, true},
		{JobOptions{Kind: "audio", AudioFormat: "m4a"}, false},
		{JobOptions{Kind: "video", Quality: "best"}, true},
		{JobOptions{Kind: "video", Quality: "1080"}, true},
		{JobOptions{Kind: "video", Quality: "720"}, false},
		{JobOptions{Kind: "video", Quality: "360"}, false},
		{JobOptions{Kind: "video", Quality: "360", MaxSizeMB: 10}, true},
		{JobOptions{Kind: "audio", AudioFormat: "m4a", MaxSizeMB: 10}, false},
	}
	for _, c := range cases {
		if got := NeedsFfmpeg(c.opts); got != c.want {
			t.Errorf("NeedsFfmpeg(%+v) = %v, want %v", c.opts, got, c.want)
		}
	}
}

func TestDecodeClip(t *testing.T) {
	cases := []struct {
		body       string
		start, end int
		detail     string
	}{
		{`{"url":"x"}`, 0, 0, ""},
		{`{"url":"x","options":{"clip_start":90,"clip_end":270}}`, 90, 270, ""},
		{`{"url":"x","options":{"clip_start":"30"}}`, 30, 0, ""},
		{`{"url":"x","options":{"clip_start":null,"clip_end":null}}`, 0, 0, ""},
		{`{"url":"x","options":{"clip_end":60}}`, 0, 60, ""},
		{`{"url":"x","options":{"clip_start":60,"clip_end":60}}`, 0, 0, "body.options.clip_end: Input should be greater than clip_start"},
		{`{"url":"x","options":{"clip_start":-1}}`, 0, 0, "body.options.clip_start: Input should be greater than or equal to 0"},
		{`{"url":"x","options":{"clip_end":360001}}`, 0, 0, "body.options.clip_end: Input should be less than or equal to 360000"},
		{`{"url":"x","options":{"clip_start":1.5}}`, 0, 0, "body.options.clip_start: Input should be a valid integer, got a number with a fractional part"},
	}
	for _, c := range cases {
		req, err := DecodeJobRequest([]byte(c.body))
		if c.detail != "" {
			if err == nil || err.Error() != c.detail {
				t.Errorf("%s: error %v, want %s", c.body, err, c.detail)
			}
			continue
		}
		if err != nil || req.Options.ClipStart != c.start || req.Options.ClipEnd != c.end {
			t.Errorf("%s: got %d-%d, %v", c.body, req.Options.ClipStart, req.Options.ClipEnd, err)
		}
	}
	bad := DefaultJobOptions()
	bad.ClipStart, bad.ClipEnd = 50, 40
	if err := bad.Validate(); err == nil || err.Error() != "clip_end: Input should be greater than clip_start" {
		t.Errorf("Validate = %v", err)
	}
}

func TestClipLabelAndLength(t *testing.T) {
	clip := func(start, end int) JobOptions {
		o := DefaultJobOptions()
		o.ClipStart, o.ClipEnd = start, end
		return o
	}
	labels := []struct {
		opts JobOptions
		want string
	}{
		{clip(0, 0), ""},
		{clip(5, 12), " (0m05s-0m12s)"},
		{clip(90, 0), " (1m30s-end)"},
		{clip(3725, 7200), " (1h02m05s-2h00m00s)"},
	}
	for _, c := range labels {
		if got := c.opts.ClipLabel(); got != c.want {
			t.Errorf("ClipLabel(%d-%d) = %q, want %q", c.opts.ClipStart, c.opts.ClipEnd, got, c.want)
		}
	}
	lengths := []struct {
		opts     JobOptions
		duration float64
		want     float64
		err      error
	}{
		{clip(0, 0), 600, 600, nil},
		{clip(60, 240), 600, 180, nil},
		{clip(60, 0), 600, 540, nil},
		{clip(500, 900), 600, 100, nil}, // end clamped to the video
		{clip(60, 240), 0, 180, nil},    // unknown length, set end
		{clip(60, 0), 0, 0, nil},        // unknown length, open end
		{clip(700, 0), 600, 0, ErrClipAfterEnd},
		{clip(600, 700), 600, 0, ErrClipAfterEnd},
	}
	for _, c := range lengths {
		got, err := c.opts.ClipLength(c.duration)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("ClipLength(%d-%d of %g) = %g, %v", c.opts.ClipStart, c.opts.ClipEnd, c.duration, got, err)
		}
	}
	audio := clip(10, 20)
	audio.Kind, audio.AudioFormat = "audio", "m4a"
	if !NeedsFfmpeg(audio) {
		t.Error("a clipped m4a download should need ffmpeg")
	}
}

func TestDecodeJobOptionsMetadata(t *testing.T) {
	opts, err := DecodeJobOptions([]byte(`{"embed_tags": true, "embed_subs": "yes", "embed_thumbnail": null, "embed_chapters": 0}`))
	if err != nil {
		t.Fatal(err)
	}
	if !opts.EmbedTags || !opts.EmbedSubs || opts.EmbedThumbnail || opts.EmbedChapters {
		t.Errorf("opts %+v", opts)
	}
	if _, err := DecodeJobOptions([]byte(`{"embed_tags": "maybe"}`)); err == nil || !strings.Contains(err.Error(), "embed_tags") {
		t.Errorf("err = %v", err)
	}
}

func TestDecodeFileHandlingOptions(t *testing.T) {
	opts, err := DecodeJobOptions([]byte(`{"file_exists": "ask", "number_prefix": true, "download_dir": "  D:\\Videos  "}`))
	if err != nil {
		t.Fatal(err)
	}
	if opts.FileExists != FileExistsAsk || !opts.NumberPrefix || opts.DownloadDir != `D:\Videos` {
		t.Errorf("opts %+v", opts)
	}
	// Absent fields keep what helpers before them did: number a clash, no prefix, the default folder
	opts, err = DecodeJobOptions([]byte(`{"download_dir": null}`))
	if err != nil || opts.FileExists != FileExistsKeep || opts.NumberPrefix || opts.DownloadDir != "" {
		t.Errorf("defaults %+v, %v", opts, err)
	}
	if _, err := DecodeJobOptions([]byte(`{"file_exists": "overwrite"}`)); err == nil ||
		err.Error() != "options.file_exists: Input should be 'ask', 'skip', 'replace' or 'keep'" {
		t.Errorf("err = %v", err)
	}
	long := `{"download_dir": "` + strings.Repeat("d", MaxDownloadDirLength+1) + `"}`
	if _, err := DecodeJobOptions([]byte(long)); err == nil || !strings.Contains(err.Error(), "download_dir") {
		t.Errorf("long folder err = %v", err)
	}
	// The prefix is the queue's to set, never the request's
	if opts, _ := DecodeJobOptions([]byte(`{"Prefix": "x", "prefix": "x"}`)); opts.Prefix != "" {
		t.Errorf("prefix decoded: %q", opts.Prefix)
	}
}

func TestDecodeResolveRequest(t *testing.T) {
	for _, action := range ResolveActions {
		got, err := DecodeResolveRequest([]byte(`{"action":"` + action + `"}`))
		if err != nil || got != action {
			t.Errorf("%s: %q, %v", action, got, err)
		}
	}
	for body, want := range map[string]string{
		`{}`:               "body.action: Field required",
		`{"action":"ask"}`: "body.action: Input should be 'replace', 'skip' or 'keep'",
		`{"action":1}`:     "body.action: Input should be 'replace', 'skip' or 'keep'",
		``:                 "body: Field required",
	} {
		if _, err := DecodeResolveRequest([]byte(body)); err == nil || err.Error() != want {
			t.Errorf("%q: err = %v, want %s", body, err, want)
		}
	}
}
