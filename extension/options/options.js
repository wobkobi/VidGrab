// Options page: edits the "settings" object in storage.local and tells the background to apply it.
const {constants} = YTDL;

const form = document.getElementById("form");
const saveStatus = document.getElementById("save-status");
const testStatus = document.getElementById("test-status");
const testButton = document.getElementById("test");
const ffmpegHint = document.getElementById("ffmpeg-hint");
const sizeHint = document.getElementById("size-hint");
const customSizeLabel = document.getElementById("max-size-custom");
const browseButton = document.getElementById("browse-folder");

const DEFAULT_FIELDS = ["kind", "quality", "codec", "container", "audio_format", "audio_bitrate"];
const SELECTOR_FIELDS = ["watchContainer", "watchInsertion", "shortsBar"];
// Whole-number settings and the names their range errors use
const NUMBER_FIELDS = {
  concurrency: "Parallel downloads",
  fragments: "Download speed-up",
  list_limit: "Videos listed in the panel",
  group_limit: "Most videos per download",
  keep_finished: "Finished downloads kept",
};
const SELECT_OPTIONS = {
  kind: constants.KINDS,
  quality: constants.QUALITIES,
  codec: constants.CODECS,
  container: constants.CONTAINERS,
  audio_format: constants.AUDIO_FORMATS,
  audio_bitrate: constants.AUDIO_BITRATES,
  max_size: constants.MAX_SIZES,
  preset: constants.DOWNLOAD_PRESETS,
  watchInsertion: constants.WATCH_INSERTIONS,
  file_exists: constants.FILE_EXISTS,
};

// ffmpeg availability from the last health check; null until known.
let hasFfmpeg = null;

/**
 * Look up a form control by id.
 * @param {string} id - Element id.
 * @returns {HTMLInputElement|HTMLSelectElement} The control.
 */
function field(id) {
  return document.getElementById(id);
}

/**
 * Set a status line's text and colour.
 * @param {HTMLElement} node - Status element.
 * @param {string} text - Message.
 * @param {"ok"|"bad"|""} [tone] - Colour class.
 */
function setStatus(node, text, tone = "") {
  node.textContent = text;
  node.className = tone ? `status ${tone}` : "status";
}

/**
 * Fill every select from its enum list in {@link constants}.
 */
function populateSelects() {
  for (const [id, list] of Object.entries(SELECT_OPTIONS)) {
    const select = field(id);
    for (const item of list) {
      const option = document.createElement("option");
      option.value = item.value;
      option.textContent = item.label;
      select.append(option);
    }
  }
}

/**
 * Add a checkbox per {@link constants.METADATA} choice, its description as the hint.
 */
function buildMetadataChecks() {
  const box = document.getElementById("metadata-checks");
  for (const {key, label, title} of constants.METADATA) {
    const input = document.createElement("input");
    input.type = "checkbox";
    input.id = key;
    input.name = key;
    const hint = document.createElement("span");
    hint.className = "hint";
    hint.id = `${key}-hint`;
    hint.textContent = title;
    const text = document.createElement("span");
    text.append(label, hint);
    const wrap = document.createElement("label");
    wrap.className = "check";
    wrap.append(input, text);
    box.append(wrap);
  }
}

/**
 * The metadata boxes as METADATA keys mapped to booleans. A box greyed out by the type or max
 * size shows unticked, but its choice is kept in data-wanted and saved as it was.
 * @returns {object} Current choices.
 */
function metadataChoices() {
  return Object.fromEntries(constants.METADATA.map(({key}) => [key, boxWanted(field(key))]));
}

/**
 * Whether a metadata box is chosen, counting the kept choice of a greyed-out one.
 * @param {HTMLInputElement} box - A metadata checkbox.
 * @returns {boolean} The choice.
 */
function boxWanted(box) {
  return box.disabled ? box.dataset.wanted === "true" : box.checked;
}

/**
 * Set a metadata box's choice, kept in data-wanted while the box is greyed out.
 * @param {HTMLInputElement} box - A metadata checkbox.
 * @param {boolean} on - The choice.
 */
function setBox(box, on) {
  box.dataset.wanted = String(on);
  box.checked = on && !box.disabled;
}

