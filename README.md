# VidGrab

Download YouTube videos, Shorts, playlists and music from Firefox on Windows, with one click.

![The Download button under a YouTube video, with its options panel open](docs/images/download-panel.webp)

**Version 2.17.1** · [Get the add-on](https://addons.mozilla.org/firefox/addon/vidgrab/) · [Get the helper](https://github.com/wobkobi/VidGrab/releases/latest) · [What's new](CHANGELOG.md)

- **Save a video or just the sound**, in the quality you choose.
- **Save a whole playlist**, or only some of it.
- **Cut out a clip**, or shrink a video to fit Discord's 20 MB limit.
- **Pause, resume and retry** from the toolbar button.
- **Free and open source**, with no ads, accounts or tracking.

## Setup

You need Windows 10 or 11 and Firefox 142 or newer. VidGrab has two parts: an **add-on** that puts the buttons on YouTube, and a **helper** program that does the downloading. An add-on can't save and convert videos by itself.

1. **Install the add-on.** Open [VidGrab for YouTube](https://addons.mozilla.org/firefox/addon/vidgrab/) in Firefox and click **Add to Firefox**.
2. **Download the helper.** Open the [latest release](https://github.com/wobkobi/VidGrab/releases/latest) and click the file ending in `setup-x64.exe`. Its version can be older than the add-on's, because the helper only gets a new one when it changes.
3. **Double-click the file you downloaded.** If Windows says "Windows protected your PC", click **More info**, then **Run anyway**. [Why does it say that?](#is-it-safe)
4. **Read what it will install, then press Enter.** Press **N** instead to cancel; nothing is changed until you agree.

   ![The helper's window, listing what it installs and asking "Install now?"](docs/images/installer-question.webp)

5. **Open a YouTube video and click Download.** The first time, wait a few minutes for the helper to finish getting its tools (about 170 MB).

You don't need to restart anything, and you can delete the setup file afterwards.

## Usage

| To do this | Click |
|---|---|
| Download the video you're watching | **Download**, next to the Like button |
| Pick the quality, or save only the sound | The arrow beside **Download** |
| Download without opening the video | The video's three-dot menu, then **Download with VidGrab** |
| Download a playlist | **Download playlist**, at the top of the playlist page |
| See progress, pause or open a file | The VidGrab button in Firefox's toolbar |

Files go to your Downloads folder unless you [choose another](docs/options.md#saving-files). For clips, music, Discord and everything else, see [Using VidGrab](docs/usage.md).

## Is it safe?

**Why does Windows warn about it?** The helper isn't code-signed. A signing certificate costs money every year, and without one Windows warns about programs it hasn't seen often. The warning means "unknown publisher", not that a virus was found.

**Can I check it myself?** Yes. All the code is [in this repository](https://github.com/wobkobi/VidGrab), and the release page lists a SHA-256 checksum you can [compare with your file](docs/troubleshooting.md#windows-or-antivirus-warning).

**What does it install?** The helper and three well-known free tools:

| Tool | What it does | Comes from |
|---|---|---|
| [yt-dlp](https://github.com/yt-dlp/yt-dlp) | Fetches the videos | Its GitHub releases |
| [ffmpeg](https://ffmpeg.org) | Joins and converts video and sound | [yt-dlp's builds](https://github.com/yt-dlp/FFmpeg-Builds) on GitHub, unless you already have it |
| [Deno](https://deno.com) | yt-dlp needs it for YouTube | Its GitHub releases |

Each download is checked against its published checksum. Everything goes in one folder, `%LOCALAPPDATA%\VidGrab`, without admin rights. It doesn't start with Windows: Firefox starts it when needed, and it closes about 5 minutes after Firefox does.

**What does it connect to?** The add-on talks only to the helper on your own computer. The helper connects to YouTube for your downloads and to GitHub for its tools.

**What about my privacy?** Nothing sends analytics or personal data. Your Firefox cookies are read only if you turn that on, for videos that need you to be signed in.

## Uninstall

1. Open Windows **Settings > Apps**, find **VidGrab helper** and click **Uninstall**. This removes the helper and the tools it downloaded.
2. In Firefox, open the menu, then **Add-ons and themes**, and remove **VidGrab**.

Your downloaded videos stay where they are.

## More help

- [Using VidGrab](docs/usage.md): everything you can do, step by step
- [Options](docs/options.md): what each setting does
- [Troubleshooting](docs/troubleshooting.md): what an error means and how to fix it
- [How it works](docs/how-it-works.md): the technical details
- [Helper API](docs/api.md): for developers

## Licence

MIT. See [LICENSE](LICENSE).
