# Helper API

The HTTP API the add-on uses to drive the helper.

The helper listens on `127.0.0.1` only. Its port is picked at random (20000 to 32767) the first time it runs and saved in `data\port`. The native messaging host gives the add-on the port along with the key, and picks a new port if another program has taken it.

## Request rules

- Every request must send `X-YTDL-Client: 1`. Any `Origin` header must start with `moz-extension://`. Otherwise the answer is 403.
- Every request except `GET /health` must also send `X-YTDL-Token` with the per-install key in `data\token` (401 otherwise). The native messaging host hands that key to the add-on, so other add-ons and local programs cannot drive the helper.
- Errors are JSON `{"error": "...", "detail": "..."}`.

## Endpoints

| Method and path | Does |
|---|---|
| [`GET /health`](#get-health) | Status, versions, settings and feature flags |
| [`GET /info`](#get-info) | Reads a video or playlist |
| [`POST /jobs`](#post-jobs) | Queues downloads |
| `GET /jobs` | Lists jobs: `{jobs: [Job]}` |
| [`POST /jobs/{id}/{action}`](#job-actions) | Pauses, resumes, cancels, retries, opens or reveals a job |
| [`POST /jobs/{id}/resolve`](#post-jobsidresolve) | Decides for a job whose file already exists |
| [`DELETE /jobs/{id}`](#delete-jobsid) | Forgets one finished job |
| [`DELETE /jobs`](#delete-jobs) | Clears finished jobs |
| [`PUT /settings`](#put-settings) | Changes helper settings |
| `POST /update` | Updates yt-dlp: `{updated, version}`. 409 while downloads are active or the setup is downloading |
| `POST /setup` | Restarts a failed yt-dlp and ffmpeg setup (`tools.state` `error`) and answers `{tools}`, the object in `/health`. In any other state it just answers |
| `POST /pick-folder` | Shows the Windows folder window: `{path}`, or `{cancelled: true}` when it was closed or nothing was picked within 5 minutes. 409 while a window is already open, 500 when it can't be shown |
| `POST /shutdown` | `{status: "stopping"}`, then cancels running jobs and exits. Used by install and uninstall |

### GET /health

Query: `?nonce=<hex>`, optional. With it the answer adds `proof`, the hex HMAC-SHA256 of the nonce under the key. The add-on and the native host check it before trusting whatever answers on the port.

```
{status, version, ffmpeg, yt_dlp_version, yt_dlp_latest, update_available,
 concurrency, fragments, cookies, auto_update,
 tools: {state, step, percent, error, detail?},
 setup_retry, remove_job, file_handling, pick_folder, proof?}
```

The feature flags say what an older or newer helper supports:

| Flag | `true` when the helper has |
|---|---|
| `setup_retry` | `POST /setup` |
| `remove_job` | `DELETE /jobs/{id}` |
| `file_handling` | The `file_exists`, `number_prefix` and `download_dir` options, and `POST /jobs/{id}/resolve` |
| `pick_folder` | `POST /pick-folder` |

`tools.state` is `installing`, `ready` or `error`. After an error, `tools.error` is a short message saying what went wrong (no connection, GitHub rate limiting, a corrupted download, or "Setting up yt-dlp and ffmpeg failed") and `tools.detail` is the raw error behind it. When only the ffmpeg step failed, yt-dlp is still used: `/info` and downloads that don't need ffmpeg work, `ffmpeg` stays `false` and the rest get the 422 "needs ffmpeg" answer.

### GET /info

Query: `?url=`.

```
{kind, id, title, uploader, duration,
 qualities: [{height, codecs, filesize_est}], audio_abr?,
 entry_count, entries, extras}
```

- `audio_abr` is the best audio-only stream's bitrate in kbps. Only original-language tracks count when yt-dlp marks one, so dubs don't. It is left out when no stream reports one, and for a playlist.
- `extras` is `{subtitles, dubs, chapters}` for a video: the subtitle language names, the audio language codes `embed_dubs` would keep (original first, empty without a recorded dub) and the chapter count. A playlist has none.
- Lists stop at `list_limit` entries, with `entry_count` null past it.

Errors: 400 bad URL, 502 yt-dlp failure, 503 during setup, 504 after a timeout of 20 s, plus 40 ms per `list_limit` entry for a playlist.

### POST /jobs

```
{url, options: {kind, quality, codec, container, audio_format, audio_bitrate,
                max_size_mb, clip_start, clip_end, embed_*,
                file_exists, number_prefix, download_dir},
 items?}
```

See [Option values](#option-values). Answers 202 `{jobs: [Job]}`. When the selection was over `group_limit`, it also has `capped` (the number of videos queued) and `next` (the list position the rest start at).

Errors: 400 bad URL or items, or a clip on a playlist; 422 needs ffmpeg; 503 during setup.

### Job actions

`POST /jobs/{id}/{action}`, where action is `pause`, `resume`, `cancel`, `retry`, `open` or `reveal`. Answers `{job: Job}`. A `waiting` job can be cancelled but not paused.

Errors: 404 unknown id; 409 invalid transition or file missing.

### POST /jobs/{id}/resolve

Body: `{action}`, one of `replace`, `skip` or `keep`. Decides for a `waiting` job and answers `{job: Job}`.

- `skip` completes the job with the file already there. If that file has gone since, it downloads as normal.
- `replace` and `keep` queue the job to download, then replace that file or save beside it.
- `replace` overwrites only the file the job showed in `existing`, and not if it has since become another video's. Otherwise the new file is numbered, with a `warning`.

Errors: 400 missing or unknown action; 404 unknown id; 409 when the job isn't waiting.

### DELETE /jobs/{id}

Forgets one complete, failed or cancelled job, even one inside a playlist, and answers `{removed: 1}`. The file is kept; a failed or cancelled job's partial files are deleted.

Errors: 404 unknown id; 409 while the job is active or a cancelled job's process is still stopping.

### DELETE /jobs

Query: `?finished=true`, plus `&failed=true` to also clear downloads with a failed or cancelled video. Answers `{removed}`. Files are kept.

### PUT /settings

Body, every field optional:

| Field | Values |
|---|---|
| `concurrency` | 1 to 5 |
| `fragments` | 1 to 8 |
| `cookies` | Boolean |
| `auto_update` | Boolean |
| `list_limit` | 50 to 5000 |
| `group_limit` | 1 to 2000 |
| `keep_finished` | 50 to 2000 |

Answers the whole settings object.

## Option values

| Option | Values |
|---|---|
| `kind` | `video` or `audio` |
| `quality` | `best`, or a whole height from 144 to 4320: the shorter side of the frame, as `/info` reports it. It's a maximum, so the tallest stream at or below it downloads |
| `codec` | `any`, `h264`, `vp9` or `av1`. With `max_size_mb`, `av1` converts to AV1 and every other value to H.264 |
| `container` | `mp4` or `mkv` |
| `audio_format` | `mp3` or `m4a`. `m4a` keeps the best AAC track. YouTube's 5.1 AC-3 and E-AC-3 tracks are also m4a; they're used only when there's no AAC |
| `audio_bitrate` | `source` (the default), `320`, `256`, `192`, `160`, `128`, `96` or `64`. MP3 only. See [MP3 bitrate](#mp3-bitrate) |
| `max_size_mb` | `0` (off, the default) or 1 to 4000. Video only. Forces MP4 and needs ffmpeg (422 without it) |
| `clip_start`, `clip_end` | Whole seconds, 0 to 360000, both 0 by default. `clip_end` 0 means the end of the video; otherwise it must be after `clip_start`. Needs ffmpeg; single videos only |
| `embed_tags`, `embed_thumbnail`, `embed_chapters`, `embed_subs`, `embed_dubs` | Booleans, all `false` by default. See [Embeds](#embeds) |
| `file_exists` | `ask`, `skip`, `replace` or `keep` (the default). See [Existing files](#existing-files) |
| `number_prefix` | Boolean, `false` by default. Playlist items get their list position at the start of the name, like `07 - Title`, zero-padded to the list's length and at least two digits. Single videos never do |
| `download_dir` | Full path of the folder to save in, up to 500 characters, or `""` (the default) for Downloads. Checked when the job is created: a folder that is missing, not absolute, a device path (`\\?\` or `\\.\`) or not writable falls back to Downloads with a `warning`. Stale pieces in its `.vidgrab-parts` folder are swept the first time a download goes there in a session |
| `items` | A 1-based range like `1-10,15` |

### MP3 bitrate

The source's cap is the smallest of 64, 96, 128, 160, 192, 256 and 320 that its `audio_abr` is at most 5% over, or 320 above that. YouTube's usual 129.5 kbps AAC therefore caps at 128.

- `source` encodes at the cap.
- A number above the cap is lowered to it.
- A job without loaded details reads them first. If that fails, `source` encodes at 160 (the highest a regular YouTube track caps at) and a number is used as given.

### Embeds

The `embed_*` options need ffmpeg and are skipped without it.

- `embed_dubs` keeps every human-dubbed language as its own audio track, original first. AI dubs are left out.
- A max size skips the thumbnail, subtitles and dubs. A clip skips chapters and subtitles. Audio skips subtitles and dubs.
- With ffmpeg, every file except an MKV video gets a stream summary in its comment tag, whatever these options say.

### Existing files

`file_exists` says what to do when the finished file's name is already taken:

| Value | Does |
|---|---|
| `ask` | Waits as `waiting` for [`POST /jobs/{id}/resolve`](#post-jobsidresolve) |
| `skip` | Completes with that file, without downloading |
| `replace` | Downloads, then swaps the new file in |
| `keep` | Saves as `Title (2).ext` |

The name is predicted from the title before downloading. A name the prediction misses is numbered as with `keep`.

Each finished file is tagged with its video id: an NTFS alternate data stream, `<file>:vidgrab.id`. On volumes without streams the helper keeps a record for the session instead, which stops counting once the file's size or modified time changes. The tag decides what happens to a taken name:

- A file tagged as another video's counts as free. It is never skipped, waited on or replaced, so the new file is numbered.
- `replace` overwrites only a file tagged as the same video. An untagged file is kept and the new one numbered with a `warning`, unless the user chose Replace for it while the job was `waiting`.
- A skip tags nothing, so a file whose owner is unknown stays unknown.
- If the swap fails, the new file is saved beside the old one with a `warning`.

## Job

```
{id, group_id, group_title, url, title, channel, kind, status, stage,
 percent, speed, eta, filename, filepath, error, detail, options, created_at,
 format, converted, embedded, warning?, existing?, skipped?, details?}
```

### State

- `status` is `queued`, `downloading`, `processing`, `paused`, `waiting`, `complete`, `error` or `cancelled`.
  - A `waiting` job's file already exists, and the job waits for `POST /jobs/{id}/resolve`. Like a paused job it holds no download slot and doesn't keep an idle helper running; the add-on's polling does while the job is shown.
  - Jobs live in memory only, so a restart drops waiting jobs like any other.
- `stage` is `""` except while a size-limited video is re-encoded, when it is `converting`. The status then stays `processing`, `percent` runs 0 to 100 for the conversion, `speed` reads like `2.4x` and `eta` is set when known.
- `details` is only present on a `queued` job whose details are read ahead of its download: `reading`, then `ready` once they are held.
- `existing` is the full path of the file already there, only while the job is `waiting`.
- `skipped` is `true` on a `complete` job that downloaded nothing because its file existed (`file_exists` `skip`, or the `skip` decision). `filepath` is then that file.

### Messages

- `error` is a short message saying what to do for common failures: a sign-in or age check, a private or members-only video, Firefox's cookies locked, or the download folder not writable. Otherwise it is yt-dlp's own error line. `detail` keeps the raw output.
- `warning` is only present when the download took a fallback instead of failing. That happens when:
  - it kept one audio track because the dubs could not be listed
  - an MP3's source bitrate could not be read (only when that could have lowered it)
  - the MP4's sound could not be converted to AAC
  - the existing file could not or may not be replaced: it failed, it wasn't VidGrab's, its name changed after the decision, or it became another video's
  - `download_dir` could not be used

  A skipped job's warning is `Already downloaded`.

### What was downloaded

- `options.audio_bitrate` is the rate an MP3 run encoded at, with `source` and capped numbers resolved. A queued job that hasn't run yet shows what was asked for.
- `format` is `null` until yt-dlp has picked a format, then `{format_id, format_note, ext, vcodec, acodec, width, height, fps, dynamic_range, vbr, abr, tbr, asr, audio_channels, filesize, size_approx}`. Fields yt-dlp doesn't know are left out. A merged download is one format, such as `137+140`. When MP4 sound is re-encoded to AAC, `acodec` and `abr` describe the new sound.
- `converted` is `null` unless a size-limited video was re-encoded, then `{codec, encoder, height, fps, video_kbps, audio_kbps, channels}`.
- `embedded` is `{subtitles, dubs, chapters}`: the subtitle language names, the audio tracks' language codes (original first) and the chapter count going into the file. Each is `null` until known or when not asked for, and empty or `0` when the video had none. Subtitles and chapters arrive with `format`. `dubs` arrives before the download starts, and is empty when only the original track is kept.
