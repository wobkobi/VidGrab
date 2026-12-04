// "Download with VidGrab" entry in the three-dot menu of videos on the home page, search results, the
// watch page's related videos and playlists. The main row downloads with the saved defaults; its
// chevron unfolds every preset and "More options", which opens the full panel for that video.
var YTDL = globalThis.YTDL || (globalThis.YTDL = {});

(function () {
  "use strict";

  const content = YTDL.content;
  if (!content || !content.ready) return;

  const el = content.el;
  const { DOWNLOAD_PRESETS, PRESET_CUSTOM, METADATA, presetOptions, downloadPreset, metadataBlocked } = YTDL.constants;

  // Video cards, innermost first: closest() returns the nearest one, so a lockup inside a
  // rich-item renderer resolves to the lockup
  const ITEM_SELECTOR = [
    "yt-lockup-view-model",
    "ytm-shorts-lockup-view-model",
    "ytm-shorts-lockup-view-model-v2",
    "ytd-rich-item-renderer",
    "ytd-video-renderer",
    "ytd-compact-video-renderer",
    "ytd-grid-video-renderer",
    "ytd-playlist-video-renderer",
    "ytd-playlist-panel-video-renderer",
    "ytd-reel-item-renderer",
  ].join(",");
  // Single-video rows inside a list, whose links carry &list= without the row being a list
  const LIST_ROWS = "ytd-playlist-video-renderer, ytd-playlist-panel-video-renderer";
  const VIDEO_LINK = 'a[href*="/watch?v="], a[href*="/shorts/"]';
  // The open menu's item list: the older Polymer menu, then the newer list view model
  const MENU_LISTS = ["ytd-menu-popup-renderer tp-yt-paper-listbox", "ytd-menu-popup-renderer #items", "yt-list-view-model", '[role="menu"]', '[role="listbox"]'];
  // How long after a click on a card's menu button the opening menu still belongs to that card
  const CLAIM_MS = 1500;
  const TOAST_MS = 3500;

  // Video whose menu button was clicked last, the button itself (the panel's anchor) and when
  let pending = null;
  let watcher = null;
  let toastTimer = null;

  /**
   * Find the video a card links to.
   * @param {Element} card - Video card element.
   * @returns {string|null} Watch URL for the video, or null when the card is not a single video.
   */
  function cardVideoUrl(card) {
    const link = card.querySelector(VIDEO_LINK);
    if (!link) return null;
    const href = link.getAttribute("href") || "";
    // A playlist or Mix card links to its first video with &list=; skip those, since the item
    // would download one video while the card stands for the whole list. Any link on the card
    // counts (the first one isn't always the list link), and Mix ids start with RD ("My Mix"
    // is RDMM). Rows of a playlist page or the watch-page queue carry &list= too, but each
    // stands for one video.
    if (!card.matches(LIST_ROWS) && !card.querySelector('a[href*="/shorts/"]')) {
      if (card.querySelector('a[href^="/playlist?list="], a[href*="start_radio="], a[href*="list=RD"]')) return null;
    }
    const id = content.videoIdFromUrl(href);
    return id ? `https://www.youtube.com/watch?v=${id}` : null;
  }

  /**
   * Find the open dropdown's item list.
   * @returns {Element|null} The list to add the item to.
   */
  function openMenuList() {
    for (const dropdown of document.querySelectorAll("ytd-popup-container tp-yt-iron-dropdown")) {
      if (!content.isVisible(dropdown) || dropdown.getAttribute("aria-hidden") === "true") continue;
      for (const selector of MENU_LISTS) {
        const list = dropdown.querySelector(selector);
        if (list && content.isVisible(list)) return list;
      }
    }
    return null;
  }

  /**
   * Close YouTube's open menu. The dropdown's own close() runs through the page's script
   * (wrappedJSObject is Firefox's way in); Escape is the fallback.
   * @param {Element} list - An element inside the open menu.
   */
  function closeMenu(list) {
    const dropdown = list.closest("tp-yt-iron-dropdown");
    try {
      const page = dropdown && dropdown.wrappedJSObject;
      if (page && typeof page.close === "function") {
        page.close();
        return;
      }
    } catch {
      // fall through to Escape
    }
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", code: "Escape", keyCode: 27, bubbles: true }));
  }

  /**
   * Show a short message in the bottom-left corner, like YouTube's own toasts.
   * @param {string} text - Message.
   * @param {boolean} [error] - Show it as an error.
   */
  function toast(text, error = false) {
    let node = document.querySelector(".yt-dl-toast");
    if (!node) {
      node = el("div", { className: "yt-dl-toast", role: "status" });
      document.body.append(node);
    }
    node.textContent = text;
    node.dataset.tone = error ? "error" : "info";
    node.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      node.hidden = true;
    }, TOAST_MS);
  }

  /**
   * Short name for the saved defaults: their preset, or the format when they match none.
   * @param {object} defaults - Settings defaults.
   * @returns {string} E.g. "Movie", "1080p MP4" or "MP3 audio".
   */
  function defaultsLabel(defaults) {
    const value = downloadPreset(defaults);
    if (value !== PRESET_CUSTOM) return DOWNLOAD_PRESETS.find((p) => p.value === value).label;
    if (defaults.kind === "audio") return `${String(defaults.audio_format || "").toUpperCase()} audio`;
    const quality = defaults.quality === "best" ? "Best" : `${defaults.quality}p`;
    // A max size always saves MP4, as download() sends it
    const container = Number(defaults.max_size_mb) > 0 ? "mp4" : String(defaults.container || "");
    return `${quality} ${container.toUpperCase()}`;
  }

  /**
   * Queue a download of url and report the result in a toast. A metadata choice the options
   * can't carry (a max size, an audio file) goes as off, as the panel sends it.
   * @param {string} url - Watch URL.
   * @param {object} options - Download options.
   * @param {string} label - What the download is called in the toast.
   */
  async function download(url, options, label) {
    const sent = { ...options };
    for (const { key } of METADATA) sent[key] = sent[key] === true && !metadataBlocked(key, sent);
    if (sent.kind === "video" && Number(sent.max_size_mb) > 0) sent.container = "mp4";
    toast(`Starting ${label} download...`);
    const res = await content.send({ type: "createJobs", url, options: sent });
    if (res.ok) {
      toast(`${label} download queued - progress is in the VidGrab toolbar popup`);
      return;
    }
    if (res.code === YTDL.constants.HELPER_MISSING) toast(content.helperMissingText(res), true);
    else toast(res.error || "Could not start the download", true);
  }

  /**
   * Make an element act on click, Enter and Space without the event reaching YouTube's menu.
   * @param {HTMLElement} node - Clickable element.
   * @param {(event: Event) => void} fn - Action.
   */
  function onActivate(node, fn) {
    const run = (event) => {
      event.preventDefault();
      event.stopPropagation();
      fn(event);
    };
    node.addEventListener("click", run);
    node.addEventListener("keydown", (event) => {
      if (event.key === "Enter" || event.key === " ") run(event);
    });
  }

  /**
   * Build a 24-unit inline SVG icon from one path.
   * @param {string} d - Path data.
   * @param {string} className - Class for sizing.
   * @returns {SVGSVGElement} Icon that inherits currentColor.
   */
  function pathIcon(d, className) {
    const ns = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("focusable", "false");
    svg.setAttribute("class", className);
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", d);
    path.setAttribute("fill", "currentColor");
    svg.append(path);
    return svg;
  }

  // Three sliders for "More options", and the chevron CSS turns when the presets are open
  const TUNE_PATH = "M3 6h10v1H3zm14 0h4v1h-4zm-3-2h1v5h-1zM3 17h4v1H3zm8 0h10v1H11zm-3-2h1v5H8zM3 11.5h14v1H3zm17 0h1v1h-1zm-2-2h1v5h-1z";
  const CHEVRON_PATH = "m12 15.7-6-6 .7-.7 5.3 5.3 5.3-5.3.7.7z";

  /**
   * Let YouTube's dropdown fit its contents to the window again. It sizes itself (an inline
   * max-height on the popup) when it opens, before the entry is added, so without a refit the
   * entry's extra height overflows into a scrollbar. refit() comes from Polymer's fit behaviour
   * and runs through the page's script. Runs on the next frame, once the new rows are laid out.
   * @param {Element} list - An element inside the open menu.
   */
  function refitMenu(list) {
    requestAnimationFrame(() => {
      try {
        const dropdown = list.closest("tp-yt-iron-dropdown");
        const page = dropdown && dropdown.wrappedJSObject;
        if (page && typeof page.refit === "function") page.refit();
      } catch {
        // the menu scrolls instead
      }
    });
  }

  /**
   * Build the menu entry: the main row, and below it the presets and "More options", folded
   * until the chevron opens them. They unfold inline because a flyout beside the menu would be
   * clipped by the dropdown. Rebuilt for every menu, since YouTube reuses one dropdown for
   * every card and may re-render its contents.
   * @param {{url: string, button: Element}} target - Video to download and the menu button clicked.
   * @param {Element} list - Menu list it goes into.
   * @returns {HTMLElement} The entry.
   */
  function buildEntry(target, list) {
    const defaults = content.settings.defaults;
    const defaultPreset = downloadPreset(defaults);
    const finish = () => closeMenu(list);

    const chevron = el("span", { className: "yt-dl-menu-chevron", role: "button", tabindex: "0", "aria-label": "More download choices", "aria-expanded": "false", title: "More download choices" }, [
      pathIcon(CHEVRON_PATH, "yt-dl-menu-chevron-icon"),
    ]);
    const main = el("div", { className: "yt-dl-menu-item yt-dl-menu-main", role: "menuitem", tabindex: "0" }, [
      content.brandIcon(),
      el("span", { className: "yt-dl-menu-text" }, [el("span", { text: "Download with VidGrab" }), el("span", { className: "yt-dl-menu-sub", text: defaultsLabel(defaults) })]),
      chevron,
    ]);
    const choices = el("div", { className: "yt-dl-menu-choices", role: "group", "aria-label": "Download as" });
    choices.hidden = true;

    for (const preset of DOWNLOAD_PRESETS) {
      if (preset.value === PRESET_CUSTOM) continue;
      const row = el("div", { className: "yt-dl-menu-item yt-dl-menu-choice", role: "menuitem", tabindex: "0" }, [
        el("span", { className: "yt-dl-menu-choice-label", text: preset.label }),
        preset.value === defaultPreset ? el("span", { className: "yt-dl-menu-tag", text: "Default" }) : null,
      ]);
      onActivate(row, () => {
        finish();
        download(target.url, { ...defaults, ...presetOptions(preset.value) }, preset.label);
      });
      choices.append(row);
    }
    const more = el("div", { className: "yt-dl-menu-item yt-dl-menu-more", role: "menuitem", tabindex: "0" }, [pathIcon(TUNE_PATH, "yt-dl-icon"), el("span", { text: "More options..." })]);
    onActivate(more, () => {
      finish();
      // Next frame, so the menu's own focus restore to its button lands before the panel
      // takes focus. open() toggles, so a panel already open for this card is left open.
      requestAnimationFrame(() => {
        if (!target.button.isConnected || content.panel.isOpenFor(target.button)) return;
        content.panel.open({ anchor: target.button, url: target.url, mode: "video" });
      });
    });
    choices.append(more);

    const setOpen = (open) => {
      choices.hidden = !open;
      chevron.setAttribute("aria-expanded", String(open));
      main.classList.toggle("yt-dl-menu-open", open);
      refitMenu(list);
    };
    onActivate(main, (event) => {
      if (event.target instanceof Element && event.target.closest(".yt-dl-menu-chevron")) {
        setOpen(choices.hidden);
        if (!choices.hidden) choices.firstElementChild.focus();
        return;
      }
      finish();
      download(target.url, defaults, defaultsLabel(defaults));
    });
    // Stopped, so the watch page's Left/Right hotkeys don't seek the video as well
    main.addEventListener("keydown", (event) => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      event.stopPropagation();
      setOpen(event.key === "ArrowRight");
    });

    const entry = el("div", { className: "yt-dl-menu" }, [main, choices]);
    // The listbox counts the entry as one of its items: its arrow keys focus the entry itself,
    // which does nothing on Enter, so focus passes on to the main row
    entry.addEventListener("focus", (event) => {
      if (event.target === entry) main.focus();
    });
    // Up/Down move through the entry's own rows. Past its last row focus goes to YouTube's
    // first item; Up from the main row is left to the listbox, which wraps to the bottom.
    entry.addEventListener("keydown", (event) => {
      if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
      const rows = [main, ...choices.querySelectorAll(".yt-dl-menu-item")].filter((row) => content.isVisible(row));
      const current = rows.indexOf(event.target instanceof Element ? event.target.closest(".yt-dl-menu-item") : null);
      const next = event.key === "ArrowDown" ? rows[current + 1] || entry.nextElementSibling : current > 0 ? rows[current - 1] : null;
      if (!next) return;
      event.preventDefault();
      event.stopPropagation();
      next.focus();
    });
    // Polymer's tap gesture comes from these on the listbox, where it would select the entry as
    // a YouTube item and close the menu, even on a tap of the chevron
    for (const type of ["mousedown", "mouseup", "touchstart", "touchend"]) {
      entry.addEventListener(type, (event) => event.stopPropagation());
    }
    return entry;
  }

  /**
   * Add the item to the open menu when it belongs to the card clicked last. Returns whether
   * the menu was found, so the watcher can stop.
   * @returns {boolean} True once the menu was handled.
   */
  function inject() {
    if (!pending || Date.now() - pending.at > CLAIM_MS) return true;
    const list = openMenuList();
    if (!list) return false;
    for (const old of document.querySelectorAll(".yt-dl-menu")) old.remove();
    list.prepend(buildEntry(pending, list));
    refitMenu(list);
    pending = null;
    return true;
  }

  /**
   * Watch the page for the menu to open, for at most CLAIM_MS. A dedicated observer keeps the
   * item from popping in late, which the throttled "dom" event would cause.
   */
  function watchForMenu() {
    if (watcher) watcher.disconnect();
    if (inject()) return;
    watcher = new MutationObserver(() => {
      if (inject()) stop();
    });
    const stop = () => {
      if (!watcher) return;
      watcher.disconnect();
      watcher = null;
    };
    watcher.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["aria-hidden", "style"] });
    setTimeout(stop, CLAIM_MS);
  }

  // Capture phase, so the card is known before YouTube's own handler opens the menu
  document.addEventListener(
    "click",
    (event) => {
      const target = event.target instanceof Element ? event.target : null;
      if (!target || target.closest(".yt-dl-menu")) return;
      const button = target.closest("button, yt-icon-button, [role='button']");
      if (!button || button.closest("a[href]")) return;
      // Remove a stale entry at once: YouTube reuses one popup for every menu, so the next one
      // opened (another card's, a comment's, the watch page's own) would still show it
      for (const old of document.querySelectorAll(".yt-dl-menu")) old.remove();
      const card = button.closest(ITEM_SELECTOR);
      if (!card) return;
      const url = cardVideoUrl(card);
      if (!url) return;
      pending = { url, button, at: Date.now() };
      watchForMenu();
    },
    true,
  );
})();
