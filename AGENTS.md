# AGENTS.md

Instructions for coding agents in this repository. These rules apply repository-wide unless a more specific nested `AGENTS.md` overrides them for its subtree.

## Project and fork rules

`danser-go` is a Go + cgo osu!standard visualisation, cursordance, replay playback, screenshot, and video-recording tool using SDL3, OpenGL, BASS audio, Dear ImGui (`cimgui-go`), SQLite, and external FFmpeg processes. Targets are 64-bit Windows and Linux; macOS is unsupported.

This repository is **`ZnCookie/danser-go`**, an unofficial fork of **`Wieku/danser-go`** with Simplified Chinese localization, CJK fonts, fork-specific defaults/release rules, and additional fixes.

### Keep upstream merges and cherry-picks practical

- Keep fork divergence intentional and localized. Separate general upstreamable bug fixes from i18n, branding, and fork-policy changes where practical.
- **No drive-by reformatting, mass renames, import cleanup, or unrelated refactors** in upstream-owned code. Match surrounding code even when upstream style is unconventional.
- **Keep the Go module path `github.com/wieku/danser-go`** and its import paths. Never bulk-replace them with `ZnCookie`.
- Fork-owned links (Issues, Releases, badges, update API, fork notices) point to `ZnCookie/danser-go`. Upstream wiki links and attribution can legitimately stay on `Wieku/danser-go`; do not blind-replace owner names.
- `origin` is the fork. Do not assume an `upstream` remote exists: stale `refs/remotes/upstream/*` refs may remain even when `git remote -v` lists only `origin`. Check remotes before comparing and never push to upstream.

Preserve these fork behaviors unless the task explicitly changes them:

- English, Simplified Chinese, and `auto` language modes; `-lang`, `DANSER_LANG`; live launcher language switching; CJK font discovery/merge for `.ttf`, `.otf`, `.ttc`, and `.otc`.
- Auto-update checks disabled by default (`-noupdatecheck` defaults to `true`; `-noupdatecheck=false` enables them), querying `ZnCookie/danser-go` releases.
- Fork version/snapshot compatibility across `app/utils/update.go`, `dist-win.sh`, and `dist-linux.sh`: 1-to-4 numeric parts (each <= 4095), snapshot <= 32766, no 4-part + snapshot combination; `-sN` artifact suffixes and `-snapshotN` embedded `build.VERSION`. Keep `parseVersion`/`TransformVersion`, Windows PE version bounds, `dist-win.sh`, `dist-linux.sh`, tests, and docs synchronized. Note that `dist-win.sh` and `dist-linux.sh` forbid combining a 4-part version with a snapshot (due to 4-field Windows PE `FILEVERSION`), while `app/utils/update.go` parses 4-part + snapshot versions cleanly (e.g. `0.12.0.1-s1`).

Licensing matters: source is GPLv3 (see `LICENSE`), third-party assets have their own terms in `CREDITS.md`, and BASS is free for non-commercial use but requires a paid license for commercial use. Do not bundle proprietary fonts (such as Microsoft YaHei) or unlicensed assets; update `CREDITS.md` when adding redistributable third-party assets.

## Repository map

| Path | Responsibility |
| --- | --- |
| `main.go`, `mainshared.go`, `cmain/` | Executable entry (`len(os.Args) == 1` -> launcher, otherwise CLI `app.Run()`); c-shared `danserMain`; C wrappers building launcher `danser` (`-D LAUNCHER`) and `danser-cli`. Preserve Windows `wmain` UTF-16 conversion and GPU preference exports. |
| `app/app.go` | `registerFlags`, `-lang` pre-scan (`valueTakingFlags`), startup flag validation, config/DB/map setup, main loop. |
| `app/beatmap/`, `app/storyboard/` | `.osu` parser, hit objects, timings, difficulty values, stacking, storyboards. |
| `app/dance/`, `app/bmath/` | Movers, schedulers, spinners, dance controllers, camera, math helpers. |
| `app/rulesets/osu/` | osu! ruleset, scoring/health/hit results, versioned `performance/ppYYYYMMDD/` calculators. |
| `app/states/`, `app/graphics/`, `app/skin/` | Visualisation/play states, HUD/overlays, cursors, sliders, skins. |
| `app/settings/` | JSON config schema/defaults/migrations, globals, `-sPatch`, fsnotify live reload hooks. |
| `app/database/` | SQLite beatmap DB and `mYYYYMMDD.go` migrations. |
| `app/ffmpeg/`, `app/audio/`, `app/utils/`, `app/osuapi/` | FFmpeg encoding, BASS audio, update/version and shared helpers, osu! OAuth/API. |
| `app/i18n/` | Language detection/normalization, thread-safe current language, English-keyed Chinese maps. |
| `launcher/` | ImGui launcher, reflection settings editor, command builder, progress parsing, CJK font parser/loader. Child process rule (`startDanser`): `Dev` re-executes `os.Args[0]` with CLI args; `Release` runs `filepath.Join(env.LibDir(), build.DanserExec)`. |
| `framework/` | Engine layer: `platform/gcontext`, GL wrappers, shaders/buffers/textures/fonts, BASS, video decode, math, `assets`, `files`, `env`, `goroutines`. |
| `assets/`, `build/`, `tools/` | Loose assets; `VERSION`/`Stream` vars; packaging/FFmpeg/config tools. |
| `dist-*.sh`, `.github/workflows/release.yml` | Packaging and manually dispatched release workflow. There is currently no PR/push CI test workflow. |

