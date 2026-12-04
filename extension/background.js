// Background script: the only HTTP client of the backend. Routes runtime messages, polls
// the job queue, broadcasts jobsUpdated, drives the badge and desktop notifications.
const {constants, api, format} = YTDL;

const NATIVE_HOST = "vidgrab";
const POLL_ACTIVE_MS = 1000;
// Poll (and refresh /health) this often while the helper downloads yt-dlp and ffmpeg
const POLL_SETUP_MS = 2000;
const POLL_IDLE_MS = 30000;
// While the helper isn't installed, look for it this often, so running the installer is picked
// up without a Firefox restart or a click. A missing native host fails on a registry lookup,
// so the check is cheap.
const POLL_MISSING_MS = 3000;
const HEALTH_REFRESH_MS = 30000;
const START_RETRY_MS = 5000;
const START_TIMEOUT_MS = 30000;
const INFO_TTL_MS = 10 * 60 * 1000;
const INFO_CACHE_MAX = 50;
// Minimum gap between native-host token requests triggered by a rejected token
const TOKEN_RETRY_MS = 10000;
const NOTIFICATION_PREFIX = "ytdl-job:";
const GROUP_NOTIFICATION_PREFIX = "ytdl-group:";
const WAIT_NOTIFICATION_PREFIX = "ytdl-wait:";
// One id for the link menu's replies, so a second click replaces the last one
const QUICK_NOTIFICATION_ID = "ytdl-quick";
const LINK_MENU_ID = "download-link";
// Links the link menu item shows on; playlist pages don't match, and videoLink checks the rest
const VIDEO_LINK_PATTERNS = ["*://*.youtube.com/watch*", "*://youtu.be/*", "*://*.youtube.com/shorts/*", "*://*.youtube.com/live/*", "*://*.youtube.com/embed/*"];
const NO_TOKEN_ERROR = "Could not get the backend key from the VidGrab helper. Run the helper once and restart Firefox.";
const FOREIGN_ERROR = "Another program is using the helper's port and is not the VidGrab helper.";
const JOB_ACTIONS = new Set(["pause", "resume", "cancel", "retry", "open", "reveal", "remove", "replace", "skip", "keep"]);
// The decisions for a job waiting because its file already exists (POST /jobs/{id}/resolve)
const RESOLVE_ACTIONS = new Set(["replace", "skip", "keep"]);
const ACTIVE = new Set(constants.ACTIVE_STATUSES);

// `code` names a known failure the UI handles specially (constants.HELPER_MISSING), with
// `detail` as the user-facing next step.
const state = {jobs: [], backend: {reachable: false, health: null, error: null, code: null, detail: null}};
// True while ensureBackend runs (and before the first attempt), so the UI can say
// "Starting backend..." instead of "Backend not running" during a normal start.
let backendStarting = true;
let settings = constants.mergeSettings(undefined);
let lastBroadcast = "";
let lastBadge = null;
// Status per job id from the previous poll; null until the first poll so jobs that
// finished before the browser started do not raise notifications.
let lastStatuses = null;
// Jobs already notified for their current finish, so no code path can notify one twice
const notified = new Set();
const NOTIFIED_MAX = 1000;
let lastHealthAt = 0;
let pollTimer = null;
let polling = false;
let pollQueued = false;
let ensurePromise = null;
let tokenPromise = null;
let lastTokenAt = 0;
// Code from the last failed native host call (constants.nativeErrorCode), null after a reply
let nativeError = null;
let autoUpdateTried = false;
let autoUpdateChecking = false;
const infoCache = new Map();

/**
 * Wait for a number of milliseconds.
 * @param {number} ms - Delay in milliseconds.
 * @returns {Promise<void>} Resolves after the delay.
 */
function delay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Count jobs that are queued, running or paused.
 * @param {Array<{status: string}>} jobs - Jobs to count.
 * @returns {number} Number of active jobs.
 */
function activeCount(jobs) {
  return jobs.filter((job) => ACTIVE.has(job.status)).length;
}

/**
 * Snapshot the backend state in the shape the runtime messages use. `reachable` is null
 * while a start attempt is still running, `error` explains a known cause of failure and
 * `code`/`detail` mark the helper_missing case.
 * @returns {{reachable: boolean|null, health: object|null, error: string|null, code: string|null, detail: string|null}} Copy of the backend state.
 */
