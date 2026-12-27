# Options

What each VidGrab setting does. The defaults suit most people, so you only need this page to change something.

[Home](../README.md) · [Using VidGrab](usage.md) · **Options** · [Troubleshooting](troubleshooting.md) · [How it works](how-it-works.md) · [API](api.md)

**To open the options**, click the VidGrab button in Firefox's toolbar, then the gear. Click **Save** when you're done; nothing changes until you do.

**On this page**

- [Default download](#default-download)
- [Downloads](#downloads)
- [Saving files](#saving-files)
- [Playlists](#playlists)
- [Advanced: page selectors](#advanced-page-selectors)
- [Backend](#backend)

## Default download

What you get when you click **Download** without opening the panel.

| Setting | Default | What it does |
|---|---|---|
| **Preset** | Standard | Fills in everything below. See [Presets](usage.md#presets) |
| **Type** | Video | Video, or audio only |
| **Quality** | Best | The sharpest picture to download |
| **Codec** | Any | How the video is compressed. H.264 plays on the most devices |
| **Container** | MP4 | MP4 plays almost anywhere; MKV can hold more |
| **Max size** | Off | Shrinks videos to fit a limit, up to 4000 MB. See [Size limit](usage.md#size-limit) |
| **Audio format** | MP3 | MP3, or M4A to keep YouTube's own sound |
| **MP3 bitrate** | Match source | Lower makes smaller files. Match source is best for music |
| **Metadata** | Tags, Chapters | What else goes in the file. See [Extras](usage.md#metadata) |

[Quality and file type](usage.md#quality-and-file-type) explains these in more detail. A greyed-out **Metadata** box can't be used with your other choices.

## Downloads

| Setting | Default | What it does |
|---|---|---|
| **Parallel downloads** | 2 | How many videos download at once, from 1 to 5 |
| **Download speed-up** | 4 | How many parts of a video are fetched at once, from 1 to 8. Lower it if downloads slow down your internet |
| **Use Firefox cookies** | Off | Lets VidGrab download as your signed-in YouTube account |
| **Desktop notifications** | On | Tells you when a download finishes or fails |
| **Update yt-dlp automatically** | On | Keeps the tool that fetches the videos working. It checks once a day and never interrupts a download |

> [!TIP]
> Turn on **Use Firefox cookies** for age-restricted, members-only or private videos, or when YouTube asks you to sign in. You need to be signed in to YouTube in Firefox.

## Saving files

These settings need helper 2.14.0 or newer. With an older one they are hidden.

| Setting | Default | What it does |
|---|---|---|
| **Download folder** | Downloads | Where files go. Click **Browse** or type a full path such as `D:\Videos` |
| **When a file already exists** | Ask | **Ask** waits for you in the popup. **Skip** keeps the old file. **Replace** swaps it. **Keep both** saves the new one as `Title (2)` |

- If the folder is missing or can't be written to, the file goes to Downloads and the download's details say so.
- **Replace** only overwrites a file VidGrab downloaded from the same video. Anything else is kept.

## Playlists

| Setting | Default | What it does |
|---|---|---|
| **Videos listed in the panel** | 200 | How many videos are read when you open a playlist's panel, from 50 to 5000. More makes it slower to open |
| **Most videos per download** | 1000 | How many videos one playlist download can take, from 1 to 2000 |
| **Finished downloads kept** | 500 | How many finished downloads stay in the popup's list, from 50 to 2000. Failed ones stay until you clear them |
| **Number playlist files** | Off | Starts each name with its place in the playlist, like `07 - Title`, so files sort in order |

## Advanced: page selectors

These tell VidGrab where to put its buttons on YouTube. Leave them alone unless the buttons disappear after YouTube changes its page. **Reset selectors** puts them back.

## Backend

**Test backend** checks that the helper is running and shows its version.

**Reset all to defaults** fills the page with the original settings. Click **Save** to keep them.

For what the speed settings cost, see [Performance](how-it-works.md#performance).
