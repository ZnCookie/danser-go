# AGENTS.md

Repository-wide instructions for coding agents, overridable by a more specific nested `AGENTS.md`.

## Project and fork rules

`danser-go` is a Go + cgo osu!standard visualisation, cursordance, replay, screenshot, and video tool using SDL3, OpenGL, BASS, Dear ImGui, SQLite, and FFmpeg. Targets 64-bit Windows/Linux and Apple Silicon macOS 26+ (unpatched SDL3 + Mesa Zink/KosmicKrisp).

This repository is **`ZnCookie/danser-go`**, an unofficial fork of **`Wieku/danser-go`** with Simplified Chinese localization, CJK fonts, fork-specific defaults/release rules, and additional fixes.

### Keep upstream merges and cherry-picks practical

- Keep fork divergence intentional and localized. Separate general upstreamable fixes from i18n, branding, and fork-policy changes where practical.
- No drive-by reformatting, mass renames, import cleanup, or unrelated refactors in upstream-owned code; match surrounding style and run `gofmt` only on modified Go files.
- Keep the Go module path `github.com/wieku/danser-go` and its import paths; never bulk-replace them with `ZnCookie`.
- Fork-owned links (Issues, Releases, badges, update API, fork notices) point to `ZnCookie/danser-go`; upstream wiki links and attribution may stay on `Wieku/danser-go`.
- `origin` is the fork. Do not assume an `upstream` remote exists (stale `refs/remotes/upstream/*` refs may remain even when `git remote -v` lists only `origin`). Check remotes before comparing.

### Preserved fork behaviors and licensing

- English, Simplified Chinese, and `auto` language modes (`-lang`, `DANSER_LANG`), live launcher language switching, and CJK font discovery/merge (`.ttf`, `.otf`, `.ttc`, `.otc`).
- Auto-update checks disabled by default (`-noupdatecheck` defaults to `true`; `-noupdatecheck=false` enables them), querying `ZnCookie/danser-go` releases.
- Version/snapshot compatibility: 1–4 numeric parts (each <= 4095), snapshot <= 32766, `-sN` suffixes and `-snapshotN` in `build.VERSION`. `dist-*.sh` reject 4-part + snapshot (Windows PE `FILEVERSION`), but `app/utils/update.go` parses it (e.g. `0.12.0.1-s1`). Keep parsers, PE bounds, dist scripts, tests, and docs aligned.
- Licensing: source is GPLv3 (`LICENSE`), third-party assets follow `CREDITS.md`, and BASS requires a paid license for commercial use. Never bundle proprietary fonts (e.g. Microsoft YaHei) or unlicensed assets; update `CREDITS.md` when adding redistributable third-party assets.

## Key modules and invariants

| Path | Non-obvious contract |
| --- | --- |
| `main.go`, `mainshared.go`, `cmain/` | `len(os.Args) == 1` starts the launcher, otherwise CLI `app.Run()`; builds c-shared `danserMain` and C wrappers `danser` (`-D LAUNCHER`) and `danser-cli`. Preserve Windows `wmain` UTF-16 conversion and GPU preference exports. |
| `app/app.go` | `registerFlags`, `-lang` pre-scan (`valueTakingFlags`), startup validation, config/DB/map setup, and main loop. |
| `app/lazer/`, `app/lazer/realm/`, `tools/lazerinspect/` | Read-only osu!lazer integration: v24 `client.realm` parser, `files/` media resolution, and on-demand materialization into `<dataDir>/lazer-cache/session-*` passed from launcher to CLI via `DANSER_LAZER_CACHE_DIR` (with ownership token) and cleaned up on exit. Never write back to `client.realm`, Lazer `files/`, Stable folders, or danser's beatmap DB. |
| `launcher/` | ImGui launcher, reflection config editor, command builder, progress parsing, and CJK font loader. `startDanser`: `Dev` re-executes `os.Args[0]` with CLI args; `Release` runs `filepath.Join(env.LibDir(), build.DanserExec)`. |
| `framework/` | Engine layer: `platform/gcontext`, GL wrappers, shaders/textures/fonts, BASS, video decode, `assets`, `env`, `goroutines`. |
| `dist-*.sh`, `scripts/`, `.github/workflows/release.yml`, `.circleci/config.yml` | Packaging and manual macOS release pipeline. `dist-macos.sh` packages `native/darwin-arm64` from `scripts/build-deps-macos-arm64.sh` (pinned static FFmpeg + license texts), requires `dri/zink_dri.so` or `libgallium-*.dylib`, audits arm64 Mach-O, bundles `LICENSE`/`LICENSES/`/`CREDITS.md`, and validates `SOURCE_ARCHIVE` when set (warns otherwise; `release.yml` enforces it at publish time). `release.yml` gates macOS via `include_macos` (default `false`) and triggers CircleCI; `MESA_EXTRA_MESON_FLAGS` is env-only. No PR/push CI test workflow. |