/**
 * Put the preset select on the preset the whole default download matches, or Custom. A Custom
 * size still waiting for a valid number counts as sized (1 MB, which no preset uses), as the
 * greyed boxes and the MP4 container already show it.
 */
function syncPreset() {
  const size = constants.maxSizeValue(field("max_size").value, field("max_size_custom").value);
  const options = {max_size_mb: size === null ? constants.LIMITS.max_size_mb.min : size, ...metadataChoices()};
  for (const key of DEFAULT_FIELDS) options[key] = field(key).value;
  field("preset").value = constants.presetMatch(options);
}

/**
 * Fill the form's default download from a preset; Custom leaves it as it is.
 * @param {string} value - A DOWNLOAD_PRESETS value.
 */
function applyPreset(value) {
  const options = constants.presetOptions(value);
  if (!options) return;
  // Let a video preset's container stand: updateDependentFields would put the one chosen before
  // a max size back. An audio preset keeps that choice for when Type goes back to Video.
  if ("container" in options) {
    const container = field("container");
    container.disabled = false;
    delete container.dataset.chosen;
  }
  for (const [key, on] of Object.entries(options)) {
    if (key === "max_size_mb") {
      field("max_size").value = constants.maxSizeChoice(on);
      field("max_size_custom").value = "";
    } else if (key.startsWith("embed_")) {
      setBox(field(key), on);
    } else {
      field(key).value = on;
    }
  }
  updateDependentFields();
}

/**
 * Disable the fields the other choices make meaningless (bitrate for M4A, container under a max
 * size) and warn when the chosen default needs ffmpeg but the backend reported none. Video and
 * audio fields stay editable whatever the type, since the panel starts from all of them.
 */
function updateDependentFields() {
  const kind = field("kind").value;
  field("audio_bitrate").disabled = field("audio_format").value !== "mp3";

  // A max size always saves MP4: show it in the disabled container select and put the
  // earlier choice back when the size is turned off
  const choice = field("max_size").value;
  const sized = kind === "video" && choice !== "0";
  const container = field("container");
  if (sized && !container.disabled) {
    container.dataset.chosen = container.value;
    container.value = "mp4";
  } else if (!sized && container.disabled) {
    container.value = container.dataset.chosen || container.value;
  }
  container.disabled = sized;
  customSizeLabel.hidden = choice !== constants.MAX_SIZE_CUSTOM;
  sizeHint.hidden = !sized;

  // Grey out the boxes the type or max size rules out, as the panel does, keeping the choice
  const blockedBy = {kind, max_size_mb: sized ? 1 : 0};
  for (const {key, title} of constants.METADATA) {
    const box = field(key);
    const wanted = boxWanted(box);
    const reason = constants.metadataBlocked(key, blockedBy);
    box.disabled = Boolean(reason);
    setBox(box, wanted);
    document.getElementById(`${key}-hint`).textContent = reason ? `${title}. ${reason}.` : title;
    box.closest(".check").classList.toggle("off", Boolean(reason));
  }

  const needs =
    constants.NEEDS_FFMPEG({
      kind,
      quality: field("quality").value,
      audio_format: field("audio_format").value,
      max_size_mb: choice === "0" ? 0 : 1,
    }) || constants.METADATA.some(({key}) => field(key).checked);
  ffmpegHint.hidden = !(needs && hasFfmpeg === false);
  ffmpegHint.textContent =
    "ffmpeg was not found. This default needs it (MP3, video above 720p, a max size or an embed). The helper sets ffmpeg up by itself; check the toolbar popup for setup errors, or pick 720p, M4A, no max size and no embeds.";
}

/**
 * Describe the chosen "When a file already exists" behaviour under its select.
 */
function updateFileExistsHint() {
  const choice = constants.FILE_EXISTS.find((item) => item.value === field("file_exists").value);
  document.getElementById("file-exists-hint").textContent = choice ? choice.title : "";
}

/**
 * Show the file settings only to a helper that applies them. While no helper has answered they
 * stay, since a helper that starts later gets them with each download.
 * @param {object|null} health - The helper's /health body, or null when it isn't running.
 */
