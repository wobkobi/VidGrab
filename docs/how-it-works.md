# How VidGrab works

The technical details: what runs on your computer, how Max size picks its quality, and what the install changes.

[Home](../README.md) · [Using VidGrab](usage.md) · [Options](options.md) · [Troubleshooting](troubleshooting.md) · **How it works** · [API](api.md)

**On this page**

- [The parts](#the-parts)
- [Install](#install)
- [Where the helper gets its tools](#where-the-helper-gets-its-tools)
- [Max size](#max-size)
- [Performance](#performance)
- [Files on disk](#files-on-disk)
- [Sound and tags](#sound-and-tags)

## The parts

**In short:** the add-on is the buttons, the helper does the work, and both stay on your computer.

```mermaid
flowchart LR
    A[Add-on in Firefox] -->|asks for a download| B[VidGrab helper]
    B --> C[yt-dlp fetches the video]
    C --> D[ffmpeg joins or converts it]
    D --> E[Your folder]
```

- The add-on talks to the helper over a [local HTTP API](api.md) on `127.0.0.1`, which other computers can't reach. A key made at install keeps web pages and other add-ons out.
- Firefox starts the helper when the add-on needs it. The add-on checks in every 30 seconds while Firefox is open, which keeps the helper running.
- The helper exits about 5 minutes after Firefox closes, once nothing is downloading.
- The download list lives in memory only, so it is empty after the helper restarts.

## Install

**In short:** one folder and two registry entries for your Windows account. No admin rights, no service and nothing at Windows startup.

The setup file shows what it will do and waits for a yes, on a first install and on every upgrade. Then it stops a running helper, copies itself and registers with Firefox. The tools are downloaded once that is done.

| What | Where |
|---|---|
| The helper and Firefox's `vidgrab.json` manifest | `%LOCALAPPDATA%\VidGrab\` |
| yt-dlp, ffmpeg and Deno | `%LOCALAPPDATA%\VidGrab\data\tools\` |
| Key, port, settings, update state and log | `%LOCALAPPDATA%\VidGrab\data\` |
| Tells Firefox where the manifest is | `HKCU\Software\Mozilla\NativeMessagingHosts\vidgrab` |
| The **VidGrab helper** entry in Settings > Apps | `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\VidGrab` |

Uninstalling from Settings > Apps, or with `vidgrab uninstall`, removes all of these. Your downloads stay.

**In a script**, skip the question with `--quiet`. Without it, a run that gets no answer changes nothing and exits with code 1.

```powershell
.\VidGrab-2.17.0-setup-x64.exe install --quiet
```

## Where the helper gets its tools

**In short:** from each project's GitHub releases, checked against the published SHA-256 sums.

| Tool | What it is for | Source |
|---|---|---|
| **yt-dlp** | Reads and downloads the videos | The latest [yt-dlp release](https://github.com/yt-dlp/yt-dlp/releases) |
| **ffmpeg** and **ffprobe** | Join, cut and convert | The static GPL build from [yt-dlp/FFmpeg-Builds](https://github.com/yt-dlp/FFmpeg-Builds/releases) |
| **Deno** | Runs the JavaScript yt-dlp needs to answer YouTube's challenges | The latest [Deno release](https://github.com/denoland/deno/releases) |

- **ffmpeg already on `PATH`** is used as it is, if `ffprobe` is there too. Set `VIDGRAB_IGNORE_PATH_FFMPEG=1` to download it anyway.
- **Deno comes last**, and downloads work meanwhile. Without it, YouTube gives a signed-in request (**Use Firefox cookies**) nothing to download. Its cache stays in `data\tmp`.
- **yt-dlp updates itself** once a day while the helper runs, unless you turn that off. An update waits until nothing is downloading.

## Max size

**In short:** VidGrab uses YouTube's own file when a good one already fits. Otherwise it converts the video, lowering the frame rate and resolution together so the picture stays sharp.

### 1. Download or convert

1. If YouTube has H.264 and AAC streams that are small enough, and at least as sharp as a conversion would be, they are downloaded as they are.
2. Otherwise the best source up to a suitable resolution is downloaded and converted at the bitrate that fits.
3. The finished download is measured either way. One that fits is kept, and one that came out too big is converted.

Pausing during a conversion keeps the download and starts the conversion again on resume. If the helper exits partway, the half-done conversion is deleted.

A video fails when it won't fit even at the lowest quality: 50 kbps of video at 10 fps, with 32 kbps mono sound.

### 2. Frame rate

A smaller sharp picture beats a bigger smeared one, so a low bitrate is spread over fewer frames. For H.264:

| Video bitrate | Frame rate |
|---|---|
| Under 200 kbps | Up to 10 fps |
| 200 to 400 kbps | Up to 15 fps |
| 400 kbps and up | Up to 30 fps |

It is never more than the source has. A 60 fps source drops to 30, and a 50 fps one to 25. AV1 keeps up to 30 fps at every bitrate, because motion costs it far less.

### 3. Resolution

VidGrab picks the tallest of 1080p, 720p, 480p, 360p, 240p and 144p that still gets enough bits for each pixel of each frame. It never goes above the source or the quality you chose. AV1 needs fewer bits per pixel, so it gets a taller picture at the same size.

| 20 MB with H.264 | Comes out at |
|---|---|
| 23-minute video | 360p, 10 fps |
| 3-minute music video at 24 fps | 720p, 24 fps |

### 4. Sound

| Whole budget | Sound (AAC) |
|---|---|
| 400 kbps and up | 96 kbps stereo |
| 200 to 400 kbps | 64 kbps stereo |
| Under 200 kbps | 32 kbps mono |

- The sound never gets more than the source has, since that would only take bits from the picture. For HE-AAC and Opus sources the limit is 1.5 times their rate, because plain AAC needs about that much more.
- Mono sound stays mono at half the stereo rate, and at least 32 kbps.
- A video with no sound gives the whole budget to the picture.

### 5. Encoder

| Codec and video bitrate | Encoder |
|---|---|
| **AV1** | SVT-AV1: preset 5 up to 480p, 7 at 720p, 8 above. Always 8 for 20 minutes or longer |
| **H.264 under 1500 kbps** | Two-pass x264, which looks far better than GPU encoders at low bitrates |
| **H.264 at 1500 kbps and up** | The first GPU encoder that passes a one-frame test: NVENC, then Quick Sync, then AMF. Two-pass x264 if there is none |

If a GPU encode fails, two-pass x264 takes over and that GPU encoder isn't used again until the helper restarts. Only NVENC and x264 have been tested on real hardware.

An AV1 download keeps YouTube's own AV1 or H.264 streams when they fit.

### AV1 against H.264

VMAF scores how close a video looks to the original, out of 100. For one 24-minute music video:

| Test | AV1 | Best H.264 |
|---|---|---|
| 20 MB limit | 29 | 13 |
| 770 kbps | 89 | 76 |

## Performance

**In short:** the defaults suit most connections. More speed costs bandwidth, not processor time, unless a video has to be converted.

- **Parallel downloads** run several videos at once. Two is a good balance; more mainly helps with many small files.
- **Download speed-up** fetches parts of one video at once. Lower it if downloads slow down the rest of your network.
- **Low priority:** yt-dlp and the ffmpeg it starts run below normal priority, so they don't compete with games or other apps in front.

### Reading details

Before a download, yt-dlp reads the video's formats and links, which takes several seconds on YouTube. Two things cut the wait:

| | Reuse | Read ahead |
|---|---|---|
| **What** | Details just read, for the panel or a check, are used for the download | The next four queued videos are read while others download, two at a time |
| **Kept for** | 5 minutes, for the last 3 videos | Up to 30 minutes |

- YouTube's links last about six hours. A download whose saved links are refused starts again from the video's page.
- The popup shows a queued video as Reading details, then Ready.
- Reading ahead skips videos whose file is already there. It stops for a few minutes if YouTube asks it to slow down, because a burst of requests can get every download refused.

### Rough file sizes

For 10 minutes of video. 4K is often 1 GB or more. The panel shows an estimate per quality when YouTube gives one.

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

## Files on disk

**In short:** only finished files appear in your folder, and VidGrab knows which video each one came from.

- **Unfinished downloads** sit in a hidden `.vidgrab-parts` folder inside the download folder. Their names include the video id (`Title [id].ext`), so two videos with one title never mix.
- **Clean-up:** the folder goes once it is empty. Pieces left there for more than a day are deleted when the helper starts.
- **Which video a file is:** each finished file is tagged with its video id in a hidden NTFS stream. That is how **Skip** and **Replace** know another video with the same title isn't the same file.
- **Drives without NTFS** (exFAT, FAT and some network shares) can't hold the tag, so the helper remembers it only until it restarts.
- **Replace** swaps the new file in once it has fully downloaded, and only over that video's own earlier download. Any other file is kept and the new one is numbered.
- **A skipped file** is left exactly as it is, without a tag.
- **Older `Title [id].ext` files** already in the folder count as downloaded and keep their name.
- **Long titles** are shortened so the whole path, unfinished pieces included, stays within Windows' 260 characters.

## Sound and tags

**In short:** the picture is never converted unless a max size or a clip needs it, and every file says where it came from.

- **Sound in MP4:** AAC is preferred. When YouTube only has sound that MP4 players handle badly (Opus, Vorbis or FLAC), it is converted to AAC and the picture is copied untouched. Stereo gets 160 kbps, mono 128, and surround 64 per channel.
- **MP3 bitrate:** YouTube's own sound tops out around 130 to 150 kbps, even on big channels. **Match source** therefore gives 128 or 160 kbps on most videos, and more for a YouTube Music Premium track. Below 64 kbps an MP3 sounds muffled even for voices.
- **Clips** are converted where they are cut, so they start and end on the exact second.
- **Source link:** every file keeps the video's address in its tags.
- **Stream summary:** every file except an MKV video also gets a line in its comment tag, which Explorer shows under Properties > Details. It reads like `1920x1080, 30 fps, avc1.640028, mp4a.40.2` or `MP3, 128 kbps, 48000 Hz, 2 ch`, and describes the converted video when a max size was used.