## Toolchain, native libraries, and checks

- `go.mod` is authoritative for Go/toolchain versions (64-bit); keep Prerequisites in `README.md` and `README_zh-CN.md` aligned when `go.mod` changes.
- `CGO_ENABLED=1` and C/C++ compilers are required (`xorg-dev libgl1-mesa-dev libgtk-3-dev` on Linux; WinLibs MinGW-w64 MSVCRT + POSIX threads on Windows; Xcode Command Line Tools/clang on Apple Silicon macOS 26+; TDM-GCC unsupported). `GOOS=windows` alone or `CGO_ENABLED=0` is invalid; Linux-to-Windows cross-compilation needs MinGW `CC`/`CXX` and `windres`.
- Native libraries live in the repo root (`libbass.so`, `libbass_fx.so`, `libbassmix.so`, `libyuv.so`, `libSDL3.so` on Linux; matching `*.dll` on Windows). macOS arm64 dependencies are generated into the ignored `native/darwin-arm64` directory by `scripts/build-deps-macos-arm64.sh` and are not committed. Do not overwrite or remove them in routine work.
- FFmpeg (with shared libraries on Windows/Linux, or pinned static binaries on macOS) is needed for recording and background video playback, not ordinary unit tests.
- `env.Init("danser")` uses the executable directory as `dataDir`/`libDir` and `<execDir>/settings` as `configDir`, except when the executable is under `/usr/bin` or `/usr/lib` (XDG dirs + `/usr/lib/danser`). In `Dev` (`build.Stream == "Dev"`), loose assets are read from `env.LibDir()`.

### Standard checks

Run from the repository root:

```bash
# Format only changed Go files.
gofmt -w path/to/changed.go
git diff --check

# Vet and compile check (no binaries left in repo).
go vet ./...
go build -tags "exclude_cimgui_glfw exclude_cimgui_sdli" ./...

# Uncached unit tests (LD_LIBRARY_PATH required on Linux).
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
(cd tools/licenses && go vet ./... && go test -count=1 ./...)
```

**Why `LD_LIBRARY_PATH` is needed:** cgo sets `-rpath,$ORIGIN`, which resolves to the temp/cache dir containing `*.test`, not the repo root; plain `go test ./...` can pass only via cached results and otherwise fails loading `libbass.so`. On Windows, prepend `$PWD` to `$env:Path` (`$env:Path = "$PWD;$env:Path"`) before running `go test -count=1 ./...`.

### Isolated CLI smoke check (Linux)

Even `-h` creates `settings/` and writes `danser.log` next to the executable. Never run a binary inside a user's installed danser directory just to check flags; use a temp directory with symlinks:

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

Interactive GUI, visual, and recording checks additionally require a display/OpenGL context, audio, and fixture files (plus FFmpeg encoders for `-record`); use isolated directories/paths (e.g. via `-sPatch`) and never mutate a user's real osu! folders or profiles.

### Release scripts

- CI runs `dist-win.sh` (`windows-latest`) and `dist-linux.sh` (`ubuntu-24.04`). macOS is published only through the optional `include_macos` path after macOS 26 GUI/recording verification; see `scripts/fetch-macos-source-archives.sh` for the corresponding-source archive.
- Prefer non-destructive `bash -n dist-linux.sh dist-win.sh dist-macos.sh scripts/build-deps-macos-arm64.sh scripts/fetch-macos-source-archives.sh` plus version unit tests; run full packaging only when requested or necessary.

