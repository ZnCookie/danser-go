#!/bin/bash
set -euo pipefail

export MACOSX_DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-26.0}"

# Build and bundle darwin/arm64 native runtime dependencies for danser-go:
#   - BASS (libbass.dylib, libbass_fx.dylib, libbassmix.dylib)
#   - libyuv (libyuv.dylib)
#   - Vulkan-Loader (libvulkan.1.dylib)
#   - SDL3 (libSDL3.dylib)
#   - Mesa Zink + KosmicKrisp (libEGL.dylib, optional libGL.dylib,
#     libgallium-*.dylib, optional standalone dri/zink_dri.so,
#     libvulkan_kosmickrisp.dylib, kosmickrisp_mesa_icd.json)
#   - FFmpeg (static ffmpeg and ffprobe under ffmpeg/bin/)
#
# Usage:
#   ./scripts/build-deps-macos-arm64.sh [OUT_DIR]

if [[ "$(uname -s)" != "Darwin" || "$(uname -m)" != "arm64" ]]; then
  echo "Error: this script must run on Apple Silicon macOS (Darwin arm64); got $(uname -s) $(uname -m)." >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
OUT_DIR_ARG="${1:-$REPO_ROOT/native/darwin-arm64}"
DEPS_DIR_MARKER=".danser-macos-deps-dir"
DEPS_DIR_MARKER_CONTENT="danser-go macOS arm64 native dependencies"

