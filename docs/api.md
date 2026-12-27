# Helper API

The local HTTP API the add-on uses to drive the helper. This page is for developers; you don't need it to use VidGrab.

[Home](../README.md) · [Using VidGrab](usage.md) · [Options](options.md) · [Troubleshooting](troubleshooting.md) · [How it works](how-it-works.md) · **API**

**On this page**

- [Quick start](#quick-start)
- [Request rules](#request-rules)
- [Endpoints](#endpoints)
  - **Status and setup:** [`GET /health`](#get-health) · [`POST /setup`](#post-setup) · [`POST /update`](#post-update) · [`POST /shutdown`](#post-shutdown)
  - **Videos:** [`GET /info`](#get-info)
  - **Jobs:** [`POST /jobs`](#post-jobs) · [`GET /jobs`](#get-jobs) · [`POST /jobs/{id}/{action}`](#post-jobsidaction) · [`POST /jobs/{id}/resolve`](#post-jobsidresolve) · [`DELETE /jobs/{id}`](#delete-jobsid) · [`DELETE /jobs`](#delete-jobs)
  - **Settings:** [`PUT /settings`](#put-settings) · [`POST /pick-folder`](#post-pick-folder)
- [Download options](#download-options)
- [The Job object](#the-job-object)

## Quick start

With the helper installed and Firefox open, run this in PowerShell:

```powershell
$data = "$env:LOCALAPPDATA\VidGrab\data"
$base = "http://127.0.0.1:$(Get-Content $data\port)"
$headers = @{
  "X-YTDL-Client" = "1"
  "X-YTDL-Token"  = (Get-Content $data\token)
}

# Is it running?
Invoke-RestMethod "$base/health" -Headers $headers

# What does this playlist hold?
$url = [uri]::EscapeDataString("https://www.youtube.com/playlist?list=PLoieWSdjTgUL0owghq6DWTiQf2nUcghJ2")
Invoke-RestMethod "$base/info?url=$url" -Headers $headers
```

> [!WARNING]
> The token lets any program on your computer use the helper. Don't share it or commit it.

## Request rules

The helper listens on `127.0.0.1` only. It picks a random port from 20000 to 32767 the first time it runs and saves it in `data\port`. If another program takes that port, it picks a new one.

| Header | Needed for | Value |
|---|---|---|
| `X-YTDL-Client` | Every request | `1` |
| `X-YTDL-Token` | Everything except `GET /health` | The key in `data\token` |
| `Origin` | Optional | Must start with `moz-extension://` when sent |

The native messaging host gives the add-on the port and the key, so web pages and other add-ons can't drive the helper.

### Errors

Every error is JSON. `detail` is left out when there is nothing to add.

```json
{
  "error": "Invalid request",
  "detail": "query.url: Field required"
}
```

These can come from any endpoint. Each endpoint below lists only its own.

| Status | Cause |
|---|---|
| 400 | A body or query value isn't valid |
| 401 | The key is missing or wrong |
| 403 | `X-YTDL-Client` is missing, or the `Host` or `Origin` isn't allowed |
| 404 | Unknown path |
| 405 | Wrong method for the path |
| 413 | The request body is too large |
| 500 | Something unexpected; see `data\server.log` |

## Endpoints

### `GET /health`

Reports the helper's status, versions, settings and features. Works without the key.

| Query | Type | Meaning |
|---|---|---|
| `nonce` | string, optional | Up to 128 characters. Adds `proof` to the answer |

```json
{
  "status": "ok",
  "version": "2.17.0",
  "ffmpeg": true,
  "yt_dlp_version": "2026.12.20",
  "yt_dlp_latest": "2026.12.20",
  "update_available": false,
  "concurrency": 2,
  "fragments": 4,
  "cookies": false,
  "auto_update": true,
  "tools": {
    "state": "ready",
    "step": "",
    "percent": 100,
    "error": ""
  },
  "setup_retry": true,
  "remove_job": true,
  "file_handling": true,
  "pick_folder": true
}
```

| Field | Type | Meaning |
|---|---|---|
| `status` | string | Always `ok` |
| `version` | string | The helper's version |
| `ffmpeg` | boolean | Whether ffmpeg is ready |
| `yt_dlp_version` | string | The installed yt-dlp, or `unknown` until it has been read |
| `yt_dlp_latest` | string or null | The newest yt-dlp, null until checked |
| `update_available` | boolean | Whether yt-dlp can be updated |
| `concurrency`, `fragments`, `cookies`, `auto_update` | | The current [settings](#put-settings) |
| `tools` | object | Setup progress, below |
| `proof` | string | Only with `nonce`: the hex HMAC-SHA256 of the nonce under the key. Check it before trusting whatever answers on the port |

**`tools`**

| Field | Type | Meaning |
|---|---|---|
| `state` | string | `installing`, `ready` or `error` |
| `step` | string | What is being set up |
| `percent` | number | Progress |
| `error` | string | A short message after a failure |
| `detail` | string | The raw error behind it. Left out when there is none |

If only the ffmpeg step fails, yt-dlp is still used. `ffmpeg` stays `false`, and downloads that need it get a 422.

**Feature flags** tell the add-on what this helper supports:

| Flag | `true` when the helper has |
|---|---|
| `setup_retry` | `POST /setup` |
| `remove_job` | `DELETE /jobs/{id}` |
| `file_handling` | The `file_exists`, `number_prefix` and `download_dir` options, and `POST /jobs/{id}/resolve` |
| `pick_folder` | `POST /pick-folder` |

### `POST /setup`

Tries the tool setup again after it failed. In any other state it changes nothing. Answers with `tools` as in [`GET /health`](#get-health).

```json
{
  "tools": {
    "state": "installing",
    "step": "Downloading yt-dlp",
    "percent": 12.5,
    "error": ""
  }
}
```

### `POST /update`

Updates yt-dlp.

```json
{
  "updated": true,
  "version": "2026.12.20"
}
```

| Status | Cause |
|---|---|
| 409 | Downloads are active, or the setup is still downloading |
| 502 | The update failed |

### `POST /shutdown`

Cancels running jobs and stops the helper. Install and uninstall use it.

```json
{
  "status": "stopping"
}
```

### `GET /info`

Reads a video or playlist without downloading it.

| Query | Type | Meaning |
|---|---|---|
| `url` | string, required | A youtube.com or youtu.be address |

**A video:**

```json
{
  "kind": "video",
  "id": "sRuCvdT8H_Y",
  "title": "Cats (2023 Remix)",
  "uploader": "The Living Tombstone",
  "duration": 121,
  "qualities": [
    { "height": 1080, "codecs": ["h264", "vp9", "av1"], "filesize_est": 31400000 },
    { "height": 720, "codecs": ["h264", "vp9"], "filesize_est": null }
  ],
  "audio_abr": 129.5,
  "entry_count": null,
  "entries": null,
  "extras": {
    "subtitles": ["English"],
    "dubs": [],
    "chapters": 0
  }
}
```

**A playlist:**

```json
{
  "kind": "playlist",
  "id": "PLoieWSdjTgUL0owghq6DWTiQf2nUcghJ2",
  "title": "EVERY FULL EPISODE",
  "uploader": "Kitchen Nightmares",
  "duration": null,
  "qualities": [],
  "entry_count": 153,
  "entries": [
    { "id": "0b7QxdubrLI", "title": "Gordon Ramsay Revisits Down City | Kitchen Nightmares" }
  ]
}
```

The numbers in the video example are samples.

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | `video` or `playlist` |
| `id`, `title`, `uploader` | string or null | As yt-dlp reports them |
| `duration` | number or null | Seconds |
| `qualities[].height` | number | The shorter side of the frame |
| `qualities[].codecs` | array | Codecs available at that height |
| `qualities[].filesize_est` | number or null | Estimated bytes |
| `audio_abr` | number | The best audio-only stream in kbps. Dubs don't count when yt-dlp marks the original. Left out for a playlist, or when unknown |
| `entry_count` | number or null | How many videos the playlist has. Null for a video, and when the list is longer than `list_limit` |
| `entries` | array or null | The first `list_limit` videos. Null for a video |
| `extras.subtitles` | array | Names of the uploader's subtitle languages |
| `extras.dubs` | array | Language codes `embed_dubs` would keep, original first. Empty when there is no recorded dub |
| `extras.chapters` | number | How many chapters. `extras` is left out for a playlist |

| Status | Cause |
|---|---|
| 400 | `url` is missing or isn't a YouTube video or playlist |
| 502 | yt-dlp failed |
| 503 | yt-dlp is still being set up |
| 504 | Took over 20 seconds, plus 40 ms per `list_limit` entry for a playlist |

### `POST /jobs`

Queues a video, or a playlist's videos. Answers 202.

| Field | Type | Meaning |
|---|---|---|
| `url` | string, required | A video or playlist address |
| `options` | object | [Download options](#download-options). Any left out use their default |
| `items` | string or null | For a playlist, a range counted from 1, like `1-10,15` |

```json
{
  "url": "https://www.youtube.com/playlist?list=PLoieWSdjTgUL0owghq6DWTiQf2nUcghJ2",
  "options": {
    "kind": "video",
    "quality": "1080",
    "container": "mp4",
    "embed_tags": true
  },
  "items": "1-10,15"
}
```

The answer is `{"jobs": [...]}`, a list of [Job objects](#the-job-object). When the selection is over `group_limit`, it has two more fields:

| Field | Type | Meaning |
|---|---|---|
| `capped` | number | How many videos were queued |
| `next` | number | The list position the rest start at |

| Status | Cause |
|---|---|
| 400 | The address, options or range isn't valid, no videos are in the range, or a clip was asked for on a playlist |
| 422 | The download needs ffmpeg, which isn't ready |
| 502, 504 | yt-dlp couldn't list the playlist, or took too long |
| 503 | yt-dlp is still being set up |

### `GET /jobs`

Lists every job as `{"jobs": [...]}`, a list of [Job objects](#the-job-object).

### `POST /jobs/{id}/{action}`

Controls one job. Answers `{"job": {...}}`, the updated [Job object](#the-job-object).

| Action | Does |
|---|---|
| `pause` | Pauses the download. A `waiting` job can't be paused |
| `resume` | Carries on a paused job |
| `cancel` | Stops the job |
| `retry` | Queues a failed or cancelled job again |
| `open` | Opens the finished file |
| `reveal` | Shows the finished file in its folder |

| Status | Cause |
|---|---|
| 404 | Unknown job or action |
| 409 | The job's status doesn't allow it, or the file is missing or can't be opened |

### `POST /jobs/{id}/resolve`

Decides what happens to a `waiting` job, whose file already exists. Answers `{"job": {...}}`.

```json
{
  "action": "replace"
}
```

| Action | Does |
|---|---|
| `replace` | Downloads, then swaps the new file in |
| `skip` | Completes the job with the file already there. If that file has gone, downloads as normal |
| `keep` | Downloads and saves beside the old file |

`replace` only overwrites the file shown in the job's `existing`, and not if it has since become another video's. Otherwise the new file is numbered and the job has a `warning`.

| Status | Cause |
|---|---|
| 400 | `action` is missing or unknown |
| 404 | Unknown job |
| 409 | The job isn't waiting |

### `DELETE /jobs/{id}`

Forgets one complete, failed or cancelled job, even one inside a playlist. A finished file is kept. A failed or cancelled job's partial files are deleted.

```json
{
  "removed": 1
}
```

| Status | Cause |
|---|---|
| 404 | Unknown job |
| 409 | The job is active, or its process is still stopping |

### `DELETE /jobs`

Clears finished and cancelled jobs from the list. Finished files are kept; the partial files of failed and cancelled ones are deleted. A playlist stays until all its videos are done. Answers `{"removed": 3}`, the number cleared.

| Query | Type | Meaning |
|---|---|---|
| `finished` | boolean, required | Must be `true` |
| `failed` | boolean, optional | `true` also clears downloads with a failed video, which otherwise stay |

| Status | Cause |
|---|---|
| 400 | `finished` isn't `true` |

### `PUT /settings`

Changes the settings sent and keeps the rest. Answers with all of them. They are saved and survive a restart.

| Field | Values | Default | Meaning |
|---|---|---|---|
| `concurrency` | 1 to 5 | 2 | Downloads at once |
| `fragments` | 1 to 8 | 4 | Parts of a video fetched at once |
| `cookies` | boolean | `false` | Use Firefox's cookies |
| `auto_update` | boolean | `true` | Update yt-dlp automatically |
| `list_limit` | 50 to 5000 | 200 | Playlist videos `/info` lists |
| `group_limit` | 1 to 2000 | 1000 | Videos one playlist download queues |
| `keep_finished` | 50 to 2000 | 500 | Complete jobs remembered |

Request:

```json
{
  "concurrency": 3
}
```

Response:

```json
{
  "concurrency": 3,
  "fragments": 4,
  "cookies": false,
  "auto_update": true,
  "list_limit": 200,
  "group_limit": 1000,
  "keep_finished": 500
}
```

### `POST /pick-folder`

Shows the Windows folder window and waits for a choice.

```json
{
  "path": "D:\\Videos"
}
```

Answers `{"cancelled": true}` instead when the window is closed, or nothing is picked within 5 minutes.

| Status | Cause |
|---|---|
| 409 | A folder window is already open |
| 500 | The window couldn't be shown |

## Download options

Everything here goes in the `options` of [`POST /jobs`](#post-jobs), and every field is optional.

### Video

| Option | Values | Default |
|---|---|---|
| `kind` | `video`, `audio` | `video` |
| `quality` | `best`, or a height from `144` to `4320`, as a string | `best` |
| `codec` | `any`, `h264`, `vp9`, `av1` | `any` |
| `container` | `mp4`, `mkv` | `mp4` |

- `quality` is a maximum, counted on the shorter side of the frame. The tallest stream at or below it is downloaded.
- With `max_size_mb`, `av1` converts to AV1 and every other `codec` converts to H.264.

### Audio

| Option | Values | Default |
|---|---|---|
| `audio_format` | `mp3`, `m4a` | `mp3` |
| `audio_bitrate` | `source`, `320`, `256`, `192`, `160`, `128`, `96`, `64`, as strings | `source` |

`m4a` keeps the best AAC track. YouTube's 5.1 AC-3 and E-AC-3 tracks are used only when there is no AAC.

**MP3 bitrate.** `audio_bitrate` applies to MP3 only and is capped by the source. The cap is the smallest step (64, 96, 128, 160, 192, 256 or 320) that `audio_abr` is at most 5% over, or 320 above that. YouTube's usual 129.5 kbps therefore caps at 128.

- `source` encodes at the cap, and a number above the cap is lowered to it.
- A job without the video's details reads them first. If that fails, `source` uses 160 and a number is used as given.

### Clip and size

| Option | Values | Default |
|---|---|---|
| `max_size_mb` | 1 to 4000, or `0` for off | `0` |
| `clip_start` | Whole seconds, 0 to 360000 | `0` |
| `clip_end` | Whole seconds, 0 to 360000. `0` means the end of the video | `0` |

- All three need ffmpeg.
- `max_size_mb` is for video only and always saves an MP4. 1 MB is 1,000,000 bytes.
- Clips work on single videos only, and `clip_end` must be after `clip_start`.

### Embeds

| Option | Adds | Default |
|---|---|---|
| `embed_tags` | Title, channel, date and description | `false` |
| `embed_thumbnail` | The thumbnail as cover art | `false` |
| `embed_chapters` | Chapter markers | `false` |
| `embed_subs` | The uploader's subtitles | `false` |
| `embed_dubs` | Every human-dubbed language as its own track, original first. AI dubs are left out | `false` |

These need ffmpeg and are skipped without it. Some are also skipped by other options:

| With | Skipped |
|---|---|
| `max_size_mb` | Thumbnail, subtitles, dubs |
| A clip | Chapters, subtitles |
| `kind` `audio` | Subtitles, dubs |

The video's address is kept in the tags whatever these say. Every file except an MKV video also gets a stream summary in its comment tag.

### Saving

| Option | Values | Default |
|---|---|---|
| `file_exists` | `ask`, `skip`, `replace`, `keep` | `keep` |
| `number_prefix` | boolean | `false` |
| `download_dir` | A full folder path of up to 500 characters, or `""` for Downloads | `""` |

- `number_prefix` starts a playlist video's name with its list position, like `07 - Title`. It is padded to the list's length and at least two digits. Single videos ignore it.
- `download_dir` is checked when the job is created. A folder that is missing, not absolute, not writable, or a device path (`\\?\` or `\\.\`) falls back to Downloads with a `warning`.

### Existing files

`file_exists` says what to do when the finished file's name is taken:

| Value | Does |
|---|---|
| `ask` | Waits as `waiting` for [`POST /jobs/{id}/resolve`](#post-jobsidresolve) |
| `skip` | Completes with that file, without downloading |
| `replace` | Downloads, then swaps the new file in |
| `keep` | Saves as `Title (2).ext` |

The name is predicted from the title before downloading. If the prediction misses, the new file is numbered as with `keep`.

Each finished file is tagged with its video id in an NTFS stream, `<file>:vidgrab.id`. On drives without streams, the helper keeps a record until it restarts, or until the file's size or modified time changes. The tag decides what happens to a taken name:

- **Another video's file** counts as free. It is never skipped, waited on or replaced, so the new file is numbered.
- **An untagged file** isn't replaced. The new one is numbered with a `warning`, unless the user chose Replace for it while the job was `waiting`.
- **A skipped file** isn't tagged, so a file whose owner is unknown stays unknown.
- **If the swap fails**, the new file is saved beside the old one with a `warning`.

## The Job object

```json
{
  "id": "057bb9bc13794afaa57252f704d56be5",
  "group_id": null,
  "group_title": null,
  "url": "https://www.youtube.com/watch?v=sRuCvdT8H_Y",
  "title": "Cats (2023 Remix)",
  "channel": "The Living Tombstone",
  "kind": "video",
  "status": "downloading",
  "stage": "",
  "percent": 42.5,
  "speed": "8.20MiB/s",
  "eta": "00:02",
  "filename": null,
  "filepath": null,
  "error": null,
  "detail": null,
  "options": {
    "kind": "video",
    "quality": "best",
    "codec": "any",
    "container": "mp4",
    "audio_format": "mp3",
    "audio_bitrate": "source",
    "max_size_mb": 0,
    "clip_start": 0,
    "clip_end": 0,
    "embed_tags": true,
    "embed_thumbnail": false,
    "embed_chapters": true,
    "embed_subs": false,
    "embed_dubs": false,
    "file_exists": "ask",
    "number_prefix": false,
    "download_dir": ""
  },
  "created_at": 1798354800.25,
  "format": {
    "format_id": "137+140",
    "ext": "mp4",
    "vcodec": "avc1.640028",
    "acodec": "mp4a.40.2",
    "width": 1920,
    "height": 1080,
    "fps": 30
  },
  "converted": null,
  "embedded": {
    "subtitles": null,
    "dubs": null,
    "chapters": 0
  }
}
```

Jobs live in memory only, so a restart drops them all.

### State

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Names the job in other requests |
| `group_id`, `group_title` | string or null | The playlist it was queued with |
| `url` | string | The video's address |
| `title`, `channel` | string or null | Null until known |
| `kind` | string | `video` or `audio` |
| `status` | string | See below |
| `stage` | string | `converting` while a size-limited video is converted, otherwise `""` |
| `percent` | number | 0 to 100. Starts again for a conversion |
| `speed` | string or null | Download speed, or a rate like `2.4x` while converting |
| `eta` | string or null | Time left, when known |
| `created_at` | number | When it was queued, in Unix seconds |
| `options` | object | The [options](#download-options) it runs with. `audio_bitrate` becomes the real rate once an MP3 runs |
| `details` | string | Only on a `queued` job being read ahead: `reading`, then `ready` |

| `status` | Meaning |
|---|---|
| `queued` | Waiting for a free slot |
| `downloading` | Downloading |
| `processing` | Joining or converting |
| `paused` | Paused |
| `waiting` | The file already exists. Needs [`POST /jobs/{id}/resolve`](#post-jobsidresolve) |
| `complete` | Finished |
| `error` | Failed |
| `cancelled` | Cancelled |

A `waiting` or `paused` job holds no download slot and doesn't keep an idle helper running.

### Messages

| Field | Type | Meaning |
|---|---|---|
| `error` | string or null | What went wrong, and what to do for common failures. Otherwise yt-dlp's own error line |
| `detail` | string or null | The raw output behind it |
| `warning` | string | Only when the download used a fallback instead of failing |

A `warning` appears when:

- the dubs couldn't be listed, so one audio track was kept
- an MP3's source bitrate couldn't be read, and that could have lowered it
- an MP4's sound couldn't be converted to AAC
- the existing file couldn't or may not be replaced
- `download_dir` couldn't be used
- the job was skipped, as `Already downloaded`

### What was downloaded

| Field | Type | Meaning |
|---|---|---|
| `filename`, `filepath` | string or null | The finished file |
| `existing` | string | Only while `waiting`: the full path of the file already there |
| `skipped` | boolean | Only when `true`: nothing was downloaded, and `filepath` is the file already there |
| `format` | object or null | What yt-dlp picked, null until it has |
| `converted` | object or null | How a size-limited video was converted, null if it wasn't |
| `embedded` | object | What goes in the file besides video and sound |

**`format`** leaves out anything yt-dlp doesn't know. A joined download is one format, such as `137+140`. When an MP4's sound is converted to AAC, `acodec` and `abr` describe the new sound.

| Field | Type | Meaning |
|---|---|---|
| `format_id`, `format_note`, `ext` | string | yt-dlp's id, note and file type |
| `vcodec`, `acodec` | string | Video and audio codecs, as yt-dlp names them |
| `width`, `height`, `fps` | number | Picture size and frame rate |
| `dynamic_range` | string | Such as `SDR` or `HDR10` |
| `vbr`, `abr`, `tbr` | number | Video, audio and total bitrate in kbps |
| `asr`, `audio_channels` | number | Sample rate in Hz, and channels |
| `filesize` | number | Bytes |
| `size_approx` | boolean | `true` when `filesize` is an estimate |

**`converted`**

| Field | Type | Meaning |
|---|---|---|
| `codec`, `encoder` | string | `h264` or `av1`, and the ffmpeg encoder used |
| `height`, `fps` | number | The shorter side, and the highest frame rate allowed |
| `video_kbps` | number | Video bitrate |
| `audio_kbps`, `channels` | number | Sound, both 0 for a silent video |

**`embedded`** fields are null until known, or when not asked for. They are empty, or 0, when the video had none.

| Field | Type | Meaning |
|---|---|---|
| `subtitles` | array or null | Language names. Arrives with `format` |
| `dubs` | array or null | Language codes, original first. Arrives before the download starts, and is empty when only the original is kept |
| `chapters` | number or null | How many. Arrives with `format` |