function backendSnapshot() {
  const reachable = state.backend.reachable ? true : backendStarting ? null : false;
  const {health, error} = state.backend;
  return {reachable, health, error, code: state.backend.code || null, detail: state.backend.detail || null};
}

/**
 * Whether the backend is still downloading yt-dlp and ffmpeg on first run.
 * @returns {boolean} True while /health.tools.state is "installing".
 */
function toolsInstalling() {
  const setup = state.backend.reachable ? format.setupStatus(state.backend.health) : null;
  return Boolean(setup && setup.state === "installing");
}

/**
 * Ask the native host for the install token. Any command other than "ping" also makes the
 * host start the backend when it is down. Concurrent callers share one request.
 * @returns {Promise<boolean>} True when the host supplied a token.
 */
function requestToken() {
  if (!tokenPromise) {
    tokenPromise = callNativeHost().finally(() => {
      tokenPromise = null;
    });
  }
  return tokenPromise;
}

/**
 * Body of {@link requestToken}.
 * @returns {Promise<boolean>} True when the host supplied a token.
 */
async function callNativeHost() {
  lastTokenAt = Date.now();
  try {
    const reply = await browser.runtime.sendNativeMessage(NATIVE_HOST, {command: "start"});
    nativeError = null;
    if (reply && reply.status === "error") console.warn("[yt-dl] Native host:", reply.detail);
    if (!reply || typeof reply.token !== "string" || !reply.token) return false;
    api.setToken(reply.token);
    api.setPort(reply.port);
    return true;
  } catch (err) {
    nativeError = constants.nativeErrorCode(err);
    console.warn("[yt-dl] Native host unavailable:", err && err.message);
    return false;
  }
}

/**
 * Let the window of a file the helper opens next come to the front. The helper's server has
 * no right to take the foreground on Windows, so a player or Explorer window it opens would
 * stay behind Firefox; the native host, freshly started by Firefox, can grant that right.
 * Failures are ignored: the file still opens, just in the background.
 * @returns {Promise<void>} Resolves once the host has answered or failed.
 */
async function allowForeground() {
  try {
    await browser.runtime.sendNativeMessage(NATIVE_HOST, {command: "foreground"});
  } catch (err) {
    console.warn("[yt-dl] Could not allow the foreground:", err && err.message);
  }
}

/**
 * Run an API call and, when the backend rejects the token, fetch it again from the native
 * host and retry once. Token refetches are spaced at least {@link TOKEN_RETRY_MS} apart.
 * @param {() => Promise<object>} call - API call returning {ok, data} or {ok: false, error, status}.
 * @returns {Promise<object>} The API result.
 */
async function authed(call) {
  const res = await call();
  if (res.status !== 401 || Date.now() - lastTokenAt < TOKEN_RETRY_MS) return res;
  return (await requestToken()) ? call() : res;
}

/**
 * Read settings from storage.local and merge them over the defaults.
 * @returns {Promise<object>} The full settings object.
 */
async function loadSettings() {
  try {
    const stored = await browser.storage.local.get("settings");
    settings = constants.mergeSettings(stored.settings);
  } catch (err) {
    console.warn("[yt-dl] Could not read settings:", err);
  }
  return settings;
}

/**
 * Send the backend-relevant settings to PUT /settings.
 * @returns {Promise<boolean>} True when the backend accepted them.
 */
async function pushSettings() {
  const res = await authed(() =>
    api.putSettings({
      concurrency: settings.concurrency,
      fragments: settings.fragments,
      cookies: settings.cookies,
      auto_update: settings.auto_update,
      // Helpers before 2.10.0 ignore these and keep 200, 1000 and 500
      list_limit: settings.list_limit,
      group_limit: settings.group_limit,
      keep_finished: settings.keep_finished,
    }),
  );
  if (!res.ok) console.warn("[yt-dl] Could not push settings:", res.error);
  return res.ok;
}

/**
 * Run the yt-dlp update once per browser session when the backend reports one, the
 * setting allows it and nothing is downloading. Jobs are re-fetched first because the
 * cached list can be stale when the backend has only just come up.
 */
async function maybeAutoUpdate() {
  const health = state.backend.health;
  if (autoUpdateTried || autoUpdateChecking || !settings.auto_update || !health || !health.update_available) return;
  autoUpdateChecking = true;
  try {
    const jobs = await authed(() => api.listJobs());
    if (!jobs.ok || activeCount((jobs.data && jobs.data.jobs) || []) > 0) return;
    autoUpdateTried = true;
    const res = await authed(() => api.update());
    if (!res.ok) console.warn("[yt-dl] yt-dlp auto-update failed:", res.error);
  } finally {
    autoUpdateChecking = false;
  }
  await refreshHealth();
  publish();
}

