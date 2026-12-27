# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Each bullet starts with the area it changes
(`- **Popup:** ...`); a release's notes on GitHub are its section regrouped by area.

## [2.17.1] - 2026-12-27

### Changed

- **Helper:** A release that doesn't change the helper offers the same setup file as the one before,
  so its version can be older than the add-on's.

### Fixed

- **Options:** The hint under "Update yt-dlp automatically" says that yt-dlp is checked once a day
  while the helper runs. It only mentioned the add-on's own check, once per browser session.

## [2.17.0] - 2026-12-27

### Added

- **Helper:** The installer says what it will install, where it goes and how much it downloads,
  then asks before changing anything. Press Enter to continue or N to cancel. An upgrade asks too
  and names the version it replaces. `install --quiet` skips the question for scripts.

### Changed

- **Helper:** The install result says what was done in plain words instead of listing registry
  and file paths, which are in the docs.
- **Docs:** Every page is rewritten in plain language and laid out by task, with screenshots. The
  README covers whether VidGrab is safe and how to uninstall it, Troubleshooting has a heading per
  message, and the API page has a quick start and a full example for each endpoint.

### Fixed

- **Docs:** The Guide link on the Options page opens the README's Usage section again.

## [2.16.0] - 2026-12-27

### Added

- **Downloads:** An audio file's cover is a small JPEG instead of a large PNG. A YouTube Music
  track's cover is cropped to its square album art, without the coloured bars YouTube pads it
  with; a music video's cover keeps the whole frame, so nothing is cut off. Videos keep the full
  thumbnail.
- **Downloads:** An audio file whose source names no artist and whose title reads
  "Artist - Title" is tagged with that artist and title. The filename keeps the whole title.
- **Downloads:** Every file keeps its source link in its tags, even with Tags off, so the link
  survives a copy to another drive or a retag, which lose the video id the helper stores.

### Changed

- **Downloads:** MP3 tags are ID3v2.4 with UTF-8 text, so titles in any language read correctly.
  The ID3v1 tag stays, because Windows Explorer shows the stream summary only from it.
- **Downloads:** The genre tag is written only when the source gives a real genre, not YouTube's
  category or the video's keyword list, and an audio file stores its description once.

- **Dependencies:** Minor updates of the Go team's `golang.org/x` modules merge on their own
  once CI passes. They stay below 1.0 but keep compatibility, so each one waited for review.

### Fixed

- **Panel:** Above its button, the panel fits its contents again after a preset, tab or other
  choice changes them, instead of keeping the taller height with empty space at the bottom.

## [2.15.2] - 2026-12-22

### Fixed

- **Helper:** A tools setup test no longer fails now and then on Windows by ending while Deno
  is still downloading in the background.

## [2.15.1] - 2026-12-21

### Changed

- **Helper:** The setup file carries its version, such as `VidGrab-2.15.1-setup-x64.exe`, so
  downloads of different versions are told apart. It still installs as the same helper.

### Fixed

- **Helper:** Downloads work again with Use Firefox cookies on. YouTube now sends a signed-in
  request a challenge that needs JavaScript, and without it every video failed with "Requested
  format is not available". The helper downloads Deno, the runtime yt-dlp uses for it, after
  yt-dlp and ffmpeg (about 45 MB more); an existing install keeps downloading while it arrives.
- **Panel:** When the video's details can't be read, the panel says what to do, such as
  turning on Use Firefox cookies for YouTube's bot check, instead of yt-dlp's full error (still
  shown on hover). Quality lists up to 1080p while the details load or when they fail, instead
  of every height up to 8K.

## [2.15.0] - 2026-12-21

### Added

- **Panel:** Quality lists every height the video has, including 4320p (8K), 240p, 144p and
  widescreen heights such as 1072p, each with its size estimate. A 1072p film still matches a
  1080p default or preset. Options offers 4320p, 240p and 144p too.
- **Panel:** MP3 bitrate offers Match source, 128, 96 and 64 kbps, the last for long speech such
  as audiobooks. YouTube's own sound tops out around 130-150 kbps, so 320, 256, 192 and 160 are
  gone. Match source encodes at the step that fits the
  source (128 or 160 on most videos). A saved rate above 128 becomes Match source.
