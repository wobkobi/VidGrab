# Development

## Building and testing

Needs Windows, Go 1.22+, Node.js and `windres` (from [llvm-mingw](https://github.com/mstorsjo/llvm-mingw) or MSYS2's mingw-w64 binutils, on `PATH`) to embed the helper's icon and version details. The helper's tests only build on Windows.

```bat
cd helper
go vet ./...
go test ./...
cd ..
node scripts/build-helper.mjs
node --test extension/tests
npx web-ext lint -s extension
npx web-ext run -s extension
```

- `build-helper.mjs` builds `dist\VidGrab-Setup.exe` and stamps it with the add-on version, or with `--version 2.8.0-dev.5` for a dev build. Its icon is `helper/winres/icon.ico`, rendered from `extension/icons/icon.svg`.
- Tests fake the network and yt-dlp. Set `VIDGRAB_TEST_YTDLP` to a yt-dlp binary to also run the real `/info` test.
- `vidgrab serve --port N --data-dir DIR --downloads-dir DIR` runs a throwaway helper that doesn't touch the installed one.
- `web-ext run` starts a throwaway Firefox profile with the add-on loaded and reloads it on change.

## Installing a development build

Temporary add-ons (`about:debugging#/runtime/this-firefox` > **Load Temporary Add-on...** > `extension\manifest.json`) are removed when Firefox restarts. To keep a build installed, either:

- **Unsigned**: in Firefox Developer Edition or Nightly, set `xpinstall.signatures.required` to `false` in `about:config`. Run `node scripts/build-xpi.mjs` and install `dist/vidgrab-<version>.xpi` from `about:addons` > gear menu > **Install Add-on From File...** (regular Firefox refuses unsigned add-ons).
- **Signed**: sign it as an unlisted add-on with your AMO API keys, `npx web-ext sign -s extension --channel unlisted --api-key ... --api-secret ...`, then install the signed `.xpi` in normal Firefox. Each signing needs a new version in `manifest.json`.

The add-on id `yt-dl-firefox@local` must stay the same, because the helper's Firefox registration only allows that id.

## Releases

Work goes into `dev` (the default branch) through pull requests, and `dev` goes into `main` when it is ready to ship. Both branches need a pull request with CI passing and can't be force-pushed or deleted. Every push to `dev` also publishes its helper as a prerelease on the [Releases page](https://github.com/wobkobi/VidGrab/releases) (`.github/workflows/dev-build.yml`). It previews the next version, e.g. `2.8.1-dev.12` after 2.8.0, and replaces the previous dev build; the latest-release links never point at it. Merging a new `version` in `extension/manifest.json` into `main` publishes it. `.github/workflows/release.yml` then:

1. Runs the tests.
2. Builds the helper.
3. Submits the add-on to AMO as a listed version.
4. Creates the `v<version>` GitHub release with the helper, `updates.json` and notes made from `CHANGELOG.md`.

AMO reviews the version, and Firefox updates installed copies from AMO once it is approved. `updates.json` only moves installs from 2.4.x (which updated from GitHub) over to AMO. A push without a version bump releases nothing.

- **Version**: a pull request into `dev` bumps the version against the latest release, not against whatever `dev` already has. The first change after a release bumps it (2.8.0 > 2.8.1); later ones before the next release only raise it when they need a bigger step (a feature turns 2.8.1 into 2.9.0, a fix after that leaves it at 2.9.0) and add their entries to that version's changelog section. Each release then gets exactly one version and none are skipped.
- **Changelog**: every version needs a `## [x.y.z]` section in `CHANGELOG.md`, with each bullet naming its area (`- **Popup:** ...`). The release stops before submitting to AMO when it is missing. `node scripts/release-notes.mjs <version>` prints the notes it would publish.
- **Helper compatibility**: users update the add-on and the helper separately, so the add-on has to keep working with any helper from `MIN_HELPER_VERSION` in `extension/shared/constants.js` on; the popup warns when the running helper is older. Before a change to the add-on, check that it only uses what that helper already has (its `/health`, `/jobs` and job fields), and raise `MIN_HELPER_VERSION` in the same change when it needs something newer.
- **Secrets**: signing needs the repository secrets `WEB_EXT_API_KEY` and `WEB_EXT_API_SECRET` (the API key and secret from addons.mozilla.org > Developer Hub > Manage API Keys).

## Project structure

```
helper/
  main.go                   Entry point: install, uninstall, serve, or native messaging host
  internal/auth/            Per-install key, /health proof and the port probe
  internal/core/            URL validation, request models, yt-dlp arguments, /info summary, progress parsing, size-limit fitting and ffmpeg re-encoding
  internal/server/          HTTP API, request guard, idle timeout, download queue (size-limited jobs in sized.go)
  internal/system/          Install dirs, tool downloads, yt-dlp updates, native host, install/uninstall, Windows specifics
scripts/build-helper.mjs    Build the helper into dist/
scripts/build-xpi.mjs       Package the add-on as an unsigned .xpi in dist/
scripts/release-notes.mjs   Release notes from CHANGELOG.md, grouped by area
extension/
  manifest.json
  background.js             Only HTTP client: message routing, polling, badge, notifications
  shared/                   constants.js, format.js, api.js
  content/                  Page buttons and the download panel (core, panel, watch, shorts, lists)
  popup/                    Toolbar popup with the job list
  options/                  Settings page
  icons/
  tests/                    node --test tests for shared/
```
