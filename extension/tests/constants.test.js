const test = require("node:test");
const assert = require("node:assert/strict");

const constants = require("../shared/constants.js");

test("NEEDS_FFMPEG covers MP3 and video above 720p", () => {
  assert.equal(constants.NEEDS_FFMPEG({kind: "audio", audio_format: "mp3"}), true);
  assert.equal(constants.NEEDS_FFMPEG({kind: "audio", audio_format: "m4a"}), false);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "best"}), true);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "2160"}), true);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "1080"}), true);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "720"}), false);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "360"}), false);
  assert.equal(constants.NEEDS_FFMPEG(null), false);
});

test("mergeSettings returns the defaults for missing or malformed input", () => {
  for (const stored of [undefined, null, "x", [], {}]) {
    assert.deepEqual(constants.mergeSettings(stored), constants.DEFAULT_SETTINGS);
  }
});

test("mergeSettings deep-merges defaults and selectors", () => {
  const merged = constants.mergeSettings({
    defaults: {kind: "audio"},
    selectors: {watchInsertion: "last"},
    cookies: true,
  });
  assert.equal(merged.defaults.kind, "audio");
  assert.equal(merged.defaults.quality, "best");
  assert.equal(merged.defaults.audio_bitrate, "192");
  assert.equal(merged.selectors.watchInsertion, "last");
  assert.equal(merged.selectors.watchContainer, constants.DEFAULT_SETTINGS.selectors.watchContainer);
  assert.equal(merged.cookies, true);
  assert.equal(merged.auto_update, true);
});

test("mergeSettings replaces invalid values and clamps numbers", () => {
  const merged = constants.mergeSettings({
    defaults: {quality: "999", codec: "h265", container: "avi"},
    concurrency: 99,
    fragments: "0",
    list_limit: 10,
    group_limit: "1500",
    keep_finished: "lots",
    notifications: "yes",
    selectors: {watchContainer: "   ", watchInsertion: "middle", shortsBar: " #bar "},
  });
  assert.equal(merged.defaults.quality, "best");
  assert.equal(merged.defaults.codec, "any");
  assert.equal(merged.defaults.container, "mp4");
  assert.equal(merged.concurrency, 5);
  assert.equal(merged.fragments, 1);
  assert.equal(merged.list_limit, 50);
  assert.equal(merged.group_limit, 1500);
  assert.equal(merged.keep_finished, 500);
  assert.equal(merged.notifications, true);
  assert.equal(merged.selectors.watchContainer, "#top-level-buttons-computed");
  assert.equal(merged.selectors.watchInsertion, "last");
  assert.equal(merged.selectors.shortsBar, "#bar");
});

test("mergeSettings moves a pre-version-2 'first' placement to 'last'", () => {
  for (const stored of [{selectors: {watchInsertion: "first"}}, {version: 1, selectors: {watchInsertion: "first"}}]) {
    const merged = constants.mergeSettings(stored);
    assert.equal(merged.selectors.watchInsertion, "last");
    assert.equal(merged.version, constants.SETTINGS_VERSION);
  }
});

test("mergeSettings keeps a 'first' placement chosen from version 2 on", () => {
  const merged = constants.mergeSettings({version: 2, selectors: {watchInsertion: "first"}});
  assert.equal(merged.selectors.watchInsertion, "first");
  // Re-merging the saved result must not migrate it again
  assert.equal(constants.mergeSettings(merged).selectors.watchInsertion, "first");
});

test("default placement puts the watch button after YouTube's buttons", () => {
  assert.equal(constants.DEFAULT_SETTINGS.selectors.watchInsertion, "last");
  assert.equal(constants.mergeSettings(undefined).selectors.watchInsertion, "last");
});

test("mergeSettings output is not tied to the frozen defaults", () => {
  const merged = constants.mergeSettings(undefined);
  merged.defaults.kind = "audio";
  assert.equal(constants.DEFAULT_SETTINGS.defaults.kind, "video");
});

test("every enum list has unique values and labels", () => {
  for (const list of [
    constants.QUALITIES,
    constants.CODECS,
    constants.CONTAINERS,
    constants.AUDIO_FORMATS,
    constants.AUDIO_BITRATES,
    constants.FILE_EXISTS,
  ]) {
    assert.equal(new Set(list.map((item) => item.value)).size, list.length);
    for (const item of list) assert.ok(item.label);
  }
  for (const status of constants.ACTIVE_STATUSES) assert.ok(constants.STATUS_LABELS[status]);
});

