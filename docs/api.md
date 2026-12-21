# Helper API

The HTTP API the add-on uses to drive the helper.

The helper listens on `127.0.0.1` only, on a port picked at random (20000 to 32767) the first time it runs and saved in `data\port`. The native messaging host tells the add-on the port along with the key, and picks a new port if another program has taken it.

## Request rules

- Every request must send `X-YTDL-Client: 1`, and any `Origin` header must start with `moz-extension://` (403 otherwise).
- Every request except `GET /health` must also send `X-YTDL-Token` with the per-install key in `data\token` (401 otherwise). The native messaging host hands that key to the add-on, so other add-ons and local programs cannot drive the helper.
- `GET /health?nonce=<hex>` adds `proof`, the hex HMAC-SHA256 of the nonce under the key. The add-on and the native host check it before trusting whatever answers on the port.
- Errors are JSON `{"error": "...", "detail": "..."}`.

## Endpoints

| Method and path | Body or query | Response |
|---|---|---|
| `GET /health` | `?nonce=` (optional) | `{status, version, ffmpeg, yt_dlp_version, yt_dlp_latest, update_available, concurrency, fragments, cookies, auto_update, tools: {state, step, percent, error, detail?}, setup_retry, remove_job, file_handling, pick_folder}`, plus `proof` when a nonce is sent. `setup_retry` is `true` on helpers that have `POST /setup`, `remove_job` on helpers that have `DELETE /jobs/{id}`, `file_handling` on helpers that take the `file_exists`, `number_prefix` and `download_dir` options and `POST /jobs/{id}/resolve`, and `pick_folder` on helpers that have `POST /pick-folder` |
| `GET /info` | `?url=` | `{kind, id, title, uploader, duration, qualities: [{height, codecs, filesize_est}], audio_abr?, entry_count, entries, extras}`. `audio_abr` is the best audio-only stream's bitrate in kbps (original-language tracks only when yt-dlp marks one, so dubs don't count), left out when none reports one and for a playlist. A video's `extras` is `{subtitles, dubs, chapters}`: subtitle language names, the audio language codes `embed_dubs` would keep (original first, empty without a recorded dub) and the chapter count; a playlist has none. 400 bad URL, 502 yt-dlp failure, 503 during setup, 504 after 20s plus 40 ms per `list_limit` entry for a playlist. Lists stop at `list_limit` entries, with `entry_count` null past it |
| `POST /jobs` | `{url, options: {kind, quality, codec, container, audio_format, audio_bitrate, max_size_mb, clip_start, clip_end, embed_*, file_exists, number_prefix, download_dir}, items?}` | 202 `{jobs: [Job]}`, plus `capped` (videos queued) and `next` (list position the rest start at) when the selection was over `group_limit`. 400 bad URL or items, or a clip on a playlist, 422 needs ffmpeg, 503 during setup |
| `GET /jobs` | | `{jobs: [Job]}` |
| `POST /jobs/{id}/{action}` | action: `pause`, `resume`, `cancel`, `retry`, `open`, `reveal` | `{job: Job}`. 404 unknown id, 409 invalid transition or file missing. A `waiting` job can be cancelled but not paused |
| `POST /jobs/{id}/resolve` | `{action}`: `replace`, `skip` or `keep` | `{job: Job}`. Decides for a `waiting` job: `skip` completes it with the file already there, `replace` and `keep` queue it to download and then replace that file or save beside it. `skip` on a file that has gone since downloads as normal. `replace` overwrites only the file the job showed in `existing`, and not if it has become another video's; otherwise the new file is numbered with a `warning`. 400 missing or unknown action, 404 unknown id, 409 when the job isn't waiting |
| `DELETE /jobs/{id}` | | `{removed: 1}`. Forgets one complete, failed or cancelled job, even one inside a playlist; the file is kept, and a failed or cancelled job's partial files are deleted. 404 unknown id, 409 while the job is active or a cancelled job's process is still stopping |
| `DELETE /jobs` | `?finished=true`, with `&failed=true` to also clear downloads with a failed or cancelled video | `{removed}` (files are kept) |
| `PUT /settings` | `{concurrency?: 1-5, fragments?: 1-8, cookies?, auto_update?, list_limit?: 50-5000, group_limit?: 1-2000, keep_finished?: 50-2000}` | Settings object |
| `POST /update` | | `{updated, version}`. 409 while downloads are active or the yt-dlp and ffmpeg setup is downloading |
| `POST /setup` | | `{tools}`, the same object as in `/health`. Restarts the yt-dlp and ffmpeg setup when it failed (`tools.state` `error`); any other state is answered as it is |
| `POST /pick-folder` | | `{path}`, or `{cancelled: true}` when the window was closed or nothing was picked within 5 minutes. Shows the Windows folder window; the add-on puts the path in the Download folder field. 409 while a window is already open, 500 when it can't be shown |
| `POST /shutdown` | | `{status: "stopping"}`, then cancels running jobs and exits. Used by install and uninstall |