# Resolve the output directory without creating it, so invalid paths are
# rejected before any filesystem mutation happens.
resolve_out_dir() {
  local path="$1"
  local dir="$path"
  local rest=""
  local base parent

  if [[ -z "$path" ]]; then
    return 1
  fi
  if [[ "$path" != /* ]]; then
    path="$PWD/$path"
    dir="$path"
  fi

  while [[ ! -d "$dir" ]]; do
    base="$(basename "$dir")"
    case "$base" in
      ""|"."|".."|"/")
        return 1
        ;;
    esac
    if [[ -n "$rest" ]]; then
      rest="$base/$rest"
    else
      rest="$base"
    fi
    parent="$(dirname "$dir")"
    if [[ "$parent" == "$dir" ]]; then
      return 1
    fi
    dir="$parent"
  done

  dir="$(cd "$dir" && pwd -P)" || return 1
  if [[ -n "$rest" ]]; then
    printf '%s/%s\n' "${dir%/}" "$rest"
  else
    printf '%s\n' "$dir"
  fi
}

validate_out_dir() {
  local out_dir="$1"
  local home_real=""
  local has_output_marker=0

  if [[ -z "$out_dir" ]]; then
    echo "Error: output directory path is empty." >&2
    exit 1
  fi

  case "$out_dir" in
    /|/private/tmp|/private/var/tmp)
      echo "Error: refusing to clean unsafe output directory '$out_dir'." >&2
      exit 1
      ;;
  esac

  if [[ "$out_dir" =~ ^/[^/]+$ ]]; then
    echo "Error: refusing to clean top-level directory '$out_dir'." >&2
    exit 1
  fi

  if [[ -n "${HOME:-}" && -d "$HOME" ]]; then
    home_real="$(cd "$HOME" && pwd -P)"
    if [[ "$out_dir" == "$home_real" ]]; then
      echo "Error: refusing to clean home directory '$out_dir'." >&2
      exit 1
    fi
  fi

  case "$REPO_ROOT/" in
    "$out_dir/"*)
      echo "Error: refusing to clean repository root or ancestor directory '$out_dir'." >&2
      exit 1
      ;;
  esac

  if [[ -f "$out_dir/$DEPS_DIR_MARKER" ]] \
    && [[ "$(cat "$out_dir/$DEPS_DIR_MARKER")" == "$DEPS_DIR_MARKER_CONTENT" ]]; then
    has_output_marker=1
  fi
  if [[ -f "$out_dir/manifest.txt" ]] \
    && grep -q '^Built at: ' "$out_dir/manifest.txt" \
    && grep -q '^--- Refs ---$' "$out_dir/manifest.txt"; then
    has_output_marker=1
  fi

  if [[ -d "$out_dir" && -n "$(ls -A "$out_dir")" && "$has_output_marker" != "1" ]]; then
    echo "Error: refusing to clean non-empty directory '$out_dir' without a valid 'manifest.txt' or '$DEPS_DIR_MARKER' marker." >&2
    exit 1
  fi
}

if ! OUT_DIR="$(resolve_out_dir "$OUT_DIR_ARG")"; then
  echo "Error: cannot resolve output directory '$OUT_DIR_ARG'." >&2
  exit 1
fi
validate_out_dir "$OUT_DIR"

MESA_DEFAULT_REF="mesa-26.3.3"
SDL3_DEFAULT_REF="release-3.4.20"
VULKAN_HEADERS_DEFAULT_REF="v1.4.370"
VULKAN_LOADER_DEFAULT_REF="vulkan-sdk-1.4.370.0"
MESA_REF="${MESA_REF:-$MESA_DEFAULT_REF}"
SDL3_REF="${SDL3_REF:-$SDL3_DEFAULT_REF}"
VULKAN_HEADERS_REF="${VULKAN_HEADERS_REF:-$VULKAN_HEADERS_DEFAULT_REF}"
VULKAN_LOADER_REF="${VULKAN_LOADER_REF:-$VULKAN_LOADER_DEFAULT_REF}"
# Expected commit SHAs for the default tags above. Tags can be moved upstream,
# so the checked-out commit is verified when the default ref is used (or when
# the expected commit is set explicitly through the environment).
MESA_EXPECTED_COMMIT_EXPLICIT="${MESA_EXPECTED_COMMIT:+1}"
MESA_EXPECTED_COMMIT="${MESA_EXPECTED_COMMIT:-fdf425f62482414d8de33b623f2519819b5cb6a0}"
SDL3_EXPECTED_COMMIT_EXPLICIT="${SDL3_EXPECTED_COMMIT:+1}"
SDL3_EXPECTED_COMMIT="${SDL3_EXPECTED_COMMIT:-f00dc919ca35b9756316e86c4777392de442f9b2}"
VULKAN_HEADERS_EXPECTED_COMMIT_EXPLICIT="${VULKAN_HEADERS_EXPECTED_COMMIT:+1}"
VULKAN_HEADERS_EXPECTED_COMMIT="${VULKAN_HEADERS_EXPECTED_COMMIT:-ca4ece43971296ea761ab4d80425b2bdc142db71}"
VULKAN_LOADER_EXPECTED_COMMIT_EXPLICIT="${VULKAN_LOADER_EXPECTED_COMMIT:+1}"
VULKAN_LOADER_EXPECTED_COMMIT="${VULKAN_LOADER_EXPECTED_COMMIT:-664d675319b3b59671709f9af46563ac65a51e6b}"
LIBYUV_REF="${LIBYUV_REF:-df421b2dbd71fc5705182bcb066590ee47f5f9be}"
# MoltenVK headers only (tag v1.4.0 commit): Mesa's Zink driver on Darwin
# unconditionally requires -Dmoltenvk-dir for <MoltenVK/mvk_*.h> includes, but
# compiles with VK_NO_PROTOTYPES and links Vulkan-Loader, not libMoltenVK.dylib.
# Only headers are staged; MoltenVK runtime is neither linked nor bundled.
MOLTENVK_REF="${MOLTENVK_REF:-458870543b9bcf6b0edd6f90aaa776707b310d96}"
# Optional whitespace-separated extra meson flags for local experiments. This
# is not wired to release workflows; pass it through the environment.
MESA_EXTRA_MESON_FLAGS="${MESA_EXTRA_MESON_FLAGS:-}"

# BASS 2.4 macOS archives. SHA-256 values were verified on 2026-12-28; update
# them whenever the URLs or upstream archive versions change.
BASS_URL="${BASS_URL:-https://www.un4seen.com/files/bass24-osx.zip}"
BASS_SHA256="${BASS_SHA256:-dfadd6238896b02b144b2870655fb9ee2445fc84d5c00f7e1c56faf9343ce59c}"
BASS_FX_URL="${BASS_FX_URL:-https://www.un4seen.com/files/z/0/bass_fx24-osx.zip}"
BASS_FX_SHA256="${BASS_FX_SHA256:-eb9e496da229cdd73dc51d16c7e3fd17c7400a8125c2be2feb88eee1ac68dc68}"
# The previous default fallback (jobnik.net) returned an HTML page instead of
# the zip, so it is disabled by default; override via the environment if needed.
BASS_FX_FALLBACK_URL="${BASS_FX_FALLBACK_URL:-}"
BASS_FX_FALLBACK_SHA256="${BASS_FX_FALLBACK_SHA256:-$BASS_FX_SHA256}"
BASSMIX_URL="${BASSMIX_URL:-https://www.un4seen.com/files/bassmix24-osx.zip}"
BASSMIX_SHA256="${BASSMIX_SHA256:-c731000fa9eb9bbe4e6804222471244a59c3832c8c28741f0e8e91d390ea6047}"

# jellyfin-ffmpeg 8.1.4-1 macOS arm64 static GPL portable archive (ffmpeg + ffprobe).
# SHA-256 verified on 2026-12-29; update whenever the URL or archive version changes.
# Keep this version >= the FFmpeg 8.1 release used by the Windows/Linux dist scripts.
FFMPEG_DEFAULT_VERSION="8.1.4-1"
FFMPEG_VERSION="${FFMPEG_VERSION:-$FFMPEG_DEFAULT_VERSION}"
FFMPEG_SHA256_EXPLICIT="${FFMPEG_SHA256:+1}"
FFMPEG_SOURCE_SHA256_EXPLICIT="${FFMPEG_SOURCE_SHA256:+1}"
FFMPEG_URL="${FFMPEG_URL:-https://github.com/jellyfin/jellyfin-ffmpeg/releases/download/v${FFMPEG_VERSION}/jellyfin-ffmpeg_${FFMPEG_VERSION}_portable_macarm64-gpl.tar.xz}"
FFMPEG_SHA256="${FFMPEG_SHA256:-351dd6c83ddf1645faf00e837160ee8f63f64b34722baf593aa10c84c6471d7f}"
# Exact jellyfin-ffmpeg source tag matching FFMPEG_VERSION so FFmpeg's own
# license files (and the Corresponding Source reference) stay in sync.
FFMPEG_SOURCE_TAG="${FFMPEG_SOURCE_TAG:-v${FFMPEG_VERSION}}"
FFMPEG_SOURCE_URL="${FFMPEG_SOURCE_URL:-https://github.com/jellyfin/jellyfin-ffmpeg/archive/refs/tags/${FFMPEG_SOURCE_TAG}.tar.gz}"
FFMPEG_SOURCE_SHA256="${FFMPEG_SOURCE_SHA256:-a9eb0f7cab48da8c6f609fb5aee7ec71a4df33354a6e173b4c1ac8395fffb925}"

if [[ "$FFMPEG_VERSION" != "$FFMPEG_DEFAULT_VERSION" ]]; then
  if [[ "$FFMPEG_SHA256_EXPLICIT" != "1" || "$FFMPEG_SOURCE_SHA256_EXPLICIT" != "1" ]]; then
    echo "Error: overriding FFMPEG_VERSION ($FFMPEG_VERSION != $FFMPEG_DEFAULT_VERSION) requires explicit FFMPEG_SHA256 and FFMPEG_SOURCE_SHA256." >&2
    exit 1
  fi
fi

KEEP_WORK_DIR="${KEEP_WORK_DIR:-0}"
JOBS="${JOBS:-$(sysctl -n hw.ncpu)}"

WORK_DIR_OWNED=0
if [[ -n "${WORK_DIR:-}" ]]; then
  mkdir -p "$WORK_DIR"
  WORK_DIR="$(cd "$WORK_DIR" && pwd -P)"
else
  WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/danser-macos-deps.XXXXXX")"
  WORK_DIR_OWNED=1
fi

cleanup() {
  if [[ "$WORK_DIR_OWNED" == "1" && "$KEEP_WORK_DIR" != "1" ]]; then
    rm -rf "$WORK_DIR"
  else
    echo "Keeping WORK_DIR=$WORK_DIR"
  fi
}
trap cleanup EXIT

for tool in curl unzip tar git cmake ninja meson pkg-config python3 file lipo otool install_name_tool codesign shasum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Error: required tool '$tool' not found in PATH." >&2
    exit 1
  fi
done
mkdir -p "$OUT_DIR"

brew_prefix() {
  if command -v brew >/dev/null 2>&1; then
    brew --prefix "$1" 2>/dev/null || true
  fi
}

prepend_path_if_dir() {
  if [[ -n "$1" && -d "$1" ]]; then
    export PATH="$1:$PATH"
  fi
}

prepend_pkg_config_if_dir() {
  if [[ -n "$1" && -d "$1" ]]; then
    export PKG_CONFIG_PATH="$1${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
  fi
}

LLVM_PREFIX="$(brew_prefix llvm)"
BISON_PREFIX="$(brew_prefix bison)"
FLEX_PREFIX="$(brew_prefix flex)"
prepend_path_if_dir "${LLVM_PREFIX:+$LLVM_PREFIX/bin}"
prepend_path_if_dir "${BISON_PREFIX:+$BISON_PREFIX/bin}"
prepend_path_if_dir "${FLEX_PREFIX:+$FLEX_PREFIX/bin}"

# Prepare clean output directory layout.
find "$OUT_DIR" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
printf '%s\n' "$DEPS_DIR_MARKER_CONTENT" > "$OUT_DIR/$DEPS_DIR_MARKER"

SRC_DIR="$WORK_DIR/src"
PREFIX_DIR="$WORK_DIR/prefix"
BASS_DIR="$WORK_DIR/bass"
FFMPEG_WORK_DIR="$WORK_DIR/ffmpeg"
VK_HEADERS_PREFIX="$PREFIX_DIR/vulkan-headers"
VK_PREFIX="$PREFIX_DIR/vulkan-loader"
SDL_PREFIX="$PREFIX_DIR/sdl3"
MESA_PREFIX="$PREFIX_DIR/mesa"
mkdir -p "$SRC_DIR" "$PREFIX_DIR" "$BASS_DIR" "$FFMPEG_WORK_DIR" "$VK_HEADERS_PREFIX" "$VK_PREFIX" "$SDL_PREFIX" "$MESA_PREFIX"

# Helper: copy the resolved real file for a single matching library pattern.
copy_real_lib() {
  local src_path="$1"
  local dst_path="$2"
  local real_src
  real_src="$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$src_path")"
  if [[ ! -f "$real_src" ]]; then
    echo "Error: resolved library '$real_src' (from '$src_path') does not exist." >&2
    exit 1
  fi
  cp -f "$real_src" "$dst_path"
  chmod 0755 "$dst_path"
}

verify_arm64_macho() {
  local path="$1"
  local archs
  if ! archs="$(lipo -archs "$path")"; then
    echo "Error: failed to inspect architectures for '$path'." >&2
    exit 1
  fi
  if [[ " $archs " != *" arm64 "* ]]; then
    echo "Error: '$path' does not contain an arm64 slice ($archs)." >&2
    exit 1
  fi
}

clone_repo() {
  local url="$1"
  local ref="$2"
  local dest="$3"
  if [[ -d "$dest/.git" ]]; then
    echo "Reusing existing checkout at $dest (fetching $ref)"
    # Fetch from $url directly: exact-commit checkouts created via git init
    # have no 'origin' remote configured.
    if git -C "$dest" fetch --depth 1 "$url" "$ref" && \
       git -C "$dest" checkout -q --detach FETCH_HEAD && \
       git -C "$dest" reset --hard -q && \
       git -C "$dest" clean -fdx -q; then
      return
    fi
    echo "Warning: reuse fetch/checkout failed for '$ref' in $dest; falling back to fresh clone..." >&2
    rm -rf "$dest"
  fi
  if ! git clone --depth 1 --branch "$ref" "$url" "$dest"; then
    rm -rf "$dest"
    echo "Shallow branch/tag clone failed for $ref; fetching exact commit from $url..."
    if ! git init -q "$dest" || \
       ! git -C "$dest" fetch --depth 1 "$url" "$ref" || \
       ! git -C "$dest" checkout -q FETCH_HEAD; then
      echo "Exact commit fetch failed for $ref; falling back to full clone..."
      rm -rf "$dest"
      git clone "$url" "$dest"
      git -C "$dest" checkout "$ref"
    fi
  fi
}

# verify_repo_commit checks that the checkout matches the expected commit SHA.
# It only runs when the default ref is in use, or when the expected commit was
# explicitly provided via the environment.
verify_repo_commit() {
  local label="$1"
  local dest="$2"
  local default_ref="$3"
  local ref="$4"
  local expected="$5"
  local explicit="${6:-}"

  if [[ -z "$expected" ]]; then
    return 0
  fi
  if [[ "$ref" != "$default_ref" && -z "$explicit" ]]; then
    echo "Skipping commit verification for $label: custom ref '$ref' is in use."
    return 0
  fi

  local head
  head="$(git -C "$dest" rev-parse HEAD)"
  if [[ "$head" != "$expected" ]]; then
    echo "Error: $label ref '$ref' resolved to commit $head, expected $expected." >&2
    echo "The tag may have moved upstream; verify the commit and update ${label}_EXPECTED_COMMIT in scripts/build-deps-macos-arm64.sh." >&2
    exit 1
  fi
  echo "Verified $label ref '$ref' at commit $head"
}

fetch_ffmpeg_binaries() {
  local url="$1"
  local expected_sha="$2"
  local dest_dir="$3"
  local archive_path="$FFMPEG_WORK_DIR/jellyfin-ffmpeg.tar.xz"
  local unpack_dir="$FFMPEG_WORK_DIR/jellyfin-ffmpeg"

  echo "Downloading jellyfin-ffmpeg $FFMPEG_VERSION from $url..."
  curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$archive_path" "$url"

  local actual_sha
  actual_sha="$(shasum -a 256 "$archive_path" | awk '{print $1}')"
  if [[ "$actual_sha" != "$expected_sha" ]]; then
    echo "Error: SHA256 mismatch for jellyfin-ffmpeg ($url): got $actual_sha, want $expected_sha" >&2
    exit 1
  fi

  rm -rf "$unpack_dir"
  mkdir -p "$unpack_dir" "$dest_dir"
  tar -xJf "$archive_path" -C "$unpack_dir" ffmpeg ffprobe

  local name found
  for name in ffmpeg ffprobe; do
    found="$unpack_dir/$name"
    if [[ ! -f "$found" || -L "$found" ]]; then
      echo "Error: $name not found as a regular file inside $archive_path" >&2
      exit 1
    fi

    verify_arm64_macho "$found"
    cp -f "$found" "$dest_dir/$name"
    chmod 0755 "$dest_dir/$name"
    echo "Bundled $name (jellyfin-ffmpeg $FFMPEG_VERSION) from $found"
  done
}

echo "=== [1/5] Fetching BASS macOS libraries ==="
fetch_bass_lib() {
  local name="$1"
  local lib_file="$2"
  local primary_url="$3"
  local primary_sha="$4"
  local fallback_url="${5:-}"
  local fallback_sha="${6:-$primary_sha}"
  local zip_path="$BASS_DIR/${name}.zip"
  local unpack_dir="$BASS_DIR/${name}"
  local download_url="$primary_url"
  local expected_sha="$primary_sha"

  rm -rf "$unpack_dir"
  mkdir -p "$unpack_dir"
  if ! curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$zip_path" "$primary_url"; then
    if [[ -n "$fallback_url" ]]; then
      echo "Primary URL failed for $name ($primary_url); trying fallback $fallback_url..."
      download_url="$fallback_url"
      expected_sha="$fallback_sha"
      curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$zip_path" "$fallback_url"
    else
      echo "Error: failed to download $name from $primary_url" >&2
      exit 1
    fi
  fi

  local actual_sha
  actual_sha="$(shasum -a 256 "$zip_path" | awk '{print $1}')"
  if [[ "$actual_sha" != "$expected_sha" ]]; then
    echo "Error: SHA256 mismatch for $name ($download_url): got $actual_sha, want $expected_sha" >&2
    exit 1
  fi

  unzip -q -o "$zip_path" -d "$unpack_dir"
  local found
  found="$(find "$unpack_dir" -type f -name "$lib_file" | head -n 1 || true)"
  if [[ -z "$found" ]]; then
    echo "Error: $lib_file not found inside $zip_path" >&2
    exit 1
  fi
  verify_arm64_macho "$found"
  copy_real_lib "$found" "$OUT_DIR/$lib_file"
  local archs
  archs="$(lipo -archs "$OUT_DIR/$lib_file" 2>/dev/null || true)"
  if [[ "$archs" == *" "* ]]; then
    lipo -thin arm64 "$OUT_DIR/$lib_file" -output "$OUT_DIR/${lib_file}.arm64"
    mv -f "$OUT_DIR/${lib_file}.arm64" "$OUT_DIR/$lib_file"
    chmod 0755 "$OUT_DIR/$lib_file"
    echo "Thinned $lib_file ($archs -> arm64)"
  fi
  echo "Bundled $lib_file from $found"
}

fetch_bass_lib "bass" "libbass.dylib" "$BASS_URL" "$BASS_SHA256"
fetch_bass_lib "bass_fx" "libbass_fx.dylib" "$BASS_FX_URL" "$BASS_FX_SHA256" "$BASS_FX_FALLBACK_URL" "$BASS_FX_FALLBACK_SHA256"
fetch_bass_lib "bassmix" "libbassmix.dylib" "$BASSMIX_URL" "$BASSMIX_SHA256"

echo "=== [2/5] Building libyuv ($LIBYUV_REF) ==="
LIBYUV_SRC="$SRC_DIR/libyuv"
clone_repo "https://chromium.googlesource.com/libyuv/libyuv" "$LIBYUV_REF" "$LIBYUV_SRC"
if [[ "$LIBYUV_REF" =~ ^[0-9a-f]{40}$ ]] && [[ "$(git -C "$LIBYUV_SRC" rev-parse HEAD)" != "$LIBYUV_REF" ]]; then
  echo "Error: libyuv checkout HEAD does not match pinned commit $LIBYUV_REF" >&2
  exit 1
fi
cmake -S "$LIBYUV_SRC" -B "$WORK_DIR/build-libyuv" \
  -G Ninja \
  -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_POLICY_VERSION_MINIMUM=3.5 \
  -DCMAKE_OSX_ARCHITECTURES=arm64 \
  -DCMAKE_OSX_DEPLOYMENT_TARGET="$MACOSX_DEPLOYMENT_TARGET" \
  -DCMAKE_SHARED_LINKER_FLAGS="-Wl,-headerpad_max_install_names"
cmake --build "$WORK_DIR/build-libyuv" --target yuv_shared --parallel "$JOBS"

LIBYUV_BUILT="$(find "$WORK_DIR/build-libyuv" -name 'libyuv*.dylib' \( -type f -o -type l \) | head -n 1 || true)"
if [[ -z "$LIBYUV_BUILT" ]]; then
  echo "Error: libyuv shared library not produced." >&2
  exit 1
fi
copy_real_lib "$LIBYUV_BUILT" "$OUT_DIR/libyuv.dylib"
verify_arm64_macho "$OUT_DIR/libyuv.dylib"
echo "Bundled libyuv.dylib"

echo "=== [3/5] Building Vulkan-Headers ($VULKAN_HEADERS_REF) and Vulkan-Loader ($VULKAN_LOADER_REF) ==="
VK_HEADERS_SRC="$SRC_DIR/Vulkan-Headers"
clone_repo "https://github.com/KhronosGroup/Vulkan-Headers.git" "$VULKAN_HEADERS_REF" "$VK_HEADERS_SRC"
verify_repo_commit "VULKAN_HEADERS" "$VK_HEADERS_SRC" "$VULKAN_HEADERS_DEFAULT_REF" "$VULKAN_HEADERS_REF" "$VULKAN_HEADERS_EXPECTED_COMMIT" "$VULKAN_HEADERS_EXPECTED_COMMIT_EXPLICIT"
cmake -S "$VK_HEADERS_SRC" -B "$WORK_DIR/build-vulkan-headers" \
  -G Ninja \
  -DCMAKE_BUILD_TYPE=Release \
  -DVULKAN_HEADERS_ENABLE_TESTS=OFF \
  -DVULKAN_HEADERS_ENABLE_INSTALL=ON \
  -DCMAKE_INSTALL_PREFIX="$VK_HEADERS_PREFIX"
cmake --build "$WORK_DIR/build-vulkan-headers" --parallel "$JOBS"
cmake --install "$WORK_DIR/build-vulkan-headers"

VK_SRC="$SRC_DIR/Vulkan-Loader"
clone_repo "https://github.com/KhronosGroup/Vulkan-Loader.git" "$VULKAN_LOADER_REF" "$VK_SRC"
verify_repo_commit "VULKAN_LOADER" "$VK_SRC" "$VULKAN_LOADER_DEFAULT_REF" "$VULKAN_LOADER_REF" "$VULKAN_LOADER_EXPECTED_COMMIT" "$VULKAN_LOADER_EXPECTED_COMMIT_EXPLICIT"
cmake -S "$VK_SRC" -B "$WORK_DIR/build-vulkan-loader" \
  -G Ninja \
  -DUPDATE_DEPS=OFF \
  -DVULKAN_HEADERS_INSTALL_DIR="$VK_HEADERS_PREFIX" \
  -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_OSX_ARCHITECTURES=arm64 \
  -DCMAKE_OSX_DEPLOYMENT_TARGET="$MACOSX_DEPLOYMENT_TARGET" \
  -DCMAKE_SHARED_LINKER_FLAGS="-Wl,-headerpad_max_install_names" \
  -DBUILD_TESTS=OFF \
  -DCMAKE_INSTALL_PREFIX="$VK_PREFIX"
cmake --build "$WORK_DIR/build-vulkan-loader" --parallel "$JOBS"
cmake --install "$WORK_DIR/build-vulkan-loader"

VK_LIB="$(find "$VK_PREFIX/lib" -maxdepth 1 -name 'libvulkan.1*.dylib' -type f | sort | head -n 1 || true)"
if [[ -z "$VK_LIB" ]]; then
  VK_LIB="$(find "$VK_PREFIX/lib" -maxdepth 1 -name 'libvulkan*.dylib' \( -type f -o -type l \) | head -n 1 || true)"
fi
if [[ -z "$VK_LIB" ]]; then
  echo "Error: libvulkan dylib not found under $VK_PREFIX/lib" >&2
  exit 1
fi
# Keep only libvulkan.1.dylib: Mesa Zink loads @rpath/libvulkan.1.dylib, and
# tools/pack2 dereferences symlinks into duplicate copies, so a libvulkan.dylib
# symlink would double the archive size.
copy_real_lib "$VK_LIB" "$OUT_DIR/libvulkan.1.dylib"
verify_arm64_macho "$OUT_DIR/libvulkan.1.dylib"
echo "Bundled libvulkan.1.dylib"

echo "=== [4/5] Building SDL3 ($SDL3_REF) ==="
SDL_SRC="$SRC_DIR/SDL"
clone_repo "https://github.com/libsdl-org/SDL.git" "$SDL3_REF" "$SDL_SRC"
verify_repo_commit "SDL3" "$SDL_SRC" "$SDL3_DEFAULT_REF" "$SDL3_REF" "$SDL3_EXPECTED_COMMIT" "$SDL3_EXPECTED_COMMIT_EXPLICIT"
cmake -S "$SDL_SRC" -B "$WORK_DIR/build-sdl3" \
  -G Ninja \
  -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_OSX_ARCHITECTURES=arm64 \
  -DCMAKE_OSX_DEPLOYMENT_TARGET="$MACOSX_DEPLOYMENT_TARGET" \
  -DCMAKE_SHARED_LINKER_FLAGS="-Wl,-headerpad_max_install_names" \
  -DSDL_SHARED=ON \
  -DSDL_STATIC=OFF \
  -DSDL_TESTS=OFF \
  -DSDL_EXAMPLES=OFF \
  -DSDL_OPENGLES=ON \
  -DCMAKE_INSTALL_PREFIX="$SDL_PREFIX"
cmake --build "$WORK_DIR/build-sdl3" --parallel "$JOBS"
cmake --install "$WORK_DIR/build-sdl3"

SDL_LIB="$(find "$SDL_PREFIX/lib" -maxdepth 1 -name 'libSDL3*.dylib' -type f | head -n 1 || true)"
if [[ -z "$SDL_LIB" ]]; then
  SDL_LIB="$(find "$SDL_PREFIX/lib" -maxdepth 1 -name 'libSDL3*.dylib' \( -type f -o -type l \) | head -n 1 || true)"
fi
if [[ -z "$SDL_LIB" ]]; then
  echo "Error: libSDL3 dylib not found under $SDL_PREFIX/lib" >&2
  exit 1
fi
copy_real_lib "$SDL_LIB" "$OUT_DIR/libSDL3.dylib"
verify_arm64_macho "$OUT_DIR/libSDL3.dylib"
echo "Bundled libSDL3.dylib"

echo "=== [5/5] Building Mesa Zink + KosmicKrisp ($MESA_REF) ==="
MESA_SRC="$SRC_DIR/mesa"
clone_repo "https://gitlab.freedesktop.org/mesa/mesa.git" "$MESA_REF" "$MESA_SRC"
verify_repo_commit "MESA" "$MESA_SRC" "$MESA_DEFAULT_REF" "$MESA_REF" "$MESA_EXPECTED_COMMIT" "$MESA_EXPECTED_COMMIT_EXPLICIT"

# Stage MoltenVK API headers in the include/MoltenVK layout Zink expects, without
# installing brew molten-vk or putting libMoltenVK.dylib on any library path.
MOLTENVK_SRC="$SRC_DIR/moltenvk"
MOLTENVK_HEADER_ROOT="$WORK_DIR/moltenvk-headers"
clone_repo "https://github.com/KhronosGroup/MoltenVK.git" "$MOLTENVK_REF" "$MOLTENVK_SRC"
if [[ "$MOLTENVK_REF" =~ ^[0-9a-f]{40}$ ]] && [[ "$(git -C "$MOLTENVK_SRC" rev-parse HEAD)" != "$MOLTENVK_REF" ]]; then
  echo "Error: MoltenVK checkout HEAD does not match pinned commit $MOLTENVK_REF" >&2
  exit 1
fi
rm -rf "$MOLTENVK_HEADER_ROOT"
mkdir -p "$MOLTENVK_HEADER_ROOT/include/MoltenVK"
for hdr in "$MOLTENVK_SRC/MoltenVK/MoltenVK/API/"*.h; do
  [[ -f "$hdr" ]] || continue
  cp "$hdr" "$MOLTENVK_HEADER_ROOT/include/MoltenVK/"
done
if [[ ! -f "$MOLTENVK_HEADER_ROOT/include/MoltenVK/mvk_config.h" ]]; then
  echo "Error: MoltenVK API headers not found under $MOLTENVK_SRC/MoltenVK/MoltenVK/API" >&2
  exit 1
fi

prepend_pkg_config_if_dir "$VK_PREFIX/lib/pkgconfig"
for pkg in llvm spirv-tools spirv-llvm-translator libclc zlib zstd expat; do
  pfx="$(brew_prefix "$pkg")"
  if [[ -n "$pfx" ]]; then
    prepend_pkg_config_if_dir "$pfx/lib/pkgconfig"
    prepend_pkg_config_if_dir "$pfx/share/pkgconfig"
  fi
done

MESA_VENV="$WORK_DIR/mesa-venv"
MESA_REQ_FILE="$WORK_DIR/mesa-requirements.txt"
cat > "$MESA_REQ_FILE" <<'REQ'
mako==1.4.3 \
    --hash=sha256:723296007c870bfd6b3f0c3230dba7198096e5269297ebf5e4eff9e7ffa39d4f \
    --hash=sha256:cd6537fe88d5fec315c55c2f8529bc4ce7a9a352ad7db3eeaa6a66e2dd4ec37a
markupsafe==3.0.4 \
    --hash=sha256:dff05cb7016dff1e9fd68f4122c127b65dfc59de5306cfb7ad92f956f230bee2 \
    --hash=sha256:7d3391b2188d18737cb2fa147028b1096236eaa7e156446c650a489fa2cadc91 \
    --hash=sha256:0930db9bdc62d22944e10b066448bb65dc9abe9112880c7cab8da54db4284d5f \
    --hash=sha256:73e77980c7207854f00fc4e71fb1626868d5740ab4012623d55c7a99ad122a72 \
    --hash=sha256:52704c5d36eb6dda8866493decd61111fff86244c9b1ad225ca01b9e91e5970f \
    --hash=sha256:fa95848c929b6a75f6848d3c9793e59db365ee436776e57db835cdbfa79ba977 \
    --hash=sha256:ae9dcb8fbe244cb82f8a6458b455b927a03685e383d9bacf1ea5ce180b96dc97 \
    --hash=sha256:1c0df495a977d10460a94941799c72d5b5ab03d3858d949b55b5a66c8f371c99 \
    --hash=sha256:2e9ad7dd851bf45fab9f75cbff4cb493fee9979e8d8c7c9c3ee119022518edd6
packaging==26.4 \
    --hash=sha256:81383611a09c1bc0b08b76e0fd5829d7c6824c65b27a6aee339da133f4233ea2 \
    --hash=sha256:c4b671c41ddb9bf26e543c37723610d28fb6bf7affc4da17cf048d419d2c062a
pyyaml==6.0.5 \
    --hash=sha256:4669bbe5e38dc123de3f08337093f3e611152519c271209ba8fcd3d7ffc5e783 \
    --hash=sha256:20923b6b33608f3d296a1ad81f123046fd7a75bdc0fd2e6f5e91919e501dff54 \
    --hash=sha256:33484b3c959ab405a3b120f664b0d8eb6aeae302b4e3fe3eab0e558d9eac7b5c \
    --hash=sha256:a4b16f83777eef76db37cc56ff6a00db7a9fd140e3b3eac8e3c10ba8bde7fe9b \
    --hash=sha256:cc7d000b00dad317f2a7498e5a1dad502aab02e1e174e6bd209e9c7b4eaece4b \
    --hash=sha256:b3d0974632f0810bc6e2e31d7d09ffa7a58c4e9dd26aa1a0cf2ddbe0a0509ac2 \
    --hash=sha256:898692e16e960e3fc48a300f4b005b89041eb6381cfbf09a9fdfc8cdbb03daac \
    --hash=sha256:e0266cb4c1362d126ed25049dd57c8504411c9a6c1a545d286a1a364801f437b \
    --hash=sha256:0a4ff1cc504d5eb9d6b29df2b701379809d9a98a6d30c09a0ae135feb9b3b5f4
REQ
python3 -m venv "$MESA_VENV"
"$MESA_VENV/bin/pip" install --quiet --require-hashes -r "$MESA_REQ_FILE"
export PATH="$MESA_VENV/bin:$PATH"

MESA_NATIVE_FILE="$WORK_DIR/mesa-native.ini"
{
  echo "[binaries]"
  echo "python = '$MESA_VENV/bin/python3'"
  echo "python3 = '$MESA_VENV/bin/python3'"
  if [[ -n "$BISON_PREFIX" && -x "$BISON_PREFIX/bin/bison" ]]; then
    echo "bison = '$BISON_PREFIX/bin/bison'"
  fi
  if [[ -n "$FLEX_PREFIX" && -x "$FLEX_PREFIX/bin/flex" ]]; then
    echo "flex = '$FLEX_PREFIX/bin/flex'"
  fi
  if [[ -n "$LLVM_PREFIX" && -x "$LLVM_PREFIX/bin/llvm-config" ]]; then
    echo "llvm-config = '$LLVM_PREFIX/bin/llvm-config'"
  fi
} > "$MESA_NATIVE_FILE"

MESA_ARGS=(
  --native-file "$MESA_NATIVE_FILE"
  --prefix="$MESA_PREFIX"
  -Dbuildtype=release
  "-Dc_args=-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
  "-Dcpp_args=-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
  "-Dc_link_args=['-Wl,-headerpad_max_install_names', '-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET']"
  "-Dcpp_link_args=['-Wl,-headerpad_max_install_names', '-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET']"
  -Dplatforms=macos
  -Degl=enabled
  -Dgallium-drivers=zink
  "-Dmoltenvk-dir=$MOLTENVK_HEADER_ROOT"
  -Dvulkan-drivers=kosmickrisp
  -Dgles1=disabled
  -Dgles2=enabled
  -Dglx=disabled
  -Dgbm=disabled
  -Dvideo-codecs=
  -Dbuild-tests=false
)

if [[ -n "$MESA_EXTRA_MESON_FLAGS" ]]; then
  # Split on whitespace intentionally so callers can pass multiple flags via
  # the MESA_EXTRA_MESON_FLAGS environment variable.
  read -r -a extra_flags <<< "$MESA_EXTRA_MESON_FLAGS" || true
  if (( ${#extra_flags[@]} > 0 )); then
    MESA_ARGS+=("${extra_flags[@]}")
  fi
fi

if [[ -d "$WORK_DIR/build-mesa" ]]; then
  rm -rf "$WORK_DIR/build-mesa"
fi
meson setup "$WORK_DIR/build-mesa" "$MESA_SRC" "${MESA_ARGS[@]}"
ninja -C "$WORK_DIR/build-mesa" -j"$JOBS"
ninja -C "$WORK_DIR/build-mesa" install

# Copy upstream license and copyright notice files from the pinned source trees
# so dist-macos.sh bundles verbatim notices instead of abbreviated fallbacks.
mkdir -p "$OUT_DIR/LICENSES"
if [[ -f "$MESA_SRC/licenses/MIT" ]]; then
  cp -f "$MESA_SRC/licenses/MIT" "$OUT_DIR/LICENSES/Mesa-MIT.txt"
fi
if [[ -f "$MESA_SRC/docs/license.rst" ]]; then
  cp -f "$MESA_SRC/docs/license.rst" "$OUT_DIR/LICENSES/Mesa-license.rst"
fi
if [[ -f "$SDL_SRC/LICENSE.txt" ]]; then
  cp -f "$SDL_SRC/LICENSE.txt" "$OUT_DIR/LICENSES/SDL3-LICENSE.txt"
fi
if [[ -f "$VK_SRC/LICENSE.txt" ]]; then
  cp -f "$VK_SRC/LICENSE.txt" "$OUT_DIR/LICENSES/Vulkan-Loader-LICENSE.txt"
fi
if [[ ! -f "$VK_HEADERS_SRC/LICENSE.md" ]]; then
  echo "Error: missing Vulkan-Headers license text at $VK_HEADERS_SRC/LICENSE.md (expected at pinned commit $VULKAN_HEADERS_EXPECTED_COMMIT)" >&2
  exit 1
fi
cp -f "$VK_HEADERS_SRC/LICENSE.md" "$OUT_DIR/LICENSES/Vulkan-Headers-LICENSE.md"
if [[ -f "$LIBYUV_SRC/LICENSE" ]]; then
  cp -f "$LIBYUV_SRC/LICENSE" "$OUT_DIR/LICENSES/libyuv-LICENSE.txt"
fi
if [[ ! -f "$MOLTENVK_SRC/LICENSE" ]]; then
  echo "Error: missing MoltenVK license text at $MOLTENVK_SRC/LICENSE (expected at pinned commit $MOLTENVK_REF)" >&2
  exit 1
fi
cp -f "$MOLTENVK_SRC/LICENSE" "$OUT_DIR/LICENSES/MoltenVK-LICENSE.txt"

# Copy libEGL.dylib (required).
MESA_EGL="$(find "$MESA_PREFIX/lib" -maxdepth 1 -name 'libEGL*.dylib' -type f | sort | head -n 1 || true)"
if [[ -z "$MESA_EGL" ]]; then
  MESA_EGL="$(find "$MESA_PREFIX/lib" -maxdepth 1 -name 'libEGL*.dylib' \( -type f -o -type l \) | head -n 1 || true)"
fi
if [[ -z "$MESA_EGL" ]]; then
  echo "Error: Mesa libEGL.dylib not found under $MESA_PREFIX/lib" >&2
  exit 1
fi
copy_real_lib "$MESA_EGL" "$OUT_DIR/libEGL.dylib"

# Copy libGL.dylib (optional; desktop GL may live in libGL.dylib depending on Mesa options).
MESA_GL="$(find "$MESA_PREFIX/lib" -maxdepth 1 \( -name 'libGL.dylib' -o -name 'libGL.*.dylib' \) | head -n 1 || true)"
if [[ -n "$MESA_GL" ]]; then
  copy_real_lib "$MESA_GL" "$OUT_DIR/libGL.dylib"
fi

# Copy libglapi*.dylib and libgallium-*.dylib if installed.
while IFS= read -r -d '' extra_lib; do
  base="$(basename "$extra_lib")"
  copy_real_lib "$extra_lib" "$OUT_DIR/$base"
done < <(find "$MESA_PREFIX/lib" -maxdepth 1 \( -name 'libglapi*.dylib' -o -name 'libgallium-*.dylib' \) -type f -print0)

# Mesa 26.3 links the zink DRI frontend into libgallium-*.dylib and libEGL
# consumes it directly. Older Mesa versions may install lib/dri/zink_dri.so as
# a megadriver alias (symlink or hardlink) of the same library. Never copy that
# alias into a second Mach-O with a different LC_ID_DYLIB, since dyld could
# load both copies in one process. Only package a genuinely standalone driver.
MESA_DRI=""
if [[ -d "$MESA_PREFIX/lib/dri" ]]; then
  MESA_DRI="$(find "$MESA_PREFIX/lib/dri" -maxdepth 1 -name 'zink_dri.so' \( -type f -o -type l \) | head -n 1 || true)"
fi
if [[ -n "$MESA_DRI" ]]; then
  if python3 - "$MESA_DRI" "$MESA_PREFIX/lib" <<'PY'
import glob
import os
import sys

driver = os.path.realpath(sys.argv[1])
for lib in glob.glob(os.path.join(sys.argv[2], "libgallium-*.dylib")):
    try:
        if os.path.samefile(driver, lib):
            sys.exit(0)
    except OSError:
        pass
sys.exit(1)
PY
  then
    echo "Skipping Mesa lib/dri/zink_dri.so alias of libgallium; Mesa 26.3 links it into libEGL"
  else
    mkdir -p "$OUT_DIR/dri"
    copy_real_lib "$MESA_DRI" "$OUT_DIR/dri/zink_dri.so"
    echo "Bundled standalone Mesa dri/zink_dri.so"
  fi
else
  if ! compgen -G "$OUT_DIR/libgallium-*.dylib" >/dev/null; then
    echo "Error: neither standalone dri/zink_dri.so nor libgallium-*.dylib found in Mesa install." >&2
    exit 1
  fi
  echo "No standalone Mesa dri/zink_dri.so installed; using linked libgallium"
fi

# Copy KosmicKrisp Vulkan ICD shared library (required).
KK_LIB="$(find "$MESA_PREFIX/lib" -name 'libvulkan_kosmickrisp*.dylib' \( -type f -o -type l \) | head -n 1 || true)"
if [[ -z "$KK_LIB" ]]; then
  echo "Error: libvulkan_kosmickrisp.dylib not found under $MESA_PREFIX/lib" >&2
  exit 1
fi
copy_real_lib "$KK_LIB" "$OUT_DIR/libvulkan_kosmickrisp.dylib"

# Rewrite ICD JSON library_path to relative ./libvulkan_kosmickrisp.dylib.
ICD_SRC="$(find "$MESA_PREFIX" -path '*/vulkan/icd.d/kosmickrisp_mesa_icd*.json' -type f | head -n 1 || true)"
if [[ -z "$ICD_SRC" ]]; then
  echo "Error: kosmickrisp_mesa_icd*.json not found under $MESA_PREFIX" >&2
  exit 1
fi

python3 - "$ICD_SRC" "$OUT_DIR/kosmickrisp_mesa_icd.json" <<'PY'
import json
import sys

src, dst = sys.argv[1], sys.argv[2]
with open(src, "r", encoding="utf-8") as f:
    data = json.load(f)

data.setdefault("ICD", {})["library_path"] = "./libvulkan_kosmickrisp.dylib"

with open(dst, "w", encoding="utf-8") as f:
    json.dump(data, f, indent=2)
    f.write("\n")
PY

echo "=== Fetching static FFmpeg ($FFMPEG_VERSION) ==="
mkdir -p "$OUT_DIR/ffmpeg/bin"
fetch_ffmpeg_binaries "$FFMPEG_URL" "$FFMPEG_SHA256" "$OUT_DIR/ffmpeg/bin"

echo "=== Fetching jellyfin-ffmpeg source ($FFMPEG_SOURCE_TAG) for FFmpeg license files ==="
FFMPEG_SOURCE_DIR="$FFMPEG_WORK_DIR/jellyfin-ffmpeg-source"
rm -rf "$FFMPEG_SOURCE_DIR"
mkdir -p "$FFMPEG_SOURCE_DIR"
curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$FFMPEG_WORK_DIR/jellyfin-ffmpeg-source.tar.gz" "$FFMPEG_SOURCE_URL"
ff_source_actual_sha="$(shasum -a 256 "$FFMPEG_WORK_DIR/jellyfin-ffmpeg-source.tar.gz" | awk '{print $1}')"
if [[ "$ff_source_actual_sha" != "$FFMPEG_SOURCE_SHA256" ]]; then
  echo "Error: SHA256 mismatch for jellyfin-ffmpeg source ($FFMPEG_SOURCE_URL): got $ff_source_actual_sha, want $FFMPEG_SOURCE_SHA256" >&2
  exit 1
fi
tar -xzf "$FFMPEG_WORK_DIR/jellyfin-ffmpeg-source.tar.gz" -C "$FFMPEG_SOURCE_DIR" --strip-components=1

echo "=== Collecting FFmpeg and statically linked third-party license texts ==="
python3 "$REPO_ROOT/tools/licenses/ffmpeg_licenses.py" collect \
  "$OUT_DIR/ffmpeg/LICENSES" \
  "$FFMPEG_SOURCE_DIR" \
  --cache-dir "$FFMPEG_WORK_DIR/license-cache"
python3 "$REPO_ROOT/tools/licenses/ffmpeg_licenses.py" verify "$OUT_DIR/ffmpeg/LICENSES"
python3 "$REPO_ROOT/tools/licenses/ffmpeg_licenses.py" manifest \
  "$OUT_DIR/ffmpeg/LICENSES/MANIFEST.txt" \
  "$OUT_DIR/ffmpeg/LICENSES"

echo "=== Relocating Mach-O install names, bundling non-system deps, and auditing ==="
python3 - "$OUT_DIR" "$MESA_PREFIX/lib" "$MESA_PREFIX/lib/dri" "$VK_PREFIX/lib" "$SDL_PREFIX/lib" "$REPO_ROOT/scripts/macos-source-archives.txt" <<'PY'
import glob
import os
import shutil
import subprocess
import sys

out_dir = os.path.realpath(sys.argv[1])
search_dirs = [os.path.realpath(p) for p in sys.argv[2:] if os.path.isdir(p)]
if os.path.isdir("/opt/homebrew/lib"):
    search_dirs.append("/opt/homebrew/lib")
for opt_lib in sorted(glob.glob("/opt/homebrew/opt/*/lib")):
    if os.path.isdir(opt_lib):
        search_dirs.append(opt_lib)

SYSTEM_PREFIXES = ("/System/Library/", "/usr/lib/")
LICENSE_PREFIXES = ("license", "copying", "copyright", "notice")
ALLOWED_HOMEBREW_PACKAGES = {
    "llvm",
    "spirv-tools",
    "spirv-llvm-translator",
    "libclc",
    "zlib",
    "zstd",
    "expat",
    "z3",
    "xz",
    "lz4",
    "ncurses",
}
source_dirs = []
collected_homebrew_licenses = {}
bundled_homebrew_versions = {}
static_candidate_versions = {}

# Every Homebrew package allowed by copy_dep must have a version-pinned
# Corresponding Source entry in scripts/macos-source-archives.txt so the
# bundled dylibs always match the published source archives.
source_list_path = sys.argv[6]
pinned_homebrew_versions = {}
with open(source_list_path, "r", encoding="utf-8") as f:
    for raw_line in f:
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        name = line.split("|", 1)[0]
        for pkg in sorted(ALLOWED_HOMEBREW_PACKAGES, key=len, reverse=True):
            prefix = "homebrew-" + pkg + "-"
            if name.startswith(prefix):
                pinned_homebrew_versions[pkg] = name[len(prefix):]
                break


def run(cmd):
    return subprocess.run(cmd, check=True, text=True, capture_output=True).stdout


def is_macho_file(path):
    if not os.path.isfile(path) or os.path.islink(path):
        return False
    res = subprocess.run(["file", "-b", path], text=True, capture_output=True)
    return "Mach-O" in res.stdout


def list_bundle_files():
    files = []
    for root_dir in (out_dir, os.path.join(out_dir, "dri")):
        if not os.path.isdir(root_dir):
            continue
        for entry in sorted(os.listdir(root_dir)):
            full = os.path.join(root_dir, entry)
            if is_macho_file(full):
                files.append(full)
    return files


def list_audit_files():
    files = list_bundle_files()
    for rel in ("ffmpeg/bin/ffmpeg", "ffmpeg/bin/ffprobe"):
        full = os.path.join(out_dir, rel)
        if is_macho_file(full):
            files.append(full)
    return files


def parse_install_id(path):
    res = subprocess.run(["otool", "-arch", "arm64", "-D", path], text=True, capture_output=True)
    if res.returncode != 0:
        return None
    for line in res.stdout.splitlines():
        stripped = line.strip()
        if not stripped or stripped.endswith(":"):
            continue
        return stripped
    return None


def parse_otool_deps(path):
    install_id = parse_install_id(path)
    out = run(["otool", "-arch", "arm64", "-L", path])
    deps = []
    seen_entry = False
    for line in out.splitlines():
        stripped = line.strip()
        if not stripped or stripped.endswith(":"):
            continue
        dep = stripped.split(" (compatibility version", 1)[0].strip()
        if not dep:
            continue
        if not seen_entry and install_id is not None and dep == install_id:
            seen_entry = True
            continue
        seen_entry = True
        deps.append(dep)
    return install_id, deps


def parse_rpaths(path):
    out = run(["otool", "-arch", "arm64", "-l", path])
    rpaths = []
    lines = out.splitlines()
    for i, line in enumerate(lines):
        if line.strip() == "cmd LC_RPATH":
            for j in range(i + 1, min(i + 6, len(lines))):
                stripped = lines[j].strip()
                if stripped.startswith("path "):
                    rpath = stripped[len("path "):].split(" (offset", 1)[0].strip()
                    rpaths.append(rpath)
                    break
    return rpaths


def is_system_dependency(dep):
    return dep.startswith(SYSTEM_PREFIXES)


def executable_dir(binary_path):
    ffmpeg_bin = os.path.join(out_dir, "ffmpeg", "bin")
    if os.path.abspath(os.path.dirname(binary_path)) == ffmpeg_bin:
        return ffmpeg_bin
    return out_dir


def resolve_rpath_dir(rpath, binary_path):
    if rpath == "@loader_path":
        return os.path.dirname(binary_path)
    if rpath.startswith("@loader_path/"):
        return os.path.normpath(os.path.join(os.path.dirname(binary_path), rpath[len("@loader_path/"):]))
    if rpath == "@executable_path":
        return executable_dir(binary_path)
    if rpath.startswith("@executable_path/"):
        return os.path.normpath(os.path.join(executable_dir(binary_path), rpath[len("@executable_path/"):]))
    if rpath.startswith("/"):
        return rpath
    return None


def dependency_candidates(dep, binary_path, rpaths, allow_abs_rpath=False):
    if dep.startswith("@loader_path/"):
        return [os.path.normpath(os.path.join(os.path.dirname(binary_path), dep[len("@loader_path/"):]))]
    if dep.startswith("@executable_path/"):
        return [os.path.normpath(os.path.join(executable_dir(binary_path), dep[len("@executable_path/"):]))]
    if dep.startswith("@rpath/"):
        suffix = dep[len("@rpath/"):]
        candidates = []
        for rpath in rpaths:
            if not rpath.startswith("@"):
                if not (allow_abs_rpath and rpath.startswith("/")):
                    continue
            rpath_dir = resolve_rpath_dir(rpath, binary_path)
            if rpath_dir is not None:
                candidates.append(os.path.normpath(os.path.join(rpath_dir, suffix)))
        return candidates
    return []


def is_within_out_dir(path):
    try:
        return os.path.commonpath([out_dir, os.path.realpath(path)]) == out_dir
    except ValueError:
        return False


def resolve_dep(dep, current_path, rpaths):
    base = os.path.basename(dep)
    # If already bundled under OUT_DIR, reuse it.
    candidate = os.path.join(out_dir, base)
    if os.path.isfile(candidate) and not os.path.islink(candidate):
        return candidate, base

    for candidate in dependency_candidates(dep, current_path, rpaths, allow_abs_rpath=True):
        if os.path.isfile(candidate):
            return os.path.realpath(candidate), base

    if dep.startswith("/") and os.path.isfile(dep):
        return os.path.realpath(dep), base

    for directory in [os.path.dirname(current_path)] + source_dirs + search_dirs:
        p = os.path.join(directory, base)
        if os.path.isfile(p):
            return os.path.realpath(p), base

    raise RuntimeError(f"Cannot resolve non-system dependency '{dep}' required by '{current_path}'")


def homebrew_cellar_package(real_src):
    parts = real_src.split(os.sep)
    for i, part in enumerate(parts):
        if part == "Cellar" and i + 2 < len(parts):
            pkg = parts[i + 1]
            ver = parts[i + 2]
            prefix = os.sep.join(parts[: i + 3])
            if pkg and ver and os.path.isdir(prefix):
                return pkg, prefix
    return None, None


def collect_homebrew_licenses(real_src):
    pkg, prefix = homebrew_cellar_package(real_src)
    if not pkg:
        return
    if pkg in collected_homebrew_licenses:
        return

    prefix_real = os.path.realpath(prefix)
    top_level_files = []
    for entry in sorted(os.listdir(prefix)):
        full = os.path.join(prefix, entry)
        if os.path.isfile(full):
            top_level_files.append((full, entry))

    doc_roots = []
    for sub in (os.path.join("share", "doc"), os.path.join("share", "licenses")):
        base_dir = os.path.join(prefix, sub)
        if not os.path.isdir(base_dir):
            continue
        for entry in sorted(os.listdir(base_dir)):
            if entry == pkg or entry.startswith(f"{pkg}-"):
                candidate = os.path.join(base_dir, entry)
                if os.path.isdir(candidate):
                    doc_roots.append(candidate)

    lic_dir = os.path.join(out_dir, "LICENSES")
    found = []
    seen_real = set()

    def record_file(full, entry):
        if not entry.lower().startswith(LICENSE_PREFIXES):
            return
        real_entry = os.path.realpath(full)
        if real_entry != prefix_real and not real_entry.startswith(prefix_real + os.sep):
            return
        if not os.path.isfile(real_entry) or real_entry in seen_real:
            return
        os.makedirs(lic_dir, exist_ok=True)
        # Relativize against the package prefix so top-level files and files in
        # share/doc or share/licenses map to distinct, ".."-free names.
        rel_entry = os.path.relpath(real_entry, prefix_real).replace(os.sep, "-")
        dst_name = f"homebrew-{pkg}-{rel_entry}"
        shutil.copy2(real_entry, os.path.join(lic_dir, dst_name))
        found.append(dst_name)
        seen_real.add(real_entry)

    for full, entry in top_level_files:
        record_file(full, entry)

    for root in doc_roots:
        # License files may live one or two levels deep inside share/licenses/<pkg>/.
        root_depth = root.rstrip(os.sep).count(os.sep)
        for cur_root, dirs, files in os.walk(root):
            dirs.sort()
            if cur_root.rstrip(os.sep).count(os.sep) - root_depth >= 2:
                dirs[:] = []
            for entry in sorted(files):
                record_file(os.path.join(cur_root, entry), entry)
    collected_homebrew_licenses[pkg] = found


def copy_dep(resolved, basename):
    if "moltenvk" in basename.lower():
        raise RuntimeError(f"Refusing to bundle MoltenVK runtime library '{basename}' (headers-only policy)")
    dst = os.path.join(out_dir, basename)
    if not os.path.exists(dst):
        real_src = os.path.realpath(resolved)
        if "moltenvk" in os.path.basename(real_src).lower():
            raise RuntimeError(f"Refusing to bundle MoltenVK runtime library '{real_src}' (headers-only policy)")
        pkg, cellar_prefix = homebrew_cellar_package(real_src)
        if pkg and cellar_prefix:
            bundled_homebrew_versions[pkg] = os.path.basename(cellar_prefix)
        if pkg and pkg not in ALLOWED_HOMEBREW_PACKAGES:
            raise RuntimeError(f"Refusing to bundle unapproved Homebrew package '{pkg}' ({real_src}); add to ALLOWED_HOMEBREW_PACKAGES after license/source review")
        archs = run(["lipo", "-archs", real_src]).split()
        if "arm64" not in archs:
            raise RuntimeError(f"Transitive dependency '{real_src}' lacks an arm64 slice: {' '.join(archs) or 'unknown'}")
        collect_homebrew_licenses(real_src)
        shutil.copy2(real_src, dst)
        if archs != ["arm64"]:
            thinned = dst + ".arm64"
            try:
                run(["lipo", "-thin", "arm64", dst, "-output", thinned])
                os.replace(thinned, dst)
            finally:
                if os.path.exists(thinned):
                    os.unlink(thinned)
            thinned_archs = run(["lipo", "-archs", dst]).split()
            if thinned_archs != ["arm64"]:
                raise RuntimeError(f"Failed to thin '{dst}' to sole arm64 slice: {' '.join(thinned_archs) or 'unknown'}")
        os.chmod(dst, 0o755)
        source_dir = os.path.dirname(real_src)
        if source_dir not in source_dirs:
            source_dirs.append(source_dir)
    return dst


processed = set()
while True:
    bundle_files = list_bundle_files()
    pending = [f for f in bundle_files if f not in processed]
    if not pending:
        break

    for path in pending:
        processed.add(path)
        in_dri = os.path.dirname(os.path.realpath(path)) == os.path.join(out_dir, "dri")
        rel_prefix = "@loader_path/.." if in_dri else "@loader_path"
        base = os.path.basename(path)

        # Normalize install name id to @rpath/<basename>.
        run(["install_name_tool", "-id", f"@rpath/{base}", path])

        # Rewrite non-system dependencies and copy missing libraries into out_dir.
        _, deps = parse_otool_deps(path)
        rpaths = parse_rpaths(path)
        for dep in deps:
            if is_system_dependency(dep):
                continue

            resolved, dep_base = resolve_dep(dep, path, rpaths)
            copy_dep(resolved, dep_base)
            new_dep = f"{rel_prefix}/{dep_base}"
            if dep != new_dep:
                run(["install_name_tool", "-change", dep, new_dep, path])

        # Strip non-@ LC_RPATH entries one at a time, re-reading after each delete
        # and verifying the count strictly decreases (install_name_tool deletes one).
        while True:
            non_at_rpaths = [rp for rp in parse_rpaths(path) if not rp.startswith("@")]
            if not non_at_rpaths:
                break
            rp = non_at_rpaths[0]
            run(["install_name_tool", "-delete_rpath", rp, path])
            remaining = [r for r in parse_rpaths(path) if not r.startswith("@")]
            if len(remaining) >= len(non_at_rpaths):
                raise RuntimeError(f"Failed to delete LC_RPATH {rp} from {path}")
        existing_rpaths = parse_rpaths(path)
        desired_rpaths = ["@loader_path/..", "@loader_path"] if in_dri else ["@loader_path"]
        for rp in desired_rpaths:
            if rp not in existing_rpaths:
                run(["install_name_tool", "-add_rpath", rp, path])

# Strict audit: reject non-system absolute paths, non-@ rpaths, unresolved
# @loader_path/@rpath dependencies, missing required LC_RPATH entries, and any
# bundled/referenced MoltenVK runtime.
violations = []
bundle_files_list = list_bundle_files()
bundle_files_set = set(bundle_files_list)
for path in bundle_files_list:
    if "moltenvk" in os.path.basename(path).lower():
        violations.append(f"{path}: MoltenVK runtime must not be bundled")
    in_dri = os.path.dirname(os.path.realpath(path)) == os.path.join(out_dir, "dri")
    required_rpaths = ["@loader_path/..", "@loader_path"] if in_dri else ["@loader_path"]

    archs = run(["lipo", "-archs", path]).split()
    if archs != ["arm64"]:
        violations.append(f"{path}: expected sole arm64 slice, got {' '.join(archs) or 'unknown'}")
    _, deps = parse_otool_deps(path)
    rpaths = parse_rpaths(path)
    for dep in deps:
        if "moltenvk" in dep.lower():
            violations.append(f"{path}: forbidden MoltenVK dependency {dep}")
        if is_system_dependency(dep):
            continue
        if not dep.startswith("@"):
            violations.append(f"{path}: non-system dependency {dep}")
            continue
        candidates = dependency_candidates(dep, path, rpaths, allow_abs_rpath=False)
        if not candidates:
            violations.append(f"{path}: unsupported dependency {dep}")
        elif not any(os.path.isfile(c) and is_within_out_dir(c) for c in candidates):
            violations.append(f"{path}: unresolved dependency {dep} (tried {', '.join(candidates)})")
    for rp in rpaths:
        if not rp.startswith("@"):
            violations.append(f"{path}: LC_RPATH {rp}")
    for rp in required_rpaths:
        if rp not in rpaths:
            violations.append(f"{path}: missing required LC_RPATH {rp}")

for path in list_audit_files():
    if path in bundle_files_set:
        continue
    if "moltenvk" in os.path.basename(path).lower():
        violations.append(f"{path}: MoltenVK runtime must not be bundled")
    archs = run(["lipo", "-archs", path]).split()
    if archs != ["arm64"]:
        violations.append(f"{path}: expected sole arm64 slice, got {' '.join(archs) or 'unknown'}")
    _, deps = parse_otool_deps(path)
    rpaths = parse_rpaths(path)
    for dep in deps:
        if "moltenvk" in dep.lower():
            violations.append(f"{path}: forbidden MoltenVK dependency {dep}")
        if is_system_dependency(dep):
            continue
        if not dep.startswith("@"):
            violations.append(f"{path}: non-system dependency {dep}")
            continue
        candidates = dependency_candidates(dep, path, rpaths, allow_abs_rpath=False)
        if not candidates:
            violations.append(f"{path}: unsupported dependency {dep}")
        elif not any(os.path.isfile(c) and is_within_out_dir(c) for c in candidates):
            violations.append(f"{path}: unresolved dependency {dep} (tried {', '.join(candidates)})")
    for rp in rpaths:
        if not rp.startswith("@"):
            violations.append(f"{path}: LC_RPATH {rp}")

# Collect license/notice texts for Homebrew packages exposed via PKG_CONFIG_PATH
# as well, since Mesa/KosmicKrisp may link some of them statically.
dynamically_bundled_homebrew_pkgs = set(collected_homebrew_licenses.keys())
static_candidate_homebrew_pkgs = set()
for pkg in ("llvm", "spirv-tools", "spirv-llvm-translator", "libclc", "zlib", "zstd", "expat"):
    if not shutil.which("brew"):
        break
    proc = subprocess.run(["brew", "--prefix", pkg], capture_output=True, text=True)
    pfx = proc.stdout.strip()
    if proc.returncode != 0 or not pfx or not os.path.isdir(pfx):
        continue
    real_pfx = os.path.realpath(pfx)
    static_candidate_versions[pkg] = os.path.basename(real_pfx)
    if pkg in collected_homebrew_licenses:
        static_candidate_homebrew_pkgs.add(pkg)
        continue
    static_candidate_homebrew_pkgs.add(pkg)
    # Reuse the same collector logic on a sentinel path inside the cellar prefix.
    collect_homebrew_licenses(os.path.join(real_pfx, "lib"))

for pkg, files in sorted(collected_homebrew_licenses.items()):
    if not files and (pkg in dynamically_bundled_homebrew_pkgs or pkg in static_candidate_homebrew_pkgs):
        violations.append(f"homebrew package '{pkg}' (bundled or exposed for static linking) lacks any license/notice file in LICENSES/")

for pkg in sorted(ALLOWED_HOMEBREW_PACKAGES):
    if pkg not in pinned_homebrew_versions:
        violations.append(f"ALLOWED_HOMEBREW_PACKAGES entry '{pkg}' has no homebrew-<pkg>-<version> source pin in {source_list_path}")
for pkg, ver in sorted({**bundled_homebrew_versions, **static_candidate_versions}.items()):
    want = pinned_homebrew_versions.get(pkg)
    if want and ver != want:
        violations.append(f"bundled Homebrew package '{pkg}' version {ver} does not match pinned source {want}; update {source_list_path} and pinned licenses before release")

if violations:
    print("ERROR: Mach-O packaging audit found violations:", file=sys.stderr)
    for v in violations:
        print("  " + v, file=sys.stderr)
    sys.exit(1)

audit_files = list_audit_files()
print(f"Mach-O relocation audit passed for {len(audit_files)} binaries.")
PY

echo "=== Signing bundled libraries (ad-hoc) ==="
while IFS= read -r -d '' macho; do
  if file -b "$macho" | grep -q "Mach-O"; then
    codesign --force --sign - "$macho"
    codesign --verify --strict "$macho"
  fi
done < <(find "$OUT_DIR" -maxdepth 2 -type f \( -name '*.dylib' -o -name '*.so' \) -print0)

echo "=== Signing static FFmpeg binaries (ad-hoc) ==="
for name in ffmpeg ffprobe; do
  codesign --force --sign - "$OUT_DIR/ffmpeg/bin/$name"
  codesign --verify --strict "$OUT_DIR/ffmpeg/bin/$name"
done

echo "=== Writing manifest.txt ==="
{
  echo "Built at: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  echo "Host: $(uname -a)"
  echo "--- sw_vers ---"
  sw_vers || true
  echo "--- xcodebuild -version ---"
  xcodebuild -version || true
  echo "--- Homebrew packages ---"
  if command -v brew >/dev/null 2>&1; then
    brew list --versions llvm spirv-tools spirv-llvm-translator libclc zlib zstd expat libelf meson ninja cmake bison flex pkg-config 2>/dev/null || true
  fi
  echo "--- Refs ---"
  echo "MESA_REF=$MESA_REF"
  echo "MESA_EXPECTED_COMMIT=$MESA_EXPECTED_COMMIT"
  echo "MESA_EXTRA_MESON_FLAGS=$MESA_EXTRA_MESON_FLAGS"
  echo "SDL3_REF=$SDL3_REF"
  echo "SDL3_EXPECTED_COMMIT=$SDL3_EXPECTED_COMMIT"
  echo "VULKAN_HEADERS_REF=$VULKAN_HEADERS_REF"
  echo "VULKAN_HEADERS_EXPECTED_COMMIT=$VULKAN_HEADERS_EXPECTED_COMMIT"
  echo "VULKAN_LOADER_REF=$VULKAN_LOADER_REF"
  echo "VULKAN_LOADER_EXPECTED_COMMIT=$VULKAN_LOADER_EXPECTED_COMMIT"
  echo "LIBYUV_REF=$LIBYUV_REF"
  echo "LIBYUV_HEAD=$(git -C "$LIBYUV_SRC" rev-parse HEAD)"
  echo "MOLTENVK_REF=$MOLTENVK_REF"
  echo "MOLTENVK_HEAD=$(git -C "$MOLTENVK_SRC" rev-parse HEAD)"
  echo "VULKAN_HEADERS_HEAD=$(git -C "$VK_HEADERS_SRC" rev-parse HEAD)"
  echo "VULKAN_LOADER_HEAD=$(git -C "$VK_SRC" rev-parse HEAD)"
  echo "SDL3_HEAD=$(git -C "$SDL_SRC" rev-parse HEAD)"
  echo "MESA_HEAD=$(git -C "$MESA_SRC" rev-parse HEAD)"
  echo "MACOSX_DEPLOYMENT_TARGET=$MACOSX_DEPLOYMENT_TARGET"
  echo "BASS_URL=$BASS_URL"
  echo "BASS_SHA256=$BASS_SHA256"
  echo "BASS_FX_URL=$BASS_FX_URL"
  echo "BASS_FX_SHA256=$BASS_FX_SHA256"
  echo "BASS_FX_FALLBACK_URL=$BASS_FX_FALLBACK_URL"
  echo "BASS_FX_FALLBACK_SHA256=$BASS_FX_FALLBACK_SHA256"
  echo "BASSMIX_URL=$BASSMIX_URL"
  echo "BASSMIX_SHA256=$BASSMIX_SHA256"
  echo "FFMPEG_VERSION=$FFMPEG_VERSION"
  echo "FFMPEG_URL=$FFMPEG_URL"
  echo "FFMPEG_SHA256=$FFMPEG_SHA256"
  echo "FFMPEG_SOURCE_TAG=$FFMPEG_SOURCE_TAG"
  echo "FFMPEG_SOURCE_URL=$FFMPEG_SOURCE_URL"
  echo "FFMPEG_SOURCE_SHA256=$FFMPEG_SOURCE_SHA256"
  echo "--- Files ---"
  (cd "$OUT_DIR" && find . -maxdepth 3 \( -type f -o -type l \) | LC_ALL=C sort | tr '\n' '\0' | xargs -0 ls -lh)
  echo "--- otool -L ---"
  while IFS= read -r -d '' macho; do
    if file -b "$macho" | grep -q "Mach-O"; then
      echo "[$macho]"
      otool -arch arm64 -L "$macho"
    fi
  done < <({ find "$OUT_DIR" -maxdepth 2 -type f \( -name '*.dylib' -o -name '*.so' \); printf '%s\n%s\n' "$OUT_DIR/ffmpeg/bin/ffmpeg" "$OUT_DIR/ffmpeg/bin/ffprobe"; } | LC_ALL=C sort | tr '\n' '\0')
} > "$OUT_DIR/manifest.txt"

echo "Done! All darwin/arm64 native dependencies are bundled in $OUT_DIR"