test("nativeErrorCode spots a missing native host and nothing else", () => {
  const missing = constants.HELPER_MISSING;
  assert.equal(missing, "helper_missing");
  assert.equal(constants.nativeErrorCode(new Error("No such native application vidgrab")), missing);
  assert.equal(constants.nativeErrorCode(new Error("no SUCH native APPLICATION vidgrab")), missing);
  assert.equal(constants.nativeErrorCode("No such native application vidgrab"), missing);
  assert.equal(constants.nativeErrorCode(new Error("Attempt to postMessage on disconnected port")), null);
  assert.equal(constants.nativeErrorCode(new Error("An unexpected error occurred")), null);
  for (const bad of [undefined, null, {}, 42]) assert.equal(constants.nativeErrorCode(bad), null);
});

test("HELPER_URL is a string (empty until there is a release page)", () => {
  assert.equal(typeof constants.HELPER_URL, "string");
  assert.ok(constants.HELPER_MISSING_ERROR);
  assert.ok(constants.HELPER_MISSING_DETAIL);
});

test("NEEDS_FFMPEG counts a video max size but not an audio one", () => {
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "360", max_size_mb: 10}), true);
  assert.equal(constants.NEEDS_FFMPEG({kind: "video", quality: "360", max_size_mb: 0}), false);
  assert.equal(constants.NEEDS_FFMPEG({kind: "audio", audio_format: "m4a", max_size_mb: 10}), false);
});

test("mergeSettings defaults max_size_mb to off", () => {
  assert.equal(constants.DEFAULT_SETTINGS.defaults.max_size_mb, 0);
  assert.equal(constants.mergeSettings(undefined).defaults.max_size_mb, 0);
  // Settings saved before the option existed need no migration
  const merged = constants.mergeSettings({version: 2, defaults: {kind: "video", quality: "720"}});
  assert.equal(merged.defaults.max_size_mb, 0);
  assert.equal(merged.version, constants.SETTINGS_VERSION);
});

test("mergeSettings keeps valid max sizes, presets and custom alike", () => {
  for (const mb of [1, 10, 50, 500, 25, 4000]) {
    assert.equal(constants.mergeSettings({defaults: {max_size_mb: mb}}).defaults.max_size_mb, mb);
  }
  assert.equal(constants.mergeSettings({defaults: {max_size_mb: "25"}}).defaults.max_size_mb, 25);
});

test("mergeSettings clamps large max sizes and turns invalid ones off", () => {
  const size = (value) => constants.mergeSettings({defaults: {max_size_mb: value}}).defaults.max_size_mb;
  assert.equal(size(9999), 4000);
  assert.equal(size(12.4), 12);
  for (const bad of [0, -5, "abc", "", null, undefined, true, {}, [], NaN, Infinity]) {
    assert.equal(size(bad), 0, `expected 0 for ${String(bad)}`);
  }
});

test("max size options have unique values and a custom choice", () => {
  const values = constants.MAX_SIZES.map((item) => item.value);
  assert.equal(new Set(values).size, values.length);
  assert.equal(values[0], "0");
  assert.ok(values.includes(constants.MAX_SIZE_CUSTOM));
  for (const item of constants.MAX_SIZES) assert.ok(item.label);
});

test("helperOutdated flags helpers older than MIN_HELPER_VERSION only", () => {
  assert.equal(constants.helperOutdated("2.3.0"), true);
  assert.equal(constants.helperOutdated("2.5.9"), true);
  assert.equal(constants.helperOutdated(constants.MIN_HELPER_VERSION), false);
  assert.equal(constants.helperOutdated("2.12.9"), true);
  assert.equal(constants.helperOutdated("2.13.1"), true);
  assert.equal(constants.helperOutdated("2.14.0"), false);
  assert.equal(constants.helperOutdated("2.14.1"), false);
  assert.equal(constants.helperOutdated("3.0"), false);
  for (const version of ["dev", "", null, undefined, 2]) assert.equal(constants.helperOutdated(version), false);
});