/**
 * Fetch /health and update the backend state. The answer only counts when its proof
 * shows it knows the install token, so nothing (the token included) is sent to a program
 * squatting on the port. A down > up transition pushes settings and checks for a yt-dlp
 * update (without blocking the caller on the update itself).
 * @returns {Promise<{reachable: boolean|null, health: object|null, error: string|null}>} The new backend state.
 */
async function refreshHealth() {
  const wasReachable = state.backend.reachable;
  lastHealthAt = Date.now();
  if (!api.hasToken()) {
    state.backend =
      nativeError === constants.HELPER_MISSING
        ? {
            reachable: false,
            health: null,
            error: constants.HELPER_MISSING_ERROR,
            code: constants.HELPER_MISSING,
            detail: constants.HELPER_MISSING_DETAIL,
          }
        : {reachable: false, health: null, error: NO_TOKEN_ERROR};
    return backendSnapshot();
  }
  const nonce = api.newNonce();
  const res = await api.health(nonce);
  if (!res.ok || !res.data) {
    state.backend = {reachable: false, health: null, error: null};
    return backendSnapshot();
  }
  if (!(await api.verifyProof(nonce, res.data.proof))) {
    state.backend = {reachable: false, health: null, error: FOREIGN_ERROR};
    return backendSnapshot();
  }
  const health = {...res.data};
  delete health.proof;
  state.backend = {reachable: true, health, error: null};
  if (!wasReachable) await pushSettings();
  maybeAutoUpdate().catch((err) => console.warn("[yt-dl] Auto-update check failed:", err));
  return backendSnapshot();
}

/**
 * Ask the native host for the token (which also starts the backend), then retry /health
 * every 5s for up to 30s. Concurrent callers share one attempt.
 * @returns {Promise<{reachable: boolean|null, health: object|null, error: string|null}>} The backend state afterwards.
 */
function ensureBackend() {
  if (!ensurePromise) {
    backendStarting = true;
    publish();
    ensurePromise = startBackend()
      .finally(() => {
        ensurePromise = null;
        backendStarting = false;
        publish();
      })
      .then(() => backendSnapshot());
  }
  return ensurePromise;
}

/**
 * Body of {@link ensureBackend}.
 */
async function startBackend() {
  if (api.hasToken() && (await refreshHealth()).reachable) return;
  await requestToken();
  const deadline = Date.now() + START_TIMEOUT_MS;
  while (Date.now() < deadline) {
    const backend = await refreshHealth();
    // Without a token, or with the port taken by something else, waiting cannot help
    if (backend.reachable || backend.error) break;
    await delay(START_RETRY_MS);
  }
  poll();
}

/**
 * Raise a desktop notification for a job that just completed or failed.
 * @param {object} job - Job from GET /jobs.
 */
function notifyJob(job) {
  if (!settings.notifications) return;
  // At most one notification per finish; handleTransitions forgets a job once it runs again
  if (notified.has(job.id)) return;
  if (notified.size >= NOTIFIED_MAX) notified.clear();
  notified.add(job.id);
  console.info(`[yt-dl] Notifying ${job.status} for job ${job.id}`);
  const name = job.title || job.filename || job.url;
  const done = job.status === "complete";
  browser.notifications
    .create(NOTIFICATION_PREFIX + job.id, {
      type: "basic",
      iconUrl: browser.runtime.getURL("icons/icon-96.png"),
      title: done ? "Download complete" : "Download failed",
      message: done ? `${name}\nClick to show in folder.` : `${name}\n${job.error || "Unknown error"}`,
    })
    .catch((err) => console.warn("[yt-dl] Notification failed:", err));
}

/**
 * Raise one summary notification for a playlist group that has just finished.
 * @param {{id: string, title: string, jobs: Array<object>}} group - The group and all its jobs.
 */
