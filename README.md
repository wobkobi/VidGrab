# VidGrab

YouTube videos, Shorts and playlists, downloaded from Firefox on Windows in one click.

**Version 2.15.1** · [Add-on on AMO](https://addons.mozilla.org/firefox/addon/vidgrab/) · [Helper download](https://github.com/wobkobi/VidGrab/releases/latest) · [Changelog](CHANGELOG.md)

- **One click**: a download button on watch pages, Shorts, the three-dot menu and playlists.
- **Video or audio**: pick the quality, codec and MP4 or MKV, or save MP3 or M4A.
- **Clips and size limits**: cut out part of a video, or shrink it to fit Discord's 20 MB or any other limit.
- **A proper queue**: parallel downloads with pause, resume, cancel and retry in the toolbar popup.
- **Signed-in videos**: can use your Firefox cookies for age-restricted, members-only or private videos.
- **Looks after itself**: a small helper drives [yt-dlp](https://github.com/yt-dlp/yt-dlp) and ffmpeg and keeps yt-dlp up to date.

## Setup

Needs Firefox 142+ and Windows 10 or 11 (x64; ARM runs it through emulation).

1. **Download the helper**, `VidGrab-<version>-setup-x64.exe`, from the [latest release](https://github.com/wobkobi/VidGrab/releases/latest).
2. **Double-click it once.** No admin rights needed. It isn't code-signed, so SmartScreen may say "Windows protected your PC"; click **More info > Run anyway**.
3. **Install [VidGrab for YouTube](https://addons.mozilla.org/firefox/addon/vidgrab/)** from addons.mozilla.org.

The order doesn't matter and no restart is needed. On first run the helper downloads yt-dlp, Deno (which yt-dlp needs for YouTube) and, if it isn't installed, ffmpeg (about 170 MB together). It installs to `%LOCALAPPDATA%\VidGrab\`, so you can delete the downloaded file; uninstall it from Settings > Apps.

## Using it

Click **Download** next to Like for your default format, or the arrow beside it for the options panel. Playlists get a **Download playlist** button in the header, and every video card's three-dot menu gets **Download with VidGrab**, with the presets and the full panel a click away. Progress, pause and retry are in the toolbar popup.

## More

- [Using VidGrab](docs/usage.md): the panel, playlists, clips, Max size, the popup and where files are saved.
- [Options](docs/options.md): every setting and its default.
- [Troubleshooting](docs/troubleshooting.md): common errors and fixes.
- [How it works](docs/how-it-works.md): how Max size picks the quality, performance, where yt-dlp, ffmpeg and Deno come from, and what the install changes.
- [Helper API](docs/api.md): the local HTTP API the add-on drives the helper through.

## Privacy

The add-on talks only to the helper on your own computer. The helper connects only to the sites you download from (through yt-dlp) and to GitHub for yt-dlp, ffmpeg and Deno. Nothing sends analytics or personal data. Firefox cookies are read only when you turn that on, and only for downloads you start.

## Licence

MIT. See [LICENSE](LICENSE).
