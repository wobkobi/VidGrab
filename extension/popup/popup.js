// Toolbar popup: backend status and the live job list, fed by the background's jobsUpdated broadcasts.
const {constants, format} = YTDL;

const FINISHED = new Set(["complete", "error", "cancelled"]);
// Job actions sent at once by a card's Cancel all or Retry; see runGroupAction
const GROUP_ACTION_BATCH = 5;
// Set by renderJobs: the clear button clears failed cards, the only finished ones left
let clearFailed = false;
// Set by renderBackend: only a helper whose /health has remove_job knows DELETE /jobs/{id}
let canRemove = false;
const ACTION_LABELS = {
  pause: "Pause",
  resume: "Resume",
  cancel: "Cancel",
  retry: "Retry",
  open: "Open",
  reveal: "Show in folder",
  replace: "Replace",
  skip: "Skip",
  keep: "Keep both",
};
// Hover text for the decisions on a job waiting because its file already exists
const DECISION_TIPS = {
  replace: "Download it and replace the file that's there",
  skip: "Keep the file that's there and don't download",
  keep: "Download it and save it beside the file that's there, as a numbered copy",
};
const ACTIONS_BY_STATUS = {
  queued: ["cancel"],
  downloading: ["pause", "cancel"],
  processing: ["cancel"],
  paused: ["resume", "cancel"],
  waiting: ["replace", "skip", "keep", "cancel"],
  complete: ["open", "reveal"],
  error: ["retry"],
  cancelled: ["retry"],
};

const els = {
  dot: document.getElementById("status-dot"),
  title: document.getElementById("status-title"),
  meta: document.getElementById("status-meta"),
  start: document.getElementById("start-btn"),
  retry: document.getElementById("setup-btn"),
  update: document.getElementById("update-btn"),
  options: document.getElementById("options-btn"),
  message: document.getElementById("message"),
  jobs: document.getElementById("jobs"),
  empty: document.getElementById("empty"),
  summary: document.getElementById("summary"),
  clear: document.getElementById("clear-btn"),
};

// Rendered blocks keyed by group id (or "job:<id>" for single jobs) and rows keyed by job id.
// Rows are updated in place so a button under the cursor survives the once-a-second refresh.
const blocks = new Map();
const rows = new Map();
const busy = {start: false, update: false, setup: false};
let messageTimer = null;

/**
 * Send a runtime message to the background script.
 * @param {object} message - Message with a `type` field.
 * @returns {Promise<{ok: boolean, data?: any, error?: string}>} The background's response.
 */
async function send(message) {
  try {
    const res = await browser.runtime.sendMessage(message);
    return res || {ok: false, error: "No response from the extension"};
  } catch (err) {
    return {ok: false, error: (err && err.message) || "Extension error"};
  }
}

/**
 * Show a short message above the job list.
 * @param {string} text - Message text; empty hides it.
 * @param {"error"|"info"} [kind] - Colour of the side marker.
 */
function showMessage(text, kind = "error") {
  clearTimeout(messageTimer);
  els.message.textContent = text || "";
  els.message.className = kind === "info" ? "message info" : "message";
  els.message.hidden = !text;
  if (text) messageTimer = setTimeout(() => (els.message.hidden = true), 8000);
}

/**
 * Create an element with an optional class and text.
 * @param {string} tag - Tag name.
 * @param {string} [className] - Class attribute.
 * @param {string} [text] - Text content.
 * @returns {HTMLElement} The new element.
 */
function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

/**
 * Describe a job's output format, for example "MP4 1080p", "MP4 best ≤20 MB" or "MP3 192k".
 * A max size always produces MP4, whatever container the job asked for.
 * @param {object} options - Job options.
 * @returns {string} Short format tag.
 */
function formatTag(options) {
  if (!options) return "";
  if (options.kind === "audio") {
    const fmt = String(options.audio_format || "").toUpperCase();
    if (options.audio_format !== "mp3") return fmt;
    // "source" before the helper has resolved it to the source's rate
    return options.audio_bitrate === "source" ? `${fmt} source` : `${fmt} ${options.audio_bitrate}k`;
  }
  const quality = options.quality === "best" ? "best" : `${options.quality}p`;
  const maxSize = Number(options.max_size_mb) > 0 ? Number(options.max_size_mb) : 0;
  const container = maxSize ? "MP4" : String(options.container || "").toUpperCase();
  return maxSize ? `${container} ${quality} ≤${maxSize} MB` : `${container} ${quality}`;
}

// Common yt-dlp failures, reworded with what to do about them. yt-dlp's messages run to
// several lines with FAQ links; the full text stays on the row's tooltip. Age checks come
// before the generic sign-in match, since YouTube words both as "Sign in to confirm...".
// Newer helpers reword these themselves (core.JobErrorMessage, same wording), so this
// list is the fallback for older helpers.
const KNOWN_ERRORS = [
  [/confirm your age|inappropriate for some users|age[- ]restricted/i, "Age-restricted: turn on Use Firefox cookies in the add-on's settings"],
  [/not a bot|sign in to confirm/i, "YouTube wants a sign-in: turn on Use Firefox cookies in the add-on's settings"],
  [/private video/i, "Private video: turn on Use Firefox cookies if your account has access"],
  [/members[- ]only|join this channel/i, "Members-only: turn on Use Firefox cookies if your account is a member"],
  [
    /could not copy .*cookie|cookie.*(is )?locked|database is locked/i,
    "Close Firefox's other profiles or restart Firefox, then retry (couldn't read Firefox cookies)",
  ],
  [/premieres? in|live event will begin|will begin in/i, "Not out yet: an upcoming premiere or stream"],
  [/video unavailable|no longer available|has been removed/i, "Video unavailable"],
];