test("parseMaxSize accepts whole MB within the limits only", () => {
  assert.equal(constants.parseMaxSize("25"), 25);
  assert.equal(constants.parseMaxSize(" 4000 "), 4000);
  assert.equal(constants.parseMaxSize(1), 1);
  for (const bad of ["", "0", "4001", "12.5", "-3", "1e3", "abc", null, undefined, 0, 12.5]) {
    assert.equal(constants.parseMaxSize(bad), null, `expected null for ${JSON.stringify(bad)}`);
  }
});

test("maxSizeChoice maps sizes onto presets, off or custom", () => {
  assert.equal(constants.maxSizeChoice(0), "0");
  assert.equal(constants.maxSizeChoice(undefined), "0");
  assert.equal(constants.maxSizeChoice(20), "20");
  assert.equal(constants.maxSizeChoice(50), "50");
  assert.equal(constants.maxSizeChoice(100), "100");
  assert.equal(constants.maxSizeChoice(500), "500");
  assert.equal(constants.maxSizeChoice(25), "25");
  assert.equal(constants.maxSizeChoice(10), "10");
  assert.equal(constants.maxSizeChoice(250), "250");
  assert.equal(constants.maxSizeChoice(1000), "1000");
  assert.equal(constants.maxSizeChoice(64), constants.MAX_SIZE_CUSTOM);
});

test("maxSizeValue resolves the choice and custom field", () => {
  assert.equal(constants.maxSizeValue("0", "99"), 0);
  assert.equal(constants.maxSizeValue("20", ""), 20);
  assert.equal(constants.maxSizeValue("500", "7"), 500);
  assert.equal(constants.maxSizeValue(constants.MAX_SIZE_CUSTOM, "25"), 25);
  assert.equal(constants.maxSizeValue(constants.MAX_SIZE_CUSTOM, ""), null);
  assert.equal(constants.maxSizeValue(constants.MAX_SIZE_CUSTOM, "5000"), null);
  assert.equal(constants.maxSizeValue("junk", ""), 0);
});

test("metadataBlocked matches what the helper embeds", () => {
  const video = {kind: "video", max_size_mb: 0};
  for (const {key} of constants.METADATA) assert.equal(constants.metadataBlocked(key, video), "");
  assert.equal(constants.metadataBlocked("embed_subs", {kind: "audio"}), "Video only");
  assert.equal(constants.metadataBlocked("embed_thumbnail", {kind: "audio", max_size_mb: 10}), "");
  assert.equal(constants.metadataBlocked("embed_thumbnail", {...video, max_size_mb: 10}), "Not with a max size");
  assert.equal(constants.metadataBlocked("embed_subs", {...video, max_size_mb: 10}), "Not with a max size");
  assert.equal(constants.metadataBlocked("embed_chapters", {...video, max_size_mb: 10}), "");
  assert.equal(constants.metadataBlocked("embed_chapters", {...video, clip_start: 30}), "Not for clips");
  assert.equal(constants.metadataBlocked("embed_subs", {...video, clip_end: 60}), "Not for clips");
  assert.equal(constants.metadataBlocked("embed_tags", {...video, clip_start: 30, max_size_mb: 10}), "");
  assert.equal(constants.metadataBlocked("embed_tags", null), "");
});

test("metadataBlocked allows dubbed audio on full videos and clips only", () => {
  const video = {kind: "video", max_size_mb: 0};
  assert.equal(constants.metadataBlocked("embed_dubs", video), "");
  assert.equal(constants.metadataBlocked("embed_dubs", {kind: "audio"}), "Video only");
  assert.equal(constants.metadataBlocked("embed_dubs", {kind: "audio", max_size_mb: 10}), "Video only");
  assert.equal(constants.metadataBlocked("embed_dubs", {...video, max_size_mb: 10}), "Not with a max size");
  assert.equal(constants.metadataBlocked("embed_dubs", {...video, clip_start: 30, clip_end: 60}), "");
  assert.equal(constants.metadataBlocked("embed_dubs", null), "");
});

test("Movie is the only preset that ticks dubbed audio", () => {
  const movie = constants.presetOptions("movie");
  assert.equal(movie.embed_dubs, true);
  assert.equal(movie.container, "mp4");
  assert.equal(constants.downloadPreset(movie), "movie");
  assert.equal(constants.downloadPreset({...movie, embed_dubs: false}), constants.PRESET_CUSTOM);
  assert.equal(constants.presetOptions("video_podcast").embed_dubs, false);
  assert.equal(constants.downloadPreset({...constants.presetOptions("video_podcast"), embed_dubs: true}), constants.PRESET_CUSTOM);
  for (const preset of constants.DOWNLOAD_PRESETS) {
    if (preset.value === "movie" || !preset.options) continue;
    assert.equal(constants.presetOptions(preset.value).embed_dubs, false, preset.value);
  }
});

