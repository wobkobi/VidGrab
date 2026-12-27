// Floating download-options panel shared by the watch, Shorts and playlist buttons.
var YTDL = globalThis.YTDL || (globalThis.YTDL = {});

(function () {
  "use strict";

  const content = YTDL.content;
  if (!content || !content.ready) return;

  const { QUALITIES, CODECS, SIZED_CODECS, CONTAINERS, AUDIO_FORMATS, AUDIO_BITRATES, BITRATE_SOURCE, bitrateCap, MAX_SIZES, MAX_SIZE_CUSTOM, LIMITS } = YTDL.constants;
  const { NEEDS_FFMPEG, HELPER_MISSING, maxSizeChoice, maxSizeValue } = YTDL.constants;
  const { METADATA, DOWNLOAD_PRESETS, PRESET_CUSTOM, presetOptions, presetMatch, presetSummary, metadataBlocked, sendableOptions } = YTDL.constants;
  const format = YTDL.format;
  // The tallest step offered until the video's details say which heights it has: nearly every
  // video reaches it, and Best still downloads a taller one
  const UNKNOWN_MAX_HEIGHT = 1080;
  const el = content.el;

  const VIEWPORT_MARGIN = 8;
  const ANCHOR_GAP = 6;
  // Height the panel may still gain once /info loads (status line swapped for a title that
  // can wrap to three lines, plus the list's video count), kept free when picking a side
  const GROW_ROOM = 80;
  // Below this much room on its side the panel stops shrinking to fit and overlaps the button;
  // at 120px the header and a couple of fields still show, with the rest scrolling inside
  const MIN_ROOM = 120;
  const CLOSE_AFTER_SUCCESS_MS = 1200;
  const METADATA_KEYS = METADATA.map(({ key }) => key);
  // Saved by "Save as default" and remembered per URL; the clip is only remembered
  const OPTION_KEYS = ["kind", "quality", "codec", "container", "audio_format", "audio_bitrate", "max_size_mb", ...METADATA_KEYS];
  const SIZE_LIMITS = LIMITS.max_size_mb;

  // Map yt-dlp vcodec prefixes onto the codec preference values
  const CODEC_ALIASES = { avc1: "h264", avc: "h264", h264: "h264", vp09: "vp9", vp9: "vp9", av01: "av1", av1: "av1" };

  let state = null;
  // Most videos or lists whose panel choices are remembered for this tab
  const MEMORY_LIMIT = 20;
  // Panel choices by URL, so closing the panel (clicking the video to play it, say) and
  // reopening it for the same video keeps them, including a clip start set with "Now". Map
  // order is insertion order, so the first key is the oldest.
  const memory = new Map();
  let idCounter = 0;
  let resizeObserver = null;
  let trackFrame = 0;

  /**
   * Normalise an /info codec string (e.g. "avc1.640028") to a codec preference value.
   * @param {string} codec - Raw codec string.
   * @returns {string|null} "h264", "vp9", "av1" or null.
   */
  function normaliseCodec(codec) {
    const prefix = String(codec || "")
      .toLowerCase()
      .split(".")[0];
    return CODEC_ALIASES[prefix] || null;
  }

  /**
   * Build a labelled select control.
   * @param {string} label - Visible label.
   * @param {string} name - Option key it edits.
   * @returns {{field: HTMLElement, select: HTMLSelectElement}} Wrapper and select.
   */
  function selectField(label, name) {
    const id = `yt-dl-field-${name}-${++idCounter}`;
    const select = el("select", { className: "yt-dl-select", id, name });
    const field = el("div", { className: "yt-dl-field" }, [el("label", { className: "yt-dl-label", for: id, text: label }), select]);
    return { field, select };
  }

  /**
   * Replace a select's options.
   * @param {HTMLSelectElement} select - Target select.
   * @param {Array<{value: string, label: string, disabled?: boolean}>} options - New options.
   * @param {string} value - Value to select; falls back to the first enabled option.
   */
  function fillSelect(select, options, value) {
    select.replaceChildren(
      ...options.map((opt) => el("option", { value: opt.value, text: opt.label, disabled: Boolean(opt.disabled) })),
    );
    const wanted = options.find((opt) => opt.value === value && !opt.disabled);
    const firstEnabled = options.find((opt) => !opt.disabled);
    select.value = (wanted || firstEnabled || options[0] || { value: "" }).value;
  }

  /**
   * Build the panel DOM once per open.
   * @param {"video"|"list"} mode - Single video or playlist.
   * @param {string} heading - Initial heading.
   * @param {string|null} listUrl - Playlist the video is played from, for the whole-playlist link.
   * @returns {object} Element references.
   */
  function buildPanel(mode, heading, listUrl) {
    const titleId = `yt-dl-panel-title-${++idCounter}`;
    const ui = {};

    ui.title = el("h2", { className: "yt-dl-panel-title", id: titleId, text: heading });
    ui.closeBtn = el("button", { className: "yt-dl-icon-btn", type: "button", "aria-label": "Close", text: "×" });
    // Loading notes sit on the heading row rather than a line of their own, so the panel keeps
    // its height when the details arrive (above its button it never shrinks, see position())
    ui.loading = el("span", { className: "yt-dl-muted yt-dl-panel-loading", role: "status", hidden: true });
    ui.status = el("p", { className: "yt-dl-status", role: "status", "aria-live": "polite" });

    ui.videoTab = el("button", { className: "yt-dl-seg", type: "button", "aria-pressed": "true", text: "Video" });
    ui.audioTab = el("button", { className: "yt-dl-seg", type: "button", "aria-pressed": "false", text: "Audio" });
    const toggle = el("div", { className: "yt-dl-segmented", role: "group", "aria-label": "Download type" }, [ui.videoTab, ui.audioTab]);

    const quality = selectField(mode === "list" ? "Max quality" : "Quality", "quality");
    const codec = selectField("Codec", "codec");
    const container = selectField("Container", "container");
    ui.quality = quality.select;
    ui.codec = codec.select;
    // Shown while a single video's details load, since Quality and Bitrate then narrow to it
    ui.qualityLoading = el("span", { className: "yt-dl-muted", text: " (loading)", hidden: true });
    quality.field.querySelector("label").append(ui.qualityLoading);
    ui.container = container.select;
    const maxSize = selectField("Max size", "max_size");
    const sizeErrorId = `yt-dl-size-error-${++idCounter}`;
    const sizeInputId = `yt-dl-size-${idCounter}`;
    ui.maxSize = maxSize.select;
    ui.sizeInput = el("input", {
      className: "yt-dl-input",
      id: sizeInputId,
      type: "number",
      inputmode: "numeric",
      min: String(SIZE_LIMITS.min),
      max: String(SIZE_LIMITS.max),
      step: "1",
      placeholder: `${SIZE_LIMITS.min}-${SIZE_LIMITS.max}`,
      autocomplete: "off",
      "aria-describedby": sizeErrorId,
    });
    ui.sizeCustom = el("div", { className: "yt-dl-field", hidden: true }, [
      el("label", { className: "yt-dl-label", for: sizeInputId, text: "Size (MB)" }),
      ui.sizeInput,
    ]);
    ui.sizeError = el("p", { className: "yt-dl-hint yt-dl-hint-error", id: sizeErrorId });
    ui.sizeHint = el("p", { className: "yt-dl-hint", hidden: true, text: "Converts to fit if needed (slower, lower quality)", title: "Converts to fit when no stream is small enough" });
    ui.av1Hint = el("p", {
      className: "yt-dl-hint",
      hidden: true,
      text: "AV1 looks better at small sizes and converts slower. Some phones and older devices cannot play it.",
    });
    // Both sections sit in the panel's two-column grid (display: contents), so their fields
    // pair up after Preset: Preset | Quality, Codec | Container, Max size | Size
    ui.videoSection = el("div", { className: "yt-dl-section" }, [
      quality.field,
      codec.field,
      container.field,
      maxSize.field,
      ui.sizeCustom,
      ui.sizeError,
      ui.sizeHint,
      ui.av1Hint,
    ]);

    const audioFormat = selectField("Format", "audio_format");
    const bitrate = selectField("Bitrate", "audio_bitrate");
    ui.audioFormat = audioFormat.select;
    ui.bitrate = bitrate.select;
    ui.bitrateLoading = el("span", { className: "yt-dl-muted", text: " (loading)", hidden: true });
    bitrate.field.querySelector("label").append(ui.bitrateLoading);
    ui.bitrateHint = el("p", { className: "yt-dl-hint", hidden: true, text: "M4A keeps the original audio, so bitrate does not apply." });
    ui.audioSection = el("div", { className: "yt-dl-section", hidden: true }, [
      audioFormat.field,
      bitrate.field,
      ui.bitrateHint,
    ]);

    if (mode === "video") {
      const clipErrorId = `yt-dl-clip-error-${++idCounter}`;
      const timeField = (label, placeholder) => {
        const id = `yt-dl-clip-${label.toLowerCase()}-${++idCounter}`;
        const input = el("input", {
          className: "yt-dl-input",
          id,
          type: "text",
          inputmode: "numeric",
          placeholder,
          autocomplete: "off",
          spellcheck: "false",
          "aria-describedby": clipErrorId,
        });
        const now = el("button", {
          className: "yt-dl-btn yt-dl-btn-secondary yt-dl-btn-small",
          type: "button",
          text: "Now",
          title: `Use the current playback time as the ${label.toLowerCase()}`,
          "aria-label": `Set ${label.toLowerCase()} to the current playback time`,
        });
        const field = el("div", { className: "yt-dl-field" }, [
          el("label", { className: "yt-dl-label", for: id, text: label }),
          el("div", { className: "yt-dl-time" }, [input, now]),
        ]);
        return { field, input, now };
      };
      const start = timeField("Start", "0:00");
      const end = timeField("End", "end");
      ui.clipStart = start.input;
      ui.clipEnd = end.input;
      ui.clipStartNow = start.now;
      ui.clipEndNow = end.now;
      ui.clipError = el("p", { className: "yt-dl-hint yt-dl-hint-error", id: clipErrorId });
      ui.clipSection = el("fieldset", { className: "yt-dl-section yt-dl-fieldset" }, [
        el("legend", { className: "yt-dl-label" }, ["Clip ", el("span", { className: "yt-dl-muted", text: "(optional)" })]),
        el("div", { className: "yt-dl-row" }, [start.field, end.field]),
        ui.clipError,
      ]);
    }

    ui.metaChecks = {};
    ui.metaLabels = {};
    const checks = METADATA.map(({ key, label, title }) => {
      ui.metaChecks[key] = el("input", { type: "checkbox", name: key });
      ui.metaLabels[key] = el("label", { className: "yt-dl-check", title }, [ui.metaChecks[key], label]);
      return ui.metaLabels[key];
    });

    // Picking a preset sets every choice in the panel; changing any of them by hand moves the
    // select to the preset they now match (or Custom). Shared by both tabs, never saved.
    const preset = selectField("Preset", "preset");
    ui.preset = preset.select;
    ui.presetField = preset.field;
    // The boxes sit in Extras, closed by default so the panel opens short; the summary line
    // says what will be embedded
    ui.extrasSummary = el("span", { className: "yt-dl-muted yt-dl-extras-summary" });
    ui.extrasToggle = el("summary", {}, [el("span", { className: "yt-dl-extras-title", text: "Extras" }), ui.extrasSummary]);
    ui.extras = el("details", { className: "yt-dl-extras" }, [
      ui.extrasToggle,
      // No visible legend: the Extras row above already heads the boxes
      el("fieldset", { className: "yt-dl-section yt-dl-fieldset", "aria-label": "Embed in the file" }, [el("div", { className: "yt-dl-checks" }, checks)]),
    ]);

    ui.ffmpegHint = el("p", {
      className: "yt-dl-hint yt-dl-hint-warn",
      hidden: true,
      text: "ffmpeg was not found, so MP3, qualities above 720p, max size, clips and embeds are unavailable. The helper sets ffmpeg up by itself; check the toolbar popup for setup errors.",
    });

    if (mode === "list") {
      const group = `yt-dl-items-${++idCounter}`;
      const rangeId = `yt-dl-range-${idCounter}`;
      const errorId = `yt-dl-range-error-${idCounter}`;
      ui.allRadio = el("input", { type: "radio", name: group, value: "all", checked: true });
      ui.rangeRadio = el("input", { type: "radio", name: group, value: "range" });
      ui.rangeInput = el("input", {
        className: "yt-dl-input",
        id: rangeId,
        type: "text",
        inputmode: "numeric",
        placeholder: "1-10,15",
        autocomplete: "off",
        spellcheck: "false",
        "aria-label": "Item range",
        "aria-describedby": errorId,
        disabled: true,
      });
      ui.rangeError = el("p", { className: "yt-dl-hint yt-dl-hint-error", id: errorId });
      ui.entryCount = el("span", { className: "yt-dl-muted" });
      ui.listSection = el("fieldset", { className: "yt-dl-section yt-dl-fieldset" }, [
        el("legend", { className: "yt-dl-label" }, ["Items ", ui.entryCount]),
        el("label", { className: "yt-dl-radio" }, [ui.allRadio, "All"]),
        el("label", { className: "yt-dl-radio" }, [ui.rangeRadio, "Range"]),
        ui.rangeInput,
        ui.rangeError,
      ]);
    }

    if (mode === "video" && listUrl) {
      ui.wholeList = el("button", { className: "yt-dl-link-btn", type: "button", text: "Download the whole playlist" });
    }

    ui.saveBtn = el("button", { className: "yt-dl-btn yt-dl-btn-secondary", type: "button", text: "Save as default" });
    ui.downloadBtn = el("button", { className: "yt-dl-btn yt-dl-btn-primary", type: "button", text: "Download" });

    ui.root = el(
      "div",
      { className: "yt-dl-panel", role: "dialog", "aria-modal": "false", "aria-labelledby": titleId, tabindex: "-1" },
      [
        el("div", { className: "yt-dl-panel-header" }, [ui.title, ui.loading, ui.closeBtn]),
        ui.status,
        toggle,
        el("div", { className: "yt-dl-grid" }, [ui.presetField, ui.videoSection, ui.audioSection]),
        ui.clipSection || null,
        ui.extras,
        ui.ffmpegHint,
        ui.listSection || null,
        ui.wholeList || null,
        el("div", { className: "yt-dl-panel-footer" }, [ui.saveBtn, ui.downloadBtn]),
      ],
    );
    return ui;
  }

  /**
   * Show a status line in the panel.
   * @param {string} text - Message; empty hides the line.
   * @param {"info"|"error"|"success"} [tone] - Visual tone.
   * @param {string} [detail] - Longer text (such as yt-dlp output) kept to a tooltip and the console.
   */
  function setStatus(text, tone = "info", detail = "") {
    if (!state) return;
    state.ui.status.textContent = text;
    state.ui.status.hidden = !text;
    state.ui.status.dataset.tone = tone;
    if (detail) {
      state.ui.status.title = detail;
      console.warn(`[yt-dl] ${text}
${detail}`);
    } else {
      state.ui.status.removeAttribute("title");
    }
  }

  /**
   * Whether an options object can run with the current ffmpeg availability.
   * @param {object} options - Download options.
   * @returns {boolean} False when it needs ffmpeg and ffmpeg is known to be missing.
   */
  function allowed(options) {
    return state.ffmpeg !== false || !NEEDS_FFMPEG(options);
  }

  /**
   * One row per height /info reports, tallest first. A height that isn't a standard step, such
   * as 1072 for a 2.4:1 film, takes the value of the smallest standard step above it (1080) when
   * no other row has that step: -S res:1080 picks the 1072 stream anyway, and a saved 1080p
   * default or preset still matches. Otherwise the row's value is its own height.
   * @returns {Array<{value: string, height: number, q: object}>|null} Rows, or null without /info heights.
   */
  function heightRows() {
    const info = state.info;
    if (!info || !Array.isArray(info.qualities) || !info.qualities.length) return null;
    const steps = QUALITIES.filter((s) => s.value !== "best").map((s) => Number(s.value));
    const heights = info.qualities.map((q) => Number(q.height)).filter((h) => Number.isInteger(h) && h > 0);
    const taken = new Set(heights.filter((h) => steps.includes(h)));
    // Tallest first before steps are handed out, so a 1076p row takes 1080 ahead of a 1072p one
    return info.qualities
      .filter((q) => Number.isInteger(Number(q.height)) && Number(q.height) > 0)
      .sort((a, b) => Number(b.height) - Number(a.height))
      .map((q) => {
        const height = Number(q.height);
        let value = height;
        if (!steps.includes(height)) {
          const above = steps.filter((s) => s > height);
          const step = above.length ? Math.min(...above) : 0;
          if (step && !taken.has(step)) {
            taken.add(step);
            value = step;
          }
        }
        return { value: String(value), height, q };
      })
      // The helper takes heights from 144 to 4320 only
      .filter((row) => Number(row.value) >= 144 && Number(row.value) <= 4320);
  }

  /**
   * Label a height the way the quality select does: "2160p (4K)" for a standard step, else "1072p".
   * @param {number} height - Frame height (the shorter side).
   * @returns {string} The label.
   */
  function heightLabel(height) {
    const step = QUALITIES.find((s) => s.value === String(height));
    return step ? step.label : `${height}p`;
  }

  /**
   * Quality options for the select: Best plus every height /info reports. While details load or
   * when they failed, the standard steps up to 1080p, since nothing says the video goes higher
   * and Best still takes whatever it has.
   * @returns {Array<{value: string, label: string, disabled: boolean}>} Select options.
   */
  function qualityOptions() {
    const rows = heightRows();
    let list;
    if (rows) {
      list = [{ value: "best", label: QUALITIES[0].label }].concat(
        rows.map(({ value, height, q }) => {
          const size = q.filesize_est ? format.bytes(q.filesize_est) : "";
          return { value, label: size ? `${heightLabel(height)} - ~${size}` : heightLabel(height) };
        }),
      );
    } else {
      const steps = QUALITIES.filter((s) => s.value === "best" || Number(s.value) <= UNKNOWN_MAX_HEIGHT);
      list = steps.map((s) => ({ value: s.value, label: s.label }));
    }
    return list.map((opt) => ({ ...opt, disabled: !allowed({ ...state.options, kind: "video", quality: opt.value }) }));
  }

  /**
   * The quality the select should show: a saved height this video lacks falls to the tallest
   * row at or below it (what -S res:N would download), or the shortest row when all are taller.
   * @param {Array<{value: string, disabled: boolean}>} list - The quality options.
   * @param {string} wanted - The chosen quality.
   * @returns {string} The value to select.
   */
  function closestQuality(list, wanted) {
    const enabled = list.filter((opt) => !opt.disabled);
    if (wanted === "best" || enabled.some((opt) => opt.value === wanted)) return wanted;
    const heights = enabled.filter((opt) => opt.value !== "best");
    if (!heights.length) return wanted;
    const below = heights.filter((opt) => Number(opt.value) <= Number(wanted));
    return (below[0] || heights[heights.length - 1]).value;
  }

  /**
   * MP3 bitrate options, none above what the video's own sound supports when /info says it.
   * "Match source" names the rate it gives.
   * @returns {Array<{value: string, label: string}>} Select options.
   */
  function bitrateOptions() {
    const cap = bitrateCap(state.info && state.info.audio_abr);
    if (!cap) return AUDIO_BITRATES.map((b) => ({ value: b.value, label: b.label }));
    return AUDIO_BITRATES.filter((b) => b.value === BITRATE_SOURCE || Number(b.value) <= cap).map((b) => {
      if (b.value === BITRATE_SOURCE) return { value: b.value, label: `${b.label} (${cap} kbps)` };
      return { value: b.value, label: b.label };
    });
  }

  /**
   * Mark the option a select shows in place of a choice this video doesn't have (a saved 2160p
   * on a 1080p video, 320 kbps over a 160 kbps source). The choice itself is kept, so the
   * download still asks for it and Save as default doesn't narrow it.
   * @param {HTMLSelectElement} select - Quality or bitrate select, already filled.
   * @param {string} chosen - The choice in state.options.
   */
  function markStandIn(select, chosen) {
    const shown = select.selectedOptions[0];
    if (shown && shown.value !== chosen) shown.textContent += " (closest here)";
  }

  /**
   * Codec options, flagging codecs /info did not list for the chosen height.
   * @returns {Array<{value: string, label: string}>} Select options.
   */
  function codecOptions() {
    const info = state.info;
    let available = null;
    const shown = state.ui.quality.value;
    const rows = shown !== "best" ? heightRows() : null;
    if (info && rows) {
      const row = rows.find((item) => item.value === shown);
      const q = row && row.q;
      if (q && Array.isArray(q.codecs) && q.codecs.length) available = new Set(q.codecs.map(normaliseCodec));
    }
    return CODECS.map((codec) => {
      const missing = available && codec.value !== "any" && !available.has(codec.value);
      return { value: codec.value, label: missing ? `${codec.label} (not at this quality)` : codec.label };
    });
  }

  /**
   * Sync every control with state.options and the ffmpeg/info state.
   */
  function render() {
    const { ui, options } = state;
    const isVideo = options.kind === "video";

    ui.videoTab.setAttribute("aria-pressed", String(isVideo));
    ui.audioTab.setAttribute("aria-pressed", String(!isVideo));
    ui.videoSection.hidden = !isVideo;
    ui.audioSection.hidden = isVideo;

    // Size first: with ffmpeg missing it falls back to Off, which re-enables the qualities below
    const sizeBlocked = !allowed({ ...options, kind: "video", max_size_mb: SIZE_LIMITS.min });
    const sizes = MAX_SIZES.map((s) => ({ ...s, disabled: s.value !== "0" && sizeBlocked }));
    fillSelect(ui.maxSize, sizes, state.sizeChoice);
    state.sizeChoice = ui.maxSize.value;
    const custom = state.sizeChoice === MAX_SIZE_CUSTOM;
    options.max_size_mb = maxSizeValue(state.sizeChoice, ui.sizeInput.value) || 0;
    const sized = custom || options.max_size_mb > 0;
    ui.sizeCustom.hidden = !custom;
    ui.sizeHint.hidden = !sized;

    // The select shows the closest height this video has, but the choice itself only changes when
    // it can't download at all (above 720p without ffmpeg). A saved 2160p stays 2160p, which
    // -S res:2160 still downloads at this video's best, so Save as default never narrows it.
    const qualities = qualityOptions();
    fillSelect(ui.quality, qualities, closestQuality(qualities, options.quality));
    if (!allowed({ ...options, kind: "video" })) options.quality = ui.quality.value;
    markStandIn(ui.quality, options.quality);
    // With a max size the codec is the one the file is converted to (or picked in), so only
    // H.264 and AV1 make sense; the plain preference comes back when the size is turned off
    fillSelect(ui.codec, sized ? SIZED_CODECS : codecOptions(), sized && options.codec !== "av1" ? "any" : options.codec);
    if (!sized || ui.codec.value === "av1") options.codec = ui.codec.value;
    ui.av1Hint.hidden = !(sized && options.codec === "av1");
    // A max size always saves MP4: show that, but keep the chosen container for when it is turned off
    fillSelect(ui.container, CONTAINERS, sized ? "mp4" : options.container);
    if (!sized) options.container = ui.container.value;
    ui.container.disabled = sized;
    if (sized) ui.container.title = "Max size always saves MP4";
    else ui.container.removeAttribute("title");

    const formats = AUDIO_FORMATS.map((f) => ({ ...f, disabled: !allowed({ ...options, kind: "audio", audio_format: f.value }) }));
    fillSelect(ui.audioFormat, formats, options.audio_format);
    options.audio_format = ui.audioFormat.value;
    // A bitrate above the source's shows as the source's rate, which the helper lowers it to; the
    // choice itself stays, so Save as default keeps it for videos with better sound
    const bitrates = bitrateOptions();
    const bitrateShown = bitrates.some((b) => b.value === options.audio_bitrate) ? options.audio_bitrate : bitrates[0].value;
    fillSelect(ui.bitrate, bitrates, bitrateShown);
    markStandIn(ui.bitrate, options.audio_bitrate);
    const loading = Boolean(state.infoLoading) && state.mode === "video";
    ui.qualityLoading.hidden = !loading;
    ui.bitrateLoading.hidden = !loading;
    const lossless = options.audio_format !== "mp3";
    ui.bitrate.disabled = lossless;
    ui.bitrateHint.hidden = !lossless;

    ui.ffmpegHint.hidden = state.ffmpeg !== false;
    const sizeOk = sizeValid();
    // Before the metadata boxes, which read the clip it fills in
    const clipOk = clipValid();
    renderMetadata();
    // Last, once the size, codec and container above have settled. Matched against the codec
    // and container on screen, which a Custom size still waiting for its number already shows
    // as sized. Custom is only offered as the current match: picked, it would change nothing.
    const matched = presetMatch({ ...options, codec: ui.codec.value, container: ui.container.value });
    const presets = DOWNLOAD_PRESETS.map((p) => ({ value: p.value, label: p.label, disabled: p.value === PRESET_CUSTOM && matched !== PRESET_CUSTOM }));
    fillSelect(ui.preset, presets, matched);
    for (const option of ui.preset.options) option.title = presetSummary(option.value);
    ui.preset.disabled = state.busy;
    renderExtrasSummary();
    if (ui.clipSection) {
      const playing = Boolean(playerVideo());
      ui.clipStartNow.hidden = !playing;
      ui.clipEndNow.hidden = !playing;
    }
    ui.saveBtn.disabled = state.busy || !sizeOk;
    if (ui.wholeList) ui.wholeList.disabled = state.busy;
    ui.downloadBtn.disabled = state.busy || !allowed(options) || !rangeValid() || !sizeOk || !clipOk;

    if (state.mode === "list") {
      const count = state.info && typeof state.info.entry_count === "number" ? state.info.entry_count : null;
      ui.entryCount.textContent = count === null ? "" : `(${count} ${count === 1 ? "video" : "videos"})`;
      ui.rangeInput.disabled = !ui.rangeRadio.checked;
    }
  }

  /**
   * Why a metadata choice can't apply to the current options, or "" when it can.
   * @param {string} key - A METADATA key.
   * @returns {string} The reason.
   */
  function metadataReason(key) {
    if (state.ffmpeg === false) return "Needs ffmpeg";
    const blocked = metadataBlocked(key, state.options);
    if (blocked) return blocked;
    const found = videoHas(key);
    return found !== null && !found ? "None on this video" : "";
  }

  /**
   * What the video has for a metadata choice that depends on it, from the helper's /info: the
   * subtitle languages, the audio languages a dubbed download keeps (original first; one means
   * no dubs) or the chapter count, as hover text. Null when it doesn't depend on the video or
   * isn't known (a playlist, or no info yet), "" when the video has none.
   * @param {string} key - A METADATA key.
   * @returns {string|null} What the video has.
   */
  function videoHas(key) {
    const extras = state.mode === "list" || !state.info ? null : state.info.extras;
    if (!extras || typeof extras !== "object") return null;
    if (key === "embed_subs" && Array.isArray(extras.subtitles)) return extras.subtitles.join(", ");
    if (key === "embed_dubs" && Array.isArray(extras.dubs)) {
      return extras.dubs.length < 2 ? "" : extras.dubs.map((code, i) => languageName(code) + (i === 0 ? " (original)" : "")).join(", ");
    }
    if (key === "embed_chapters" && typeof extras.chapters === "number") {
      return extras.chapters > 0 ? `${extras.chapters} chapter${extras.chapters === 1 ? "" : "s"}` : "";
    }
    return null;
  }

  // Built on first use, once per page
  let languageNames = null;

  /**
   * Name a language code ("es-US" > "American Spanish") in the browser's language, or return the
   * code when the browser doesn't know it.
   * @param {string} code - BCP 47 code.
   * @returns {string} The language's name.
   */
  function languageName(code) {
    try {
      languageNames ||= new Intl.DisplayNames(undefined, { type: "language" });
      return languageNames.of(code) || code;
    } catch {
      return code;
    }
  }

  /**
   * Sync the metadata boxes with state.options. A box that can't apply is shown
   * unticked and disabled, with the reason on hover, but the choice stays in state.options so it
   * comes back once the max size, clip or tab that blocked it changes, or on the next video that
   * has subtitles, dubs or chapters. A box that can apply lists what the video has on hover.
   */
  function renderMetadata() {
    const { ui, options } = state;
    for (const { key, title } of METADATA) {
      const reason = metadataReason(key);
      ui.metaChecks[key].checked = !reason && options[key] === true;
      ui.metaChecks[key].disabled = Boolean(reason) || state.busy;
      const found = videoHas(key);
      ui.metaLabels[key].title = reason ? `${title}. ${reason}.` : found ? `${title}. On this video: ${found}.` : title;
      ui.metaLabels[key].classList.toggle("yt-dl-check-off", Boolean(reason));
    }
  }

  /**
   * Fill the Extras summary line with what will really be embedded: boxes greyed out by the tab,
   * max size, clip or a missing ffmpeg are left out, so it describes this download rather than
   * the saved choices.
   */
  function renderExtrasSummary() {
    const { ui, options } = state;
    const embedded = METADATA.filter(({ key }) => options[key] === true && !metadataReason(key)).map(({ short }) => short);
    const text = embedded.length ? embedded.join(", ") : "Nothing embedded";
    ui.extrasSummary.textContent = text;
    ui.extrasToggle.title = text;
  }

  /**
   * Validate the range field and update its error text.
   * @returns {boolean} True when "All" is chosen or the range is valid.
   */
  function rangeValid() {
    const ui = state.ui;
    if (state.mode !== "list" || !ui.rangeRadio.checked) {
      if (ui.rangeInput) {
        ui.rangeInput.removeAttribute("aria-invalid");
        ui.rangeError.textContent = "";
      }
      return true;
    }
    const raw = ui.rangeInput.value.trim();
    let message = "";
    const normalised = raw ? format.parseRange(raw) : null;
    if (!raw) message = "Enter items, e.g. 1-10,15";
    else if (!normalised) message = "Use item numbers and ranges, e.g. 1-10,15";
    else {
      const count = state.info && state.info.entry_count;
      const highest = Math.max(...normalised.split(/[,-]/).map(Number));
      if (typeof count === "number" && highest > count) message = `This list only has ${count} items`;
    }
    // Hold back the empty-field message until the user has typed, to avoid an instant error
    const shown = !raw && !state.rangeTouched ? "" : message;
    ui.rangeError.textContent = shown;
    if (shown) ui.rangeInput.setAttribute("aria-invalid", "true");
    else ui.rangeInput.removeAttribute("aria-invalid");
    return !message;
  }

  /**
   * Validate the custom max size field and update its error text.
   * @returns {boolean} True unless a video download has Custom chosen with an invalid size.
   */
  function sizeValid() {
    const ui = state.ui;
    if (state.options.kind !== "video" || state.sizeChoice !== MAX_SIZE_CUSTOM) {
      ui.sizeInput.removeAttribute("aria-invalid");
      ui.sizeError.textContent = "";
      return true;
    }
    const valid = maxSizeValue(MAX_SIZE_CUSTOM, ui.sizeInput.value) !== null;
    // Same as the range field: no error for an empty field until the user has typed
    const shown = valid || (!ui.sizeInput.value && !state.sizeTouched) ? "" : `Enter a whole number of MB from ${SIZE_LIMITS.min} to ${SIZE_LIMITS.max}`;
    ui.sizeError.textContent = shown;
    if (shown) ui.sizeInput.setAttribute("aria-invalid", "true");
    else ui.sizeInput.removeAttribute("aria-invalid");
    return valid;
  }

  /**
   * Read the clip fields into state.options and update their error text. Empty fields mean
   * the start and the end of the video.
   * @returns {boolean} True when there is no clip field or both fields are usable.
   */
  function clipValid() {
    const { ui, options } = state;
    options.clip_start = 0;
    options.clip_end = 0;
    if (!ui.clipSection) return true;
    const rawStart = ui.clipStart.value.trim();
    const rawEnd = ui.clipEnd.value.trim();
    const start = rawStart ? format.parseTime(rawStart) : 0;
    const end = rawEnd ? format.parseTime(rawEnd) : 0;
    const duration = state.info && Number(state.info.duration) > 0 ? Number(state.info.duration) : 0;
    let message = "";
    let bad = null;
    if (start === null || end === null) {
      message = "Use m:ss or h:mm:ss, e.g. 1:30";
      bad = start === null ? ui.clipStart : ui.clipEnd;
    } else if (end && end <= start) {
      message = "End must be after start";
      bad = ui.clipEnd;
    } else if (duration && start >= duration) {
      message = `This video is only ${format.clock(duration)} long`;
      bad = ui.clipStart;
    }
    ui.clipError.textContent = message;
    for (const input of [ui.clipStart, ui.clipEnd]) {
      if (input === bad) input.setAttribute("aria-invalid", "true");
      else input.removeAttribute("aria-invalid");
    }
    if (message) return false;
    // An end at or past the video's end is the same as no end
    options.clip_start = start;
    options.clip_end = duration && end >= duration ? 0 : end;
    return true;
  }

  /**
   * Find the page's playing video for the "Now" buttons: the largest visible video element,
   * which is the main player on a watch page and the active Short on Shorts.
   * @returns {HTMLVideoElement|null} The player, or null when the page has none.
   */
  function playerVideo() {
    let best = null;
    let bestArea = 0;
    for (const video of document.querySelectorAll("video")) {
      const rect = video.getBoundingClientRect();
      const area = rect.width * rect.height;
      if (area > bestArea && Number.isFinite(video.duration)) {
        best = video;
        bestArea = area;
      }
    }
    return best;
  }

  /**
   * Fill a clip field with the player's current time.
   * @param {HTMLInputElement} input - Start or end field.
   */
  function useCurrentTime(input) {
    const video = playerVideo();
    if (!video) return;
    input.value = format.clock(video.currentTime);
    render();
  }

  /**
   * Fetch /info and backend health for the open panel, ignoring results from an older open.
   */
  /**
   * The panel's message for a failed details read. Reading details picks no format, so yt-dlp's
   * "Requested format is not available" there means YouTube offered nothing usable, unlike in
   * a download, where it can mean the chosen format doesn't exist.
   * @param {string} raw - The helper's error text.
   * @returns {string} A short message saying what to do.
   */
  function infoErrorText(raw) {
    if (/requested format is not available/i.test(raw)) {
      return "YouTube offered nothing to download: click Update in the popup, or turn on Use Firefox cookies";
    }
    return format.plainError(raw);
  }

  async function loadInfo() {
    const token = state.token;
    state.info = null;
    state.infoLoading = true;
    state.ui.loading.textContent = "Loading...";
    state.ui.loading.hidden = false;
    render();

    const known = content.backend && content.backend.health;
    const [infoRes, healthRes] = await Promise.all([
      content.send({ type: "info", url: state.url }),
      known ? Promise.resolve({ ok: true, data: content.backend }) : content.send({ type: "health" }),
    ]);
    if (!state || state.token !== token) return;
    state.ui.loading.hidden = true;
    state.infoLoading = false;

    if (healthRes.ok && healthRes.data && healthRes.data.health) {
      state.ffmpeg = Boolean(healthRes.data.health.ffmpeg);
    }

    if (infoRes.ok) {
      state.info = infoRes.data;
      if (infoRes.data && infoRes.data.title && !state.ownPage) state.ui.title.textContent = infoRes.data.title;
      setStatus("");
    } else if (infoRes.code === HELPER_MISSING) {
      setStatus(content.helperMissingText(infoRes), "error");
    } else {
      const down = healthRes.ok && healthRes.data && healthRes.data.reachable === false;
      // yt-dlp's own text runs to several lines with FAQ links, so the reworded one shows and
      // the raw one stays on hover
      const raw = infoRes.error || "Could not load details";
      setStatus(down ? "Backend not running. Download will try to start it." : infoErrorText(raw), "error", infoRes.detail || raw);
    }
    render();
  }

  /**
   * Collect the option fields in the shape the backend expects.
   * @returns {object} Download options.
   */
  function currentOptions() {
    const out = {};
    for (const key of OPTION_KEYS) out[key] = state.options[key];
    if (out.kind === "video" && out.max_size_mb > 0) out.container = "mp4";
    return out;
  }

  /**
   * The options for a download: {@link currentOptions} plus the clip, which is never saved
   * as a default because it only fits the one video.
   * @returns {object} Download options.
   */
  function jobOptions() {
    const out = sendableOptions(currentOptions());
    if (state.options.clip_start > 0) out.clip_start = state.options.clip_start;
    if (state.options.clip_end > 0) out.clip_end = state.options.clip_end;
    // Also off: a choice this video has none of, or one a missing ffmpeg rules out
    for (const key of METADATA_KEYS) out[key] = out[key] === true && !metadataReason(key);
    return out;
  }

  /**
   * Queue the download, starting the backend first when it is known to be down. Every
   * trigger (button click or Enter in the range field) goes through the same busy and
   * ffmpeg checks, so one list cannot be queued twice.
   */
  async function download() {
    if (!state || state.busy || !allowed(state.options)) return;
    if (!sizeValid()) {
      state.sizeTouched = true;
      sizeValid();
      state.ui.sizeInput.focus();
      return;
    }
    if (!rangeValid()) {
      state.rangeTouched = true;
      rangeValid();
      state.ui.rangeInput.focus();
      return;
    }
    const token = state.token;
    state.busy = true;
    render();
    setStatus("Adding to queue...");

    if (content.backendDown()) {
      setStatus("Starting backend...");
      const started = await content.send({ type: "ensureBackend" });
      if (!state || state.token !== token) return;
      if (!started.ok || !started.data || !started.data.reachable) {
        state.busy = false;
        render();
        if (started.data && started.data.code === HELPER_MISSING) setStatus(content.helperMissingText(started.data), "error");
        else setStatus((started.data && started.data.error) || "Backend not running. Check the README setup steps.", "error");
        return;
      }
    }

    const message = { type: "createJobs", url: state.url, options: jobOptions() };
    if (state.mode === "list" && state.ui.rangeRadio.checked) {
      message.items = format.parseRange(state.ui.rangeInput.value.trim());
    }
    const res = await content.send(message);
    if (res.ok) memory.delete(message.url);
    if (!state || state.token !== token) return;
    if (!res.ok) {
      state.busy = false;
      render();
      if (res.code === HELPER_MISSING) setStatus(content.helperMissingText(res), "error");
      else setStatus(res.error || "Download failed to start", "error", res.detail);
      return;
    }
    // Stay busy until the panel closes so a second click or Enter cannot queue it again
    const count = res.data && Array.isArray(res.data.jobs) ? res.data.jobs.length : 1;
    const capped = res.data && res.data.capped;
    if (capped) {
      // next is where the left-out videos start; it is capped + 1 only for a selection from 1
      const next = Number.isInteger(res.data.next) ? res.data.next : capped + 1;
      setStatus(`Added the first ${capped === 1 ? "video" : `${capped} videos`}, the most one download can queue. Download the rest as a range starting at ${next}.`, "success");
    } else {
      setStatus(count === 1 ? "Added to the queue" : `Added ${count} downloads to the queue`, "success");
    }
    // A capped list leaves longer to read the note
    setTimeout(() => {
      if (state && state.token === token) close();
    }, capped ? CLOSE_AFTER_SUCCESS_MS * 4 : CLOSE_AFTER_SUCCESS_MS);
  }

  /**
   * Save the panel's options as the default for one-click downloads.
   */
  async function saveDefault() {
    const options = currentOptions();
    // A height that isn't a standard step (a widescreen 1076p) saves as the step above it, which
    // -S res picks the same stream with; the stored settings hold standard steps only
    const steps = QUALITIES.filter((s) => s.value !== "best").map((s) => Number(s.value));
    if (options.quality !== "best" && !steps.includes(Number(options.quality))) {
      const above = steps.filter((step) => step >= Number(options.quality));
      options.quality = above.length ? String(Math.min(...above)) : "best";
    }
    const ok = await content.saveDefaults(options);
    if (state) setStatus(ok ? "Saved as default" : "Could not save the default", ok ? "success" : "error");
  }

  /**
   * Place the panel next to its anchor, below it or flipped above.
   *
   * The side is picked once per open (and again when the button moves) rather than on every
   * call. The panel opens with "Loading formats..." and changes height when /info fills in
   * the details; re-picking on that change would flip it to the other side of the button a
   * moment after opening. GROW_ROOM leaves space for growth when picking. On the chosen side the height is
   * capped to the room there, so the panel scrolls inside instead of covering the button, and
   * it stays attached to the button even when that scrolls off screen. Only when neither side
   * has MIN_ROOM is it clamped into the viewport over the button.
   *
   * Above the button the panel hangs from its bottom edge, so any shrink would move its top
   * (or, holding the top, open a gap over the button). Its height there never drops below the
   * tallest it has been since the side was picked or the user last changed a choice: the loaded
   * panel keeps the loading height, with the spare space at the bottom.
   */
  function position() {
    if (!state) return;
    const { anchor, ui } = state;
    if (!anchor.isConnected) {
      close();
      return;
    }
    const panel = ui.root;
    const vw = document.documentElement.clientWidth;
    const vh = window.innerHeight;
    const a = anchor.getBoundingClientRect();
    state.anchorRect = { top: a.top, left: a.left };
    const spaceBelow = vh - VIEWPORT_MARGIN - (a.bottom + ANCHOR_GAP);
    const spaceAbove = a.top - ANCHOR_GAP - VIEWPORT_MARGIN;
    const full = vh - VIEWPORT_MARGIN * 2;

    if (!state.side) {
      panel.style.maxHeight = `${full}px`;
      panel.style.minHeight = "";
      const needed = panel.getBoundingClientRect().height + GROW_ROOM;
      const side = spaceBelow >= needed || spaceBelow >= spaceAbove ? "below" : "above";
      // The height lock survives re-picking the same side (a scroll, YouTube moving the
      // button), or the loaded panel would shrink and its title drop
      if (side !== state.lastSide) state.minHeight = 0;
      state.side = side;
      state.lastSide = side;
    }
    // Capped to the viewport: with the button scrolled off the top, the room below it is
    // larger than the window
    const room = Math.min(state.side === "below" ? spaceBelow : spaceAbove, full);
    const cramped = room < MIN_ROOM;
    const maxHeight = cramped ? full : room;
    panel.style.maxHeight = `${maxHeight}px`;

    if (state.side === "above" && !cramped) {
      panel.style.minHeight = "";
      const natural = panel.getBoundingClientRect().height;
      state.minHeight = Math.min(Math.max(state.minHeight, natural), maxHeight);
      panel.style.minHeight = `${state.minHeight}px`;
    } else {
      panel.style.minHeight = "";
    }
    const p = panel.getBoundingClientRect();

    let left = a.left;
    if (left + p.width > vw - VIEWPORT_MARGIN) left = a.right - p.width;
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, vw - p.width - VIEWPORT_MARGIN));

    let top = state.side === "below" ? a.bottom + ANCHOR_GAP : a.top - ANCHOR_GAP - p.height;
    // A tiny window, the only case where the panel may cover the button
    if (cramped) top = Math.max(VIEWPORT_MARGIN, Math.min(top, vh - p.height - VIEWPORT_MARGIN));

    panel.style.left = `${Math.round(left)}px`;
    panel.style.top = `${Math.round(top)}px`;
  }

  /**
   * The button moved (page scroll, window resize, YouTube shifting its layout), so the side
   * is picked again from scratch.
   */
  function reposition() {
    if (!state) return;
    state.side = null;
    position();
  }

  /**
   * Page scrolls reposition the panel; scrolling inside the panel itself is left alone, or
   * scrolling a long panel could flip it to the other side of the button.
   * @param {Event} event - Scroll event, caught in the capture phase from any scroller.
   */
  function onScroll(event) {
    if (state && event.target instanceof Node && state.ui.root.contains(event.target)) return;
    reposition();
  }

  /**
   * Follow the button every frame while open. YouTube moves it without any scroll or resize
   * event (the player or description resizing, a banner closing), and the panel would end up
   * covering the button. One rect read per frame; it repositions only when the button moved.
   */
  function trackAnchor() {
    if (!state) return;
    const a = state.anchor.getBoundingClientRect();
    const last = state.anchorRect;
    if (!last || Math.abs(a.top - last.top) > 0.5 || Math.abs(a.left - last.left) > 0.5) reposition();
    trackFrame = requestAnimationFrame(trackAnchor);
  }

  /**
   * Keep wheel scrolling inside the panel. overscroll-behavior alone does not stop the page
   * scrolling once the panel hits its end (the panel is position: fixed over the page), so a
   * wheel turn the panel can't use any more is cancelled instead.
   * @param {WheelEvent} event - Wheel event on the panel.
   */
  function onWheel(event) {
    // Ctrl+wheel is page zoom, not a scroll
    if (!state || !event.deltaY || event.ctrlKey) return;
    const panel = state.ui.root;
    const atTop = panel.scrollTop <= 0;
    const atEnd = panel.scrollTop + panel.clientHeight >= panel.scrollHeight - 1;
    if ((event.deltaY < 0 && atTop) || (event.deltaY > 0 && atEnd)) event.preventDefault();
  }

  /**
   * Keep Tab focus inside the panel while it is open.
   * @param {KeyboardEvent} event - Keydown event.
   */
  function trapTab(event) {
    const focusable = [...state.ui.root.querySelectorAll("button, select, input, summary")].filter(
      (node) => !node.disabled && content.isVisible(node),
    );
    if (!focusable.length) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  /**
   * Close on Escape and trap Tab while focus is inside the panel.
   * @param {KeyboardEvent} event - Keydown event (capture phase on the document).
   */
  function onKeydown(event) {
    if (!state) return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close({ restoreFocus: true });
    } else if (event.key === "Tab" && state.ui.root.contains(document.activeElement)) {
      trapTab(event);
    }
  }

  /**
   * Close when the user presses anywhere outside the panel and its anchor.
   * @param {PointerEvent} event - Pointerdown event (capture phase on the document).
   */
  function onPointerDown(event) {
    if (!state) return;
    const path = event.composedPath();
    if (path.includes(state.ui.root) || path.includes(state.anchor)) return;
    close({ restoreFocus: false });
  }

  /**
   * Stop keystrokes typed inside the panel from reaching YouTube's document-level
   * shortcuts (k, f, m, arrows). Escape and Tab still bubble for the panel's own handling.
   * @param {KeyboardEvent} event - Key event.
   */
  function isolateKeys(event) {
    if (event.key !== "Escape" && event.key !== "Tab") event.stopPropagation();
  }

  /**
   * Wire control events for a freshly built panel.
   */
  function bindEvents() {
    const { ui } = state;
    const setOption = (key, value) => {
      state.options[key] = value;
      render();
    };
    ui.closeBtn.addEventListener("click", () => close({ restoreFocus: true }));
    // A choice the user makes can resize the panel (Extras opening, a preset switching tabs, a
    // max size showing its field), so above its button the height lock is dropped and the
    // panel follows; the next placement locks the new height. Cleared before the change is
    // drawn (on click, before Extras toggles, and on change in the capture phase), and the
    // style too: a shrink held by min-height never resizes the panel, so nothing re-places it.
    const unlockHeight = () => {
      state.minHeight = 0;
      ui.root.style.minHeight = "";
    };
    ui.extrasToggle.addEventListener("click", unlockHeight);
    ui.root.addEventListener("change", unlockHeight, true);
    ui.videoTab.addEventListener("click", () => {
      unlockHeight();
      setOption("kind", "video");
    });
    ui.audioTab.addEventListener("click", () => {
      unlockHeight();
      setOption("kind", "audio");
    });
    ui.quality.addEventListener("change", () => setOption("quality", ui.quality.value));
    ui.codec.addEventListener("change", () => setOption("codec", ui.codec.value));
    ui.container.addEventListener("change", () => setOption("container", ui.container.value));
    ui.audioFormat.addEventListener("change", () => setOption("audio_format", ui.audioFormat.value));
    ui.bitrate.addEventListener("change", () => setOption("audio_bitrate", ui.bitrate.value));
    ui.preset.addEventListener("change", () => {
      // Custom keeps every choice as it is; render puts the select back on what they match
      const chosen = presetOptions(ui.preset.value);
      if (chosen) {
        Object.assign(state.options, chosen);
        if ("max_size_mb" in chosen) state.sizeChoice = maxSizeChoice(chosen.max_size_mb);
      }
      render();
    });
    for (const key of METADATA_KEYS) {
      ui.metaChecks[key].addEventListener("change", () => setOption(key, ui.metaChecks[key].checked));
    }
    ui.maxSize.addEventListener("change", () => {
      state.sizeChoice = ui.maxSize.value;
      render();
      if (state.sizeChoice === MAX_SIZE_CUSTOM) ui.sizeInput.focus();
    });
    ui.sizeInput.addEventListener("input", () => {
      state.sizeTouched = true;
      render();
    });
    ui.sizeInput.addEventListener("keydown", (event) => {
      if (event.key === "Enter") download();
    });
    ui.downloadBtn.addEventListener("click", download);
    if (ui.wholeList) ui.wholeList.addEventListener("click", openWholeList);
    ui.saveBtn.addEventListener("click", saveDefault);
    ui.root.addEventListener("keydown", isolateKeys);
    ui.root.addEventListener("keyup", isolateKeys);
    ui.root.addEventListener("keypress", isolateKeys);

    if (ui.clipSection) {
      for (const input of [ui.clipStart, ui.clipEnd]) {
        input.addEventListener("input", render);
        input.addEventListener("keydown", (event) => {
          if (event.key === "Enter") download();
        });
      }
      ui.clipStartNow.addEventListener("click", () => useCurrentTime(ui.clipStart));
      ui.clipEndNow.addEventListener("click", () => useCurrentTime(ui.clipEnd));
    }

    if (state.mode === "list") {
      const onRadio = () => {
        render();
        if (ui.rangeRadio.checked) ui.rangeInput.focus();
      };
      ui.allRadio.addEventListener("change", onRadio);
      ui.rangeRadio.addEventListener("change", onRadio);
      ui.rangeInput.addEventListener("input", () => {
        state.rangeTouched = true;
        render();
      });
      ui.rangeInput.addEventListener("keydown", (event) => {
        if (event.key === "Enter") download();
      });
    }
  }

  /**
   * Swap the video panel for the list panel of the playlist the video is played from, on the
   * same button, as the playlist page's own button opens it. The video's choices are
   * remembered by close() as usual.
   */
  function openWholeList() {
    if (!state || state.busy || !state.listUrl) return;
    const { anchor, listUrl, onClose } = state;
    close();
    open({ anchor, url: listUrl, mode: "list", heading: "Download playlist", onClose });
  }

  /**
   * Store the open panel's choices under its URL: the options, the max size field, the clip
   * times and a list's range. The oldest entry goes once there are more than
   * {@link MEMORY_LIMIT}.
   */
  function remember() {
    const { ui } = state;
    memory.delete(state.url);
    memory.set(state.url, {
      // The raw choices, not currentOptions(), which swaps in MP4 while a max size is set
      options: Object.fromEntries(OPTION_KEYS.map((key) => [key, state.options[key]])),
      sizeChoice: state.sizeChoice,
      sizeInput: ui.sizeInput.value,
      clipStart: ui.clipSection ? ui.clipStart.value : "",
      clipEnd: ui.clipSection ? ui.clipEnd.value : "",
      range: state.mode === "list" && ui.rangeRadio.checked,
      rangeInput: state.mode === "list" ? ui.rangeInput.value : "",
    });
    if (memory.size > MEMORY_LIMIT) memory.delete(memory.keys().next().value);
  }

  /**
   * Put back the choices {@link remember} stored for the freshly opened panel's URL, before
   * its first render. render() still drops anything ffmpeg or /info rule out.
   */
  function recall() {
    const saved = memory.get(state.url);
    if (!saved) return;
    const { ui } = state;
    Object.assign(state.options, saved.options);
    state.sizeChoice = saved.sizeChoice;
    ui.sizeInput.value = saved.sizeInput;
    if (ui.clipSection) {
      ui.clipStart.value = saved.clipStart;
      ui.clipEnd.value = saved.clipEnd;
    }
    if (state.mode === "list") {
      ui.rangeRadio.checked = saved.range;
      ui.allRadio.checked = !saved.range;
      ui.rangeInput.value = saved.rangeInput;
    }
  }

  /**
   * Close the panel if open. Focus returns to the anchor when asked, or by default when it
   * was inside the panel; a pointer press elsewhere passes restoreFocus: false so the click
   * keeps its target. The focus never scrolls, since the panel follows the page scroll and
   * the anchor may be far off screen.
   * @param {{restoreFocus?: boolean}} [opts] - Return focus to the anchor.
   */
  function close(opts = {}) {
    if (!state) return;
    const { ui, anchor, onClose } = state;
    // A busy panel may already have queued its download (the reply can arrive after the
    // close), so only an idle panel is remembered
    if (!state.busy) remember();
    const hadFocus = opts.restoreFocus !== false && ui.root.contains(document.activeElement);
    state = null;
    ui.root.remove();
    document.removeEventListener("keydown", onKeydown, true);
    document.removeEventListener("pointerdown", onPointerDown, true);
    window.removeEventListener("resize", reposition);
    window.removeEventListener("scroll", onScroll, true);
    if (resizeObserver) resizeObserver.disconnect();
    resizeObserver = null;
    cancelAnimationFrame(trackFrame);
    anchor.setAttribute("aria-expanded", "false");
    if ((opts.restoreFocus || hadFocus) && anchor.isConnected) anchor.focus({ preventScroll: true });
    if (onClose) onClose();
  }

  /**
   * Open the panel next to a button. Opening for the anchor that is already open closes it.
   * @param {object} opts - Panel options.
   * @param {HTMLElement} opts.anchor - Button that toggles the panel; gets aria-expanded.
   * @param {string} opts.url - Canonical URL to download.
   * @param {"video"|"list"} [opts.mode] - Single video or playlist list.
   * @param {string} [opts.heading] - Heading shown until /info supplies the title.
   * @param {string|null} [opts.listUrl] - For a video played from a playlist, that playlist's URL:
   *   the panel then offers to download the whole playlist instead.
   * @param {() => void} [opts.onClose] - Called after the panel closes.
   */
  function open(opts) {
    if (state && state.anchor === opts.anchor) {
      close({ restoreFocus: true });
      return;
    }
    close();

    const mode = opts.mode === "list" ? "list" : "video";
    // On the video's own watch page or Short the title is already on screen, so the panel
    // keeps its one-line heading; from a card's menu elsewhere it names the video
    const ownPage = mode === "video" && Boolean(content.page.videoId) && content.videoIdFromUrl(opts.url) === content.page.videoId;
    const listUrl = mode === "video" ? opts.listUrl || null : null;
    const ui = buildPanel(mode, opts.heading || (mode === "list" ? "Download list" : "Download video"), listUrl);
    state = {
      token: ++idCounter,
      ui,
      mode,
      url: opts.url,
      listUrl,
      anchor: opts.anchor,
      // "below" or "above" the anchor; null until position() picks it
      side: null,
      // Side of the last pick, so a re-pick to the same side keeps minHeight
      lastSide: null,
      // Height the panel may not shrink below while above its button; see position()
      minHeight: 0,
      // Button position at the last placement, for trackAnchor
      anchorRect: null,
      onClose: opts.onClose,
      ownPage,
      options: { ...content.settings.defaults },
      info: null,
      ffmpeg: null,
      busy: false,
      rangeTouched: false,
      sizeChoice: maxSizeChoice(content.settings.defaults.max_size_mb),
      sizeTouched: false,
    };
    if (state.sizeChoice === MAX_SIZE_CUSTOM) ui.sizeInput.value = String(content.settings.defaults.max_size_mb);
    recall();

    bindEvents();
    setStatus("");
    render();
    // Hidden until the ResizeObserver's first callback below has placed it; that runs before
    // the first paint, after anything else that changed its height in the opening frame
    ui.root.style.visibility = "hidden";
    document.body.append(ui.root);
    opts.anchor.setAttribute("aria-expanded", "true");
    position();

    document.addEventListener("keydown", onKeydown, true);
    document.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("resize", reposition);
    window.addEventListener("scroll", onScroll, true);
    // Content changes (loaded details, Video/Audio tabs, hints) resize the panel; keep it placed
    // on its side. Runs after layout and before paint, so it never shows in a stale spot.
    resizeObserver = new ResizeObserver(() => {
      position();
      if (!state || state.ui !== ui || !ui.root.style.visibility) return;
      ui.root.style.visibility = "";
      // A hidden element can't take focus, so the first tab is focused once shown
      // preventScroll: a focus scroll would move the button and re-place the panel
      (state.options.kind === "audio" ? ui.audioTab : ui.videoTab).focus({ preventScroll: true });
    });
    resizeObserver.observe(ui.root);
    ui.root.addEventListener("wheel", onWheel, { passive: false });
    trackFrame = requestAnimationFrame(trackAnchor);

    loadInfo();
  }

  content.on("navigate", () => close());

  content.panel = {
    open,
    close,
    /**
     * Whether the panel is currently open for a given anchor.
     * @param {HTMLElement} anchor - Button to test.
     * @returns {boolean} True when that anchor owns the open panel.
     */
    isOpenFor(anchor) {
      return Boolean(state && state.anchor === anchor);
    },
  };
})();