- **Presets:** Podcast downloads an MP3 at 96 kbps, plenty for speech, with tags, cover and
  chapters.
- **Helper:** An M4A download keeps an AAC track over YouTube's 5.1 AC-3 or E-AC-3 ones, which
  most music players can't play. Quality size estimates count the original audio track, not a
  bigger dub.
- **Helper:** `/info` reports `audio_abr`, the source's audio bitrate. Jobs take any whole height
  from 144 to 4320 as the quality and `source`, 256, 160, 96 or 64 as the MP3 bitrate.

### Changed

- **Helper:** An MP3 never goes above the source's bitrate: any higher choice, including one from
  the one-click button or a playlist, is lowered to the source's step. A source up to 5% over a
  step counts as that step, so YouTube's 129.5 kbps AAC gives 128, and dubbed tracks don't count.
  The popup shows the rate it was encoded at. Needs helper 2.15.0, so the popup asks older helpers to update.
- **Presets:** Each embeds only what its use needs. Standard adds tags and chapters, Movie saves
  MKV so YouTube's own VP9/AV1 video and Opus sound are kept untouched, and Music is an MP3 at the
  source's rate with tags and cover (it was MP3 320 kbps with chapters). Phone and Video podcast
  are gone; a default that matched one now shows as Custom and downloads the same way.
- **Options:** The default download embeds tags and chapters and uses Match source for MP3. A
  saved default that was the old Standard, Movie or Music moves to the new one.
- **Panel:** A choice above what the video has shows its closest entry marked (closest here) and
  is kept for other videos. Quality and Bitrate say (loading) until the video's details arrive.
- **Downloads:** A video download sends only video options, so older helpers keep downloading video
  until they are updated.

## [2.14.2] - 2026-12-19

### Changed

- **Popup:** A playlist card counts videos YouTube won't serve (removed, blocked or private) as
  unavailable instead of failed. They no longer turn the card red, and Retry failed leaves them
  out; each still has its own Retry.
- **Notifications:** A playlist's summary counts unavailable videos separately, and only says it
  finished with errors when a download really failed.

## [2.14.1] - 2026-12-05

### Fixed

- **Panel:** Closing Extras shrinks the panel again when it opens above the download button.
- **Panel:** Settings sit in two even columns (Preset beside Quality, Max size beside Codec's
  column) and the panel, fields and Now buttons are a size smaller. Greyed-out dropdowns dim like
  the other disabled fields.

## [2.14.0] - 2026-12-05

### Added

- **Options:** When a file already exists chooses what a download does when its file is already
  there: Ask (the default), Skip, Replace or Keep both. Replace swaps the new file in only once it
  has fully downloaded, and only over that video's own earlier download: another video with the
  same name, or a file VidGrab didn't save, is kept and the new one saved beside it.
- **Popup:** A download whose file already exists waits with Replace, Skip and Keep both buttons,
  and a playlist card with waiting videos has Replace all, Skip all and Keep all. A skipped
  download says Already downloaded, and Open and Show in folder use the file that was there.
- **Notifications:** One "A file needs a decision" notification when a download starts waiting,
  and one per playlist however many of its videos wait.
- **Options:** Number playlist files starts each playlist video's file name with its place in the
  list, such as `07 - Title`, padded to the list's length.
- **Options:** Download folder saves downloads somewhere other than Downloads, typed or picked
  with Browse. A folder that is missing or can't be written to falls back to Downloads, and the
  download's details say so.
- **Helper:** Finished files are tagged with their video id in an NTFS stream
  (`:vidgrab.id`), so Skip, Ask and Replace never mistake another video's file for this one's.
- **Helper:** Jobs take `file_exists`, `number_prefix` and `download_dir` options, a `waiting`
  status with `POST /jobs/{id}/resolve`, and `POST /pick-folder` shows the Windows folder window.
  `/health` reports `file_handling` and `pick_folder`.
- **Three-dot menu:** The Download with VidGrab item names the default it downloads with, and its
  chevron unfolds the presets to download as one of them instead. More options... opens the full
  download panel for that video.