function showFileHandling(health) {
  const supported = !health || health.file_handling === true;
  for (const node of document.querySelectorAll(".needs-file-handling")) node.hidden = !supported;
  document.getElementById("file-handling-hint").hidden = supported;
  browseButton.hidden = !(health && health.pick_folder === true);
}

/**
 * Ask the helper for its folder window and put the chosen folder in the field. Closing the
 * window changes nothing; Save still applies the choice.
 */
async function browseFolder() {
  browseButton.disabled = true;
  setStatus(saveStatus, "Choose a folder in the window that opened.");
  let res;
  try {
    res = await browser.runtime.sendMessage({type: "pickFolder"});
  } catch (err) {
    res = {ok: false, error: err.message};
  }
  browseButton.disabled = false;
  if (!res || !res.ok) {
    setStatus(saveStatus, `Could not open the folder window: ${(res && res.error) || "no response"}`, "bad");
    return;
  }
  const path = res.data && typeof res.data.path === "string" ? res.data.path : "";
  if (!path) {
    setStatus(saveStatus, "");
    return;
  }
  field("download_dir").value = path;
  setStatus(saveStatus, "Unsaved changes");
}

/**
 * Write a settings object into the form.
 * @param {object} settings - Full settings object.
 */
function fillForm(settings) {
  field("container").disabled = false;
  for (const key of DEFAULT_FIELDS) field(key).value = settings.defaults[key];
  const size = settings.defaults.max_size_mb;
  field("max_size").value = constants.maxSizeChoice(size);
  field("max_size_custom").value = field("max_size").value === constants.MAX_SIZE_CUSTOM ? String(size) : "";
  for (const {key} of constants.METADATA) {
    field(key).disabled = false;
    setBox(field(key), settings.defaults[key] === true);
  }
  for (const key of SELECTOR_FIELDS) field(key).value = settings.selectors[key];
  for (const key of Object.keys(NUMBER_FIELDS)) field(key).value = settings[key];
  field("cookies").checked = settings.cookies;
  field("notifications").checked = settings.notifications;
  field("auto_update").checked = settings.auto_update;
  field("file_exists").value = settings.file_exists;
  field("number_prefix").checked = settings.number_prefix;
  field("download_dir").value = settings.download_dir;
  updateFileExistsHint();
  updateDependentFields();
  syncPreset();
}

/**
 * Read the form into a settings object, or report the first invalid number.
 * @returns {{settings?: object, error?: string}} The validated settings or an error message.
 */
function readForm() {
  const numbers = {};
  for (const [key, name] of Object.entries(NUMBER_FIELDS)) {
    const value = Number(field(key).value);
    const {min, max} = constants.LIMITS[key];
    if (!Number.isInteger(value) || value < min || value > max) {
      return {error: `${name} must be a whole number from ${min} to ${max}.`};
    }
    numbers[key] = value;
  }
  const defaults = {};
  for (const key of DEFAULT_FIELDS) defaults[key] = field(key).value;
  const maxSize = constants.maxSizeValue(field("max_size").value, field("max_size_custom").value);
  if (maxSize === null) {
    const {min, max} = constants.LIMITS.max_size_mb;
    return {error: `Custom max size must be a whole number of MB from ${min} to ${max}.`};
  }
  defaults.max_size_mb = maxSize;
  const downloadDir = constants.parseFolder(field("download_dir").value);
  if (downloadDir === null) {
    return {error: `Download folder must be a full path without "..", such as D:\\Videos, or blank for your Downloads folder.`};
  }
  Object.assign(defaults, metadataChoices());
  const selectors = {};
  for (const key of SELECTOR_FIELDS) selectors[key] = field(key).value.trim();
  for (const key of ["watchContainer", "shortsBar"]) {
    try {
      document.querySelector(selectors[key]);
    } catch (err) {
      return {error: `"${selectors[key]}" is not a valid CSS selector.`};
    }
  }
  return {
    settings: constants.mergeSettings({
      // Built from the form, so it is current-version and a "first" placement is deliberate
      version: constants.SETTINGS_VERSION,
      defaults,
      selectors,
      ...numbers,
      cookies: field("cookies").checked,
      notifications: field("notifications").checked,
      auto_update: field("auto_update").checked,
      file_exists: field("file_exists").value,
      number_prefix: field("number_prefix").checked,
      download_dir: downloadDir,
    }),
  };
}

