# How VidGrab works

Details behind [Max size](usage.md#size-limit) and the [Options](options.md).

## Max size

**Download or convert.** When YouTube already has H.264 + AAC streams small enough, and at least as sharp as a conversion would be, they are downloaded as they are. Otherwise the best source up to a suitable resolution is downloaded and re-encoded at the bitrate that fits. The finished download is measured either way: one that fits is kept, one that came out too big is converted. If the helper exits mid-conversion, the half-done work is deleted.

**Frame rate.** The lower the bitrate, the fewer frames and pixels it is spread over, because a smaller sharp picture beats a bigger smeared one. For H.264:

| Video bitrate | Frame rate |
|---|---|
| Under 200 kbps | up to 10 fps |
| 200 to 400 kbps | up to 15 fps |
| 400 kbps and up | up to 30 fps |

It is never more than the source has; a 60 fps source drops to 30 and a 50 fps one to 25. AV1 keeps up to 30 fps at every bitrate, since it loses far less to motion than H.264 does.

**Resolution.** The tallest of 1080p, 720p, 480p, 360p, 240p and 144p that still gets enough bits for each pixel of each frame, never above the source or the chosen quality. AV1 needs fewer bits per pixel, so it gets a taller picture at the same size. For example, with H.264:

- 20 MB over 23 minutes comes out at 360p 10 fps.
- 20 MB over a 3-minute 24 fps music video comes out at 720p 24 fps.

**Sound.** AAC, never more than the downloaded sound itself has (1.5 times that for HE-AAC or Opus, which need about that much more in plain AAC), since extra kbps could not make it sound better and would only come out of the picture.

| Whole budget | Sound |
|---|---|
| 400 kbps and up | 96 kbps stereo |
| 200 to 400 kbps | 64 kbps stereo |
| Under 200 kbps | 32 kbps mono |

Mono sound stays mono at half the stereo rate, at least 32 kbps. A video with no sound gives the whole budget to the picture.

**AV1 against H.264.** On a music video at 20 MB for 24 minutes, AV1 scored VMAF 29 against 13 for the best H.264, and at 770 kbps 89 against 76. An AV1 download keeps YouTube's own AV1 or H.264 streams when they fit, and otherwise converts with SVT-AV1.

**Encoder.**

- **AV1** always uses SVT-AV1: preset 5 up to 480p, 7 at 720p, 8 above.
- **H.264 under 1500 kbps** always uses two-pass x264, because at low bitrates it looks far better than GPU encoders.
- **H.264 at 1500 kbps and up** uses the first GPU encoder that passes a one-frame test: NVENC, then Quick Sync, then AMF. Without one, or if the GPU encode fails, it uses two-pass x264 (and stops using that encoder until the helper restarts). Only NVENC and x264 have been tested on real hardware.

## Performance

- **Parallel downloads** run several videos at once. Two is a good balance; more mainly helps with many small files.
- **Download speed-up** fetches parts of one video at once. This uses more bandwidth, not more CPU. Lower it if downloads slow down the rest of your network.
- **Low priority**: yt-dlp and the ffmpeg it starts run at below-normal priority, so downloads and conversions don't compete with games or other foreground apps.
- **Details read once**: before a download, yt-dlp reads the video's details (its formats and their download links), which takes several seconds on YouTube. When the helper has just read them, for the panel or to check for an existing file, dubbed audio or a max size, the download uses those instead of reading them again. They are reused for up to an hour, well inside the roughly six hours YouTube's links last, and a download whose saved links are refused starts again from the video's page.
- **Read ahead**: once a download is under way, the helper reads the details of the next four queued videos, two at a time, so each starts as soon as a slot frees up. The popup shows a queued video as Reading details, then Ready. It reads no further ahead, skips videos whose file is already there (they need no download), and stops for a few minutes if YouTube asks it to slow down, since a burst of requests can get every download refused for a while. Details read ahead are kept for up to 30 minutes.

Rough file sizes per 10 minutes of video (4K is often 1 GB or more). The panel shows an estimate per quality when YouTube reports one.

| Format | Size |
|---|---|
| 1080p (H.264) | 200 to 350 MB |
| 1080p (VP9/AV1) | 100 to 200 MB |
| 720p (H.264) | 100 to 180 MB |
| 720p (VP9/AV1) | 50 to 100 MB |
| MP3 160 kbps (Match source on a higher Opus track) | about 12 MB |
| MP3 128 kbps (Match source on most videos) | about 10 MB |
| MP3 96 kbps (Podcast) | about 7 MB |
| MP3 64 kbps (speech) | about 5 MB |
| M4A (YouTube's own 128 kbps AAC, no re-encode) | about 10 MB |

## Where the helper gets its tools

- **yt-dlp**: the standalone build from the latest [yt-dlp release](https://github.com/yt-dlp/yt-dlp/releases), checked against the release's `SHA2-256SUMS`.
- **ffmpeg**: an `ffmpeg` and `ffprobe` already on `PATH` are used as they are. Otherwise the helper downloads the static GPL build from [yt-dlp/FFmpeg-Builds](https://github.com/yt-dlp/FFmpeg-Builds/releases), checked against the published SHA-256 sums. Set `VIDGRAB_IGNORE_PATH_FFMPEG=1` to force the download even when ffmpeg is on `PATH`.
- **Deno**: the JavaScript runtime yt-dlp uses to answer YouTube's challenges. Without one, YouTube gives a signed-in request (Use Firefox cookies) nothing to download. The helper downloads the latest [Deno release](https://github.com/denoland/deno/releases), checked against its published SHA-256 sum, after yt-dlp and ffmpeg; downloads work meanwhile. Its cache stays in the helper's `data\tmp` folder.

All three live in the install folder under `data\tools\`. The folder also holds the backend key (`data\token`), settings, update state and the log (`data\server.log`).

## Install

The helper copies itself to `%LOCALAPPDATA%\VidGrab\`, registers with Firefox under `HKCU\Software\Mozilla\NativeMessagingHosts\vidgrab` and lists itself as **VidGrab helper** in Settings > Apps. Running a newer helper upgrades it; uninstalling it from Settings > Apps (or `vidgrab uninstall`) removes it. Firefox starts it when the add-on needs it, and it exits about 5 minutes after Firefox closes once nothing is downloading.