- **Popup:** Hovering Subtitles, Dubbed audio or Chapters in a download's details shows what went
  in: the subtitle languages, the audio languages (original first) or the number of chapters.
- **Panel:** On a single video, the Subtitles, Dubbed audio and Chapters boxes are greyed out with
  "None on this video" when it has none, and otherwise list what it has on hover. Your choice is
  kept for the next video.
- **Helper:** Jobs report the subtitles, audio languages and chapters they embed (`embedded`), and
  `/info` reports what a video has (`extras`).
- **Popup:** A failed yt-dlp and ffmpeg setup has a Try again button, and hovering the reason
  shows the full error.
- **Popup:** A download's details add a Note when it took a fallback instead of failing: only the
  original sound kept because the dubbed tracks couldn't be listed, or Opus sound left in an MP4
  because converting it to AAC failed.
- **Helper:** `POST /setup` retries a failed tool setup, and `/health` reports `setup_retry` and
  the raw setup error as `tools.detail`. Jobs carry a `warning` when they took a fallback.
- **Popup:** Playlist cards have Pause all and Resume all, shown while some of their videos can
  be paused or resumed.
- **Popup:** A × on a finished, failed or cancelled download removes just that one from the list,
  including a single video inside a playlist card. Needs the helper's new route; older helpers
  don't show it.
- **Popup:** A download's details show the file it was Saved as, and a failed one's full yt-dlp
  Error when the row shows a shorter message. Both can be selected and copied.
- **Helper:** `DELETE /jobs/{id}` forgets one finished job and deletes a failed or cancelled
  one's partial files, and `/health` reports `remove_job`.
- **Panel:** On a video played from a playlist, the panel has a Download the whole playlist
  link that turns it into the playlist's panel, as the playlist page's button opens it. Mixes
  don't get it.
- **Three-dot menu:** Playlist cards have a Download playlist... item that opens the panel for
  the whole playlist. Mixes still get no item.

### Changed

- **Helper:** Downloads start several seconds sooner: the video's details are read once instead
  of twice. A download started from the panel uses the details the panel just read, and one that
  checks for an existing file, dubbed audio or a max size downloads from what that check read.
- **Helper:** Queued downloads read their details while others download, so each starts as soon
  as a slot frees up. The next four are read ahead, two at a time, and the popup shows a queued
  one as Reading details or Ready. Read-ahead pauses for a few minutes when YouTube asks it to
  slow down.
- **Helper:** Setup and download errors say what to do: no internet or GitHub rate limiting
  during setup, a sign-in, age check, private or members-only video, Firefox's cookies locked by
  another profile, or a download folder it can't write to. The raw error stays in the details.
- **Helper:** Automatic yt-dlp updates are checked once a day for as long as the helper runs,
  not only when it starts, and an update held up by running downloads or a setup retry is
  installed once they finish.
- **Helper:** When only the ffmpeg download fails during setup, yt-dlp is used anyway: video info
  and downloads that don't need ffmpeg work while the popup offers to retry the rest.
- **Helper:** Long titles are shortened so the whole path, including the pieces in
  `.vidgrab-parts`, stays within Windows' 260-character limit.
- **Popup:** The details' hover text is a larger tooltip inside the popup, in place of the
  browser's small one, and no longer shows raw codec names such as `av01.0.12M.08`.
- **Popup:** The details' Format line is now File, showing just the file type and size, without
  yt-dlp's format id (such as `401+140-19`). The Audio line counts the tracks when dubs are added.
- **Popup:** The add-on needs helper 2.14.0 or newer.
- **Panel:** The Preset select sits beside the Video and Audio tabs instead of inside Extras, and
  hovering a preset in the list shows what it downloads. Custom is only shown while it is what
  the choices match, since picking it did nothing.
- **Panel:** On a video's own page the panel's heading stays "Download video" instead of
  repeating the title shown under the player, and the max size note fits on one line, so the
  panel is shorter. "Loading..." shows beside the heading instead of on a line of its own, so a
  panel above its button no longer keeps an empty strip at the bottom once loaded.