## Option values

| Option | Values |
|---|---|
| `kind` | `video` or `audio` |
| `quality` | `best` or a whole height from 144 to 4320 (the shorter side of the frame, as `/info` reports it). A maximum: the tallest stream at or below it downloads |
| `codec` | `any`, `h264`, `vp9` or `av1`. With `max_size_mb`, `av1` converts to AV1 and every other value to H.264 |
| `container` | `mp4` or `mkv` |
| `audio_format` | `mp3` or `m4a`. `m4a` keeps the best AAC track (YouTube's 5.1 AC-3 and E-AC-3, also m4a, only when there's no AAC) |
| `audio_bitrate` | `source`, `320`, `256`, `192`, `160`, `128`, `96` or `64` (the default is `source`). MP3 only. The source's cap is the smallest of 64, 96, 128, 160, 192, 256 and 320 that its `audio_abr` is at most 5% over (320 above that), so YouTube's 129.5 kbps AAC caps at 128: `source` encodes at the cap and a higher number is lowered to it. A job without loaded details reads them first; when that fails `source` encodes at 160 (the highest a regular YouTube track caps at) and a number as given |
| `max_size_mb` | `0` (off, the default) or 1 to 4000. Video only; forces MP4 and needs ffmpeg (422 without it) |
| `clip_start`, `clip_end` | Whole seconds, 0 to 360000, both 0 by default. `clip_end` 0 means the end of the video, otherwise it must be after `clip_start`. Needs ffmpeg; single videos only |
| `embed_tags`, `embed_thumbnail`, `embed_chapters`, `embed_subs`, `embed_dubs` | Booleans, all `false` by default. Need ffmpeg and are skipped without it. `embed_dubs` keeps every human-dubbed language as its own audio track, original first (AI dubs are left out). A max size skips the thumbnail, subtitles and dubs, a clip skips chapters and subtitles, and audio skips subtitles and dubs. With ffmpeg every file except an MKV video gets a stream summary in its comment tag whatever these say |
| `file_exists` | What to do when the finished file's name is already taken: `ask` (wait as `waiting` for `POST /jobs/{id}/resolve`), `skip` (complete with that file without downloading), `replace` (download, then swap the new file in) or `keep` (save as `Title (2).ext`, the default when left out). The name is predicted from the title before downloading; a name it misses is numbered as with `keep`. Each finished file is tagged with its video id (an NTFS alternate data stream, `<file>:vidgrab.id`, plus a record for this session on volumes without streams, which stops counting once the file's size or modified time changes). A skip tags nothing, so a file of unknown owner stays unknown. A file tagged as another video's counts as free: never skipped, waited on or replaced, so the new file is numbered. `replace` overwrites only a file tagged as the same video; an untagged file is kept and the new one numbered with a `warning`, unless the user chose Replace for it while the job was `waiting`. If the swap fails the new file is saved beside the old one with a `warning` |
| `number_prefix` | Boolean, `false` by default. Playlist items get their list position at the start of the name, `07 - Title`, zero-padded to the list's length and at least two digits. Single videos never do |
| `download_dir` | Full path of the folder to save in, `""` (the default) for Downloads. Checked when the job is created: a folder that is missing, not absolute, a device path (`\\?\` or `\\.\`) or can't be written to falls back to Downloads with a `warning`. Up to 500 characters. Stale pieces in its `.vidgrab-parts` are swept the first time a download goes there in a session |
| `items` | A 1-based range like `1-10,15` |

`tools.state` is `installing`, `ready` or `error`. After an error, `tools.error` is a short message saying what went wrong (no connection, GitHub rate limiting, a corrupted download, or "Setting up yt-dlp and ffmpeg failed") and `tools.detail` the raw error behind it. When only the ffmpeg step failed, yt-dlp is still used: `/info` and downloads that don't need ffmpeg work, `ffmpeg` stays `false` and the rest get the 422 "needs ffmpeg" answer.

## Job

`{id, group_id, group_title, url, title, channel, kind, status, stage, percent, speed, eta, filename, filepath, error, detail, options, created_at, format, converted, embedded, warning?, existing?, skipped?, details?}`.

- `error` is a short message saying what to do for common failures (a sign-in or age check, a private or members-only video, Firefox's cookies locked, the download folder not writable), otherwise yt-dlp's own error line. `detail` keeps the raw output.
- `warning` is only present when the download took a fallback instead of failing: it kept one audio track because the dubs could not be listed, an MP3's source bitrate could not be read (only when that could have lowered it), the MP4's sound could not be converted to AAC, the existing file could not or may not be replaced (it failed, it wasn't VidGrab's, its name changed after the decision, or it became another video's), or `download_dir` could not be used. A skipped job's is `Already downloaded`.
- `options.audio_bitrate` is the rate an MP3 run encoded at (`source` and capped numbers resolved); a queued job that hasn't run yet shows what was asked for.
- `existing` is the full path of the file already there, only while the job is `waiting`.
- `details` is only present on a `queued` job whose details are read ahead of its download: `reading`, then `ready` once they are held.
- `skipped` is `true` on a `complete` job that downloaded nothing because its file existed (`file_exists` `skip`, or the `skip` decision); `filepath` is that file.

- `format` is `null` until yt-dlp has picked a format, then `{format_id, format_note, ext, vcodec, acodec, width, height, fps, dynamic_range, vbr, abr, tbr, asr, audio_channels, filesize, size_approx}`. Fields yt-dlp doesn't know are left out. A merged download is one format, such as `137+140`. When MP4 sound is re-encoded to AAC, `acodec` and `abr` describe the new sound.
- `converted` is `null` unless a size-limited video was re-encoded, then `{codec, encoder, height, fps, video_kbps, audio_kbps, channels}`.
- `embedded` is `{subtitles, dubs, chapters}`: the subtitle language names, the audio tracks' language codes (original first) and the chapter count going into the file. Each is `null` until known or when not asked for, and empty or `0` when the video had none. Subtitles and chapters arrive with `format`; `dubs` before the download starts, empty when only the original track is kept.

- `status` is `queued`, `downloading`, `processing`, `paused`, `waiting`, `complete`, `error` or `cancelled`. A `waiting` job's file already exists and it waits for `POST /jobs/{id}/resolve`. Like a paused job it holds no download slot and doesn't keep an idle helper running; the add-on's polling does while it shows. Jobs live in memory only, so a restart drops waiting jobs like any other.
- `stage` is `""` except while a size-limited video is re-encoded, when it is `converting`. The status then stays `processing`, `percent` runs 0-100 for the conversion, `speed` reads like `2.4x` and `eta` is set when known.
