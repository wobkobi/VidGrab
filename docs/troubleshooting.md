# Troubleshooting

| Problem | Fix |
|---|---|
| "VidGrab helper not installed" | Download the helper from the [latest release](https://github.com/wobkobi/VidGrab/releases/latest) (the popup and the page button both link there; a fresh install opens it by itself), run it once. The add-on notices it within a few seconds |
| "Helper out of date" | Download the latest helper and run it once; it replaces the installed one |
| "Setting up yt-dlp and ffmpeg" stays for a long time | The first run downloads up to about 170 MB, Deno last. If it shows an error, check your connection and click **Check again**; details are in `data\server.log` |
| "Another program is using the helper's port" | Something other than the helper answered on its port, so the add-on refuses to talk to it. Click **Check again**: the helper then moves to a new random port by itself |
| No button on the page | Reload the tab. If YouTube changed its layout, adjust the selectors in [Options](options.md) |
| "YouTube wants a sign-in" or "Sign in to confirm you're not a bot" | YouTube is checking for bots from your connection. Turn on **Use Firefox cookies** and make sure you are signed in to YouTube in Firefox |
| "Sign in to confirm your age", members-only or private videos | Turn on **Use Firefox cookies** and make sure you are signed in to YouTube in Firefox |
| HTTP 403 or "Requested format is not available" | Usually an outdated yt-dlp. Click **Update** in the popup |
| "Extension was reloaded - refresh this page" | The add-on was reloaded after the tab opened; refresh the tab |