## Toolchain, native libraries, and runtime paths

- `go.mod` is authoritative for Go/toolchain versions (currently Go `1.27.0`, toolchain `go1.27.2`, 64-bit). Keep the Prerequisites sections of `README.md` and `README_zh-CN.md` aligned with it.
- `CGO_ENABLED=1` and C/C++ compilers are required. Linux needs OpenGL/Xorg/GTK development headers (`xorg-dev libgl1-mesa-dev libgtk-3-dev` in CI). Windows release builds use WinLibs MinGW-w64 (MSVCRT + POSIX threads; TDM-GCC unsupported).
- Native libraries live in the repository root: `libbass.so`, `libbass_fx.so`, `libbassmix.so`, `libyuv.so`, `libSDL3.so` on Linux and `bass.dll`, `bass_fx.dll`, `bassmix.dll`, `libyuv.dll`, `SDL3.dll` on Windows. Do not overwrite or remove them in routine work.
- FFmpeg (plus its shared libraries) is needed for recording and background video playback, not ordinary unit tests. Packaging downloads FFmpeg via `tools/ffmpeg/ffmpeg.go`.
- Cross-compiling Windows needs cgo and MinGW/CGO libraries; `GOOS=windows` alone or `CGO_ENABLED=0` is invalid. From Linux it also needs MinGW `CC`/`CXX` and `windres`, which may not be installed.
- `env.Init("danser")` (called in `main.go`/`mainshared.go` before `app.Run` or launcher startup) creates and selects runtime directories. Normally `dataDir` and `libDir` are the **executable directory** and `configDir` is `<execDir>/settings`. When the executable path starts with `/usr/bin` or `/usr/lib` (case-insensitive), `dataDir` instead uses `XDG_DATA_HOME` or `~/.local/share/danser`, `configDir` uses `XDG_CONFIG_HOME` or `~/.config/danser`, and `libDir` is `/usr/lib/danser`. In `Dev` (`build.Stream == "Dev"`), loose assets are read from `env.LibDir()`.

## Build, test, and smoke checks

Run from the repository root.

### Standard checks

```bash
# Format only changed Go files; never mass-format upstream files.
gofmt -w path/to/changed.go
git diff --check

# Vet and compile check (compiles packages without leaving binaries in repo).
go vet ./...
go build -tags "exclude_cimgui_glfw exclude_cimgui_sdli" ./...

# Uncached unit tests. LD_LIBRARY_PATH is required on Linux for BASS/LibYuv test binaries.
LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" go test -count=1 ./...

# Race checks for concurrency, reload hooks, caches, or shared globals.
LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" go test -race -count=1 ./...

# Fast targeted loop.
LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" go test -count=1 ./app/i18n ./app/settings ./launcher

# Standalone tools/* modules are excluded from root ./... commands.
(cd tools/ffmpeg && go vet ./... && go test -race -count=1 ./...)
(cd tools/pack2 && go vet ./... && go test -race -count=1 ./...)
(cd tools/assets && go vet ./...)
(cd tools/pack && go vet ./...)
(cd tools/config-extractor && go vet ./...)
```

**Why `LD_LIBRARY_PATH` is needed:** cgo sets `-rpath,$ORIGIN`, which resolves to the temporary/cache directory containing `*.test`, not the repo root. Plain `go test ./...` can pass only because cached results were reused; uncached `app` and `launcher` test binaries otherwise fail at startup with `libbass.so: cannot open shared object file`.

On Windows, `LD_LIBRARY_PATH` does not apply: make the repo root DLLs discoverable to the test process instead (for PowerShell, prepend `$PWD` to `$env:Path`: `$env:Path = "$PWD;$env:Path"`, then run `go test -count=1 ./...`).

