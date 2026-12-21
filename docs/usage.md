# Using VidGrab

Firefox starts the helper when the add-on needs it. While Firefox is open the add-on checks in every 30 seconds, which keeps the helper running. It exits about 5 minutes after Firefox closes, once nothing is downloading.

## Watch pages and Shorts

A split button sits next to Like (on Shorts, in the action bar).

- **The main part** downloads straight away with your default options. It then shows live progress, "Done", or an error you can click to retry.
- **While a download is active** (queued, running, converting or paused), the arrow turns into an X that cancels it.
- **Otherwise the arrow** opens the panel. **Save as default** there changes what the main button does. The panel has:
  - Video or Audio tabs, with a [preset](#presets) beside them
  - quality (every height the video has, with size estimates), codec and container
  - MP3 or M4A, and the bitrate (never above what the video's own sound supports)
  - [Max size](#size-limit) and [clip](#clips) times
  - an **Extras** row holding the [metadata](#metadata)
- **Played from a playlist** (a watch page with `&list=` in its address), the panel also has a **Download the whole playlist** link, which turns it into that playlist's panel (see [Playlists](#playlists)). Mixes don't have it, since they never end.
- **Choices are kept per video**: close the panel and reopen it on the same video or playlist and everything you picked is still there, clip times and range included. Each tab remembers the last 20, and a video's choices reset to your defaults once it is queued.

The download runs in the helper, so you can leave the page or close the tab once it has started. The popup keeps showing it.

## Three-dot menu

On the home page, search results, related videos and playlists, a video's menu has a **Download with VidGrab** item, with the red VidGrab icon. It is separate from YouTube's own Download.

- **Clicking it** downloads with your default options, whose name shows under the label.
- **The chevron at its end** (or the Right arrow key) unfolds the presets: Standard, Movie, Music, Podcast and Discord, each with what it downloads under its name. Pick one to download as that instead.
- **More options...** opens the full download panel for that video.

A notice in the bottom-left corner confirms a download, and progress is in the popup.

A playlist card's menu has **Download playlist...** instead, which opens the panel for the whole playlist. There is no one-click download for a whole list, so you always see how many videos it has and can pick a range. Mix cards get no item.

## Playlists

A **Download playlist** button in the page header opens the panel in list mode. The same panel opens from **Download playlist...** in a playlist card's three-dot menu, and from **Download the whole playlist** in a video's panel while it plays from a playlist.

- Choose all items or a range such as `1-10,15`.
- Quality is a maximum; items that don't reach it download at their best.
- The panel lists the first 200 videos, and one download queues at most 1000. "All" on a bigger playlist queues the first 1000 and says where the rest start. Both limits are in Options.

## Clips

On a single video, fill in **Start** and/or **End** in the panel: `1:30`, `1:02:05` or plain seconds. An empty start means the beginning and an empty end the end of the video. **Now** next to each field takes the player's current time.

- The times stay filled in when the panel closes, so you can press **Now** for the start, click the video to keep watching, then reopen the panel and press **Now** for the end.
- Only that part is downloaded, cut on the exact second (ffmpeg re-encodes the cut).
- It is saved as `Title (1m30s-4m05s).mp4` or `.mp3`, so a clip never replaces the whole video or another clip.
- Clips combine with **Max size**, which then only has to fit the clip. That is the easy way to get a sharp Discord upload out of a long video.
- A clip is never saved as a default.

## Presets

The **Preset**, beside the Video and Audio tabs in the panel, sets the whole download in one go. Hovering a preset in the list (or in the three-dot menu) shows what it downloads:

| Preset | Download | Embeds |
|---|---|---|
| **Standard** | Video, best quality, any codec, MP4 | Tags, chapters |
| **Movie** | Video, best quality, any codec, MKV (YouTube's own streams, untouched) | Tags, thumbnail, chapters, subtitles, dubbed audio |
| **Music** | Audio, MP3 at the source's rate | Tags, thumbnail |
| **Podcast** | Audio, MP3 96 kbps, plenty for speech | Tags, thumbnail, chapters |
| **Discord** | Video, 1080p, H.264, 20 MB max size | Nothing extra |

Changing anything by hand switches it to **Custom**. Standard is what a fresh install downloads; pick another as your default in [Options](options.md) or with **Save as default**.

## Quality and bitrate

**Quality** lists every height the video has, such as 4320p (8K), 1072p for a widescreen film or 144p.

**Bitrate** for MP3 offers:

| Choice | Use |
|---|---|
| **Match source** | The step that fits the video's own sound: 128 or 160 kbps on most videos, more for a YouTube Music Premium track |
| **128 kbps** | A set size |
| **96 kbps** | A smaller file for talk |
| **64 kbps** | The smallest, for long speech such as audiobooks and lectures |

YouTube's own sound tops out around 130 to 150 kbps even on big channels, and a higher MP3 makes a bigger file that sounds no better. Below 64 kbps an MP3 sounds muffled even for voices. M4A keeps YouTube's own track as it is, with no bitrate to pick.

When your choice is above what the video has, the list shows the closest entry marked *(closest here)* and keeps your choice for other videos. Both lists say *(loading)* until the video's details arrive, and Quality lists up to 1080p until then; Download works meanwhile and gives the same file.

## Metadata

The boxes under **Extras** in the panel choose what is embedded in the file besides the video and sound. Extras starts closed; its line shows what will be embedded, such as `Tags, Cover, Chapters, Subs, Dubs`. Nothing is embedded unless you tick it (or a preset does). Your default is in [Options](options.md), and the panel can change it for one video or playlist.

- **Tags**: title, channel (as artist), upload date, description and video URL.
- **Thumbnail**: the video's thumbnail as cover art.
- **Chapters**: the video's chapter markers, when it has them.
- **Subtitles**: every subtitle language the uploader added. YouTube's automatic captions are not included. YouTube sometimes refuses a burst of subtitle requests, which fails the download; retry it, or untick Subtitles.
- **Dubbed audio**: every language the uploader had dubbed, each as its own audio track with its language set, the original first and marked as the default. YouTube's AI dubs are left out. A video with no dubs downloads as normal.

Every choice needs ffmpeg. Some can't apply, so the panel greys them out and keeps your choice for the next video:

- **A max size** skips the thumbnail, subtitles and dubbed audio, since the re-encode keeps one video and one audio stream.
- **A clip** skips chapters and subtitles, since their times would count from the start of the whole video.
- **Audio** skips subtitles and dubbed audio.
- **On a single video**, Subtitles, Dubbed audio and Chapters say "None on this video" when it has none. When it has some, hovering the box lists them.

Whatever is ticked, every file except an MKV video also gets a stream summary in its comment tag, which Explorer shows under Properties > Details. It reads like `1920x1080, 30 fps, avc1.640028, mp4a.40.2` for video and `MP3, 128 kbps, 48000 Hz, 2 ch` for audio, and gives the new resolution and bitrates for a video converted to fit a max size. It needs ffmpeg.

## Size limit

Set **Max size** in the panel (presets from 10 MB to 1 GB, including 20 MB for Discord, or any custom size). The video is saved as an MP4 that fits, named `Title (20 MB).mp4` so it never replaces a normal download of the same video.

- **Codec**: H.264 plays everywhere. AV1 looks clearly better at the same size but encodes slower, and some phones and older devices cannot play it.
- **Progress**: the job shows "converting" with its own progress while it encodes. Pausing during the conversion keeps the download and restarts the conversion on resume.
- **Too long to fit**: a video that won't fit even at the lowest quality (50 kbps of video at 10 fps, 32 kbps mono sound) fails with the longest length that would fit. Use a clip instead.

How the helper picks the resolution, frame rate, sound and encoder is under [How Max size works](how-it-works.md#max-size).

## Sound in MP4

MP4 downloads prefer AAC sound. When YouTube only has sound that MP4 players handle badly (Opus, Vorbis, FLAC), the sound is re-encoded to AAC (160 kbps stereo, 128 mono, 64 per channel for surround) and the picture is copied untouched.

## Popup

Click the toolbar icon for the helper's status, its ffmpeg and yt-dlp versions, and an **Update** button when a newer yt-dlp is out. Below that is every job (title and channel) with progress, speed and ETA. Click a title to go back to the video.

### Job buttons

- **Pause, resume, cancel and retry** while a job runs or after it fails.
- **Open** and **Show in folder** on a finished job.
- **×** beside a finished, failed or cancelled job removes just that one from the list. The file stays; a failed or cancelled job's leftover pieces are deleted.
- **Replace**, **Skip** and **Keep both** on a job whose file already exists, when Options > When a file already exists is on Ask. Its details show the file that's already there.
  - **Replace** downloads it and swaps it in for the file shown.
  - **Skip** keeps the old file and marks the job Already downloaded.
  - **Keep both** saves the new one as `Title (2)`.

### Playlist cards

Playlist jobs are grouped on one card with a total. The card has:

- **Pause all** while any of its videos are downloading or waiting, and **Resume all** while any are paused
- **Replace all**, **Skip all** and **Keep all** while any wait for a decision
- **Cancel all**, **Retry failed** and **Show folder**

Videos YouTube won't serve (removed, blocked or private) are counted as **unavailable** rather than failed, and Retry failed leaves them out. Each still has its own **Retry**, for after turning on Use Firefox cookies or a VPN.

### Job details

The arrow beside a job's format tag shows:

- the video and audio codecs yt-dlp picked, with resolution, frame rate, HDR, bitrates and sample rate, plus the file type and size
- what a Max size download was converted to, and the clip
- what was embedded. Subtitles, dubbed audio and chapters are listed only when the video had some; hover them for the languages or the chapter count.
- the file name a finished download was **Saved as**, or yt-dlp's full **Error** for a failed one when the row shows a shorter message. Both can be selected and copied.

### Clearing the list

**Clear finished** removes finished jobs from the list. The files stay; the leftover pieces of a failed or cancelled job are deleted. The list keeps the newest 500 finished jobs (Options > Finished downloads kept).

The queue lives in memory only, so it is empty after the helper restarts.

## Notifications

One per finished or failed single video, and one summary per playlist when its last item finishes, with any failed and unavailable videos counted separately. Clicking a notification shows the (first) downloaded file in its folder.

A download that starts waiting because its file already exists raises "A file needs a decision", once per playlist however many of its videos wait. Make the choice in the popup.

## Saved files

- **Where**: your Downloads folder, or the Download folder in Options. Playlist items go into `<folder>\<playlist title>\`.
- **Which video a file is**: each file VidGrab downloads is tagged with its video id in a hidden NTFS stream (a skip leaves the file as it is), so another video with the same title is never skipped or replaced in its place. Drives without NTFS (exFAT, FAT, some network shares) keep the tag only until the helper restarts.
- **Names**: `Title.ext`, or `07 - Title.ext` for playlist items with Options > Number playlist files on. Long titles are shortened so the whole path stays within Windows' 260-character limit, the pieces in `.vidgrab-parts` included.
- **Taken names**: Options > When a file already exists decides.
  - **Ask** (the default) waits in the popup.
  - **Skip** downloads nothing.
  - **Replace** swaps the new file in once it has fully downloaded, but only over that video's own earlier download. Anything else is kept and the new one numbered.
  - **Keep both** saves the new one as `Title (2).ext`, `Title (3).ext` and so on.
- **While downloading**, the separate video and audio streams, fragments and merge files sit in a hidden `.vidgrab-parts` folder inside the download folder, so only finished files appear beside your downloads. They carry the video id (`Title [id].ext`) so two videos with the same title never get mixed up; the id is dropped once the download finishes. The folder is removed once it is empty, and pieces a download left there more than a day ago are deleted when the helper starts.
- **`Title [id].ext` files** already in the folder count as downloaded and keep their name.
- **Metadata**: the stream summary, plus only what you ticked (see [Metadata](#metadata)).

See also [Options](options.md) and [Troubleshooting](troubleshooting.md).