/**
 * Short form of a job's error message, for the row's meta line.
 * @param {string} [error] - Error from the backend.
 * @returns {string} A known error reworded, otherwise the error itself.
 */
function shortError(error) {
  if (!error) return "Download failed";
  const known = KNOWN_ERRORS.find(([pattern]) => pattern.test(error));
  return known ? known[1] : error;
}

/**
 * Build the status/progress line for a job.
 * @param {object} job - Job from the backend.
 * @returns {string} Meta text.
 */
function metaText(job) {
  const label = format.statusLabel(job.status);
  switch (job.status) {
    case "downloading": {
      if (format.isPreparing(job)) return "Preparing...";
      const parts = [format.percent(job.percent)];
      if (job.speed) parts.push(job.speed);
      const eta = format.eta(job.eta);
      if (eta) parts.push(`ETA ${eta}`);
      return parts.join(" · ");
    }
    case "processing":
      if (format.isConverting(job)) return format.convertingMeta(job);
      return job.kind === "audio" ? "Converting audio..." : "Merging video and audio...";
    // The helper reads the next queued videos' details while others download (older helpers
    // send no details), so these start without their own Preparing wait
    case "queued":
      if (job.details === "reading") return `${label} · Reading details...`;
      if (job.details === "ready") return `${label} · Ready`;
      return label;
    case "paused":
      return `${label} at ${format.percent(job.percent)}`;
    // The title and full bar already say it finished; the filename is on the Open button's
    // tooltip. A skipped one says why nothing downloaded.
    case "complete":
      return job.skipped === true ? "Already downloaded" : "";
    case "error":
      return shortError(job.error);
    default:
      return label;
  }
}

/**
 * Run a job action through the background and report failures.
 * @param {string} id - Job id.
 * @param {string} action - pause|resume|cancel|retry|open|reveal|remove, or replace|skip|keep
 *   for a job waiting because its file exists.
 * @param {HTMLButtonElement} button - Button to disable while the request runs.
 */
async function runAction(id, action, button) {
  button.disabled = true;
  const res = await send({type: "jobAction", id, action});
  button.disabled = false;
  if (!res.ok) showMessage(res.error);
}

/**
 * Create the DOM for one job row.
 * @param {string} id - Job id.
 * @returns {object} Row record with references to the parts that change.
 */
function createRow(id) {
  const row = {el: el("div", "job"), status: null};
  // A link only for its keyboard focus and hover cue: a click goes through showVideo
  row.title = el("a", "job-title");
  row.title.addEventListener("click", (event) => {
    event.preventDefault();
    if (row.url) showVideo(row.url);
  });
  row.channel = el("div", "job-channel muted small");
  row.tag = el("span", "tag");
  // Opens the format details; rows survive the refresh, so the choice stays while the popup is open
  row.more = el("button", "job-more");
  row.more.type = "button";
  row.more.append(el("span", "job-chevron"));
  row.more.addEventListener("click", () => setExpanded(row, !row.expanded));
  row.details = el("dl", "job-details muted small");
  row.details.id = `job-details-${id}`;
  row.more.setAttribute("aria-controls", row.details.id);
  // Forgets this one finished row; updateRow shows it only for a helper that has the route
  row.remove = el("button", "job-remove", "×");
  row.remove.type = "button";
  row.remove.title = "Remove from list";
  row.remove.setAttribute("aria-label", row.remove.title);
  row.remove.hidden = true;
  row.remove.addEventListener("click", () => runAction(id, "remove", row.remove));
  const head = el("div", "job-head");
  head.append(row.title, row.tag, row.more, row.remove);
  const bar = el("div", "bar");
  row.fill = el("span");
  bar.append(row.fill);
  row.meta = el("span", "job-meta muted small");
  row.actions = el("div", "actions");
  const foot = el("div", "job-foot");
  foot.append(row.meta, row.actions);
  row.el.append(head, row.channel, bar, foot, row.details);
  setExpanded(row, false);
  rows.set(id, row);
  return row;
}

/**
 * Show or hide a row's format details.
 * @param {object} row - Row record from {@link createRow}.
 * @param {boolean} expanded - True to show them.
 */
function setExpanded(row, expanded) {
  row.expanded = expanded;
  row.details.hidden = !expanded;
  row.el.classList.toggle("expanded", expanded);
  row.more.setAttribute("aria-expanded", String(expanded));
  row.more.title = expanded ? "Hide details" : "Show details";
  row.more.setAttribute("aria-label", row.more.title);
  if (expanded && row.job) renderDetails(row, row.job);
}

/**
 * The output container a job saves, as the format tag names it.
 * @param {object} options - Job options.
 * @returns {string} "MP4", "MKV", "MP3" or "M4A".
 */
function outputContainer(options) {
  if (options.kind === "audio") return String(options.audio_format || "").toUpperCase();
  return Number(options.max_size_mb) > 0 ? "MP4" : String(options.container || "").toUpperCase();
}

// Language names for dub tracks' codes ("es-US" > "American Spanish"), in the browser's language
const languageNames = (() => {
  try {
    return new Intl.DisplayNames(undefined, {type: "language"});
  } catch {
    return null;
  }
})();

/**
 * Name a language code, or return the code when the browser doesn't know it.
 * @param {string} code - BCP 47 code, such as "en" or "es-US".
 * @returns {string} The language's name.
 */
function languageName(code) {
  try {
    return (languageNames && languageNames.of(code)) || code;
  } catch {
    return code;
  }
}