/**
 * Store settings and ask the background to push them to the backend.
 * @param {object} settings - Full settings object.
 * @param {string} doneText - Status text on success.
 */
async function persist(settings, doneText) {
  try {
    await browser.storage.local.set({settings});
  } catch (err) {
    setStatus(saveStatus, `Could not save: ${err.message}`, "bad");
    return;
  }
  fillForm(settings);
  let res;
  try {
    res = await browser.runtime.sendMessage({type: "settingsChanged"});
  } catch (err) {
    res = null;
  }
  if (res && res.ok && res.data && res.data.pushed) setStatus(saveStatus, doneText, "ok");
  else setStatus(saveStatus, `${doneText} The backend is not running; it gets these settings when it starts.`, "ok");
}

/**
 * Load stored settings into the form.
 */
async function load() {
  let stored;
  try {
    stored = (await browser.storage.local.get("settings")).settings;
  } catch (err) {
    setStatus(saveStatus, `Could not load settings: ${err.message}`, "bad");
  }
  fillForm(constants.mergeSettings(stored));
}

/**
 * Check the backend through the background script and describe the result.
 */
async function testBackend() {
  testButton.disabled = true;
  setStatus(testStatus, "Checking...");
  let res;
  try {
    res = await browser.runtime.sendMessage({type: "health"});
  } catch (err) {
    res = {ok: false, error: err.message};
  }
  testButton.disabled = false;
  if (!res || !res.ok) {
    setStatus(testStatus, (res && res.error) || "No response from the extension", "bad");
    return;
  }
  const health = res.data.health;
  if (!res.data.reachable || !health) {
    hasFfmpeg = null;
    updateDependentFields();
    showFileHandling(null);
    setStatus(
      testStatus,
      res.data.error || "Helper not running. Download the VidGrab helper, run it once, then restart Firefox.",
      "bad",
    );
    return;
  }
  hasFfmpeg = Boolean(health.ffmpeg);
  updateDependentFields();
  showFileHandling(health);
  const parts = [
    `Backend v${health.version} running`,
    `yt-dlp ${health.yt_dlp_version}${health.update_available ? ` (update to ${health.yt_dlp_latest} available)` : ""}`,
    health.ffmpeg ? "ffmpeg found" : constants.FFMPEG_MISSING,
  ];
  setStatus(testStatus, parts.join(" · "), health.ffmpeg ? "ok" : "bad");
}

form.addEventListener("change", (event) => {
  if (["kind", "quality", "audio_format", "max_size"].includes(event.target.id) || event.target.id.startsWith("embed_")) {
    if (event.target.id.startsWith("embed_")) setBox(event.target, event.target.checked);
    updateDependentFields();
  }
  if (event.target.id === "max_size" && event.target.value === constants.MAX_SIZE_CUSTOM) field("max_size_custom").focus();
  if (event.target.id === "preset") applyPreset(event.target.value);
  if (event.target.id === "file_exists") updateFileExistsHint();
  syncPreset();
  setStatus(saveStatus, "Unsaved changes");
});

form.addEventListener("submit", (event) => {
  event.preventDefault();
  const {settings, error} = readForm();
  if (error) {
    setStatus(saveStatus, error, "bad");
    return;
  }
  persist(settings, "Saved.");
});

// Fills the form only, like Reset selectors, so Save is still the step that changes anything
document.getElementById("reset").addEventListener("click", () => {
  fillForm(constants.mergeSettings(undefined));
  setStatus(saveStatus, "Defaults loaded. Save to apply.");
});

document.getElementById("reset-selectors").addEventListener("click", () => {
  for (const key of SELECTOR_FIELDS) field(key).value = constants.DEFAULT_SETTINGS.selectors[key];
  setStatus(saveStatus, "Selectors reset. Save to apply.");
});

testButton.addEventListener("click", testBackend);
browseButton.addEventListener("click", browseFolder);

populateSelects();
for (const option of field("preset").options) option.title = constants.presetSummary(option.value);
buildMetadataChecks();
document.getElementById("version").textContent = `v${browser.runtime.getManifest().version}`;
load().then(testBackend);