function notifyGroup(group) {
  if (!settings.notifications) return;
  const done = group.jobs.filter((job) => job.status === "complete").length;
  const failed = group.jobs.filter((job) => job.status === "error").length;
  const summary = `Downloaded ${done} of ${group.jobs.length}${failed ? `, ${failed} failed` : ""}.`;
  browser.notifications
    .create(GROUP_NOTIFICATION_PREFIX + group.id, {
      type: "basic",
      iconUrl: browser.runtime.getURL("icons/icon-96.png"),
      title: failed ? "Downloads finished with errors" : "Downloads complete",
      message: done ? `${group.title}\n${summary} Click to show in folder.` : `${group.title}\n${summary}`,
    })
    .catch((err) => console.warn("[yt-dl] Notification failed:", err));
}

/**
 * Raise a notification that downloads are waiting because their files already exist. The
 * decision itself is made in the popup.
 * @param {string} id - Notification id: {@link WAIT_NOTIFICATION_PREFIX} and the job or group id.
 * @param {string} name - The video's or playlist's title.
 * @param {number} count - How many of its downloads are waiting.
 */
function notifyWaiting(id, name, count) {
  if (!settings.notifications) return;
  console.info(`[yt-dl] Notifying ${count} waiting for ${id}`);
  const what = count > 1 ? `${count} files are already in the folder.` : "The file is already in the folder.";
  browser.notifications
    .create(WAIT_NOTIFICATION_PREFIX + id, {
      type: "basic",
      iconUrl: browser.runtime.getURL("icons/icon-96.png"),
      title: count > 1 ? "Files need a decision" : "A file needs a decision",
      message: `${name}\n${what} Open VidGrab to replace, skip or keep both.`,
    })
    .catch((err) => console.warn("[yt-dl] Notification failed:", err));
}

/**
 * Notify on transitions into complete or error since the previous poll, including jobs
 * that appeared and finished between two polls. Single videos notify per job; a playlist
 * group notifies once, when its last active item finishes, so a long list does
 * not flood the notification centre.
 *
 * A job that starts waiting for a decision about an existing file notifies too. A playlist
 * group raises one such notification for each batch: none while it already had a waiting job
 * at the previous poll, so items stopping one after another don't each raise their own.
 * @param {Array<object>} jobs - Jobs from the current poll.
 */
function handleTransitions(jobs) {
  const next = new Map(jobs.map((job) => [job.id, job.status]));
  if (lastStatuses) {
    const groups = new Map();
    for (const job of jobs) {
      if (ACTIVE.has(job.status)) notified.delete(job.id);
      const prev = lastStatuses.get(job.id);
      const finishedNow = prev !== job.status && (job.status === "complete" || job.status === "error");
      const waitingNow = prev !== "waiting" && job.status === "waiting";
      if (!job.group_id) {
        if (finishedNow) notifyJob(job);
        if (waitingNow) notifyWaiting(job.id, job.title || job.url, 1);
        continue;
      }
      let group = groups.get(job.group_id);
      if (!group) {
        group = {id: job.group_id, title: job.group_title || "Playlist", jobs: [], finishedNow: false, waitingNow: false, waitedBefore: false};
        groups.set(job.group_id, group);
      }
      group.jobs.push(job);
      if (finishedNow) group.finishedNow = true;
      if (waitingNow) group.waitingNow = true;
      if (prev === "waiting") group.waitedBefore = true;
    }
    for (const group of groups.values()) {
      if (group.finishedNow && activeCount(group.jobs) === 0) notifyGroup(group);
      if (group.waitingNow && !group.waitedBefore) {
        notifyWaiting(group.id, group.title, group.jobs.filter((job) => job.status === "waiting").length);
      }
    }
  }
  lastStatuses = next;
}

/**
 * Send a message to the popup and every YouTube tab, ignoring "no receiver" errors.
 * @param {object} message - Message to broadcast.
 */
async function broadcast(message) {
  browser.runtime.sendMessage(message).catch(() => {});
  let tabs = [];
  try {
    tabs = await browser.tabs.query({url: ["*://*.youtube.com/*"]});
  } catch (err) {
    console.warn("[yt-dl] Could not list tabs:", err);
  }
  for (const tab of tabs) browser.tabs.sendMessage(tab.id, message).catch(() => {});
}

/**
 * Update the badge and broadcast jobsUpdated when the state differs from the last broadcast.
 */
function publish() {
  const count = activeCount(state.jobs);
  const badge = count > 0 ? String(count) : "";
  if (badge !== lastBadge) {
    lastBadge = badge;
    browser.browserAction.setBadgeText({text: badge});
  }
  const message = {type: "jobsUpdated", jobs: state.jobs, backend: backendSnapshot()};
  const serialised = JSON.stringify(message);
  if (serialised === lastBroadcast) return;
  lastBroadcast = serialised;
  broadcast(message);
}