/**
 * List the embeds a job asked for that go into its file, each with what it holds for the
 * tooltip. Subtitles, dubbed audio and chapters depend on the video, and one the video turns out
 * to have none of is left out. The helper reports dubs before the download starts, so once the
 * format is picked an unreported dub list means one track. Subtitles and chapters arrive just
 * after the format, so they count as missing only once the job has finished without them.
 * @param {object} job - Job from the backend.
 * @param {boolean} known - Whether yt-dlp has picked the format.
 * @returns {Array<Array<string>>} Label and tooltip ("" for none) per embed.
 */
function embedParts(job, known) {
  const options = job.options || {};
  const got = job.embedded || {};
  const parts = [];
  for (const {key, label} of constants.METADATA) {
    if (options[key] !== true || constants.metadataBlocked(key, options)) continue;
    if (key === "embed_subs") {
      const subs = got.subtitles;
      if (Array.isArray(subs) ? subs.length === 0 : FINISHED.has(job.status)) continue;
      parts.push([label, Array.isArray(subs) ? subs.join(", ") : ""]);
    } else if (key === "embed_dubs") {
      // One language is just the original: the video had no dubs the uploader recorded. With
      // no list, the dubs are unknown until the format is picked, and missing once it is or
      // once the job has ended without one.
      const dubs = got.dubs;
      if (Array.isArray(dubs) ? dubs.length < 2 : known || FINISHED.has(job.status)) continue;
      const names = Array.isArray(dubs) ? dubs.map((code, i) => languageName(code) + (i === 0 ? " (original)" : "")) : [];
      parts.push([label, names.join(", ")]);
    } else if (key === "embed_chapters") {
      const count = got.chapters;
      if (typeof count === "number" ? count < 1 : FINISHED.has(job.status)) continue;
      parts.push([label, typeof count === "number" ? `${count} chapter${count === 1 ? "" : "s"}` : ""]);
    } else {
      parts.push([label, ""]);
    }
  }
  return parts;
}

/**
 * Describe what a job downloads and how, for its details: the streams yt-dlp picked, the file
 * type and size, a size-limited job's re-encode, the clip and what gets embedded. A completed
 * job adds the file it saved, and a failed one yt-dlp's full error when the row shows a
 * shorter message.
 * @param {object} job - Job from the backend.
 * @returns {Array<Array<string|Array<Array<string>>>>} Label, text and an optional tooltip per
 *   line. The Embeds line's text is a list of label and tooltip pairs instead.
 */
function detailLines(job) {
  const lines = [];
  const options = job.options || {};
  const f = job.format;
  const known = Boolean(f && typeof f === "object");
  // A merged format id is the video's id then one per audio track, so "401+140-19+251-0" is
  // the original sound plus one dub
  const tracks = known && format.codecName(f.vcodec) && f.format_id ? String(f.format_id).split("+").length - 1 : 1;
  if (known) {
    const video = format.codecName(f.vcodec);
    if (video) {
      const parts = [video];
      if (f.width && f.height) parts.push(`${f.width}×${f.height}`);
      if (f.fps) parts.push(`${Math.round(f.fps * 100) / 100} fps`);
      if (f.dynamic_range && f.dynamic_range !== "SDR") parts.push(f.dynamic_range);
      const rate = format.bitrate(f.vbr);
      if (rate) parts.push(rate);
      lines.push(["Video", parts.join(" · ")]);
    }
    const audio = format.codecName(f.acodec);
    if (audio) {
      const parts = [audio];
      if (f.asr) parts.push(`${Math.round(f.asr / 100) / 10} kHz`);
      const layout = format.channels(f.audio_channels);
      if (layout) parts.push(layout);
      const rate = format.bitrate(f.abr);
      if (rate) parts.push(rate);
      if (tracks > 1) parts.push(`${tracks} tracks`);
      lines.push(["Audio", parts.join(" · "), tracks > 1 ? "The original sound first, then one track per dub" : ""]);
    }
    // The streams' own container, then the file's when the merge or conversion changes it
    const ext = String(f.ext || "").toUpperCase();
    const out = outputContainer(options);
    const parts = [];
    if (ext) parts.push(out && ext !== out ? `${ext} > ${out}` : ext);
    const size = f.filesize > 0 ? format.bytes(f.filesize) : "";
    if (size) parts.push(f.size_approx ? `~${size}` : size);
    const tip = size ? "Size before any conversion" + (f.size_approx ? ", estimated" : "") : "";
    if (parts.length) lines.push(["File", parts.join(" · "), tip]);
  } else if (f === undefined) {
    // A helper older than 2.12.0 sends no format field at all
    lines.push(["File", "Update the helper to see format details"]);
  } else {
    lines.push(["File", FINISHED.has(job.status) ? "Not known" : "Not picked yet"]);
  }

  const c = job.converted;
  if (c && typeof c === "object") {
    const parts = [c.codec === "av1" ? "AV1" : "H.264"];
    if (c.height) parts.push(`${c.height}p`);
    if (c.fps) parts.push(`up to ${Math.round(c.fps * 100) / 100} fps`);
    const videoRate = format.bitrate(c.video_kbps);
    if (videoRate) parts.push(`${videoRate} video`);
    const audioRate = format.bitrate(c.audio_kbps);
    if (audioRate) parts.push(`${audioRate} audio`);
    lines.push(["Converted", parts.join(" · "), c.encoder ? `Encoded with ${c.encoder}` : ""]);
  }

  const start = Number(options.clip_start) || 0;
  const end = Number(options.clip_end) || 0;
  if (start > 0 || end > 0) lines.push(["Clip", `${format.clock(start)}-${end > 0 ? format.clock(end) : "end"}`]);

  const embeds = embedParts(job, known);
  lines.push(["Embeds", embeds.length ? embeds : "Nothing"]);
  // A fallback the helper took instead of failing; older helpers never send one
  if (typeof job.warning === "string" && job.warning) lines.push(["Note", job.warning]);
  // Plain lines, not tooltips, so the name and yt-dlp's raw error can be selected and copied
  if (job.status === "waiting" && typeof job.existing === "string" && job.existing) {
    lines.push(["Already there", job.existing.split(/[\\/]/).pop()]);
  }
  if (job.status === "complete" && job.filename) lines.push(["Saved as", job.filename]);
  const raw = job.status === "error" && typeof job.detail === "string" ? job.detail.trim() : "";
  if (raw && raw !== metaText(job)) lines.push(["Error", raw]);
  return lines;
}