test("every metadata choice has a short summary word and a false default", () => {
  for (const {key, short} of constants.METADATA) {
    assert.ok(typeof short === "string" && short.length > 0, key);
    assert.equal(constants.DEFAULT_SETTINGS.defaults[key], false, key);
  }
  assert.equal(constants.mergeSettings({defaults: {embed_dubs: true}}).defaults.embed_dubs, true);
  assert.equal(constants.mergeSettings({defaults: {embed_dubs: "yes"}}).defaults.embed_dubs, false);
});

test("download presets round-trip and anything else is Custom", () => {
  for (const preset of constants.DOWNLOAD_PRESETS) {
    const options = constants.presetOptions(preset.value);
    if (preset.value === constants.PRESET_CUSTOM) {
      assert.equal(options, null);
      continue;
    }
    for (const {key} of constants.METADATA) assert.equal(typeof options[key], "boolean");
    // Applied over the defaults, as the panel and options page do
    assert.equal(constants.downloadPreset({...constants.DEFAULT_SETTINGS.defaults, ...options}), preset.value);
    // A hand change to any field the preset sets makes it Custom
    for (const [key, value] of Object.entries(options)) {
      if (key === "kind") continue;
      const changed = typeof value === "boolean" ? !value : key === "max_size_mb" ? 50 : "other";
      assert.equal(constants.downloadPreset({...options, [key]: changed}), constants.PRESET_CUSTOM, `${preset.value} ${key}`);
    }
  }
  assert.equal(constants.downloadPreset(null), constants.PRESET_CUSTOM);
  assert.equal(constants.presetOptions("nope"), null);
});

test("the shipped default is Standard and presets ignore the other tab", () => {
  assert.equal(constants.downloadPreset(constants.DEFAULT_SETTINGS.defaults), "standard");
  // Music is audio, so the video fields left behind don't count
  const music = {...constants.DEFAULT_SETTINGS.defaults, quality: "720", max_size_mb: 50, ...constants.presetOptions("music")};
  assert.equal(constants.downloadPreset(music), "music");
  assert.equal(constants.downloadPreset({...constants.presetOptions("discord"), audio_bitrate: "128"}), "discord");
  assert.equal(constants.presetOptions("discord").max_size_mb, 20);
});

test("mergeSettings keeps boolean metadata defaults only", () => {
  assert.equal(constants.mergeSettings({}).defaults.embed_tags, false);
  const merged = constants.mergeSettings({defaults: {embed_tags: true, embed_subs: "yes", embed_chapters: 1}});
  assert.equal(merged.defaults.embed_tags, true);
  assert.equal(merged.defaults.embed_subs, false);
  assert.equal(merged.defaults.embed_chapters, false);
  assert.equal(merged.defaults.embed_thumbnail, false);
});

test("presetMatch counts boxes the tab or size greys out as unticked", () => {
  const music = constants.presetOptions("music");
  assert.equal(constants.presetMatch({...music, embed_subs: true, embed_dubs: true}), "music");
  assert.equal(constants.downloadPreset({...music, embed_subs: true}), constants.PRESET_CUSTOM);
  const discord = constants.presetOptions("discord");
  assert.equal(constants.presetMatch({...discord, embed_thumbnail: true, container: "mkv", codec: "h264"}), "discord");
  // A clip is per video, so it never changes the preset
  assert.equal(constants.presetMatch({...constants.presetOptions("movie"), clip_start: 10}), "movie");
});

test("sendableOptions drops blocked embeds and forces MP4 under a max size", () => {
  const sent = constants.sendableOptions({kind: "video", container: "mkv", max_size_mb: 20, embed_tags: true, embed_subs: true});
  assert.equal(sent.container, "mp4");
  assert.equal(sent.embed_tags, true);
  assert.equal(sent.embed_subs, false);
  assert.equal(sent.embed_dubs, false);
  const clip = constants.sendableOptions({kind: "video", container: "mkv", max_size_mb: 0, clip_start: 5, embed_chapters: true});
  assert.equal(clip.container, "mkv");
  assert.equal(clip.embed_chapters, false);
});