/**
 * Schedule the next poll: every second while anything is active, every 2s while the
 * helper sets up yt-dlp and ffmpeg, otherwise every 30s (the heartbeat that keeps the
 * idle-timeout backend alive).
 * @param {number} [ms] - Explicit delay; defaults to the active/setup/idle interval.
 */
function schedulePoll(ms) {
  clearTimeout(pollTimer);
  let wait = ms;
  if (wait === undefined) {
    if (activeCount(state.jobs) > 0) wait = POLL_ACTIVE_MS;
    else if (toolsInstalling()) wait = POLL_SETUP_MS;
    else if (state.backend.code === constants.HELPER_MISSING) wait = POLL_MISSING_MS;
    else wait = POLL_IDLE_MS;
  }
  pollTimer = setTimeout(poll, wait);
}

/**
 * Fetch GET /jobs, refresh health when stale or after an outage, then publish. Calls
 * made while a poll is in flight collapse into one follow-up poll.
 */
async function poll() {
  if (polling) {
    pollQueued = true;
    return;
  }
  polling = true;
  clearTimeout(pollTimer);
  try {
    // Health first: job requests carry the token, so they only go to a verified backend.
    // During first-run setup it is refreshed on every poll to track the progress.
    if (state.backend.code === constants.HELPER_MISSING && !ensurePromise) {
      // Asking the native host also starts the backend once the helper has been installed
      await requestToken();
    }
    if (!state.backend.reachable || toolsInstalling() || Date.now() - lastHealthAt > HEALTH_REFRESH_MS) {
      await refreshHealth();
    }
    const res = state.backend.reachable ? await authed(() => api.listJobs()) : {ok: false};
    if (res.ok) {
      const jobs = res.data && Array.isArray(res.data.jobs) ? res.data.jobs : [];
      handleTransitions(jobs);
      state.jobs = jobs;
    } else if (!res.status) {
      // No HTTP status means nothing answered: the backend is gone and so is its in-memory queue.
      if (state.backend.reachable) state.backend = {reachable: false, health: null, error: null};
      state.jobs = [];
      lastStatuses = null;
    }
    publish();
  } catch (err) {
    console.warn("[yt-dl] Poll failed:", err);
  } finally {
    polling = false;
    const again = pollQueued;
    pollQueued = false;
    schedulePoll(again ? 0 : undefined);
  }
}

/**
 * Turn a failed start into an API-style error, keeping the helper_missing code and detail.
 * @param {{error: string|null, code: string|null, detail: string|null}} backend - Snapshot from {@link ensureBackend}.
 * @returns {{ok: false, error: string, code?: string, detail?: string}} Error result.
 */
function startFailure(backend) {
  const res = {ok: false, error: backend.error || api.NOT_RUNNING};
  if (backend.code) res.code = backend.code;
  if (backend.detail) res.detail = backend.detail;
  return res;
}

/**
 * Replace the backend's generic 503 "Setting up yt-dlp and ffmpeg" with the current
 * progress, and refresh health so polling switches to the setup interval.
 * @param {object} res - API result with status 503.
 * @returns {Promise<object>} The result, with the progress text when setup is running.
 */
async function withSetupProgress(res) {
  await refreshHealth();
  poll();
  const setup = state.backend.reachable ? format.setupStatus(state.backend.health) : null;
  return setup ? {...res, error: setup.text} : res;
}

/**
 * Run a backend call against a verified backend, starting it first when it is not known
 * to be up; when nothing answers, start the backend once and retry. A 503 during first-run
 * setup comes back with the setup progress as its message.
 * @param {() => Promise<object>} call - API call returning {ok, data} or {ok: false, error, status}.
 * @returns {Promise<object>} The API result.
 */
async function withBackend(call) {
  if (!state.backend.reachable) {
    const backend = await ensureBackend();
    if (!backend.reachable) return startFailure(backend);
  }
  const first = await authed(call);
  if (first.status === 503) return withSetupProgress(first);
  if (first.ok || first.status) return first;
  state.backend = {reachable: false, health: null, error: null};
  const backend = await ensureBackend();
  if (!backend.reachable) return startFailure(backend);
  const second = await authed(call);
  return second.status === 503 ? withSetupProgress(second) : second;
}