### Isolated CLI smoke check (Linux)

Even `-h` creates `settings/` and writes `danser.log` next to the executable before exiting. Never run a binary inside a user's installed danser directory just to check flags; use a temporary directory with symlinks to repo assets/libs:

```bash
(
  set -e
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  go build -tags "exclude_cimgui_glfw exclude_cimgui_sdli" -o "$tmp/danser-go" .
  ln -s "$PWD/assets" "$tmp/assets"
  for lib in libbass.so libbass_fx.so libbassmix.so libyuv.so libSDL3.so; do
    ln -s "$PWD/$lib" "$tmp/$lib"
  done
  "$tmp/danser-go" -lang=en -h
  "$tmp/danser-go" -lang=zh-CN -h
)
```

Interactive GUI/visual/recording checks additionally require a display/OpenGL context, audio, and `.osu`/skin/`.osr` fixtures (`-record` also needs working FFmpeg encoders). Use isolated executable/config/data directories and temporary fixture paths (for example via `-sPatch`); do not mutate a user's real osu! Songs/Replays or profiles. Do not claim visual/recording verification when you only ran unit/compile checks.

### Release scripts (non-routine)

- CI runs `dist-win.sh` in Git Bash on `windows-latest` and `dist-linux.sh` on `ubuntu-24.04` (with `chmod +x`). Both compile a c-shared core and C launchers, download FFmpeg over the network, and write archives to `dist/`.
- Both `dist-linux.sh` and `dist-win.sh` use `set -euo pipefail`, validate version/snapshot bounds, and remove their build dir on success (`dist-win.sh` also temporarily copies `danser.syso` to the repo root). Inspect logs/artifacts rather than trusting partial output.
- For script edits, prefer non-destructive `bash -n dist-linux.sh dist-win.sh` plus unit tests for shared version logic. Run full packaging only when requested or necessary; never run `gh workflow run` or publish a Release without explicit user authorization.

## Change-specific rules

### Go style, platforms, and external inputs

- Run `gofmt` on modified Go files only. Use `filepath` for OS paths and `/` for asset/archive/URL keys. Add source comments and commit messages in English.
- Pair OS-specific code with `*_windows.go` / `*_others.go` and `//go:build windows` / `//go:build !windows` constraints (some legacy files also carry `// +build`); keep pairs in sync.
- Follow local error patterns: return errors from reusable helpers when callers handle them; startup/runtime code sometimes panics into a top-level crash handler. Do not add deep `log.Fatal`/`os.Exit` calls that bypass cleanup.
- Treat `.osu`, `.osr`, fonts, JSON patches, and subprocess output as untrusted: check slice bounds and integer overflow before offset arithmetic/slicing, handle malformed/NaN/extreme values deliberately, and add regression tests.
- Keep render/dance/audio hot loops allocation-light. Measure performance changes; do not introduce unbounded caches or change float32/float64 rounding behavior in gameplay calculations casually.

### CLI flags

When adding/changing flags in `app/app.go`:

1. Update `cliFlags` and `registerFlags`. For every **non-boolean** flag and alias, add its name to `valueTakingFlags`; never put boolean flags there. `prescanLangFlag` relies on this map, and `TestValueTakingFlagsMatchesRegisteredFlags` enforces exact parity.
2. Wrap English help strings with `i18n.T` (composite help uses separately translated constants such as `artistDesc` + `shorthand`) and update `app/i18n/zh_cli.go` for the exact English keys.
3. Update `README.md` and `README_zh-CN.md` flag lists, defaults, examples, and conflicts. Check `launcher/commandbuilder.go` and launcher mode logic (launcher passes `-nodbcheck -noupdatecheck -lang <resolved>`).
4. Preserve flag precedence and conflicts (`-mods` vs `-mods2`, replay/map overrides, `-record` vs `-ss` vs `-play`, `-sPatch` surviving config reloads). Add pre-scan and conflict regression tests for parsing edge cases (`-flag=value`, `-flag value`, `--`, aliases, dangling values, values starting with `-`).

### Localization and CJK fonts

- Chinese lookup keys are the **exact English source strings**. Changing English punctuation/case/spacing requires updating the matching key in `zh_ui.go`, `zh_cli.go`, or `zh_settings.go`. Missing translations intentionally fall back to English.
- Use the matching helper/map:
  - `i18n.T` / `i18n.Tf` -> `zhUI` then `zhCLI` (preserve format placeholders).
  - `SettingLabel` -> `zhSettingsLabels` -> `zhUI`.
  - `SettingTooltip` -> `zhSettingsTooltips`.
  - `SettingCombo` -> `zhSettingsCombos` -> `zhSettingsLabels`.
  - `SettingDialog` -> `zhSettingsDialogs` -> `zhUI`.