/**
 * Fill a row's details, rebuilding them only when their text changed, since the job list
 * refreshes every second.
 * @param {object} row - Row record from {@link createRow}.
 * @param {object} job - Job from the backend.
 */
function renderDetails(row, job) {
  const lines = detailLines(job);
  const key = JSON.stringify(lines);
  if (row.detailsKey === key) return;
  row.detailsKey = key;
  if (row.details.contains(tipTarget)) hideTip();
  row.details.replaceChildren(
    ...lines.flatMap(([label, text, tip]) => {
      const value = el("dd");
      if (Array.isArray(text)) {
        text.forEach(([part, partTip], i) => {
          if (i > 0) value.append(", ");
          value.append(partTip ? withTip(el("span", "", part), partTip) : part);
        });
      } else {
        value.textContent = text;
        if (tip) withTip(value, tip);
      }
      return [el("dt", "", label), value];
    }),
  );
}

// One tooltip for the details in place of the browser's own, whose tiny text is hard to read
// in a popup. It is fixed to the window, so the job list's scrolling can't clip it.
const tip = el("div", "tip");
tip.id = "detail-tip";
tip.setAttribute("role", "tooltip");
tip.hidden = true;
document.body.append(tip);
let tipTarget = null;

/**
 * Give a details item a tooltip, reachable by keyboard too.
 * @param {HTMLElement} node - The item.
 * @param {string} text - Tooltip text.
 * @returns {HTMLElement} The same item.
 */
function withTip(node, text) {
  node.dataset.tip = text;
  node.tabIndex = 0;
  return node;
}

/**
 * Show the tooltip for an item: above it, where the mouse pointer (which hangs down and right
 * from its tip) can't cover it, or below it when the popup has no room above. Below, it also
 * clears the pointer by the cursor's height. Shifted left as needed to stay inside the popup.
 * @param {HTMLElement} target - An element with a data-tip.
 * @param {number} [pointerY] - The pointer's y for a hover; absent for keyboard focus.
 */
function showTip(target, pointerY) {
  if (tipTarget === target) return;
  hideTip();
  tipTarget = target;
  tip.textContent = target.dataset.tip;
  tip.hidden = false;
  target.setAttribute("aria-describedby", tip.id);
  // From the corner, so its width is measured unwrapped rather than squeezed against an edge
  tip.style.left = "0px";
  tip.style.top = "0px";
  const box = target.getBoundingClientRect();
  const margin = 6;
  const gap = 6;
  // A cursor arrow is about 20px tall below its tip
  const cursor = 24;
  const left = Math.max(margin, Math.min(box.left, window.innerWidth - tip.offsetWidth - margin));
  const above = box.top - gap - tip.offsetHeight;
  const below = Math.max(box.bottom + gap, pointerY === undefined ? 0 : pointerY + cursor);
  const top = above >= margin ? above : Math.max(margin, Math.min(below, window.innerHeight - tip.offsetHeight - margin));
  tip.style.left = `${left}px`;
  tip.style.top = `${top}px`;
}

/** Hide the tooltip. */
function hideTip() {
  if (tipTarget) tipTarget.removeAttribute("aria-describedby");
  tipTarget = null;
  tip.hidden = true;
}

/**
 * Show or hide the tooltip for whatever the pointer or focus moved onto.
 * @param {Event} event - pointerover or focusin.
 */
function followTip(event) {
  const target = event.target instanceof Element ? event.target.closest("[data-tip]") : null;
  if (target) showTip(target, event.type === "pointerover" ? event.clientY : undefined);
  else hideTip();
}

document.addEventListener("pointerover", followTip);
document.addEventListener("focusin", followTip);
document.addEventListener("focusout", hideTip);
document.documentElement.addEventListener("pointerleave", hideTip);
// Capture, since scroll doesn't bubble: the job list scrolls inside the popup
document.addEventListener("scroll", hideTip, true);

/**
 * Bring up a job's video: switch to a tab already on it (in any window), or open it in a new tab.
 * @param {string} url - The job's video link.
 */
async function showVideo(url) {
  try {
    const id = format.videoId(url);
    const tabs = id ? await browser.tabs.query({url: "*://*.youtube.com/*"}) : [];
    const tab = tabs.find((t) => format.videoId(t.url) === id);
    if (tab) {
      await browser.tabs.update(tab.id, {active: true});
      await browser.windows.update(tab.windowId, {focused: true});
    } else {
      await browser.tabs.create({url});
    }
    window.close();
  } catch (err) {
    showMessage(`Couldn't open the video: ${(err && err.message) || err}`);
  }
}

/**
 * Update a job row in place; action buttons are rebuilt only when the status changes.
 * @param {object} row - Row record from {@link createRow}.
 * @param {object} job - Job from the backend.
 */