/**
 * Validate that a value is a non-empty string.
 * @param {unknown} value - Value to check.
 * @returns {boolean} True for non-empty strings.
 */
function isText(value) {
  return typeof value === "string" && value.length > 0;
}

/**
 * Return cached /info data, dropping expired entries.
 * @param {string} url - Cache key: the list limit and page URL.
 * @returns {object|null} Cached /info body, or null.
 */
function cachedInfo(url) {
  const hit = infoCache.get(url);
  if (!hit) return null;
  if (Date.now() - hit.at > INFO_TTL_MS) {
    infoCache.delete(url);
    return null;
  }
  return hit.data;
}

/**
 * Cache an /info body, evicting the oldest entry once the cache is full.
 * @param {string} url - Cache key: the list limit and page URL.
 * @param {object} data - /info body.
 */
function storeInfo(url, data) {
  infoCache.delete(url);
  if (infoCache.size >= INFO_CACHE_MAX) infoCache.delete(infoCache.keys().next().value);
  infoCache.set(url, {at: Date.now(), data});
}

const HANDLERS = {
  async health() {
    const backend = api.hasToken() ? await refreshHealth() : await ensureBackend();
    if (backend.reachable) poll();
    else publish();
    return {ok: true, data: backend};
  },

  async ensureBackend() {
    return {ok: true, data: await ensureBackend()};
  },

  async info(message) {
    if (!isText(message.url)) return {ok: false, error: "Missing URL", status: 400};
    // Keyed on the list limit too, so a listing cut at an older limit never answers for a new one
    const listLimit = settings.list_limit;
    const key = `${listLimit} ${message.url}`;
    const hit = cachedInfo(key);
    if (hit) return {ok: true, data: hit};
    const res = await withBackend(() => api.info(message.url, listLimit));
    if (res.ok) storeInfo(key, res.data);
    return res;
  },

  async createJobs(message) {
    if (!isText(message.url)) return {ok: false, error: "Missing URL", status: 400};
    if (!message.options || typeof message.options !== "object") {
      return {ok: false, error: "Missing download options", status: 400};
    }
    const items = isText(message.items) ? message.items : undefined;
    // What to do about an existing file, the number prefix and the folder are options-page
    // settings, so they go with every download whichever page started it
    const options = {...message.options, ...constants.fileOptions(settings)};
    const res = await withBackend(() => api.createJobs(message.url, options, items));
    if (!res.ok) return res;
    poll();
    const data = {jobs: (res.data && res.data.jobs) || []};
    // Set when a list had more videos than one download may queue; only the first were queued
    if (res.data && Number.isInteger(res.data.capped)) {
      data.capped = res.data.capped;
      if (Number.isInteger(res.data.next)) data.next = res.data.next;
    }
    return {ok: true, data};
  },

  async jobAction(message) {
    if (!isText(message.id)) return {ok: false, error: "Missing job id", status: 400};
    if (!JOB_ACTIONS.has(message.action)) return {ok: false, error: "Unknown action", status: 400};
    if (message.action === "open" || message.action === "reveal") await allowForeground();
    // Remove is DELETE /jobs/{id}, which answers without a job since it is gone
    const res = await withBackend(() => {
      if (message.action === "remove") return api.removeJob(message.id);
      if (RESOLVE_ACTIONS.has(message.action)) return api.resolveJob(message.id, message.action);
      return api.jobAction(message.id, message.action);
    });
    if (!res.ok) return res;
    poll();
    return {ok: true, data: {job: res.data && res.data.job}};
  },

  async clearFinished(message) {
    const res = await withBackend(() => api.clearFinished(message.failed === true));
    if (!res.ok) return res;
    poll();
    return {ok: true, data: {removed: (res.data && res.data.removed) || 0}};
  },

  async getJobs() {
    return {ok: true, data: {jobs: state.jobs, backend: backendSnapshot()}};
  },

  async updateYtDlp() {
    const res = await withBackend(() => api.update());
    await refreshHealth();
    publish();
    return res;
  },

  async retrySetup() {
    const res = await withBackend(() => api.retrySetup());
    // The setup is installing again, so health now polls at the setup interval
    await refreshHealth();
    poll();
    return res;
  },

  async pickFolder() {
    // The folder window is the helper's, so it needs the same right to come to the front
    await allowForeground();
    return withBackend(() => api.pickFolder());
  },

  async settingsChanged() {
    const listLimit = settings.list_limit;
    await loadSettings();
    const pushed = state.backend.reachable ? await pushSettings() : false;
    // A listing asked for before the helper took the new limit came back cut at the old one
    // but is keyed on the new one
    if (settings.list_limit !== listLimit) infoCache.clear();
    return {ok: true, data: {pushed}};
  },
};