## Change-specific rules

- **Go style & platforms:** Write source comments in English. Keep paired `*_windows.go` / `*_others.go` files (`//go:build windows` / `//go:build !windows`) in sync. Follow local error patterns (avoid deep `log.Fatal`/`os.Exit` bypassing cleanup). Treat `.osu`, `.osr`, fonts, JSON patches, and subprocess output as untrusted, and avoid casual float32/float64 rounding changes in gameplay calculations.
- **CLI flags (`app/app.go`):** Update `cliFlags`, `registerFlags`, and `valueTakingFlags` (**non-boolean** flags/aliases only; `TestValueTakingFlagsMatchesRegisteredFlags` enforces exact parity for `prescanLangFlag`). Wrap English help strings with `i18n.T` and update `app/i18n/zh_cli.go`. Sync `README.md`, `README_zh-CN.md`, and `launcher/commandbuilder.go` (launcher passes `-nodbcheck -noupdatecheck -lang <resolved>`). Preserve precedence/conflicts (`-mods` vs `-mods2`, replay/map overrides, `-record` vs `-ss` vs `-play`, `-sPatch` across reloads) with parsing/conflict tests.
- **Localization & CJK fonts (`app/i18n/`, `launcher/fonts_cjk.go`):** Chinese keys in `zh_ui.go`, `zh_cli.go`, and `zh_settings.go` are the exact English source strings (follow the existing helper/map conventions). Translate display text only—never JSON names, stored enum values, CLI flag names, or machine IDs. Keep ImGui `##ID` suffixes outside `i18n.T` (`i18n.T("Reset") + "##Mods"`). Keep settings search matching both English and `SettingLabel`, launcher language persistence (`launcher.json`, `i18n.SetLanguage`, window title), `NormalizeLanguage`/locale precedence tests (`detect_windows.go`, `detect_darwin.go` `AppleLanguages`, and POSIX env vars), and strict SFNT/TTC/OTC/CFF bounds checks plus lookup order (`assets/fonts` -> override dirs -> OS font paths -> Linux `fc-match`).
- **Settings & live reload (`app/settings/`, `launcher/configeditor.go`):** Set defaults in `init*()` (`NewConfigFile()`), wire runtime globals in `Config.attachToGlobals()`, and check both `Config` and `CombinedConfig`. Respect `launcher/configeditor.go` struct tags (including `liveedit:"false"`) and keep serialized JSON names/enums compatible with existing migrations. Preserve `applyReloadedConfig` order (`currentConfig` -> `JsonPatch` -> pre-reload listeners -> `attachToGlobals()` -> post-reload listeners), and marshal SDL/GL work from background watcher callbacks back to the main thread.
- **Threading, OpenGL & bundled assets (`framework/`):** Serialize SDL/ImGui/OpenGL on the main thread; never call blocking `CallMain` from it (self-deadlock); use `goroutines.Run`/`RunOS` per nearby code. GL caches must handle direct `gl.*`, context recreation, third-party bindings, and `amdHack`; keep 4.4/4.5 behind 3.3 fallbacks and query extensions on the current context. On macOS, SDL3 owns only the window (windowed `SDL_WINDOW_METAL`; offscreen external graphics context), Mesa surfaceless EGL provides the Pbuffer, windowed `SwapBuffers` presents via Metal, and runtime sets `GALLIUM_DRIVER=zink`, `MESA_GL_VERSION_OVERRIDE=3.3`, `MESA_GLSL_VERSION_OVERRIDE=330` (never `LIBGL_ALWAYS_SOFTWARE=1`). Dev runs resolve `libDir/native/darwin-arm64` for SDL3, EGL, ICD/DRI, and FFmpeg. Keep SDL3/Mesa unpatched and preserve the `!darwin` path. Load assets via `framework/assets`, never `os.Open("assets/...")` (breaks `assets.dpak`).
- **Gameplay, PP, database & FFmpeg:** Only osu!standard is supported (`.osu` mode 0, replay `PlayMode == 0`); preserve stable/lazer (`rplpa`) replay handling, `mods2`, and precedence. Do not change historical `performance/ppYYYYMMDD/` snapshots for current-version-only tasks; when intentionally changing current PP/stars, check `GetVersion()`, DB `StarsVersion` recalculation triggers, and numeric regression tests. DB changes require a new chronological `mYYYYMMDD.go` registered in `app/database/manager.go`, bumped `databaseVersion`, matching base `CREATE TABLE`, and fresh + upgrade temp-DB tests. FFmpeg/recording code must tolerate partial/malformed progress lines and subprocess failures without unchecked indexing; unit-test args/progress parsing without launching encoders and respect `platform.PrepareFFMpeg` and encoder prechecks.

