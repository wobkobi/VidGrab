# Using VidGrab

How to download videos, music, playlists and clips, and where to find them afterwards.

[Home](../README.md) · **Using VidGrab** · [Options](options.md) · [Troubleshooting](troubleshooting.md) · [How it works](how-it-works.md) · [API](api.md)

**On this page**

- [Download a video](#download-a-video)
- [Save just the music](#save-just-the-music)
- [Download without opening the video](#download-without-opening-the-video)
- [Download a playlist](#playlists)
- [Cut a clip](#clips)
- [Fit Discord's limit, or any other size](#size-limit)
- [Presets](#presets)
- [Quality and file type](#quality-and-file-type)
- [Extras: tags, cover, subtitles and more](#metadata)
- [Follow your downloads](#follow-your-downloads)
- [Find your files](#saved-files)

## Download a video

1. Open the video or Short on YouTube.
2. Click **Download**, next to the Like button.

The button shows progress, then "Done". If something goes wrong it shows the error; click it to try again. You can leave the page or close the tab once the download has started.

To choose the quality or anything else first, click the **arrow** beside **Download**. That opens the options panel:

![The options panel, with Video and Audio tabs, a preset, quality, codec, container, max size, clip times and extras](images/download-panel.webp)

- **Download** in the panel downloads this video with these choices.
- **Save as default** makes them what the main button does from now on.
- The panel remembers your choices for a video if you close and reopen it.
- While a download is running, the arrow becomes an **X** that cancels it.

## Save just the music

1. Click the arrow beside **Download**.
2. Choose **Music** under **Preset**. This saves an MP3 with its title, artist and cover.
3. Click **Download**.

For talk, choose **Podcast** instead: a smaller MP3 that still sounds fine for speech.

## Download without opening the video

On the home page, in search results and beside other videos:

1. Click the three dots on the video.
2. Click **Download with VidGrab** to use your default.

![A video's three-dot menu, with Download with VidGrab opened to show the presets](images/three-dot-menu.webp)

Click the small arrow at the end of that line to pick a [preset](#presets) instead, or **More options...** for the full panel. YouTube's own **Download** in the same menu is a separate feature.

A playlist's menu has **Download playlist...**, which opens the panel so you can see how many videos it has first.

## Playlists

1. Open the playlist page and click **Download playlist**.
2. Keep **All**, or choose **Range** and type the ones you want, such as `1-10,15`.
3. Click **Download**.

![The Download playlist button, with its panel open and All selected](images/playlist-panel.webp)

- The videos go in their own folder, named after the playlist.
- **Max quality** is an upper limit. Videos that don't go that high download at their best.
- One download takes up to 1000 videos, and says where to carry on from if there are more. You can [change this](options.md#playlists).
- When you're watching a video from a playlist, its panel also has **Download the whole playlist**.
- YouTube Mixes can't be downloaded as a list, because they never end.

## Clips

To save only part of a video:

1. Go to where the clip should start and open the panel.
2. Click **Now** beside **Start**.
3. Play or skip to where it should end, reopen the panel if it closed, and click **Now** beside **End**.
4. Click **Download**.

You can also type times, such as `1:30`, `1:02:05` or plain seconds. Leave **Start** empty to begin at the beginning, or **End** empty to go to the end.

Clips are cut to the exact second and saved with their times in the name, like `Title (1m30s-4m05s).mp4`. They work on single videos only.

## Size limit

To send a video on Discord, choose the **Discord** preset. It makes a file of 20 MB or less.

For any other limit, set **Max size** in the panel. Choose from 10 MB to 1 GB, or type your own.

> [!TIP]
> The longer the video, the worse it looks when squeezed into a small file. [Cut a clip](#clips) as well and the whole limit goes to the part you want.

- The file is saved as an MP4 named like `Title (20 MB).mp4`, so it never replaces a full-quality download.
- The download may show "converting" for a while. That is the video being made smaller.
- A video that is far too long fails with a message saying the longest length that would fit.
- For **Codec**, H.264 plays everywhere. AV1 looks better at the same size, but takes longer to convert and doesn't play on some phones and older devices.

[How Max size works](how-it-works.md#max-size) explains how it picks the picture and sound quality.

## Presets

A preset fills in the whole panel for you:

| Preset | Good for | What you get |
|---|---|---|
| **Standard** | Most videos | Best quality MP4, with tags and chapters |
| **Movie** | Keeping everything | Best quality MKV, with tags, cover, chapters, subtitles and dubbed audio |
| **Music** | Songs | MP3 at the video's own sound quality, with tags and cover |
| **Podcast** | Talk | Smaller MP3 (96 kbps), with tags, cover and chapters |
| **Discord** | Sharing | 1080p MP4 of 20 MB or less |

Change anything yourself and the preset shows **Custom**. **Standard** is the default until you choose another.

## Quality and file type

If you're not sure, leave these alone: the defaults give the best quality in a file that plays almost anywhere.

| Setting | What it means |
|---|---|
| **Quality** | How sharp the picture is. A bigger number is sharper and makes a bigger file. The list shows what the video really has, with rough sizes |
| **Codec** | How the video is compressed. H.264 plays on the most devices; VP9 and AV1 make smaller files |
| **Container** | The type of file. MP4 plays almost anywhere; MKV keeps YouTube's video and sound exactly as they are |
| **Audio format** | MP3 plays everywhere. M4A keeps YouTube's own sound without converting it |
| **MP3 bitrate** | How much detail the sound keeps. **Match source** is the best choice for music; **96** or **64 kbps** make smaller files for speech |

A higher MP3 bitrate than the video's own sound only makes a bigger file, so VidGrab never goes above it.

*(loading)* beside a list means the video's details are still being read. You don't have to wait: **Download** works straight away. *(closest here)* means this video doesn't have what you chose, so the nearest is used.

## Metadata

Open **Extras** in the panel to choose what else goes in the file:

| Extra | Adds |
|---|---|
| **Tags** | Title, channel, date and description |
| **Thumbnail** | The video's picture as the file's cover |
| **Chapters** | The video's chapter markers |
| **Subtitles** | Every language the uploader added, but not YouTube's automatic captions |
| **Dubbed audio** | Every language the uploader had dubbed, but not YouTube's AI dubs. The original stays first |

A box is greyed out when it can't be used, and your choice is kept for the next video:

- **With a max size**, there is no thumbnail, subtitles or dubbed audio.
- **With a clip**, there are no chapters or subtitles.
- **With audio only**, there are no subtitles or dubbed audio.
- **"None on this video"** means the video doesn't have any.

If a download with subtitles fails, try again or untick **Subtitles**. YouTube sometimes refuses many subtitle requests at once.

The link to the video is always saved in the file, even with **Tags** off.

## Follow your downloads

Click the VidGrab button in Firefox's toolbar to see every download. Click a title to go back to the video.

![The toolbar popup, with one video in progress and one finished](images/popup.webp)

| Button | Does |
|---|---|
| **Pause**, **Resume**, **Cancel**, **Retry** | Controls the download |
| **Open**, **Show in folder** | Finds a finished file |
| **×** | Takes a finished download off the list. The file stays |
| **Clear finished** | Takes finished downloads off the list. The files stay. Failed ones stay listed until only they are left; the button then says **Clear failed** |
| **Update** | Appears when a newer yt-dlp, the tool that fetches the videos, is out |

The arrow beside a download's format shows more: its exact quality, what was added to it, its file name, and the full error if it failed.

**Playlists** share one card, with buttons to pause, resume, cancel or retry everything at once. Videos that are private, removed or blocked are counted as **unavailable**. **Retry failed** skips those, but each has its own **Retry**.

**Notifications** tell you when a video, or a whole playlist, is finished or has failed. Click one to see the file in its folder.

> [!NOTE]
> The list is emptied when the helper restarts. Your files are not affected.

### When the file already exists

VidGrab asks what to do. Open the popup and choose:

| Choice | Does |
|---|---|
| **Replace** | Downloads the video again and swaps it for the file shown |
| **Skip** | Keeps the file you have |
| **Keep both** | Saves the new one as `Title (2)` |

A playlist card has the same choices for all its waiting videos. To always do the same thing, set [When a file already exists](options.md#saving-files).

## Saved files

- **Single videos** go in your Downloads folder, or the [folder you chose](options.md#saving-files).
- **Playlist videos** go in a folder inside it, named after the playlist.
- **Names** are the video's title. Very long titles are shortened, because Windows limits how long a path can be.
- **Unfinished pieces** stay in a hidden `.vidgrab-parts` folder until the download is done, so you only see finished files.

A different video with the same title is never overwritten. [Files on disk](how-it-works.md#files-on-disk) explains how VidGrab tells them apart.