function updateRow(row, job) {
  // A single video has no title until yt-dlp has read the page; the link stays on hover. One
  // that ended before that (members-only, private) never gets one, so it shows its link.
  const pending = FINISHED.has(job.status) ? (job.url || "").replace(/^https?:\/\/(www\.)?/, "") : "";
  const title = job.title || job.filename || pending || "Getting video details...";
  const channel = typeof job.channel === "string" ? job.channel.trim() : "";
  row.title.textContent = title;
  row.url = /^https?:\/\//.test(job.url || "") ? job.url : "";
  if (row.url) {
    row.title.href = row.url;
    row.title.title = `${title}\nGo to the video`;
  } else {
    row.title.removeAttribute("href");
    row.title.title = title;
  }
  row.channel.textContent = channel;
  row.channel.title = channel;
  row.remove.hidden = !(canRemove && FINISHED.has(job.status));
  row.job = job;
  if (row.expanded) renderDetails(row, job);
  row.tag.textContent = formatTag(job.options);
  row.el.dataset.status = job.status;
  row.el.toggleAttribute("data-unavailable", format.isUnavailable(job));
  row.el.toggleAttribute("data-skipped", job.status === "complete" && job.skipped === true);
  const pct = job.status === "complete" ? 100 : Math.min(100, Math.max(0, Number(job.percent) || 0));
  row.fill.style.width = `${pct}%`;
  const meta = metaText(job);
  row.meta.textContent = meta;
  // A reworded error keeps yt-dlp's own text on hover
  row.meta.title = job.status === "error" ? job.detail || job.error || meta : meta;

  if (row.status === job.status) return;
  row.status = job.status;
  row.actions.replaceChildren();
  for (const action of ACTIONS_BY_STATUS[job.status] || []) {
    const button = el("button", "btn", ACTION_LABELS[action]);
    button.type = "button";
    if (action === "open" && job.filename) button.title = `Open ${job.filename}`;
    if (DECISION_TIPS[action]) button.title = DECISION_TIPS[action];
    button.addEventListener("click", () => runAction(job.id, action, button));
    row.actions.append(button);
  }
}

/**
 * Get or create the DOM block for a group (or a single ungrouped job).
 * @param {string} key - Block key.
 * @param {boolean} grouped - True for playlist groups.
 * @returns {object} Block record.
 */
function getBlock(key, grouped) {
  let block = blocks.get(key);
  if (block) return block;
  if (grouped) {
    block = {el: el("section", "group"), grouped: true, collapsed: null, actionsKey: ""};
    block.toggle = el("button", "group-toggle");
    block.toggle.type = "button";
    block.toggle.append(el("span", "group-chevron"), folderIcon());
    block.toggle.addEventListener("click", () => setCollapsed(block, !block.collapsed));
    block.title = el("span", "group-title");
    block.sub = el("span", "group-sub muted small");
    const text = el("div", "group-text");
    text.append(block.title, block.sub);
    const head = el("div", "group-head");
    head.append(block.toggle, text);
    // The group buttons sit beside the overall bar, like a finished row's, so the summary line
    // above keeps the full width
    const bar = el("div", "bar group-bar");
    block.fill = el("span");
    bar.append(block.fill);
    block.actions = el("div", "actions");
    const foot = el("div", "group-foot");
    foot.append(bar, block.actions);
    block.list = el("div", "group-list");
    block.el.append(head, foot, block.list);
  } else {
    block = {el: null, grouped: false};
  }
  blocks.set(key, block);
  return block;
}

/**
 * Folder icon for playlist groups, whose videos share a folder on disk.
 * @returns {SVGSVGElement} The icon.
 */
function folderIcon() {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  svg.classList.add("group-icon");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "M3 6.5A1.5 1.5 0 0 1 4.5 5h4.38a1.5 1.5 0 0 1 1.06.44L11.5 7h8A1.5 1.5 0 0 1 21 8.5v9a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 17.5z");
  svg.append(path);
  return svg;
}

/**
 * Show or hide a group's video rows.
 * @param {object} block - Group block from {@link getBlock}.
 * @param {boolean} collapsed - True to hide the rows.
 */
function setCollapsed(block, collapsed) {
  block.collapsed = collapsed;
  block.el.classList.toggle("collapsed", collapsed);
  block.list.hidden = collapsed;
  block.toggle.setAttribute("aria-expanded", String(!collapsed));
  block.toggle.title = collapsed ? "Show videos" : "Hide videos";
  block.toggle.setAttribute("aria-label", block.toggle.title);
}

/**
 * Whether Pause all stops a job. Queued items pause too, or the helper would start them as
 * the downloading ones stop; a job already processing is left to finish, as its row offers
 * no Pause either.
 * @param {object} job - Job from the backend.
 * @returns {boolean} True for a downloading or queued job.
 */
function pausable(job) {
  return job.status === "downloading" || job.status === "queued";
}

/**
 * Whether a group's retry button restarts a job. An unavailable video is left out, as it would
 * only fail again; its own row keeps a Retry for after turning on cookies or a VPN.
 * @param {object} job - Job from the backend.
 * @returns {boolean} True for a cancelled job, or one that failed for any other reason.
 */
function retryable(job) {
  return job.status === "cancelled" || (job.status === "error" && !format.isUnavailable(job));
}

/**
 * Run one action on several jobs of a group, for Pause all, Resume all, Cancel all, Retry
 * failed and the decisions for every waiting item (Replace all, Skip all, Keep all).
 * @param {Array<object>} jobs - Jobs to act on.
 * @param {string} action - Job action.
 * @param {HTMLButtonElement} button - Button to disable while the requests run.
 */
