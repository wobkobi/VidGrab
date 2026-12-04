# Options

Open them from the popup's gear button or `about:addons`.

| Setting | Default | Notes |
|---|---|---|
| Preset | Standard | Sets the whole default download; see [Presets](usage.md#presets). Changing a field shows Custom |
| Default download | Video, Best, any codec, MP4 (audio: MP3 192 kbps) | Used by the one-click button |
| Max size | Off | Video only. Up to 4000 MB, where 1 MB = 1,000,000 bytes |
| Metadata | None | Tags, thumbnail, chapters, subtitles and dubbed audio to embed. The panel starts from it; see [Metadata](usage.md#metadata). A box the type or max size rules out is greyed out and keeps your choice |
| Parallel downloads | 2 | 1 to 5 |
| Download speed-up | 4 | Fragments fetched at once per download, 1 to 8 |
| Use Firefox cookies | Off | Passes `--cookies-from-browser firefox` to yt-dlp |
| Videos listed in the panel | 200 | 50 to 5000. A big playlist lists about 40 videos a second, so more makes the panel slower to open |
| Most videos per download | 1000 | 1 to 2000 for one playlist download |
| Finished downloads kept | 500 | 50 to 2000. Past it the oldest successful downloads leave the popup; failed ones stay until cleared |
| Notifications | On | |
| Auto-update yt-dlp | On | Checks GitHub once a day for as long as the helper runs, and only updates while nothing is downloading: an update that downloads held up is installed once they finish |
| Page selectors | | Where the buttons go on watch pages and Shorts. Change these if YouTube moves its buttons; **Reset selectors** restores the defaults |

**Test backend** shows whether the helper is reachable and which versions it runs. **Reset all to defaults** fills the form with the defaults; nothing changes until you click **Save**.

What the speed settings cost is under [Performance](how-it-works.md#performance).