// Link menu: one-click downloads started outside a YouTube page's buttons, so a notification is
// their only reply

// Whether the last quick reply was about the helper, so clicking it opens the download page
let quickNeedsHelper = false;
// Canonical URLs of quick downloads still starting, so a second click while the helper starts
// (up to START_TIMEOUT_MS) doesn't queue the same video twice
const quickPending = new Set();

/**
 * Show the reply to the link menu, replacing the previous one. Shown whatever the notifications
 * setting says: it answers a click that has no other feedback, where the setting is about
 * downloads finishing.
 * @param {string} title - Notification title.
 * @param {string} message - Notification text.
 * @param {boolean} [helperLink] - Clicking it opens the helper's download page.
 */
function notifyQuick(title, message, helperLink = false) {
  quickNeedsHelper = helperLink && Boolean(constants.HELPER_URL);
  browser.notifications
    .create(QUICK_NOTIFICATION_ID, {
      type: "basic",
      iconUrl: browser.runtime.getURL("icons/icon-96.png"),
      title,
      message: quickNeedsHelper ? `${message}\nClick to open the download page.` : message,
    })
    .catch((err) => console.warn("[yt-dl] Notification failed:", err));
}

/**
 * Pick a title out of a link's text. A YouTube thumbnail's link text is mostly overlays such as
 * "12:34" or "Now playing", so the longest line wins, and lines that are only a duration or
 * only the link's own address are left out.
 * @param {unknown} text - The link text from the menu click.
 * @returns {string} The likely title, or "" when nothing fits.
 */
function linkTitle(text) {
  if (typeof text !== "string") return "";
  const lines = text
    .split(/\n/)
    .map((line) => line.trim())
    .filter((line) => line && !/^[\d:.\s]+$/.test(line) && !/^(https?:\/\/|www\.|youtu\.be\/|youtube\.com\/)/i.test(line));
  return lines.reduce((best, line) => (line.length > best.length ? line : best), "").slice(0, 120);
}

/**
 * Download one video with the saved defaults, through the same path as the watch page's button:
 * {@link HANDLERS}.createJobs adds the file settings and starts the backend when needed. The
 * helper is checked first so a missing or outdated one gets its own short explanation.
 * @param {unknown} href - The tab's URL or the clicked link.
 * @param {string} name - Title to show while the helper hasn't fetched the real one.
 * @param {string} notVideo - Explanation when href isn't a single YouTube video.
 * @returns {Promise<void>} Resolves once the reply has been shown.
 */
async function quickDownload(href, name, notVideo) {
  const link = constants.videoLink(href);
  if (!link) {
    notifyQuick("Not a YouTube video", notVideo);
    return;
  }
  if (quickPending.has(link.url)) return;
  quickPending.add(link.url);
  try {
    await startQuick(link, name);
  } finally {
    quickPending.delete(link.url);
  }
}

/**
 * Body of {@link quickDownload}, once the link is known to be a video.
 * @param {{videoId: string, url: string}} link - The video, from videoLink.
 * @param {string} name - Title to show while the helper hasn't fetched the real one.
 * @returns {Promise<void>} Resolves once the reply has been shown.
 */
async function startQuick(link, name) {
  // Defaults saved from a panel go straight to storage, so read them fresh
  await loadSettings();
  // Starting can take a while; the result replaces this, since it shares the id
  if (!state.backend.reachable) notifyQuick("VidGrab", "Starting the VidGrab helper...");
  const backend = state.backend.reachable ? backendSnapshot() : await ensureBackend();
  if (!backend.reachable) {
    if (backend.code === constants.HELPER_MISSING) {
      notifyQuick(backend.error || constants.HELPER_MISSING_ERROR, `${backend.detail || constants.HELPER_MISSING_DETAIL}.`, true);
    } else {
      notifyQuick("Could not download", backend.error || api.NOT_RUNNING);
    }
    return;
  }
  // A helper this old may not take the file settings, so it isn't trusted with a download no one is watching
  const version = backend.health && backend.health.version;
  if (constants.helperOutdated(version)) {
    notifyQuick(`Helper out of date (v${version})`, `Download helper ${constants.MIN_HELPER_VERSION} or newer and run it once.`, true);
    return;
  }
  const res = await HANDLERS.createJobs({url: link.url, options: constants.sendableOptions(settings.defaults)});
  if (!res.ok) {
    if (res.code === constants.HELPER_MISSING) notifyQuick(res.error, `${res.detail || constants.HELPER_MISSING_DETAIL}.`, true);
    else notifyQuick("Could not download", res.error || "The helper refused the download.");
    return;
  }
  const job = res.data.jobs[0];
  notifyQuick("VidGrab", `Downloading ${(job && job.title) || name || "video"}`);
}