async function runGroupAction(jobs, action, button) {
  button.disabled = true;
  // A playlist can hold 2000 jobs. All at once, the requests queue behind Firefox's few
  // connections per host and the later ones time out, so they go GROUP_ACTION_BATCH at a time.
  // Running jobs are cancelled or paused last: stopping one frees a slot, which would start a
  // queued job only for its own cancel or pause to stop it moments later.
  const running = (job) => job.status === "downloading" || job.status === "processing";
  const stops = action === "cancel" || action === "pause";
  const order = stops ? [...jobs.filter((job) => !running(job)), ...jobs.filter(running)] : jobs;
  const results = [];
  for (let i = 0; i < order.length; i += GROUP_ACTION_BATCH) {
    const batch = order.slice(i, i + GROUP_ACTION_BATCH);
    results.push(...(await Promise.all(batch.map((job) => send({type: "jobAction", id: job.id, action})))));
  }
  button.disabled = false;
  // A 409 is a job that changed state since the last poll (finished, or paused by hand), so
  // the action no longer applies to it; only other failures are worth reporting
  const failed = results.find((res) => !res.ok && res.status !== 409);
  if (failed) showMessage(failed.error);
}

/**
 * Update a group's header: title, summary line, overall progress and the group-wide actions.
 * @param {object} block - Group block from {@link getBlock}.
 * @param {{title: string, jobs: Array<object>}} entry - Group from {@link groupJobs}.
 */
function updateGroup(block, entry) {
  const jobs = entry.jobs;
  const done = jobs.filter((job) => job.status === "complete");
  const unavailable = jobs.filter(format.isUnavailable).length;
  const errored = jobs.filter((job) => job.status === "error").length - unavailable;
  const cancelled = jobs.filter((job) => job.status === "cancelled").length;
  const active = jobs.filter((job) => constants.ACTIVE_STATUSES.includes(job.status));
  const waiting = jobs.filter((job) => job.status === "waiting");
  const running = jobs.some((job) => job.status === "downloading" || job.status === "processing");
  let tags = new Set(jobs.map((job) => formatTag(job.options)));
  // An MP3 list's rate differs per video once each resolves "source", so it shows as plain MP3
  if (tags.size > 1 && [...tags].every((tag) => tag.startsWith("MP3 "))) tags = new Set(["MP3"]);

  block.title.textContent = entry.title;
  block.title.title = entry.title;
  const parts = ["Playlist"];
  if (tags.size === 1) parts.push([...tags][0]);
  parts.push(`${done.length} of ${jobs.length} done`);
  if (errored) parts.push(`${errored} failed`);
  if (unavailable) parts.push(`${unavailable} unavailable`);
  if (cancelled) parts.push(`${cancelled} cancelled`);
  if (waiting.length) parts.push(`${waiting.length} already exist${waiting.length === 1 ? "s" : ""}`);
  block.sub.textContent = parts.join(" · ");
  block.el.classList.toggle("same-tag", tags.size === 1);

  // Done items count as full and failed, unavailable or cancelled ones as empty, so a finished
  // card missing some shows how much of the list actually arrived (2 of 3 > two-thirds)
  const total = jobs.reduce((sum, job) => {
    if (job.status === "complete") return sum + 100;
    if (FINISHED.has(job.status)) return sum;
    return sum + Math.min(100, Math.max(0, Number(job.percent) || 0));
  }, 0);
  block.fill.style.width = `${total / jobs.length}%`;
  // Unavailable videos alone don't make a card red: everything that could be saved was. With
  // nothing saved at all it takes the grey of a cancelled card, as green would read as success.
  let state = "active";
  if (!active.length) state = errored ? "error" : cancelled || !done.length ? "cancelled" : "complete";
  else if (!running && waiting.length) state = "waiting";
  else if (!running && active.every((job) => job.status === "paused" || job.status === "queued") && active.some((job) => job.status === "paused")) state = "paused";
  block.el.dataset.status = state;

  // Start finished groups folded so an old playlist doesn't fill the popup, but keep ones
  // with a real failure open so the error shows
  if (block.collapsed === null) setCollapsed(block, !active.length && !errored);

  // Buttons are rebuilt only when the set changes, so one under the cursor survives the refresh;
  // clicks read block.jobs, so they act on the latest state
  block.jobs = jobs;
  const labels = [];
  if (waiting.length) labels.push("replace", "skip", "keep");
  if (jobs.some(pausable)) labels.push("pause");
  if (jobs.some((job) => job.status === "paused")) labels.push("resume");
  if (active.length) labels.push("cancel");
  else if (jobs.some(retryable)) labels.push("retry");
  if (done.length) labels.push("reveal");
  // Retry's label names what it restarts, so the key covers that too
  const retryLabel = !errored ? "Retry cancelled" : cancelled ? "Retry all" : "Retry failed";
  const key = `${labels.join("|")}:${retryLabel}`;
  if (block.actionsKey === key) return;
  block.actionsKey = key;
  block.actions.replaceChildren(...labels.map((action) => groupButton(block, action, retryLabel)));
}

/**
 * Build one group-wide action button.
 * @param {object} block - Group block from {@link getBlock}.
 * @param {"pause"|"resume"|"cancel"|"retry"|"reveal"|"replace"|"skip"|"keep"} action - Pause
 *   every downloading or queued item, resume every paused one, cancel every active one, retry
 *   every {@link retryable} one, show the group's folder (through its first finished file), or
 *   make one decision for every item waiting because its file exists.
 * @param {string} retryLabel - Label for the retry button: Retry failed, Retry cancelled or Retry all.
 * @returns {HTMLButtonElement} The button.
 */
