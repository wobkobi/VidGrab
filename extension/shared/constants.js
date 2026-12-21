// Shared enums, labels and default settings for the background, popup, options and content scripts.
var YTDL = globalThis.YTDL || (globalThis.YTDL = {});

YTDL.constants = (function () {
  // Bump when a stored value needs migrating; see mergeSettings
  const SETTINGS_VERSION = 4;

  const DEFAULT_SETTINGS = Object.freeze({
    version: SETTINGS_VERSION,
    defaults: Object.freeze({
      kind: "video",
      quality: "best",
      codec: "any",
      container: "mp4",
      audio_format: "mp3",
      // "source" is the highest step the video's own sound supports; see AUDIO_BITRATES
      audio_bitrate: "source",
      // Target file size in MB for video (0 = no limit); see MAX_SIZES
      max_size_mb: 0,
      // What gets embedded besides the streams; see METADATA. Tags and chapters make it Standard
      embed_tags: true,
      embed_thumbnail: false,
      embed_chapters: true,
      embed_subs: false,
      embed_dubs: false,
    }),
    concurrency: 2,
    fragments: 4,
    // Videos the options panel lists for a playlist; more takes longer to open
    list_limit: 200,
    // Most videos one playlist download queues; "All" on a bigger one stops here
    group_limit: 1000,
    // Finished downloads the popup keeps before the oldest successful ones are forgotten
    keep_finished: 500,
    cookies: false,
    auto_update: true,
    notifications: true,
    // What a download does when its file is already there; see FILE_EXISTS
    file_exists: "ask",
    // Start each playlist video's file name with its position, "07 - Title"
    number_prefix: false,
    // Folder downloads are saved to; "" is the helper's default, the user's Downloads folder
    download_dir: "",
    selectors: Object.freeze({
      watchContainer: "#top-level-buttons-computed",
      // After YouTube's own buttons, so the like/dislike pill stays the row's first child and
      // never moves once the page has rendered (Return YouTube Dislike anchors its ratio bar
      // to it once, at load)
      watchInsertion: "last",
      shortsBar: "#actions.ytd-reel-player-overlay-renderer, ytd-reel-player-overlay-renderer #actions",
    }),
  });

  const KINDS = [
    {value: "video", label: "Video"},
    {value: "audio", label: "Audio"},
  ];

  const QUALITIES = [
    {value: "best", label: "Best available"},
    {value: "4320", label: "4320p (8K)"},
    {value: "2160", label: "2160p (4K)"},
    {value: "1440", label: "1440p"},
    {value: "1080", label: "1080p"},
    {value: "720", label: "720p"},
    {value: "480", label: "480p"},
    {value: "360", label: "360p"},
    {value: "240", label: "240p"},
    {value: "144", label: "144p"},
  ];

  const CODECS = [
    {value: "any", label: "Any codec"},
    {value: "h264", label: "H.264 (most compatible)"},
    {value: "vp9", label: "VP9"},
    {value: "av1", label: "AV1"},
  ];

  // Codec choices while a max size is set: the output is always re-encoded or picked as one of
  // these, so a preference like VP9 has no meaning there
  const SIZED_CODECS = [
    {value: "any", label: "H.264 (plays everywhere)"},
    {value: "av1", label: "AV1 (sharper, newer devices)"},
  ];

  const CONTAINERS = [
    {value: "mp4", label: "MP4"},
    {value: "mkv", label: "MKV"},
  ];

  const AUDIO_FORMATS = [
    {value: "mp3", label: "MP3"},
    {value: "m4a", label: "M4A"},
  ];

  // MP3 bitrates. YouTube's original track is a 129.5 kbps AAC plus a 105-150 kbps Opus, even on
  // big channels, and an MP3 above the source is bigger without sounding better, so the helper
  // lowers any choice to the step the source fits under (see bitrateCap). "source" asks for that
  // step outright and also picks up YouTube Music Premium's 256 kbps track. Menus offer only
  // "source", 128 for a set size, 96 for talk and 64 for long speech (YouTube's own lowest tiers
  // are about 50 and 70 kbps; below 64 an MP3 sounds muffled even for voices). 320, 192 could
  // never be reached on YouTube. The other steps keep "Match source" close to the source and are
  // still accepted from older settings and add-ons.
  const BITRATE_SOURCE = "source";
  const BITRATE_STEPS = [320, 256, 192, 160, 128, 96, 64];
  const AUDIO_BITRATES = [
    {value: BITRATE_SOURCE, label: "Match source"},
    {value: "128", label: "128 kbps"},
    {value: "96", label: "96 kbps"},
    {value: "64", label: "64 kbps (speech)"},
  ];

  // How far over a step a source may be and still count as that step: YouTube's 128 kbps AAC
  // reports about 129.5, which would otherwise cap at 160. Matches the helper's bitrateSlack.
  const BITRATE_SLACK = 1.05;

  /**
   * The highest MP3 bitrate worth encoding for a source: the smallest of {@link BITRATE_STEPS} it
   * fits under, allowing {@link BITRATE_SLACK} over, so a 129.5 kbps AAC track gets 128 and a 135
   * kbps Opus one 160. Matches the helper's CapBitrate.
   * @param {unknown} abr - The source's audio bitrate in kbps, from /info's audio_abr.
   * @returns {number} The cap in kbps, or 0 when the source's bitrate is unknown.
   */
  function bitrateCap(abr) {
    const n = Number(abr);
    if (!Number.isFinite(n) || n <= 0) return 0;
    const above = BITRATE_STEPS.filter((step) => step * BITRATE_SLACK >= n);
    return above.length ? Math.min(...above) : Math.max(...BITRATE_STEPS);
  }

  /**
   * A stored MP3 bitrate as one the menus offer: anything above 128 becomes "source", the rate
   * the helper already lowered it to on YouTube.
   * @param {unknown} value - Stored audio_bitrate.
   * @param {string} fallback - Default when the value is not a known bitrate.
   * @returns {string} A value from {@link AUDIO_BITRATES}.
   */
  function storedBitrate(value, fallback) {
    if (AUDIO_BITRATES.some((b) => b.value === value)) return value;
    const n = Number(value);
    if (!BITRATE_STEPS.includes(n)) return fallback;
    return BITRATE_SOURCE;
  }

  // Max size presets, a ladder of common upload limits: 10 MB free GitHub and many forums, 20 MB
  // Discord's free limit (since August 2026), 25 MB Gmail and Outlook, 50 MB Discord Nitro Basic,
  // 100 MB WhatsApp HD, Signal and Messenger, 250 MB Streamable and Bluesky (300 MB), 500 MB Discord
  // Nitro and X (512 MB), 1 GB Slack and Reddit. Only Discord is named, since the others cover
  // several apps each. A saved size that is not a preset shows as Custom. "custom" takes a typed MB
  // value.
  const MAX_SIZE_CUSTOM = "custom";
  const MAX_SIZES = [
    {value: "0", label: "Off"},
    {value: "10", label: "10 MB"},
    {value: "20", label: "20 MB (Discord)"},
    {value: "25", label: "25 MB"},
    {value: "50", label: "50 MB"},
    {value: "100", label: "100 MB"},
    {value: "250", label: "250 MB"},
    {value: "500", label: "500 MB"},
    {value: "1000", label: "1 GB"},
    {value: MAX_SIZE_CUSTOM, label: "Custom"},
  ];

  const WATCH_INSERTIONS = [
    {value: "first", label: "Before the other buttons"},
    {value: "last", label: "After the other buttons"},
  ];

  // What a download does when a file with its name is already there. "ask" leaves it waiting
  // for a decision in the popup; "keep" saves the new one beside it as "Title (2)"
  const FILE_EXISTS = [
    {value: "ask", label: "Ask", title: "The download waits in the popup until you choose Replace, Skip or Keep both."},
    {value: "skip", label: "Skip", title: "Nothing is downloaded. The popup's Open and Show in folder use the file that's there."},
    {value: "replace", label: "Replace", title: "The new file replaces that video's earlier download once it has fully downloaded. Any other file with the name is kept and the new one saved beside it."},
    {value: "keep", label: "Keep both", title: 'The new file is saved beside the old one as "Title (2)".'},
  ];

  // Match MaxDownloadDirLength in the helper's core/models.go
  const MAX_FOLDER_LENGTH = 500;

  // "waiting" holds no download slot, but still counts as active: the download isn't finished
  const ACTIVE_STATUSES = ["queued", "downloading", "processing", "paused", "waiting"];

  const STATUS_LABELS = {
    queued: "Queued",
    downloading: "Downloading",
    processing: "Processing",
    paused: "Paused",
    waiting: "File already exists",
    complete: "Complete",
    error: "Failed",
    cancelled: "Cancelled",
  };

  // Match the helper's bounds in core/models.go
  const LIMITS = {
    concurrency: {min: 1, max: 5},
    fragments: {min: 1, max: 8},
    list_limit: {min: 50, max: 5000},
    group_limit: {min: 1, max: 2000},
    keep_finished: {min: 50, max: 2000},
    max_size_mb: {min: 1, max: 4000},
  };

  // Download page for the native helper: the latest GitHub release carries every platform's
  // build next to the signed add-on. Empty would show the instruction as plain text instead.
  const HELPER_URL = "https://github.com/wobkobi/VidGrab/releases/latest";

  // Backend state code for "the native host is not registered with Firefox"
  const HELPER_MISSING = "helper_missing";
  const HELPER_MISSING_ERROR = "VidGrab helper not installed";
  const HELPER_MISSING_DETAIL = "Download the VidGrab helper and run it once";

  // Oldest helper this add-on fully works with (2.15.0 accepts any height as the quality, the
  // "source" and new MP3 bitrates, and reports audio_abr). Raise it when the add-on starts
  // relying on something a newer helper adds. It isn't the add-on's own version: every release
  // rebuilds the helper, so that would ask for a reinstall on every add-on-only patch.
  const MIN_HELPER_VERSION = "2.15.0";

  /**
   * Report whether a running helper is older than {@link MIN_HELPER_VERSION}. A version that isn't
   * dotted numbers, such as "dev" from a local go build, counts as current.
   * @param {unknown} version - The helper's version from /health.
   * @returns {boolean} True when the helper should be updated.
   */
  function helperOutdated(version) {
    if (typeof version !== "string" || !/^\d+(\.\d+)*$/.test(version)) return false;
    const have = version.split(".").map(Number);
    const need = MIN_HELPER_VERSION.split(".").map(Number);
    for (let i = 0; i < Math.max(have.length, need.length); i++) {
      if ((have[i] ?? 0) !== (need[i] ?? 0)) return (have[i] ?? 0) < (need[i] ?? 0);
    }
    return false;
  }

  /**
   * Classify a sendNativeMessage rejection. Firefox rejects with "No such native
   * application <name>" when no manifest is registered for the host; anything else (a
   * crashed host, "Attempt to postMessage on disconnected port") is a generic failure.
   * @param {unknown} err - The rejection value.
   * @returns {string|null} {@link HELPER_MISSING} when the host is not installed, otherwise null.
   */
  function nativeErrorCode(err) {
    let message = "";
    if (typeof err === "string") message = err;
    else if (err && typeof err.message === "string") message = err.message;
    return /no such native application/i.test(message) ? HELPER_MISSING : null;
  }

  /**
   * Report whether a download needs ffmpeg: MP3 conversion, video above 720p (or "best"),
   * which arrives as separate streams that must be merged, any video max size, since
   * fitting a size may re-encode, and any clip, which ffmpeg cuts.
   * @param {{kind?: string, quality?: string, audio_format?: string, max_size_mb?: number, clip_start?: number, clip_end?: number}} options - Job options.
   * @returns {boolean} True when the backend must have ffmpeg to run the job.
   */
  function NEEDS_FFMPEG(options) {
    if (!options) return false;
    if (Number(options.clip_start) > 0 || Number(options.clip_end) > 0) return true;
    if (options.kind === "audio") return options.audio_format === "mp3";
    if (Number(options.max_size_mb) > 0) return true;
    if (options.quality === "best") return true;
    return Number(options.quality) > 720;
  }

  // What a download can embed besides its streams, chosen per download in the panel and all off
  // unless ticked. Each needs ffmpeg; see metadataBlocked for the other limits. `short` is the
  // word the panel's Extras summary line uses.
  const METADATA = Object.freeze([
    {key: "embed_tags", label: "Tags", short: "Tags", title: "Title, channel, upload date, description and link"},
    {key: "embed_thumbnail", label: "Thumbnail", short: "Cover", title: "The video's thumbnail as cover art"},
    {key: "embed_chapters", label: "Chapters", short: "Chapters", title: "Chapter markers, when the video has them"},
    {key: "embed_subs", label: "Subtitles", short: "Subs", title: "Every subtitle language the uploader added (not automatic captions)"},
    {key: "embed_dubs", label: "Dubbed audio", short: "Dubs", title: "Every dubbed language as its own audio track, original first (not AI voices)"},
  ]);

  // The fields a preset sets and compares for each kind; a video preset leaves the audio tab's
  // choices alone and an audio preset the video tab's
  const PRESET_FIELDS = Object.freeze({
    video: ["quality", "codec", "container", "max_size_mb"],
    audio: ["audio_format", "audio_bitrate"],
  });

  // Ready-made downloads for the Preset select in the panel and on the options page, each
  // embedding only what its use needs. Standard is DEFAULT_SETTINGS.defaults, so a fresh install
  // shows it. Movie is MKV so YouTube's VP9/AV1 and Opus streams are kept as they are (MP4
  // prefers AAC sound). Music matches the source's bitrate and has no chapters, which music
  // players ignore in an MP3. Podcast's 96 kbps is plenty for speech and a quarter smaller than
  // the 128 most videos' sound comes to. Discord's "any" codec is H.264, since a max
  // size narrows the codecs to SIZED_CODECS. "custom" has no options: it is what the select shows
  // when the choices match no preset.
  const PRESET_CUSTOM = "custom";
  const DOWNLOAD_PRESETS = Object.freeze([
    {value: "standard", label: "Standard", options: {kind: "video", quality: "best", codec: "any", container: "mp4", max_size_mb: 0}, embeds: ["embed_tags", "embed_chapters"]},
    {value: "movie", label: "Movie", options: {kind: "video", quality: "best", codec: "any", container: "mkv", max_size_mb: 0}, embeds: ["embed_tags", "embed_thumbnail", "embed_chapters", "embed_subs", "embed_dubs"]},
    {value: "music", label: "Music", options: {kind: "audio", audio_format: "mp3", audio_bitrate: BITRATE_SOURCE}, embeds: ["embed_tags", "embed_thumbnail"]},
    {value: "podcast", label: "Podcast", options: {kind: "audio", audio_format: "mp3", audio_bitrate: "96"}, embeds: ["embed_tags", "embed_thumbnail", "embed_chapters"]},
    {value: "discord", label: "Discord", options: {kind: "video", quality: "1080", codec: "any", container: "mp4", max_size_mb: 20}, embeds: []},
    {value: PRESET_CUSTOM, label: "Custom", options: null, embeds: []},
  ]);

  /**
   * The options a preset sets: its kind, that kind's fields and every METADATA key.
   * @param {string} value - A {@link DOWNLOAD_PRESETS} value.
   * @returns {object|null} A fresh options object, or null for Custom or an unknown value.
   */
  function presetOptions(value) {
    const preset = DOWNLOAD_PRESETS.find((p) => p.value === value);
    if (!preset || !preset.options) return null;
    return {...preset.options, ...Object.fromEntries(METADATA.map(({key}) => [key, preset.embeds.includes(key)]))};
  }

  /**
   * Name the preset that options match: the same kind, the same fields for that kind and exactly
   * the same METADATA ticked.
   * @param {object} options - Job options or settings defaults.
   * @returns {string} A {@link DOWNLOAD_PRESETS} value, {@link PRESET_CUSTOM} when none matches.
   */
  function downloadPreset(options) {
    const o = options || {};
    const match = DOWNLOAD_PRESETS.find((preset) => {
      const p = preset.options;
      if (!p || o.kind !== p.kind) return false;
      if (!PRESET_FIELDS[p.kind].every((field) => String(o[field]) === String(p[field]))) return false;
      return METADATA.every(({key}) => (o[key] === true) === preset.embeds.includes(key));
    });
    return match ? match.value : PRESET_CUSTOM;
  }

  /**
   * Say why a metadata choice can't apply to a download, matching the helper's MetadataArgs: a
   * max size re-encodes to one video and one audio stream, so no thumbnail, subtitles or dubbed
   * tracks; a clip's chapters and subtitles would be timed from the whole video's start; an audio
   * file has nowhere to show subtitles and holds a single audio track.
   * @param {string} key - A {@link METADATA} key.
   * @param {{kind?: string, max_size_mb?: number, clip_start?: number, clip_end?: number}} options - Job options.
   * @returns {string} The reason, or "" when the choice applies.
   */
  function metadataBlocked(key, options) {
    const o = options || {};
    const video = o.kind !== "audio";
    const sized = video && Number(o.max_size_mb) > 0;
    const clipped = Number(o.clip_start) > 0 || Number(o.clip_end) > 0;
    if ((key === "embed_subs" || key === "embed_dubs") && !video) return "Video only";
    if ((key === "embed_subs" || key === "embed_dubs" || key === "embed_thumbnail") && sized) return "Not with a max size";
    if ((key === "embed_subs" || key === "embed_chapters") && clipped) return "Not for clips";
    return "";
  }

  /**
   * Name the preset that options match as the panel shows them: under a max size the codec and
   * container the file really gets (MP4, H.264 unless AV1), and a box the tab or size greys out
   * as unticked. A clip never blocks a box here, since the clip is per video and never part of
   * a preset. Panel, options and menu all name a download this way, so they agree.
   * @param {object} options - Job options or settings defaults.
   * @returns {string} A {@link DOWNLOAD_PRESETS} value, {@link PRESET_CUSTOM} when none matches.
   */
  function presetMatch(options) {
    const o = {...(options || {}), clip_start: 0, clip_end: 0};
    if (o.kind === "video" && Number(o.max_size_mb) > 0) {
      o.container = "mp4";
      o.codec = o.codec === "av1" ? "av1" : "any";
    }
    for (const {key} of METADATA) o[key] = o[key] === true && !metadataBlocked(key, o);
    return downloadPreset(o);
  }

  /**
   * The options as they go to the helper: a metadata choice the download can't carry (a max
   * size, a clip, an audio file) goes as off, so the job's details list only what is embedded,
   * and a video max size always saves MP4. Only the chosen kind's fields go (the helper fills
   * the rest with its defaults), so a video job never carries an MP3 bitrate an older helper
   * would reject.
   * @param {object} options - Job options or settings defaults.
   * @returns {object} A fresh options object.
   */
  function sendableOptions(options) {
    const sent = {...(options || {})};
    for (const {key} of METADATA) sent[key] = sent[key] === true && !metadataBlocked(key, sent);
    if (sent.kind === "video" && Number(sent.max_size_mb) > 0) sent.container = "mp4";
    const otherKind = sent.kind === "audio" ? ["quality", "codec", "container", "max_size_mb"] : ["audio_format", "audio_bitrate"];
    for (const key of otherKind) delete sent[key];
    return sent;
  }

  const CODEC_NAMES = {h264: "H.264", vp9: "VP9", av1: "AV1"};

  /**
   * Write a size in MB the way the size select does: whole GB as GB, otherwise MB.
   * @param {number} mb - Size in MB.
   * @returns {string} E.g. "20 MB" or "1 GB".
   */
  function sizeText(mb) {
    return mb >= 1000 && mb % 1000 === 0 ? `${mb / 1000} GB` : `${mb} MB`;
  }

  /**
   * Describe a download's streams in a few words, without the embeds.
   * @param {object} o - Job options or a preset's options.
   * @returns {string} E.g. "1080p H.264 MP4", "Best MP4 · max 20 MB" or "MP3 320 kbps".
   */
  function streamsText(o) {
    if (o.kind === "audio") {
      const fmt = String(o.audio_format || "").toUpperCase();
      if (o.audio_format !== "mp3") return fmt;
      return o.audio_bitrate === BITRATE_SOURCE ? `${fmt} source rate` : `${fmt} ${o.audio_bitrate} kbps`;
    }
    const size = Number(o.max_size_mb) > 0 ? Number(o.max_size_mb) : 0;
    const codec = size && o.codec !== "av1" ? "" : CODEC_NAMES[o.codec] || "";
    const parts = [o.quality === "best" ? "Best" : `${o.quality}p`];
    if (codec) parts.push(codec);
    parts.push(size ? "MP4" : String(o.container || "").toUpperCase());
    const text = parts.join(" ");
    return size ? `${text} · max ${sizeText(size)}` : text;
  }

  /**
   * Say what a preset downloads, for the menu's preset rows and the Preset selects' hover text.
   * @param {string} value - A {@link DOWNLOAD_PRESETS} value.
   * @returns {string} E.g. "1080p H.264 MP4 · Tags, Cover", or "" for Custom.
   */
  function presetSummary(value) {
    const options = presetOptions(value);
    if (!options) return "";
    const embeds = METADATA.filter(({key}) => options[key] && !metadataBlocked(key, options)).map(({short}) => short);
    return embeds.length ? `${streamsText(options)} · ${embeds.join(", ")}` : streamsText(options);
  }

  /**
   * Short name for the saved defaults: their preset, or the streams when they match none.
   * @param {object} defaults - Settings defaults.
   * @returns {string} E.g. "Movie", "1080p MP4" or "Best MP4 · max 37 MB".
   */
  function defaultsLabel(defaults) {
    const value = presetMatch(defaults);
    if (value !== PRESET_CUSTOM) return DOWNLOAD_PRESETS.find((p) => p.value === value).label;
    return streamsText(defaults || {});
  }

  // What a missing ffmpeg rules out, for the popup's and options page's status lines
  const FFMPEG_MISSING = "ffmpeg missing: MP3, video above 720p, max size, clips and embeds are unavailable";

  /**
   * Parse a typed custom max size. Only whole numbers within {@link LIMITS} count, so
   * "12.5", "0" and "5000" are rejected rather than rounded or clamped behind the user's back.
   * @param {unknown} raw - Input value (string or number).
   * @returns {number|null} Size in MB, or null when invalid.
   */
  function parseMaxSize(raw) {
    const text = typeof raw === "number" ? String(raw) : typeof raw === "string" ? raw.trim() : "";
    if (!/^\d+$/.test(text)) return null;
    const n = Number(text);
    const {min, max} = LIMITS.max_size_mb;
    return n >= min && n <= max ? n : null;
  }

  /**
   * Map a stored max size onto its {@link MAX_SIZES} choice.
   * @param {unknown} mb - Size in MB (0 = off).
   * @returns {string} The preset's value, "0" for off, or {@link MAX_SIZE_CUSTOM}.
   */
  function maxSizeChoice(mb) {
    const n = Number(mb);
    if (!Number.isFinite(n) || n <= 0) return "0";
    const preset = MAX_SIZES.find((item) => item.value !== MAX_SIZE_CUSTOM && Number(item.value) === n);
    return preset ? preset.value : MAX_SIZE_CUSTOM;
  }

  /**
   * Resolve a {@link MAX_SIZES} choice plus the custom field into a size.
   * @param {string} choice - Select value.
   * @param {unknown} custom - Custom field value, used only for {@link MAX_SIZE_CUSTOM}.
   * @returns {number|null} Size in MB (0 = off), or null when the custom value is invalid.
   */
  function maxSizeValue(choice, custom) {
    if (choice === MAX_SIZE_CUSTOM) return parseMaxSize(custom);
    const n = Number(choice);
    return Number.isInteger(n) && n > 0 ? n : 0;
  }

  /**
   * Parse a typed download folder: blank for the default folder, otherwise a full Windows path
   * ("D:\Videos" or a "\\server\share" network path). The helper checks that the folder
   * exists and can be written to when each download starts.
   * @param {unknown} raw - Input value.
   * @returns {string|null} The trimmed path ("" for the default), or null when it isn't a full path.
   */
  function parseFolder(raw) {
    if (typeof raw !== "string") return null;
    const text = raw.trim();
    if (!text) return "";
    if (text.length > MAX_FOLDER_LENGTH || [...text].some((ch) => ch.charCodeAt(0) < 32)) return null;
    // "\\?\" and "\\.\" device paths look like network paths but skip Windows' path checks;
    // the helper refuses them too
    if (/^[\\/]{2}[?.][\\/]/.test(text)) return null;
    // The helper turns away a folder with ".." in it, so say so here rather than letting the
    // download fall back to Downloads
    if (text.includes("..")) return null;
    return /^[a-z]:[\\/]/i.test(text) || /^\\\\[^\\/]+[\\/][^\\/]+/.test(text) ? text : null;
  }

  /**
   * The settings every download sends with its options, so the helper names and places the file
   * the way the options page says.
   * @param {object} settings - Merged settings.
   * @returns {{file_exists: string, number_prefix: boolean, download_dir: string}} Options fields.
   */
  function fileOptions(settings) {
    return {file_exists: settings.file_exists, number_prefix: settings.number_prefix, download_dir: settings.download_dir};
  }

  /**
   * Build the playlist page URL for a list id, the one the playlist page's button downloads.
   * Mixes (ids starting with RD, "My Mix" is RDMM) are endless and made up for each viewer, and
   * TL ids are temporary queues; neither has a playlist page, so both give null.
   * @param {unknown} list - The `list` parameter of a link or page.
   * @returns {string|null} The canonical playlist URL, or null for a mix, a queue or a malformed id.
   */
  function playlistUrl(list) {
    if (typeof list !== "string" || !/^[\w-]+$/.test(list) || /^(RD|TL)/.test(list)) return null;
    return `https://www.youtube.com/playlist?list=${list}`;
  }

  /**
   * Check that a value is a plain object (not an array or null).
   * @param {unknown} value - Value to test.
   * @returns {boolean} True for plain objects.
   */
  function isObject(value) {
    return value !== null && typeof value === "object" && !Array.isArray(value);
  }

  /**
   * Pick a value from an enum list, falling back when the stored value is unknown.
   * @param {unknown} value - Stored value.
   * @param {Array<{value: string}>} list - Allowed values.
   * @param {string} fallback - Default when the value is not in the list.
   * @returns {string} A valid enum value.
   */
  function pickEnum(value, list, fallback) {
    return list.some((item) => item.value === value) ? value : fallback;
  }

  /**
   * Clamp a stored number into its allowed range, falling back when it is not a number.
   * @param {unknown} value - Stored value.
   * @param {{min: number, max: number}} range - Inclusive bounds.
   * @param {number} fallback - Default when the value is not numeric.
   * @returns {number} An integer within the range.
   */
  function clampInt(value, range, fallback) {
    const n = Math.round(Number(value));
    if (!Number.isFinite(n)) return fallback;
    return Math.min(range.max, Math.max(range.min, n));
  }

  /**
   * Validate a stored max size: whole MB within {@link LIMITS}, clamped down to the max.
   * Anything non-numeric, zero or negative turns the limit off.
   * @param {unknown} value - Stored value.
   * @returns {number} Size in MB, or 0 for off.
   */
  function storedMaxSize(value) {
    if (typeof value !== "number" && typeof value !== "string") return 0;
    const n = Math.round(Number(value));
    if (!Number.isFinite(n) || n < LIMITS.max_size_mb.min) return 0;
    return Math.min(LIMITS.max_size_mb.max, n);
  }

  // Presets as they were before version 4, for migratePresetDefaults: the fields each set and
  // the embeds it ticked, each moved onto that preset's version 4 form
  const OLD_PRESETS = [
    {fields: {kind: "video", quality: "best", codec: "any", container: "mp4"}, embeds: [], to: "standard"},
    {fields: {kind: "video", quality: "best", codec: "any", container: "mp4"}, embeds: ["embed_tags", "embed_thumbnail", "embed_chapters", "embed_subs", "embed_dubs"], to: "movie"},
    {fields: {kind: "audio", audio_format: "mp3", audio_bitrate: "320"}, embeds: ["embed_tags", "embed_thumbnail", "embed_chapters"], to: "music"},
  ];

  /**
   * Move saved defaults from before version 4 that were exactly an old Standard, Movie or Music
   * onto that preset's new form: whoever picked a preset follows what it now means. A video one
   * also needs no max size. Anything else, and anything saved from version 4 on, is a choice and
   * stays.
   * @param {object} defaults - The stored defaults.
   * @param {number} storedVersion - The stored settings version.
   * @returns {object} The defaults, moved onto the new preset when they were an old one.
   */
  function migratePresetDefaults(defaults, storedVersion) {
    if (storedVersion >= 4) return defaults;
    const d = defaults;
    const old = OLD_PRESETS.find(({fields, embeds}) => {
      if (!Object.entries(fields).every(([key, value]) => d[key] === value)) return false;
      if (fields.kind === "video" && Number(d.max_size_mb) > 0) return false;
      return METADATA.every(({key}) => (d[key] === true) === embeds.includes(key));
    });
    return old ? {...d, ...presetOptions(old.to)} : defaults;
  }

  /**
   * Merge a stored settings object over {@link DEFAULT_SETTINGS}. `defaults` and
   * `selectors` merge key by key; unknown or invalid values fall back to the default
   * so a corrupted store never reaches the backend.
   *
   * Migration to version 2: the watch button used to go before the like/dislike pill by
   * default, which left Return YouTube Dislike's ratio bar under it. Settings saved before
   * version 2 that still say "first" move to "last"; a "first" saved from version 2 on is a
   * deliberate choice and stays.
   *
   * Version 3 adds the file settings (file_exists, number_prefix, download_dir). Older settings
   * have none, so they take the defaults and need no other change.
   *
   * Version 4 reworks the presets. A default saved before then that was exactly the old
   * Standard, Movie or Music moves to its new form (see migratePresetDefaults), so it still shows
   * as that preset; any other saved default is a choice and stays.
   * @param {unknown} stored - Value read from storage.local (may be undefined).
   * @returns {object} A complete, validated settings object.
   */
  function mergeSettings(stored) {
    const src = isObject(stored) ? stored : {};
    const d = DEFAULT_SETTINGS;
    const storedVersion = Number.isInteger(src.version) ? src.version : 1;
    const sd = migratePresetDefaults(isObject(src.defaults) ? src.defaults : {}, storedVersion);
    const ss = isObject(src.selectors) ? src.selectors : {};
    const text = (value, fallback) => (typeof value === "string" && value.trim() ? value.trim() : fallback);
    const bool = (value, fallback) => (typeof value === "boolean" ? value : fallback);
    const insertion = storedVersion < 2 && ss.watchInsertion === "first" ? "last" : ss.watchInsertion;

    return {
      version: SETTINGS_VERSION,
      defaults: {
        kind: pickEnum(sd.kind, KINDS, d.defaults.kind),
        quality: pickEnum(sd.quality, QUALITIES, d.defaults.quality),
        codec: pickEnum(sd.codec, CODECS, d.defaults.codec),
        container: pickEnum(sd.container, CONTAINERS, d.defaults.container),
        audio_format: pickEnum(sd.audio_format, AUDIO_FORMATS, d.defaults.audio_format),
        audio_bitrate: storedBitrate(sd.audio_bitrate, d.defaults.audio_bitrate),
        max_size_mb: storedMaxSize(sd.max_size_mb),
        ...Object.fromEntries(METADATA.map(({key}) => [key, bool(sd[key], d.defaults[key])])),
      },
      concurrency: clampInt(src.concurrency, LIMITS.concurrency, d.concurrency),
      fragments: clampInt(src.fragments, LIMITS.fragments, d.fragments),
      list_limit: clampInt(src.list_limit, LIMITS.list_limit, d.list_limit),
      group_limit: clampInt(src.group_limit, LIMITS.group_limit, d.group_limit),
      keep_finished: clampInt(src.keep_finished, LIMITS.keep_finished, d.keep_finished),
      cookies: bool(src.cookies, d.cookies),
      auto_update: bool(src.auto_update, d.auto_update),
      notifications: bool(src.notifications, d.notifications),
      file_exists: pickEnum(src.file_exists, FILE_EXISTS, d.file_exists),
      number_prefix: bool(src.number_prefix, d.number_prefix),
      download_dir: parseFolder(src.download_dir) ?? d.download_dir,
      selectors: {
        watchContainer: text(ss.watchContainer, d.selectors.watchContainer),
        watchInsertion: pickEnum(insertion, WATCH_INSERTIONS, d.selectors.watchInsertion),
        shortsBar: text(ss.shortsBar, d.selectors.shortsBar),
      },
    };
  }

  return {
    SETTINGS_VERSION,
    DEFAULT_SETTINGS,
    KINDS,
    QUALITIES,
    CODECS,
    SIZED_CODECS,
    CONTAINERS,
    AUDIO_FORMATS,
    AUDIO_BITRATES,
    BITRATE_SOURCE,
    bitrateCap,
    MAX_SIZES,
    MAX_SIZE_CUSTOM,
    WATCH_INSERTIONS,
    FILE_EXISTS,
    MAX_FOLDER_LENGTH,
    ACTIVE_STATUSES,
    STATUS_LABELS,
    LIMITS,
    HELPER_URL,
    HELPER_MISSING,
    HELPER_MISSING_ERROR,
    HELPER_MISSING_DETAIL,
    MIN_HELPER_VERSION,
    helperOutdated,
    NEEDS_FFMPEG,
    METADATA,
    PRESET_CUSTOM,
    DOWNLOAD_PRESETS,
    presetOptions,
    downloadPreset,
    metadataBlocked,
    presetMatch,
    sendableOptions,
    presetSummary,
    defaultsLabel,
    FFMPEG_MISSING,
    parseMaxSize,
    maxSizeChoice,
    maxSizeValue,
    parseFolder,
    fileOptions,
    playlistUrl,
    nativeErrorCode,
    mergeSettings,
  };
})();

if (typeof module !== "undefined") module.exports = YTDL.constants;
