# Troubleshooting

Find the message you see, then follow the steps. To search this page, press Ctrl+F.

[Home](../README.md) · [Using VidGrab](usage.md) · [Options](options.md) · **Troubleshooting** · [How it works](how-it-works.md) · [API](api.md)

**On this page**

- **Setting up:** [Windows or antivirus warning](#windows-or-antivirus-warning) · [Helper not installed](#vidgrab-helper-not-installed) · [Helper out of date](#helper-out-of-date) · [Setup is slow or fails](#setting-up-yt-dlp-and-ffmpeg) · [Backend not running](#backend-not-running) · [Another program is using the helper's port](#another-program-is-using-the-helpers-port)
- **On YouTube:** [No Download button](#no-download-button) · [Extension was reloaded](#extension-was-reloaded---refresh-this-page)
- **Downloading:** [YouTube wants a sign-in](#youtube-wants-a-sign-in) · [Age-restricted, private or members-only](#age-restricted-private-or-members-only) · [Couldn't read Firefox cookies](#couldnt-read-firefox-cookies) · [Video unavailable](#video-unavailable) · [Can't write to the folder](#cant-write-to-the-folder) · [HTTP 403 or format not available](#http-403-or-requested-format-is-not-available)
- [Still stuck?](#still-stuck)

## Setting up

### Windows or antivirus warning

"Windows protected your PC" appears because the helper isn't code-signed. It means Windows doesn't know the publisher, not that it found a virus.

If you downloaded it from the [release page](https://github.com/wobkobi/VidGrab/releases/latest), click **More info**, then **Run anyway**.

To check first that your file is the one that was published:

1. On the release page, find the `sha256:` code beside the setup file.
2. Open PowerShell from the Start menu and run:

   ```powershell
   Get-FileHash "$HOME\Downloads\VidGrab-*-setup-x64.exe"
   ```

3. Compare the two codes. Capital letters don't matter.

> [!WARNING]
> If the codes are different, don't run the file. Delete it and download it again from the release page.

### "VidGrab helper not installed"

The button may say "Helper not installed".

1. Download the setup file from the [latest release](https://github.com/wobkobi/VidGrab/releases/latest).
2. Double-click it, then press Enter to agree.

The add-on notices within a few seconds. If it doesn't, click **Check again** in the popup.

### "Helper out of date"

Download the [latest release](https://github.com/wobkobi/VidGrab/releases/latest) and run it. It replaces the old helper and keeps your settings. Let any downloads finish first, because it stops them.

### "Setting up yt-dlp and ffmpeg"

The first run downloads about 170 MB, so give it a few minutes. If an error appears, fix the cause and click **Try again** in the popup:

| Message | What to do |
|---|---|
| "No internet connection, or GitHub can't be reached" | Check your connection, and that a firewall or VPN isn't blocking GitHub |
| "GitHub is rate-limiting downloads; try again in an hour" | Wait an hour, then try again |
| "The download was corrupted; try again" | Try again |
| "Setting up yt-dlp and ffmpeg failed" | Try again, then look in the [log](#still-stuck) |

### "Backend not running"

The "backend" is the helper.

1. Click the VidGrab button in Firefox's toolbar, then **Start**.
2. If that doesn't help, restart Firefox.
3. If it still doesn't, run the helper's setup file again.

### "Another program is using the helper's port"

Another program has taken the connection the helper uses. Click **Start** in the popup and the helper moves to a new one by itself.

## On YouTube

### No Download button

1. Reload the tab.
2. Check that VidGrab is turned on in Firefox's **Add-ons and themes**.
3. If it's still missing, YouTube may have changed its page. Check for an add-on update.

If you know CSS, you can also change where the buttons go under [Advanced: page selectors](options.md#advanced-page-selectors).

### "Extension was reloaded - refresh this page"

The add-on was updated or restarted while the tab was open. Refresh the tab.

## Downloading

### "YouTube wants a sign-in"

You may also see "Sign in to confirm you're not a bot". YouTube is checking for bots on your connection.

1. Sign in to YouTube in Firefox.
2. Open VidGrab's [Options](options.md#downloads), turn on **Use Firefox cookies** and click **Save**.
3. Retry the download.

### Age-restricted, private or members-only

These need an account that can watch the video. Follow the same steps as [YouTube wants a sign-in](#youtube-wants-a-sign-in). If you can't watch the video in Firefox, VidGrab can't download it.

### "Couldn't read Firefox cookies"

Close any other Firefox profiles, or restart Firefox, then retry.

### "Video unavailable"

The video was removed, made private, or blocked in your country. For "Not out yet", wait until the premiere or stream has finished.

### Can't write to the folder

Windows won't let VidGrab save there. Choose another **Download folder** in [Options](options.md#saving-files), and check that the drive is connected and not full.

### HTTP 403 or "Requested format is not available"

The tool that fetches videos, yt-dlp, is usually out of date. Click **Update** in the popup, then retry. If there is no **Update** button, wait a while and retry.

## Still stuck?

Open the arrow beside the failed download in the popup to see the full error. The helper also keeps a log. To open it, press Windows+R, paste this and press Enter:

```text
notepad %LOCALAPPDATA%\VidGrab\data\server.log
```

Then [open an issue](https://github.com/wobkobi/VidGrab/issues) with the error and what you were trying to do. Read the log before sharing it: it can include video links and your Windows user name.