test("presetSummary describes each preset", () => {
  assert.equal(constants.presetSummary("standard"), "Best MP4");
  assert.equal(constants.presetSummary("movie"), "Best MP4 · Tags, Cover, Chapters, Subs, Dubs");
  assert.equal(constants.presetSummary("music"), "MP3 320 kbps · Tags, Cover, Chapters");
  assert.equal(constants.presetSummary("discord"), "1080p MP4 · max 20 MB");
  assert.equal(constants.presetSummary("phone"), "1080p H.264 MP4 · Tags, Cover");
  assert.equal(constants.presetSummary(constants.PRESET_CUSTOM), "");
  for (const preset of constants.DOWNLOAD_PRESETS) {
    if (preset.value !== constants.PRESET_CUSTOM) assert.ok(constants.presetSummary(preset.value), preset.value);
  }
});

test("defaultsLabel names the preset, or the streams with any max size", () => {
  const defaults = constants.DEFAULT_SETTINGS.defaults;
  assert.equal(constants.defaultsLabel(defaults), "Standard");
  assert.equal(constants.defaultsLabel({...defaults, quality: "720"}), "720p MP4");
  assert.equal(constants.defaultsLabel({...defaults, max_size_mb: 37}), "Best MP4 · max 37 MB");
  assert.equal(constants.defaultsLabel({...defaults, max_size_mb: 1000}), "Best MP4 · max 1 GB");
  assert.equal(constants.defaultsLabel({...defaults, kind: "audio", audio_format: "m4a"}), "M4A");
  assert.equal(constants.defaultsLabel({...defaults, kind: "audio", audio_format: "mp3", audio_bitrate: "192"}), "MP3 192 kbps");
});

test("mergeSettings gives version 2 settings the file defaults", () => {
  const merged = constants.mergeSettings({version: 2, cookies: true, selectors: {watchInsertion: "first"}});
  assert.equal(merged.version, 3);
  assert.equal(merged.file_exists, "ask");
  assert.equal(merged.number_prefix, false);
  assert.equal(merged.download_dir, "");
  assert.equal(merged.cookies, true);
  assert.equal(merged.selectors.watchInsertion, "first");
});

test("mergeSettings keeps valid file settings and drops invalid ones", () => {
  const kept = constants.mergeSettings({file_exists: "keep", number_prefix: true, download_dir: "  D:/Videos  "});
  assert.equal(kept.file_exists, "keep");
  assert.equal(kept.number_prefix, true);
  assert.equal(kept.download_dir, "D:/Videos");
  const dropped = constants.mergeSettings({file_exists: "overwrite", number_prefix: "yes", download_dir: "Videos"});
  assert.equal(dropped.file_exists, "ask");
  assert.equal(dropped.number_prefix, false);
  assert.equal(dropped.download_dir, "");
});

test("parseFolder accepts blank and full Windows paths only", () => {
  const bs = String.fromCharCode(92);
  assert.equal(constants.parseFolder("   "), "");
  assert.equal(constants.parseFolder(`D:${bs}Videos`), `D:${bs}Videos`);
  assert.equal(constants.parseFolder(" e:/clips "), "e:/clips");
  assert.equal(constants.parseFolder(`${bs}${bs}server${bs}share`), `${bs}${bs}server${bs}share`);
  for (const bad of ["Videos", "C:", "C:Videos", `${bs}${bs}server`, `${bs}Videos`, `C:${bs}a\nb`, `${bs}${bs}?${bs}C:${bs}V`, `${bs}${bs}.${bs}C:${bs}V`, "//?/C:/V", `C:${bs}a${bs}..${bs}b`, "D:/a..b", null, 5]) {
    assert.equal(constants.parseFolder(bad), null, String(bad));
  }
  assert.equal(constants.parseFolder("C:/" + "a".repeat(constants.MAX_FOLDER_LENGTH)), null);
});

test("fileOptions copies the file settings for a job", () => {
  const settings = constants.mergeSettings({file_exists: "skip", number_prefix: true, download_dir: "D:/V"});
  assert.deepEqual(constants.fileOptions(settings), {file_exists: "skip", number_prefix: true, download_dir: "D:/V"});
});

test("a job waiting for a decision counts as active", () => {
  assert.ok(constants.ACTIVE_STATUSES.includes("waiting"));
  assert.equal(constants.STATUS_LABELS.waiting, "File already exists");
});