## Testing rules

- Add focused unit tests for non-trivial logic and every reproducible bug fix.
- Use `t.TempDir()` and `t.Setenv`; never touch real user osu! folders, profiles, home configs, DBs, or live network services.
- Isolate and restore package globals (`i18n` active language, `settings` globals/listeners, `performance` cached calculators, flags) via `t.Cleanup`; never use `t.Parallel()` with shared globals.
- Match verification to risk: pure logic -> `go vet` + uncached tests; shared state/reload/caches -> also `-race`; CLI/i18n -> isolated bilingual `-h` smoke; render/dance/recording or Windows-only code -> state explicitly what was not run.

## Git permissions, branches, and commits

### Default Git permissions

- Check `git status --short` first and preserve pre-existing modified/untracked files. Read-only Git (`status`, `diff`, `log`, `show`, `blame`, `branch --list`, `remote -v`) is allowed.
- **Do not run Git state-changing or remote operations unless explicitly asked** (`add`, `commit`, branch creation/switching, mutating `checkout`/`restore`/`reset`/`clean`/`stash`, merge/rebase/cherry-pick, tags, `fetch`, remote/config changes, `push`).
- Never force-push, push to `upstream`, amend commits, create PRs/Releases, or trigger `gh workflow run` without explicit authorization.

### Branches and commits (when requested)

- Never commit directly to `master`; always work on a feature/fix branch (`feat/...`, `fix/...`, `perf/...`, `chore/...`).
- Keep `master` history clean and linear: squash single-topic PRs on merge; for multi-layer PRs, organize commits before merging so generic upstream-friendly changes come first and fork-specific changes (`i18n`, CJK fonts, fork release/update config, bilingual docs) come in separate follow-up commits.
- Include unit tests in the same commit as the fix or feature they verify; avoid standalone follow-up test/fixup commits on `master`.
- Use English Conventional Commits (`feat`, `fix`, `perf`, `refactor`, `docs`, `chore`) with imperative lowercase subject <= 72 chars (no trailing period) and consistent scopes: `app`, `beatmap`, `bass`, `ffmpeg`, `video`, `gl`, `sdl`, `lazer`, `settings`, `launcher`, `i18n`, `tools`, `release`. Omit scope only for genuinely cross-cutting changes; add a body (~72-column wrap) when the reason/trade-off is not obvious; use `!` or `BREAKING CHANGE:` for breaking changes.
- Do not mention fork-only context (`AGENTS.md`, Chinese translations, fork update defaults) in generic-layer commit messages.
- Review `git diff --cached` and stage explicit paths rather than `git add -A`. Never commit `settings/`, `*.db`, `*.osr`, logs, `assets.dpak`, `dist/`, `danser.syso`, binaries, videos, screenshots, or smoke-test leftovers.

## Final report

- Before finishing, verify `git status --short`, `git diff --check`, formatting on modified Go files, relevant tests/checks, and only the touched cross-surface items (READMEs, `zh_*.go`, `valueTakingFlags`, command builder, `dist-*.sh`, OS pairs).
- Report to the user in their language: what changed, exact checks run and results, checks not run and why, and any pre-existing issues noticed but left untouched.