- Translate display text only—never JSON field names, stored enum values, CLI flag names, or machine identifiers. Keep ImGui `##ID` suffixes outside `i18n.T` (`i18n.T("Reset") + "##Mods"`, never `i18n.T("Reset##Mods")`) and unique within the window.
- Keep settings editor search matching both English tag labels and `SettingLabel`. The launcher language selector updates `launcherConfig.Language`, calls `i18n.SetLanguage`, saves `launcher.json`, and updates the window title; preserve that persistence path and keep dynamic status text/search/tooltips language-correct.
- Preserve `NormalizeLanguage` (`auto`, `en`, `zh-CN` and prefix/case rules) and locale precedence across `detect_windows.go`, POSIX env vars (`DANSER_LANG` > non-empty `LC_ALL` locking strictly including `C`/`POSIX`/`C.UTF-8` > `LANGUAGE` scanning for supported `zh*`/`en*` while skipping unsupported and `C`/`POSIX` entries > non-empty `LC_MESSAGES` locking strictly including `C`/`POSIX`/`C.UTF-8` > `LANG` skipping `C`/`POSIX`/`C.UTF-8`), and existing tests.
- CJK font validation in `launcher/fonts_cjk.go` handles untrusted SFNT/TTC/OTC and CFF data: preserve strict bounds/overflow checks on offsets, INDEX/DICT/CharStrings tables, `cmap` subtables, subfont counts, and CJK glyph coverage. Preserve lookup order: `assets/fonts` custom names -> lib/data override font dirs -> OS font paths -> Linux `fc-match`, including selected collection subfont index and ImGui merge.

### Settings and live reload

- Settings types are unexported structs with exported fields. Set defaults in `init*()` constructors used by `NewConfigFile()` (JSON unmarshal overlays defaults). Wire runtime package globals via `Config.attachToGlobals()` and check both `Config` and `CombinedConfig` (launcher editor, including global `Credentials`) when adding sections/fields.
- The reflection UI in `launcher/configeditor.go` depends on struct tags such as `label`, `tooltip`, `min`/`max`/`scale`/`format`, `combo`/`comboSrc`, `showif`, `vector`/`left`/`right`, `path`/`file`/`filter`, `long`, `liveedit`, `key`, `password`, `search`, `wiki`, `skip`, `icon`. Respect `liveedit:"false"`. Keep serialized JSON names and enum values compatible; migrate renamed/legacy fields (`migrateCursorDance`, hit counter colors, blend weights, etc.).
- Reload order in `applyReloadedConfig` is: set `currentConfig` -> apply `JsonPatch` -> pre-reload listeners -> `attachToGlobals()` -> post-reload listeners. Watcher callbacks run on background goroutines, so marshal window/SDL/GL work back to the main thread. Tests mutating globals/listeners/config must restore them via `t.Cleanup` and never use `t.Parallel()`.

### Threading, OpenGL, and bundled assets

- SDL window/context, ImGui, and OpenGL work is serialized on the main/context thread via `goroutines.CallMain`, `CallNonBlockMain`, and `RunMainLoop`.
- **Never call blocking `CallMain` from code already running on that main thread** (self-deadlock). Check `gcontext.IsMainThread()` or use the surrounding non-blocking pattern. Use `goroutines.Run` for normal goroutines and `goroutines.RunOS` for OS-locked worker threads (audio/video/FFmpeg), matching nearby code.
- GL state caches must account for direct `gl.*` calls, context recreation, third-party bindings, and workarounds like `amdHack`; do not assume texture units, FBOs, or VAOs were left unchanged. Leave bindings/state consistent with local contracts, and keep optional GL 4.4/4.5 features behind checks with OpenGL 3.3-era fallbacks.
- Load bundled assets through `framework/assets` (`assets.Open`, `assets.GetBytes`, etc.) using `assets/...` paths. `Dev` reads loose files under `env.LibDir()`; `Release` reads XOR-packed `assets.dpak` (built by `tools/assets/assets.go`). Direct `os.Open("assets/...")` works only accidentally in loose/dev layouts and breaks packed releases; reserve OS file APIs for external user overrides.

### Gameplay, PP, database, and FFmpeg