/**
 * Run {@link quickDownload}, turning an unexpected failure into its notification.
 * @param {unknown} href - The tab's URL or the clicked link.
 * @param {string} name - Title to show while the helper hasn't fetched the real one.
 * @param {string} notVideo - Explanation when href isn't a single YouTube video.
 */
function startQuickDownload(href, name, notVideo) {
  quickDownload(href, name, notVideo).catch((err) => {
    console.error("[yt-dl] Quick download failed:", err);
    notifyQuick("Could not download", (err && err.message) || "Unexpected error");
  });
}

browser.menus.create(
  {id: LINK_MENU_ID, title: "Download with VidGrab", contexts: ["link"], targetUrlPatterns: VIDEO_LINK_PATTERNS},
  () => {
    if (browser.runtime.lastError) console.warn("[yt-dl] Could not add the link menu item:", browser.runtime.lastError.message);
  },
);

browser.menus.onClicked.addListener((info) => {
  if (info.menuItemId !== LINK_MENU_ID) return;
  startQuickDownload(info.linkUrl, linkTitle(info.linkText), "That link isn't a single YouTube video.");
});

browser.runtime.onMessage.addListener((message) => {
  if (!message || typeof message.type !== "string" || !Object.hasOwn(HANDLERS, message.type)) return undefined;
  return HANDLERS[message.type](message).catch((err) => {
    console.error(`[yt-dl] ${message.type} failed:`, err);
    return {ok: false, error: (err && err.message) || "Unexpected error"};
  });
});

browser.notifications.onClicked.addListener((notificationId) => {
  let job = null;
  if (notificationId.startsWith(NOTIFICATION_PREFIX)) {
    const id = notificationId.slice(NOTIFICATION_PREFIX.length);
    job = state.jobs.find((item) => item.id === id && item.status === "complete");
  } else if (notificationId.startsWith(GROUP_NOTIFICATION_PREFIX)) {
    const groupId = notificationId.slice(GROUP_NOTIFICATION_PREFIX.length);
    job = state.jobs.find((item) => item.group_id === groupId && item.status === "complete");
  } else if (notificationId === QUICK_NOTIFICATION_ID) {
    browser.notifications.clear(notificationId);
    if (quickNeedsHelper) browser.tabs.create({url: constants.HELPER_URL});
    return;
  } else if (notificationId.startsWith(WAIT_NOTIFICATION_PREFIX)) {
    // The decision buttons are in the popup; Firefox may refuse to open it from here, and the
    // badge still counts the waiting download
    browser.notifications.clear(notificationId);
    browser.browserAction.openPopup().catch((err) => console.warn("[yt-dl] Could not open the popup:", err && err.message));
    return;
  } else {
    return;
  }
  browser.notifications.clear(notificationId);
  if (!job || !state.backend.reachable) return;
  allowForeground()
    .then(() => authed(() => api.jobAction(job.id, "reveal")))
    .then((res) => {
      if (!res.ok) console.warn("[yt-dl] Could not show file:", res.error);
    });
});

browser.browserAction.setBadgeBackgroundColor({color: "#cc0000"});

const startup = loadSettings()
  .then(() => ensureBackend())
  .catch((err) => {
    console.warn("[yt-dl] Startup failed:", err);
    return null;
  })
  .finally(() => schedulePoll(0));

// A fresh install with no helper opens the download page, since the add-on can do nothing
// without it. Updates and restarts don't, so a removed helper never reopens it.
browser.runtime.onInstalled.addListener(({reason}) => {
  if (reason !== "install" || !constants.HELPER_URL) return;
  startup.then((backend) => {
    if (backend && backend.code === constants.HELPER_MISSING) browser.tabs.create({url: constants.HELPER_URL});
  });
});