- **Three-dot menu:** Each preset shows what it downloads under its name, such as `1080p H.264
  MP4 · Tags, Cover`, and the Left arrow key folds the presets back up.
- **Download button:** Its tooltip names the default it downloads with, such as "Download as
  Movie". A default with a max size that matches no preset shows the size too.
- **Options:** Metadata boxes the type or max size rules out are greyed out, as in the panel,
  and keep your choice. The preset reads the same in the options, the panel and the three-dot
  menu.
- **Options:** Reset all to defaults fills the form with the defaults; Save applies them.
- **Popup:** Tooltips in a download's details open above the item, clear of the mouse pointer.
- **Popup:** The ffmpeg notes in the popup, panel and options list clips and embeds among what
  needs it, and say the helper sets ffmpeg up by itself.

### Fixed

- **Helper:** Clearing failed or cancelled downloads deletes the pieces they left in
  `.vidgrab-parts`, and pieces more than a day old that no download owns are deleted when the
  helper starts, so the hidden folder no longer fills up.
- **Popup:** A download's details no longer list Subtitles, Dubbed audio or Chapters as embedded
  when the video had none to add (for dubs, when it had only YouTube's automatic AI dubs, which
  are skipped).
- **Popup:** A download that failed before its format was picked no longer lists Dubbed audio as
  embedded.
- **Popup:** Screen readers no longer read out the job list every second while downloads run.
- **Download button:** Its screen reader label and the playlist button's tooltip say VidGrab
  instead of yt-dl.

## [2.13.0] - 2026-12-04

### Added

- **Panel:** A Dubbed audio box, ticked by the Movie preset, keeps every language the uploader
  had dubbed as its own audio track with its language set, the original first and the default.
  YouTube's AI dubs are left out. Other presets keep the original language only.
- **Panel:** The preset and the metadata boxes sit together under a closed Extras row, so the
  panel opens shorter. Its line shows the preset and what will be embedded.

### Changed

- **Helper:** The progress bar shares the audio part between every audio track, so it keeps
  moving through a download with many dubs.

## [2.12.1] - 2026-12-04

### Changed

- **Panel:** The Movie preset saves MP4 instead of MKV, so Windows Explorer shows the frame size,
  frame rate, bitrate and audio details (it reads none of them from MKV). Subtitles go in as
  MP4 text tracks; MKV is still in the Container select.
- **Helper:** MKV videos no longer get the stream summary in their comment tag. Explorer shows
  no stream details for MKV, and the comment is left to Tags (or empty).

### Fixed

- **Helper:** With subtitles embedded, the progress bar no longer sits at 100% while the video
  is still downloading. Each subtitle file was counted as one of the video's streams.
- **Helper:** Embedded subtitles no longer also leave a .vtt file per language beside the video.

## [2.12.0] - 2026-12-04

### Added

- **Popup:** An arrow beside each download's format tag shows what yt-dlp picked: the video and
  audio codecs with resolution, frame rate, HDR, bitrates and sample rate, the format id and
  size, what a Max size download was converted to, the clip and what was embedded.
- **Panel:** A Preset select at the top sets the whole download in one go: Standard, Movie,
  Music / podcast, Video podcast, Discord (20 MB) or Phone. Changing anything shows Custom.
- **Panel:** A Metadata section chooses what is embedded per video or playlist: tags,
  thumbnail, chapters and subtitles (every language the uploader added). All are off unless
  ticked, and a max size, clip or audio download greys out the ones that can't apply.
- **Options:** The Default download card has the same Preset select and metadata boxes, so the
  one-click button can use them.