test("videoLink finds the video in watch, Shorts and youtu.be links", () => {
  const watch = (id) => ({videoId: id, url: `https://www.youtube.com/watch?v=${id}`});
  const short = (id) => ({videoId: id, url: `https://www.youtube.com/shorts/${id}`});
  assert.deepEqual(constants.videoLink("https://www.youtube.com/watch?v=dQw4w9WgXcQ"), watch("dQw4w9WgXcQ"));
  assert.deepEqual(constants.videoLink("https://youtube.com/watch?feature=share&v=dQw4w9WgXcQ&t=42s"), watch("dQw4w9WgXcQ"));
  assert.deepEqual(constants.videoLink("http://m.youtube.com/watch?v=dQw4w9WgXcQ"), watch("dQw4w9WgXcQ"));
  assert.deepEqual(constants.videoLink("https://music.youtube.com/watch?v=dQw4w9WgXcQ&si=abc"), watch("dQw4w9WgXcQ"));
  assert.deepEqual(constants.videoLink("https://youtu.be/dQw4w9WgXcQ?si=abc&t=10"), watch("dQw4w9WgXcQ"));
  assert.deepEqual(constants.videoLink("https://www.youtube.com/shorts/aBc-_12345Z?feature=share"), short("aBc-_12345Z"));
  assert.deepEqual(constants.videoLink("https://www.youtube.com/shorts/aBc-_12345Z/"), short("aBc-_12345Z"));
});

test("videoLink downloads just the video from a watch link in a list", () => {
  const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PLabcdefghijklmnop&index=3";
  assert.deepEqual(constants.videoLink(link), {videoId: "dQw4w9WgXcQ", url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ"});
});

test("videoLink rejects playlists, other pages and other sites", () => {
  for (const bad of [
    "https://www.youtube.com/playlist?list=PLabcdefghijklmnop",
    "https://www.youtube.com/watch?list=PLabcdefghijklmnop",
    "https://www.youtube.com/watch?v=short",
    "https://www.youtube.com/watch?v=dQw4w9WgXcQx",
    "https://www.youtube.com/@channel",
    "https://www.youtube.com/shorts/",
    "https://www.youtube.com/shorts/dQw4w9WgXcQ/extra",
    "https://youtu.be/",
    "https://youtu.be/bad!id12345",
    "https://notyoutube.com/watch?v=dQw4w9WgXcQ",
    "https://youtube.com.evil.example/watch?v=dQw4w9WgXcQ",
    "https://example.com/?u=https://youtu.be/dQw4w9WgXcQ",
    "ftp://youtu.be/dQw4w9WgXcQ",
    "about:blank",
    "not a url",
    "",
    null,
    undefined,
  ]) {
    assert.equal(constants.videoLink(bad), null, String(bad));
  }
});

test("videoLink turns live and embed links into watch links", () => {
  const watch = {videoId: "dQw4w9WgXcQ", url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ"};
  assert.deepEqual(constants.videoLink("https://www.youtube.com/live/dQw4w9WgXcQ?si=abc"), watch);
  assert.deepEqual(constants.videoLink("https://m.youtube.com/live/dQw4w9WgXcQ/"), watch);
  assert.deepEqual(constants.videoLink("https://www.youtube.com/embed/dQw4w9WgXcQ?start=30&list=PLabcdefghijklmnop"), watch);
  for (const bad of [
    "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ",
    "https://www.youtube.com/embed/videoseries?list=PLabcdefghijklmnop",
    "https://www.youtube.com/live/",
    "https://www.youtube.com/live/dQw4w9WgXcQ/extra",
  ]) {
    assert.equal(constants.videoLink(bad), null, bad);
  }
});

test("playlistUrl builds playlist pages but not for mixes or queues", () => {
  assert.equal(constants.playlistUrl("PLabc_def-123"), "https://www.youtube.com/playlist?list=PLabc_def-123");
  assert.equal(constants.playlistUrl("WL"), "https://www.youtube.com/playlist?list=WL");
  for (const bad of ["RDdQw4w9WgXcQ", "RDMM", "TLGGabcdefghijkl", "", "PL bad", "PL&x=1", null, undefined, 5]) {
    assert.equal(constants.playlistUrl(bad), null, String(bad));
  }
});