function groupButton(block, action, retryLabel) {
  const labels = {
    pause: "Pause all",
    resume: "Resume all",
    cancel: "Cancel all",
    retry: retryLabel,
    reveal: "Show folder",
    replace: "Replace all",
    skip: "Skip all",
    keep: "Keep all",
  };
  const button = el("button", "btn", labels[action]);
  button.type = "button";
  if (DECISION_TIPS[action]) button.title = `For every video whose file is already there: ${DECISION_TIPS[action].toLowerCase()}`;
  button.addEventListener("click", () => {
    const jobs = block.jobs || [];
    if (action === "reveal") {
      const done = jobs.find((job) => job.status === "complete");
      if (done) runAction(done.id, "reveal", button);
    } else if (action === "pause") {
      runGroupAction(jobs.filter(pausable), "pause", button);
    } else if (action === "resume") {
      runGroupAction(jobs.filter((job) => job.status === "paused"), "resume", button);
    } else if (DECISION_TIPS[action]) {
      runGroupAction(jobs.filter((job) => job.status === "waiting"), action, button);
    } else if (action === "cancel") {
      runGroupAction(jobs.filter((job) => constants.ACTIVE_STATUSES.includes(job.status)), "cancel", button);
    } else {
      runGroupAction(jobs.filter(retryable), "retry", button);
    }
  });
  return button;
}

/**
 * Place a child at a position, moving it only when it is not already there.
 * @param {HTMLElement} parent - Container.
 * @param {HTMLElement} child - Element to place.
 * @param {number} index - Target index.
 */
function placeAt(parent, child, index) {
  const current = parent.children[index];
  if (current !== child) parent.insertBefore(child, current || null);
}

/**
 * Group jobs by group_id, newest block first, jobs inside a group in playlist order.
 * @param {Array<object>} jobs - Jobs from the backend.
 * @returns {Array<{key: string, grouped: boolean, title: string, jobs: Array<object>}>} Ordered blocks.
 */
function groupJobs(jobs) {
  const byKey = new Map();
  for (const job of jobs) {
    const key = job.group_id ? `group:${job.group_id}` : `job:${job.id}`;
    let entry = byKey.get(key);
    if (!entry) {
      entry = {key, grouped: Boolean(job.group_id), title: job.group_title || "Playlist", jobs: [], newest: 0};
      byKey.set(key, entry);
    }
    entry.jobs.push(job);
    entry.newest = Math.max(entry.newest, Number(job.created_at) || 0);
  }
  const list = [...byKey.values()];
  for (const entry of list) entry.jobs.sort((a, b) => (a.created_at || 0) - (b.created_at || 0));
  return list.sort((a, b) => b.newest - a.newest);
}

/**
 * Render the job list, reusing existing rows and blocks.
 * @param {Array<object>} jobs - Jobs from the backend.
 */
function renderJobs(jobs) {
  const ordered = groupJobs(jobs);
  const seenBlocks = new Set();
  const seenRows = new Set();

  ordered.forEach((entry, index) => {
    seenBlocks.add(entry.key);
    const block = getBlock(entry.key, entry.grouped);
    let blockEl;
    if (entry.grouped) {
      updateGroup(block, entry);
      entry.jobs.forEach((job, i) => {
        seenRows.add(job.id);
        const row = rows.get(job.id) || createRow(job.id);
        updateRow(row, job);
        placeAt(block.list, row.el, i);
      });
      while (block.list.children.length > entry.jobs.length) block.list.lastElementChild.remove();
      blockEl = block.el;
    } else {
      const job = entry.jobs[0];
      seenRows.add(job.id);
      const row = rows.get(job.id) || createRow(job.id);
      updateRow(row, job);
      blockEl = row.el;
    }
    placeAt(els.jobs, blockEl, index);
  });

  while (els.jobs.children.length > ordered.length) els.jobs.lastElementChild.remove();
  for (const key of [...blocks.keys()]) if (!seenBlocks.has(key)) blocks.delete(key);
  for (const id of [...rows.keys()]) if (!seenRows.has(id)) rows.delete(id);

  const active = jobs.filter((job) => constants.ACTIVE_STATUSES.includes(job.status)).length;
  const finished = jobs.filter((job) => FINISHED.has(job.status)).length;
  els.empty.hidden = jobs.length > 0;
  // The helper clears whole cards, and keeps ones with a failure until asked again, so an
  // error is not cleared away unread. With only those left, the button clears them.
  const done = ordered.filter((block) => block.jobs.every((job) => FINISHED.has(job.status)));
  const failed = done.filter((block) => block.jobs.some((job) => job.status === "error"));
  clearFailed = failed.length > 0 && failed.length === done.length;
  els.clear.textContent = clearFailed ? "Clear failed" : "Clear finished";
  els.clear.disabled = done.length === 0;
  els.summary.textContent = jobs.length ? `${active} active · ${finished} finished` : "";
  // A removed row fires no focusout, so its tooltip would stay up
  if (tipTarget && !tipTarget.isConnected) hideTip();
}

/**
 * Show the helper download instruction in the meta line, as a link when
 * {@link constants.HELPER_URL} is set and as plain text otherwise.
 * @param {string} text - Instruction text.
 */
function renderHelperLink(text) {
  if (!constants.HELPER_URL) {
    els.meta.textContent = text;
  } else {
    const link = el("a", "", text);
    link.href = constants.HELPER_URL;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    els.meta.replaceChildren(link);
  }
  els.meta.title = text;
}