- Only osu!standard is supported (`.osu` mode 0, replay `PlayMode == 0`). Preserve stable/lazer replay handling (`rplpa`), `mods2` settings, and replay/mods precedence.
- `performance/ppYYYYMMDD/` packages are dated algorithm snapshots selected by `settings.Gameplay.PPVersion`. Do not change historical snapshots for a current-version-only task. When intentionally changing current star/difficulty values, check `GetVersion()` and DB `StarsVersion` recalculation triggers and add numeric regression tests.
- DB changes use a new `mYYYYMMDD.go` implementing `Migration`, registered in chronological order in `migrations` (`app/database/manager.go`) with `databaseVersion` bumped and base `CREATE TABLE` kept consistent. Test fresh creation and upgrade from an older temp DB; never commit `*.db`.
- FFmpeg/recording code must tolerate partial/malformed progress lines and child failures without unchecked indexing panics. Unit-test command arguments and progress parsing without launching encoders; respect `platform.PrepareFFMpeg` working-directory/library layout and encoder prechecks.

## Testing expectations

- Add focused unit tests for non-trivial logic and every reproducible bug fix. Use standard `testing`, table-driven cases with `t.Run`, and descriptive `got`/`want` messages.
- Use `t.TempDir()` and `t.Setenv`; never touch real user osu! folders, profiles, home configs, DBs, or live network services in unit tests.
- Isolate and restore package globals (`i18n` active language, `settings` globals/listeners, `performance` cached calculators, flag sets). Do not use `t.Parallel()` with shared globals.
- Cover boundaries relevant to the change: nil/empty, overflow/zero/max, invalid UTF-8/NUL/surrogates, truncated font tables, path/locale platform differences, malformed subprocess lines. Use fixed seeds for randomized tests.
- Match verification to risk: pure logic -> vet + uncached tests; shared state/reload/caches -> also `-race`; CLI/i18n -> unit tests + isolated bilingual `-h` smoke; render/dance/recording -> compile/unit tests plus explicit note if GPU/visual/recording checks were not run; Windows-only code -> state clearly if only Linux checks ran.

## Git and commit rules

### Default Git permissions

- Check `git status --short` first and preserve pre-existing modified/untracked files. Never overwrite, revert, delete, or accidentally stage user work.
- Read-only Git (`status`, `diff`, `log`, `show`, `blame`, `branch --list`, `remote -v`) is allowed.
- **Do not run Git state-changing or remote operations unless the user explicitly asks for that operation.** This includes `git add`, `commit`, branch creation/switching, mutating `checkout`/`restore`/`reset`/`clean`/`stash`, merge/rebase/cherry-pick, tags, `fetch`, remote/config changes, and `push`.
- Never force-push, push to upstream, amend commits, create PRs/Releases, or trigger workflows unless specifically requested.

### Commit format (only when committing is requested)

Use **English Conventional Commits**, one atomic logical change per commit:

```text
<type>(<scope>): <concise English imperative summary>
```

- Common types: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `chore` (`build`/`ci` for build/workflow tooling).
- Short lowercase scope preferred: `cli`, `i18n`, `launcher`, `sdl`, `gl`, `bass`, `play`, `release`, `osu`, `camera`, etc. Omit scope only for genuinely cross-cutting changes.
- Subject is imperative, lowercase after `:`, with no trailing period. Add a body (~72-column wrap) when the reason/trade-off is not obvious; use `!` or `BREAKING CHANGE:` for breaking changes.
- Examples: `fix(sdl): preserve resolved fullscreen size before publishing reloaded config`, `test(i18n): verify valueTakingFlags stays in sync with registered CLI flags`, `perf(bass): cache relative volume and skip idle FFT updates`.
- Review `git diff --cached` and stage explicit paths rather than blindly running `git add -A`. Never commit `settings/`, `*.db`, `*.osr`, logs, `assets.dpak`, `dist/`, `danser.syso`, binaries, videos, screenshots, or smoke-test leftovers.

## Definition of done and final report

Before finishing:

1. Check `git status --short` and `git diff` for only intended changes and no generated artifacts. Run `git diff --check` and verify formatting on modified Go files.
2. Run `go vet ./...` and uncached tests with the platform's native library path (`LD_LIBRARY_PATH` on Linux, repo root on `PATH` on Windows; add `-race` when warranted); run relevant isolated smoke or script checks.
3. Verify affected cross-surface items are synchronized (both READMEs, relevant `zh_*.go` maps, `valueTakingFlags`, launcher command builder/settings tags, version scripts, or platform pairs)—only those touched by the behavior.
4. Report to the user in their language: what changed, exact checks run and results, checks not run and why (for example Windows runtime, interactive GUI/visuals, encoders, or packaging), and any pre-existing issues noticed but left untouched.