- **Downloads:** Every file gets a stream summary in its comment tag (Explorer's Details tab)
  describing the saved file: resolution, frame rate and codecs for video, format, bitrate,
  sample rate and channels for audio, and the new values for a video converted to fit.

### Changed

- **Downloads:** Title, channel, date and description tags are only embedded when Tags is
  ticked.
- **Popup:** The add-on needs helper 2.12.0 or newer.

## [2.11.0] - 2026-12-03

### Added

- **Panel:** Choices are kept per video or playlist when the panel closes: Video or Audio,
  quality, codec, container, max size, audio format, clip times and range. Pressing Now for a
  clip start, clicking the video to keep watching and reopening the panel keeps the start for
  pressing Now on the end. Each tab remembers the last 20; queuing resets that video to the
  defaults.
- **Options:** A Playlists section sets how many videos the panel lists (200 by default, up to
  5000), the most one download queues (1000, up to 2000) and how many finished downloads the
  popup keeps (500, up to 2000).

### Changed

- **Downloads:** Separate video and audio streams, fragments, resume state and merge files go in
  a hidden `.vidgrab-parts` folder inside the download folder, so only finished files appear
  beside your downloads. The folder is removed once empty.

### Removed

- **Channels:** Channel downloads. Channel pages no longer show a Download button and the helper
  rejects channel URLs. Playlists work as before.

## [2.10.0] - 2026-11-24

### Added

- **Playlists and channels:** A playlist or channel download goes into its own folder, named after
  the list, and shows in the popup as one card with overall progress, a count of done, failed and
  cancelled videos, and Pause all, Resume all, Cancel all and Retry for the whole list.
- **Playlists and channels:** "All" on a channel with more than 1000 videos queues the newest 1000
  and says where the rest start, instead of refusing.
- **Popup:** Private and members-only errors say that turning on Use Firefox cookies helps when
  the signed-in account has access.

### Changed

- **Playlists and channels:** The Download playlist and Download channel buttons match YouTube's
  own buttons, sit beside them when there is room and take their own row when there isn't.
- **Playlists and channels:** Choosing a range on a big channel lists only the videos in that
  range, so it starts in seconds instead of timing out. The options panel lists up to 200 videos.
- **Popup:** Clear finished keeps cards with a failed video, then becomes Clear failed to remove
  them. Cards are cleared whole, never part of a playlist.
- **Watch page:** The Download button keeps one width through a whole download, so YouTube's
  like and share buttons no longer shift. Labels are shorter: Finishing, Retry, Stopping.
- **Watch page:** Download after a cancel restarts the cancelled download instead of adding a
  second one.

### Fixed

- **Options panel:** It opens in its final spot instead of jumping after the formats load, follows
  its button when the page scrolls or YouTube moves the layout, and no longer scrolls the page
  behind it.
- **Popup:** Progress bars fill at their real percentage, and a finished list keeps its full count
  after Cancel all or when other downloads finish.
- **Menus:** The three-dot menu no longer offers a single-video download on Mix and playlist cards.

## [2.9.0] - 2026-11-23

### Added

- **Installing:** The helper lists itself as "VidGrab helper" in Settings > Apps, so it can be
  uninstalled there like any other program instead of with `vidgrab uninstall`.
- **Installing:** The helper starts fetching yt-dlp and ffmpeg as soon as it is installed, so they
  are often ready by the time the add-on is set up. A slow first download no longer stops when the
  helper has been idle for 5 minutes.
- **Installing:** While the helper is missing, the add-on looks for it every few seconds, so
  running the installer is picked up without restarting Firefox or clicking **Check again**.

### Changed

- **Installing:** The install window shows short next steps instead of registry paths, and the
  uninstall window started from Settings stays open until Enter is pressed.
- **Helper:** `VidGrab-Setup.exe` is about 17% smaller (7.1 MB, down from 8.5 MB). It leaves out
  unused HTTP/2 support, skips inlining, and stores its icon compressed.

## [2.8.0] - 2026-11-23

### Removed

- **Helper:** macOS and Linux builds. VidGrab supports Windows 10 and 11 only. A macOS or Linux helper
  that is already installed keeps working with this add-on, but gets no new versions.

### Changed

- **Helper:** The download is called `VidGrab-Setup.exe`. It installs itself as before.

## [2.7.1] - 2026-11-22

### Changed

- **Helper:** The Windows helper carries VidGrab's icon and version details, so Windows and antivirus
  software see a named, versioned program instead of a bare one.

## [2.7.0] - 2026-11-22

### Added

- **Popup:** When the helper is older than this version of the add-on needs, the popup says so and
  links to the download page.
- **Popup:** Clicking a job's title goes back to its video, switching to the tab it is open in
  or opening a new one.
- **Size limit:** 10 MB, 25 MB, 100 MB, 250 MB and 1 GB presets.
- **Settings:** Advanced lists other page selectors to add to or remove from each field when YouTube
  moves its buttons.

### Changed

- **Popup:** Open and Show in folder sit beside a finished job's bar instead of on their own line.
- **Settings:** A new look: a header with the version and links to the guide, changelog, helper
  download and problem reports, the sections stacked in one panel with Save below, Advanced folded
  away until opened, and notes and warnings in tinted boxes.
- **Settings:** Video and audio defaults no longer look greyed out when they don't match the default
  type; the panel starts from all of them. MP3 bitrate is only greyed out for M4A.

## [2.6.1] - 2026-11-22

### Changed

- **Three-dot menu:** The item reads "Download with VidGrab" and has the red VidGrab icon, so it
  stands apart from YouTube's own Download.
- **Popup:** Finished jobs no longer repeat the file name under the bar; hovering Open shows it.
- **Installing:** Firefox 142 or newer is needed.
- **Helper:** Downloads are for Windows x64 (which also runs on Windows on ARM), macOS on Apple
  silicon or Intel, and Linux x64.

## [2.6.0] - 2026-11-21

### Added

- **Three-dot menu:** Videos on the home page, in search results, related videos and playlists have
  a Download item in their three-dot menu, which downloads with your default options.
- **Popup:** Each job shows the video's channel under its title.
- **Popup:** The list keeps the newest 500 finished jobs.

### Fixed

- **Download button:** Stays in the like and share row instead of landing in the Wikipedia or
  fact-check box above the title.
- **Download button:** Keeps its width while a download runs instead of shrinking to the percentage.
- **Download button:** Shows "Preparing" until the first progress report instead of sitting at 0%.
- **Download button:** A failed download shows "Failed - retry", with the whole error on hover,
  instead of a cut-off message.
- **Popup:** Open brings the video's window to the front instead of opening it behind Firefox.
- **Popup:** A long list scrolls inside the popup instead of pushing the footer off the screen.
- **Notifications:** A finished download notifies once.

## [2.5.1] - 2026-11-21

### Changed

- **Installing:** VidGrab is listed on addons.mozilla.org and updates from there once each version
  is approved. Copies installed from GitHub move over to AMO by themselves.

### Fixed

- **Popup:** When the helper isn't installed, the message links to its download page.
- **Download button:** Clicking it while the helper isn't installed opens the download page instead
  of retrying.
- **Installing:** A fresh install with no helper opens the download page in a new tab.

## [2.4.2] - 2026-11-21

### Fixed

- **Helper:** Builds again after Go version updates. Nothing changes in how it works.

## [2.4.1] - 2026-11-21

### Added

- **Download button:** A split button next to Like on watch pages and in the Shorts action bar.
  The main part downloads with your default options and shows live progress; the arrow opens a
  panel for video or audio, quality with size estimates, codec, container, MP3 or M4A and bitrate.
- **Download button:** While a download is queued, running, converting or paused, the arrow turns
  into an X that cancels it.
- **Playlists and channels:** A Download playlist or Download channel button in the page header
  downloads every item or a range such as 1-10,15, up to 1000 at a time.
- **Clips:** Start and End times in the panel download only that part of a video, saved under its
  own name so it never replaces the whole video.
- **Size limit:** Max size (such as 20 MB for Discord) saves an MP4 that fits, in H.264 for any
  player or AV1 for a sharper picture at the same size.
- **Popup:** Every job with progress, speed and ETA. Pause, resume, cancel and retry downloads,
  open finished files or show them in their folder, and update yt-dlp.
- **Notifications:** One when a video finishes or fails, and one summary per playlist or channel.
- **Files:** Saved to Downloads as Title.ext without ever replacing a file, with the title,
  channel, upload date, description and link embedded.
- **Settings:** Can use your Firefox cookies for age-restricted, members-only or private videos.
- **Helper:** One program for Windows, macOS and Linux that installs itself, fetches yt-dlp and
  ffmpeg on first run and starts whenever Firefox needs it.
