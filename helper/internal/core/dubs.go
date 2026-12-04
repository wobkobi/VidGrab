// Picks the audio formats for a download that keeps every human-dubbed language
package core

import (
	"encoding/json"
	"net/url"
	"strings"
)

// keptAudioKinds are the audio kinds a dubbed download keeps. YouTube marks each DASH audio
// stream's kind in its URL's xtags parameter, "acont=<kind>:lang=<code>": "original" is the
// uploaded track, "dubbed" a dub someone recorded and "dubbed-auto" YouTube's AI voice. The
// labels yt-dlp shows are the same for a recorded and an AI dub, so this tag is the only way
// to tell them apart. Descriptive audio and any kind YouTube adds later are left out too.
var keptAudioKinds = map[string]bool{"original": true, "dubbed": true}

// audioKind returns the acont value from a format URL's xtags, or "" when it has none.
func audioKind(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	for _, part := range strings.Split(u.Query().Get("xtags"), ":") {
		if kind, ok := strings.CutPrefix(part, "acont="); ok {
			return kind
		}
	}
	return ""
}

// DubbedAudio returns the -f audio ids for a download that keeps every language: one
// audio-only format per language, original first, then the dubs in the order yt-dlp listed
// them. Only tracks tagged original or dubbed count (see keptAudioKinds), so AI dubs and
// descriptive audio are left out, as are DRC copies. Within a language the container's own
// codec wins (AAC for MP4, Opus for MKV) so the merge is a plain copy, then the extractor's
// quality score. Returns nil when there is no original track or no dub, so the caller keeps
// its normal single-track download.
func DubbedAudio(info map[string]any, container string) []string {
	formats, _ := info["formats"].([]any)
	type pick struct {
		id       string
		native   bool
		quality  float64
		original bool
	}
	best := map[string]*pick{}
	var order []string
	for _, raw := range formats {
		f, _ := raw.(map[string]any)
		if f == nil || f["vcodec"] != "none" || f["acodec"] == nil || f["acodec"] == "none" {
			continue
		}
		// Only plain HTTPS (DASH) streams carry xtags; HLS copies of the same tracks don't
		if proto, _ := f["protocol"].(string); proto != "https" {
			continue
		}
		rawURL, _ := f["url"].(string)
		kind := audioKind(rawURL)
		lang, _ := f["language"].(string)
		id, _ := f["format_id"].(string)
		rank := audioRankOf(f)
		if !keptAudioKinds[kind] || lang == "" || id == "" || rank.DRC {
			continue
		}
		acodec, _ := f["acodec"].(string)
		p := &pick{
			id:       id,
			native:   nativeAudio(container, acodec),
			quality:  rank.Quality,
			original: kind == "original",
		}
		cur, seen := best[lang]
		switch {
		case !seen:
			order = append(order, lang)
			best[lang] = p
		case p.native != cur.native:
			if p.native {
				best[lang] = p
			}
		case p.quality > cur.quality:
			best[lang] = p
		}
	}
	var original string
	var dubs []string
	for _, lang := range order {
		if p := best[lang]; p.original && original == "" {
			original = p.id
		} else {
			dubs = append(dubs, p.id)
		}
	}
	if original == "" || len(dubs) == 0 {
		return nil
	}
	return append([]string{original}, dubs...)
}

// TrackLanguages returns the language code of each format in ids ("en", "es-US"), in order,
// as a non-nil slice; a format info doesn't list, or one with no language, is left out.
func TrackLanguages(info map[string]any, ids []string) []string {
	langs := []string{}
	formats, _ := info["formats"].([]any)
	for _, id := range ids {
		for _, raw := range formats {
			f, _ := raw.(map[string]any)
			if f == nil || f["format_id"] != id {
				continue
			}
			if lang, _ := f["language"].(string); lang != "" {
				langs = append(langs, lang)
			}
			break
		}
	}
	return langs
}

// nativeAudio reports whether acodec goes into container without conversion: AAC ("mp4a...")
// for MP4, Opus for MKV.
func nativeAudio(container, acodec string) bool {
	if container == "mkv" {
		return acodec == "opus"
	}
	return strings.HasPrefix(acodec, "mp4a")
}

// SoundOf returns the format details of the format with id in info, for OutputParser.Sound;
// nil when info has no such format.
func SoundOf(info map[string]any, id string) *StreamFormat {
	formats, _ := info["formats"].([]any)
	for _, raw := range formats {
		f, _ := raw.(map[string]any)
		if f == nil || f["format_id"] != id {
			continue
		}
		data, err := json.Marshal(f)
		if err != nil {
			return nil
		}
		return parseStreamFormat(string(data))
	}
	return nil
}

// TracksCodec returns the audio codec of the first track in ids that an MP4 can't hold as it
// is (see MP4AudioNeedsFix), or the first track's codec when all of them fit. A language with
// no AAC stream gets an Opus pick in DubbedAudio, and yt-dlp reports the merged file's audio as
// "none", so this is what decides whether the MP4 needs its audio fixed.
func TracksCodec(info map[string]any, ids []string) string {
	first := ""
	for _, id := range ids {
		sound := SoundOf(info, id)
		if sound == nil {
			continue
		}
		if MP4AudioNeedsFix(sound.ACodec) {
			return sound.ACodec
		}
		if first == "" {
			first = sound.ACodec
		}
	}
	return first
}