/**
 * Render the backend status line.
 * @param {{reachable: boolean|null, health: object|null, error?: string|null, code?: string|null, detail?: string|null}} backend - Backend state; reachable is null while it starts.
 */
function renderBackend(backend) {
  const health = backend && backend.reachable ? backend.health : null;
  els.dot.className = health ? "dot ok" : "dot bad";
  const setup = health ? format.setupStatus(health) : null;
  canRemove = Boolean(health && health.remove_job === true);
  // Only a helper that reports setup_retry has POST /setup
  els.retry.hidden = !(setup && setup.state === "error" && health.setup_retry === true);
  els.retry.disabled = busy.setup;
  els.retry.textContent = busy.setup ? "Retrying..." : "Try again";
  if (!health) {
    const starting = busy.start || (backend && backend.reachable === null);
    const missing = !starting && backend && backend.code === constants.HELPER_MISSING;
    els.start.hidden = starting;
    els.start.disabled = busy.start;
    els.start.textContent = missing ? "Check again" : "Start";
    els.update.hidden = true;
    if (missing) {
      els.title.textContent = backend.error || constants.HELPER_MISSING_ERROR;
      renderHelperLink(backend.detail || constants.HELPER_MISSING_DETAIL);
      return;
    }
    els.title.textContent = starting ? "Starting backend..." : "Backend not running";
    els.meta.textContent = starting ? "" : (backend && backend.error) || "Run the VidGrab helper once and restart Firefox.";
    els.meta.title = els.meta.textContent;
    return;
  }
  els.start.hidden = true;
  // First-run setup: the background refreshes /health every 2s and rebroadcasts progress
  if (setup) {
    els.dot.className = setup.state === "error" ? "dot bad" : "dot busy";
    els.title.textContent = setup.state === "error" ? "Setting up yt-dlp and ffmpeg failed" : setup.text;
    // The title already says setup failed, so the meta line gives only the reason
    els.meta.textContent = setup.state === "error" ? setup.message : "Downloads can start once setup finishes.";
    // The raw error behind the helper's plain message, which older helpers don't send
    els.meta.title = (setup.state === "error" && setup.detail) || els.meta.textContent;
    els.update.hidden = true;
    return;
  }
  els.update.hidden = !health.update_available && !busy.update;
  els.update.disabled = busy.update;
  els.update.textContent = busy.update ? "Updating..." : "Update";
  els.update.title = health.yt_dlp_latest ? `Update yt-dlp to ${health.yt_dlp_latest}` : "Update yt-dlp";
  // Downloads still work with an old helper, so this warns rather than blocks
  if (constants.helperOutdated(health.version)) {
    els.dot.className = "dot busy";
    els.title.textContent = `Helper out of date (v${health.version})`;
    renderHelperLink(`Download helper ${constants.MIN_HELPER_VERSION} or newer and run it once`);
    return;
  }
  els.title.textContent = `Backend running (v${health.version})`;
  const parts = [`yt-dlp ${health.yt_dlp_version}`];
  parts.push(health.ffmpeg ? "ffmpeg found" : constants.FFMPEG_MISSING);
  els.meta.textContent = parts.join(" · ");
  els.meta.title = els.meta.textContent;
}

/**
 * Render a full state snapshot from the background.
 * @param {{jobs: Array<object>, backend: object}} data - Jobs and backend state.
 */
function render(data) {
  renderBackend(data.backend);
  renderJobs(Array.isArray(data.jobs) ? data.jobs : []);
}

els.options.addEventListener("click", () => {
  browser.runtime.openOptionsPage();
  window.close();
});

els.start.addEventListener("click", async () => {
  busy.start = true;
  renderBackend({reachable: false});
  const res = await send({type: "ensureBackend"});
  busy.start = false;
  if (!res.ok) showMessage(res.error);
  else if (res.data.code === constants.HELPER_MISSING) showMessage("Still not found. Run the helper, then check again.");
  else if (!res.data.reachable) showMessage(res.data.error || "Backend did not start. Check that the VidGrab helper is installed.");
  renderBackend(res.ok ? res.data : {reachable: false});
});

els.retry.addEventListener("click", async () => {
  busy.setup = true;
  els.retry.disabled = true;
  els.retry.textContent = "Retrying...";
  const res = await send({type: "retrySetup"});
  busy.setup = false;
  if (!res.ok) showMessage(res.error);
  const latest = await send({type: "getJobs"});
  if (latest.ok) render(latest.data);
});

els.update.addEventListener("click", async () => {
  busy.update = true;
  els.update.disabled = true;
  els.update.textContent = "Updating...";
  const res = await send({type: "updateYtDlp"});
  busy.update = false;
  if (!res.ok) showMessage(res.error);
  else if (res.data && res.data.updated) showMessage(`yt-dlp updated to ${res.data.version}`, "info");
  else showMessage("yt-dlp is already up to date", "info");
  const latest = await send({type: "getJobs"});
  if (latest.ok) render(latest.data);
});

els.clear.addEventListener("click", async () => {
  els.clear.disabled = true;
  const res = await send({type: "clearFinished", failed: clearFailed});
  if (!res.ok) {
    showMessage(res.error);
    els.clear.disabled = false;
  }
});

browser.runtime.onMessage.addListener((message) => {
  if (message && message.type === "jobsUpdated") render(message);
});

send({type: "getJobs"}).then((res) => {
  if (res.ok) render(res.data);
  else showMessage(res.error);
  // Refresh health in the background; any change arrives as jobsUpdated.
  send({type: "health"});
});
