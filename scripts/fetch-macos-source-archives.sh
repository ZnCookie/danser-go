#!/bin/bash
set -euo pipefail

# Bundle the Corresponding Source archives for the macOS arm64 release
# (jellyfin-ffmpeg/FFmpeg plus every third-party library statically linked
# into the bundled FFmpeg binaries, and the bundled native libraries such as
# Mesa/SDL3/Vulkan-Loader/libyuv and version-pinned Homebrew packages) so the
# release pipeline can attach them next to the binary assets in accordance with
# GPLv3 section 6(d).
#
# Usage:
#   ./scripts/fetch-macos-source-archives.sh <output.tar.xz|output.tar.gz> [source-list]
#
# To minimize archive size without omitting any source code, downloaded/exported
# tarballs are verified against their pinned upstream SHA-256 (or exact git/svn
# revision), decompressed to raw `.tar` files when beneficial without modifying
# their contents (already-compressed `.tar.xz` inner archives are kept verbatim),
# and compressed once together as a solid `.tar.xz` archive (when the output
# path ends in `.tar.xz`). Identical pinned archives are downloaded only once.
# Original upstream filenames, sizes, and SHA-256 digests are recorded in
# SOURCES.txt.
#
# The source list defaults to scripts/macos-source-archives.txt with
# `<name>|<url>|<sha256>` lines and `#` comments. HTTP(S) archives are verified
# against `<sha256>` and checked to be non-empty, readable tar/zip archives.
# Only https:// URLs are accepted unless ALLOW_FILE_URLS=1 is set for local tests.
# A URL may also be:
#   - `svn:<https-url>@<rev>` (with `-` in the sha256 column) to export an
#     exact Subversion revision (used for LAME).
#   - `git:<https-url>@<40-hex-commit>` (with `-` in the sha256 column) to
#     fetch and archive an exact Git commit (used for hosts whose tarball
#     endpoint embeds changing timestamps, such as googlesource +archive).
#
# Optional environment variables recorded in SOURCES.txt:
#   SOURCE_REPO_URL, SOURCE_VERSION, SOURCE_REF, SOURCE_COMMIT
# Set INCLUDE_PROJECT_SOURCE=1 to also include `danser-go-source.tar`
# archived from SOURCE_COMMIT (or HEAD) via `git archive` (excluding unrelated
# prebuilt Linux/Windows `.so`/`.dll` binaries).
# Set INCLUDE_DEPS=0 together with EXTERNAL_DEPS_ARCHIVE_URL and
# EXTERNAL_DEPS_ARCHIVE_SHA256 (plus optional EXTERNAL_DEPS_ARCHIVE_NAME,
# EXTERNAL_DEPS_TAG, EXTERNAL_DEPS_LIST_SHA256) to emit a project-only
# Corresponding Source archive that references a permanent immutable deps
# archive instead of re-bundling all third-party sources on every release.

if [[ $# -lt 1 || $# -gt 2 ]]; then
  echo "Usage: $0 <output.tar.xz|output.tar.gz> [source-list]" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
OUTPUT="$1"
LIST_FILE="${2:-$SCRIPT_DIR/macos-source-archives.txt}"

include_deps="${INCLUDE_DEPS:-1}"
if [[ "$include_deps" != "0" && "$include_deps" != "1" ]]; then
  echo "Error: INCLUDE_DEPS must be 0 or 1 (got '$include_deps')." >&2
  exit 1
fi
if [[ "$include_deps" == "0" && "${INCLUDE_PROJECT_SOURCE:-0}" != "1" ]]; then
  echo "Error: INCLUDE_DEPS=0 requires INCLUDE_PROJECT_SOURCE=1." >&2
  exit 1
fi
if [[ "$include_deps" == "1" && ! -f "$LIST_FILE" ]]; then
  echo "Error: source list '$LIST_FILE' not found." >&2
  exit 1
fi

ext_deps_url="${EXTERNAL_DEPS_ARCHIVE_URL:-}"
ext_deps_name="${EXTERNAL_DEPS_ARCHIVE_NAME:-}"
ext_deps_tag="${EXTERNAL_DEPS_TAG:-}"
ext_deps_sha="$(printf '%s' "${EXTERNAL_DEPS_ARCHIVE_SHA256:-}" | tr '[:upper:]' '[:lower:]')"
ext_deps_list_sha="$(printf '%s' "${EXTERNAL_DEPS_LIST_SHA256:-}" | tr '[:upper:]' '[:lower:]')"
if [[ "$include_deps" == "0" ]]; then
  if [[ "$ext_deps_url" != https://* ]]; then
    echo "Error: EXTERNAL_DEPS_ARCHIVE_URL must use https:// when INCLUDE_DEPS=0 (got '$ext_deps_url')." >&2
    exit 1
  fi
  if [[ ! "$ext_deps_sha" =~ ^[0-9a-f]{64}$ ]]; then
    echo "Error: EXTERNAL_DEPS_ARCHIVE_SHA256 must be a 64-character hex SHA when INCLUDE_DEPS=0 (got '$ext_deps_sha')." >&2
    exit 1
  fi
  if [[ -n "$ext_deps_list_sha" && ! "$ext_deps_list_sha" =~ ^[0-9a-f]{64}$ ]]; then
    echo "Error: EXTERNAL_DEPS_LIST_SHA256 must be a 64-character hex SHA (got '$ext_deps_list_sha')." >&2
    exit 1
  fi
  if [[ -z "$ext_deps_name" ]]; then
    ext_deps_name="$(basename "$ext_deps_url")"
  fi
fi

required_tools=(tar python3)
if [[ "$include_deps" == "1" ]]; then
  required_tools+=(curl)
fi
for tool in "${required_tools[@]}"; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Error: required tool '$tool' not found in PATH." >&2
    exit 1
  fi
done
if [[ "$OUTPUT" == *.tar.xz ]] && ! command -v xz >/dev/null 2>&1; then
  echo "Error: required tool 'xz' not found in PATH (needed for .tar.xz output)." >&2
  exit 1
fi
if [[ "$OUTPUT" != *.tar.xz ]] && ! command -v gzip >/dev/null 2>&1; then
  echo "Error: required tool 'gzip' not found in PATH (needed for .tar.gz output)." >&2
  exit 1
fi

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$path" | awk '{print $1}'
  else
    shasum -a 256 "$path" | awk '{print $1}'
  fi
}

file_size() {
  local path="$1"
  wc -c < "$path" | tr -d '[:space:]'
}

verify_archive_readable() {
  local path="$1"
  python3 - "$path" <<'PY'
import sys, tarfile, zipfile
path = sys.argv[1]
if zipfile.is_zipfile(path):
    with zipfile.ZipFile(path) as zf:
        if not zf.infolist():
            raise SystemExit("archive has no entries")
        bad = zf.testzip()
        if bad is not None:
            raise SystemExit(f"corrupt zip entry: {bad}")
elif tarfile.is_tarfile(path):
    with tarfile.open(path, "r:*") as tf:
        if sum(1 for _ in tf) == 0:
            raise SystemExit("archive has no entries")
else:
    raise SystemExit("not a recognized tar or zip archive")
PY
}

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/danser-macos-sources.XXXXXX")"
BUNDLE_DIR="$WORK_DIR/bundle"
mkdir -p "$BUNDLE_DIR"
tmp_output=""
trap 'rm -rf "$WORK_DIR"; [[ -n "$tmp_output" ]] && rm -f "$tmp_output"' EXIT

resolved_commit="${SOURCE_COMMIT:-}"
if [[ -z "$resolved_commit" ]] && command -v git >/dev/null 2>&1 && git -C "$REPO_ROOT" rev-parse --verify HEAD >/dev/null 2>&1; then
  resolved_commit="$(git -C "$REPO_ROOT" rev-parse HEAD)"
fi
resolved_ref="${SOURCE_REF:-}"
if [[ -z "$resolved_ref" ]] && command -v git >/dev/null 2>&1 && git -C "$REPO_ROOT" rev-parse --verify HEAD >/dev/null 2>&1; then
  resolved_ref="$(git -C "$REPO_ROOT" describe --tags --exact-match HEAD 2>/dev/null || git -C "$REPO_ROOT" rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
fi
resolved_repo="${SOURCE_REPO_URL:-}"
resolved_version="${SOURCE_VERSION:-}"

MANIFEST="$BUNDLE_DIR/SOURCES.txt"
{
  echo "danser-go macOS arm64 Corresponding Source archives"
  echo "Generated at: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  echo "List: $LIST_FILE"
  if [[ -n "$resolved_repo" ]]; then
    echo "Repository: $resolved_repo"
  fi
  if [[ -n "$resolved_version" ]]; then
    echo "Version: $resolved_version"
  fi
  if [[ -n "$resolved_ref" ]]; then
    echo "Ref: $resolved_ref"
  fi
  if [[ -n "$resolved_commit" ]]; then
    echo "Commit: $resolved_commit"
  fi
  if [[ "$include_deps" == "0" ]]; then
    if [[ -n "$ext_deps_tag" ]]; then
      echo "Deps-Tag: $ext_deps_tag"
    fi
    echo "Deps-Archive: $ext_deps_name"
    echo "Deps-URL: $ext_deps_url"
    echo "Deps-SHA256: $ext_deps_sha"
    if [[ -n "$ext_deps_list_sha" ]]; then
      echo "Deps-List-SHA256: $ext_deps_list_sha"
    fi
    echo ""
    echo "The third-party dependency Corresponding Source archives (jellyfin-ffmpeg/FFmpeg,"
    echo "statically linked FFmpeg libraries, Mesa, SDL3, Vulkan-Headers, Vulkan-Loader,"
    echo "libyuv, and MoltenVK headers) are distributed as the immutable archive listed"
    echo "above (Deps-URL / Deps-SHA256) on the same repository."
  else
    echo ""
    echo "Each inner archive below is the complete unmodified source tree (stored as"
    echo "an uncompressed .tar for solid outer compression) for a component statically"
    echo "linked into the bundled jellyfin-ffmpeg binaries or a macOS native dependency."
    echo "Original upstream archive filenames, sizes, and SHA-256 digests are listed."
  fi
  if [[ "${INCLUDE_PROJECT_SOURCE:-0}" == "1" ]]; then
    echo "The matching danser-go source code and build/packaging scripts are included"
    echo "as danser-go-source.tar (prebuilt Linux/Windows .so/.dll blobs excluded)."
  else
    echo "The danser-go source itself is available from this repository at the"
    echo "matching release tag/commit."
  fi
  echo ""
  echo "--- Archives ---"
  echo "# <name>|<url>|<orig_file>|<orig_size>|<orig_sha256>|<bundled_file>"
} > "$MANIFEST"

count=0
seen_names="|"

if [[ "${INCLUDE_PROJECT_SOURCE:-0}" == "1" ]]; then
  if ! command -v git >/dev/null 2>&1; then
    echo "Error: required tool 'git' not found in PATH (needed for INCLUDE_PROJECT_SOURCE=1)." >&2
    exit 1
  fi
  if [[ -z "$resolved_commit" ]]; then
    echo "Error: SOURCE_COMMIT (or a git checkout) is required when INCLUDE_PROJECT_SOURCE=1." >&2
    exit 1
  fi
  if [[ ! "$resolved_commit" =~ ^[0-9a-fA-F]{40}$ ]]; then
    echo "Error: resolved commit must be a 40-character hex SHA (got '$resolved_commit')." >&2
    exit 1
  fi
  short_sha="${resolved_commit:0:12}"
  proj_dest="$BUNDLE_DIR/danser-go-source.tar"
  echo "Archiving danser-go source at $resolved_commit ..."
  git -C "$REPO_ROOT" -c core.autocrlf=false archive --format=tar --prefix="danser-go-${short_sha}/" -- "$resolved_commit" ':(exclude)*.so' ':(exclude)*.dll' > "$proj_dest"
  proj_size="$(file_size "$proj_dest")"
  if [[ "$proj_size" == "0" ]] || ! verify_archive_readable "$proj_dest"; then
    echo "Error: generated danser-go-source.tar is empty or unreadable." >&2
    exit 1
  fi
  proj_sha="$(sha256_file "$proj_dest")"
  echo "danser-go|${resolved_repo:-local}@${resolved_commit}|danser-go-source.tar|$proj_size|$proj_sha|danser-go-source.tar" >> "$MANIFEST"
  echo "  -> danser-go-source.tar ($proj_size bytes, sha256=$proj_sha)"
  seen_names+="danser-go-source|"
  count=$((count + 1))
fi

if [[ "$include_deps" == "1" ]]; then

while IFS='|' read -r name url expected_sha || [[ -n "$name" ]]; do
  name="${name%%$'\r'}"
  url="${url%%$'\r'}"
  expected_sha="${expected_sha%%$'\r'}"
  [[ -z "$name" || "$name" == \#* ]] && continue
  if [[ -z "$url" ]]; then
    echo "Error: missing URL for source archive '$name' in $LIST_FILE" >&2
    exit 1
  fi
  if [[ ! "$name" =~ ^[A-Za-z0-9_][A-Za-z0-9._+-]*$ || "$name" == "." || "$name" == ".." ]]; then
    echo "Error: invalid source archive name '$name' in $LIST_FILE" >&2
    exit 1
  fi
  if [[ "$seen_names" == *"|$name|"* ]]; then
    echo "Error: duplicate source archive name '$name' in $LIST_FILE" >&2
    exit 1
  fi
  seen_names+="$name|"

  if [[ "$url" == svn:* ]]; then
    if [[ -n "$expected_sha" && "$expected_sha" != "-" ]]; then
      echo "Error: svn source '$name' must use '-' in the sha256 column (revision is pinned in URL)." >&2
      exit 1
    fi
    if ! command -v svn >/dev/null 2>&1; then
      echo "Error: required tool 'svn' not found in PATH (needed for source archive $name)." >&2
      exit 1
    fi
    svn_target="${url#svn:}"
    svn_url="${svn_target%@*}"
    svn_rev="${svn_target##*@}"
    if [[ -z "$svn_url" || -z "$svn_rev" || "$svn_url" == "$svn_target" ]]; then
      echo "Error: invalid svn source specification '$url' for $name (expected svn:<url>@<rev>)" >&2
      exit 1
    fi
    if [[ "$svn_url" != https://* ]]; then
      echo "Error: svn source URL for $name must use https:// (got '$svn_url')" >&2
      exit 1
    fi
    if [[ ! "$svn_rev" =~ ^[0-9]+$ ]]; then
      echo "Error: svn revision for $name must be numeric (got '$svn_rev')" >&2
      exit 1
    fi

    echo "Exporting source tree $name from $svn_url@$svn_rev ..."
    svn_ok=0
    for attempt in 1 2 3; do
      rm -rf "$WORK_DIR/$name"
      # Pin the peg revision in the URL as well as the operative revision with
      # -r so later upstream moves/deletions of the path cannot break exports
      # of historical revisions.
      if svn export --quiet --non-interactive -r "$svn_rev" -- "${svn_url}@${svn_rev}" "$WORK_DIR/$name"; then
        svn_ok=1
        break
      fi
      if (( attempt < 3 )); then
        echo "  retrying svn export ($attempt/3) for $name in 3s..." >&2
        sleep 3
      fi
    done
    if [[ "$svn_ok" != "1" ]]; then
      echo "Error: failed to export $svn_url at revision $svn_rev for $name" >&2
      exit 1
    fi

    dest="$BUNDLE_DIR/$name.tar"
    COPYFILE_DISABLE=1 tar -cf "$dest" -C "$WORK_DIR" "$name"
    rm -rf "$WORK_DIR/$name"
  elif [[ "$url" == git:* ]]; then
    if [[ -n "$expected_sha" && "$expected_sha" != "-" ]]; then
      echo "Error: git source '$name' must use '-' in the sha256 column (commit is pinned in URL)." >&2
      exit 1
    fi
    if ! command -v git >/dev/null 2>&1; then
      echo "Error: required tool 'git' not found in PATH (needed for source archive $name)." >&2
      exit 1
    fi
    git_target="${url#git:}"
    git_url="${git_target%@*}"
    git_rev="${git_target##*@}"
    if [[ -z "$git_url" || -z "$git_rev" || "$git_url" == "$git_target" ]]; then
      echo "Error: invalid git source specification '$url' for $name (expected git:<url>@<commit>)" >&2
      exit 1
    fi
    if [[ "$git_url" != https://* ]]; then
      echo "Error: git source URL for $name must use https:// (got '$git_url')" >&2
      exit 1
    fi
    if [[ ! "$git_rev" =~ ^[0-9a-f]{40}$ ]]; then
      echo "Error: git commit for $name must be a 40-character lowercase hex SHA (got '$git_rev')" >&2
      exit 1
    fi

    echo "Archiving git source $name from $git_url@$git_rev ..."
    git_dir="$WORK_DIR/.git-$name"
    git_ok=0
    for attempt in 1 2 3; do
      rm -rf "$git_dir"
      git init -q "$git_dir"
      git -C "$git_dir" remote add origin "$git_url"
      if git -C "$git_dir" fetch --depth 1 -q origin "$git_rev"; then
        fetched="$(git -C "$git_dir" rev-parse FETCH_HEAD)"
        if [[ "$fetched" != "$git_rev" ]]; then
          echo "Error: fetched commit $fetched does not match pinned commit $git_rev for $name" >&2
          exit 1
        fi
        git_ok=1
        break
      fi
      if (( attempt < 3 )); then
        echo "  retrying git fetch ($attempt/3) for $name in 3s..." >&2
        sleep 3
      fi
    done
    if [[ "$git_ok" != "1" ]]; then
      echo "Error: failed to fetch $git_url at commit $git_rev for $name" >&2
      exit 1
    fi

    dest="$BUNDLE_DIR/$name.tar"
    git -C "$git_dir" -c core.autocrlf=false archive --format=tar --prefix="${name}-${git_rev}/" -- "$git_rev" > "$dest"
    rm -rf "$git_dir"
  else
    if [[ "$url" != https://* ]]; then
      if [[ "${ALLOW_FILE_URLS:-0}" == "1" && "$url" == file://* ]]; then
        :
      else
        echo "Error: source archive '$name' URL must use https:// (got '$url')." >&2
        exit 1
      fi
    fi
    expected_sha="$(printf '%s' "$expected_sha" | tr '[:upper:]' '[:lower:]')"
    if [[ ! "$expected_sha" =~ ^[0-9a-f]{64}$ ]]; then
      echo "Error: source archive '$name' must have a 64-character sha256 column in $LIST_FILE (got '$expected_sha')." >&2
      exit 1
    fi
    url_path="${url%%[?#]*}"
    case "$url_path" in
      *.tar.xz|*.txz) ext="tar.xz" ;;
      *.tar.bz2|*.tbz2) ext="tar.bz2" ;;
      *.tar.gz|*.tgz) ext="tar.gz" ;;
      *.zip) ext="zip" ;;
      *.tar) ext="tar" ;;
      *) ext="tar.gz" ;;
    esac

    dest="$WORK_DIR/$name.$ext"
    cache_dest="$WORK_DIR/http-$expected_sha.$ext"
    echo "Downloading source archive $name from $url ..."
    curl_proto_args=()
    if [[ "$url" == https://* ]]; then
      curl_proto_args=(--proto '=https' --proto-redir '=https')
    fi
    if [[ -f "$cache_dest" ]]; then
      cp -f "$cache_dest" "$dest"
    else
      if ! curl -fsSL ${curl_proto_args[@]+"${curl_proto_args[@]}"} --retry 5 --retry-delay 3 --retry-all-errors --max-time 1800 -o "$cache_dest" "$url"; then
        echo "Error: failed to download source archive $name from $url" >&2
        exit 1
      fi
      cp -f "$cache_dest" "$dest"
    fi
  fi

  size="$(file_size "$dest")"
  if [[ "$size" == "0" ]]; then
    echo "Error: downloaded source archive $name is empty ($url)" >&2
    exit 1
  fi

  sha="$(sha256_file "$dest")"
  if [[ "$url" != svn:* && "$url" != git:* && "$sha" != "$expected_sha" ]]; then
    echo "Error: SHA256 mismatch for source archive $name ($url): got $sha, want $expected_sha" >&2
    exit 1
  fi
  if ! verify_archive_readable "$dest"; then
    echo "Error: source archive $name is not a readable non-empty archive ($url)" >&2
    exit 1
  fi

  orig_name="$(basename "$dest")"
  bundled_name="$orig_name"
  if [[ "$dest" != "$BUNDLE_DIR/"* ]]; then
    case "$dest" in
      *.tar.gz)
        if ! command -v gzip >/dev/null 2>&1; then
          echo "Error: required tool 'gzip' not found in PATH (needed to unpack $name)." >&2
          exit 1
        fi
        bundled_name="$name.tar"
        gzip -dc "$dest" > "$BUNDLE_DIR/$bundled_name"
        rm -f "$dest"
        ;;
      *.tar.xz)
        # Keep already-compressed .tar.xz sources verbatim: unpacking large
        # archives such as llvm-project would multiply disk usage and runtime.
        bundled_name="$orig_name"
        mv -f "$dest" "$BUNDLE_DIR/$bundled_name"
        ;;
      *.tar.bz2)
        if ! command -v bzip2 >/dev/null 2>&1; then
          echo "Error: required tool 'bzip2' not found in PATH (needed to unpack $name)." >&2
          exit 1
        fi
        bundled_name="$name.tar"
        bzip2 -dc "$dest" > "$BUNDLE_DIR/$bundled_name"
        rm -f "$dest"
        ;;
      *)
        mv -f "$dest" "$BUNDLE_DIR/$bundled_name"
        ;;
    esac
    if [[ "$(file_size "$BUNDLE_DIR/$bundled_name")" == "0" ]]; then
      echo "Error: unpacked inner archive '$bundled_name' is empty ($url)" >&2
      exit 1
    fi
  fi

  echo "$name|$url|$orig_name|$size|$sha|$bundled_name" >> "$MANIFEST"
  echo "  -> $bundled_name (orig $orig_name, $size bytes, sha256=$sha)"
  count=$((count + 1))
done < "$LIST_FILE"
fi

if [[ "$count" == "0" ]]; then
  echo "Error: no source archives listed in $LIST_FILE" >&2
  exit 1
fi

echo ""
echo "Packaging $count source archives into $OUTPUT ..."
out_dir="$(dirname "$OUTPUT")"
mkdir -p "$out_dir"
tmp_output="$(mktemp "$out_dir/.danser-sources.XXXXXX")"

bundle_entries=("SOURCES.txt")
if [[ -f "$BUNDLE_DIR/danser-go-source.tar" ]]; then
  bundle_entries+=("danser-go-source.tar")
fi
while IFS= read -r entry; do
  [[ -z "$entry" || "$entry" == "SOURCES.txt" || "$entry" == "danser-go-source.tar" ]] && continue
  bundle_entries+=("$entry")
done < <(LC_ALL=C ls -1 "$BUNDLE_DIR")

if [[ "$OUTPUT" == *.tar.xz ]]; then
  COPYFILE_DISABLE=1 tar -cf - -C "$BUNDLE_DIR" "${bundle_entries[@]}" | xz -T0 -9 --memlimit-compress=4GiB > "$tmp_output"
  if ! tar -tJf "$tmp_output" >/dev/null 2>&1; then
    echo "Error: produced source archive '$tmp_output' is not a valid xz tar." >&2
    rm -f "$tmp_output"
    tmp_output=""
    exit 1
  fi
else
  COPYFILE_DISABLE=1 tar -czf "$tmp_output" -C "$BUNDLE_DIR" "${bundle_entries[@]}"
  if ! tar -tzf "$tmp_output" >/dev/null 2>&1; then
    echo "Error: produced source archive '$tmp_output' is not a valid gzip tar." >&2
    rm -f "$tmp_output"
    tmp_output=""
    exit 1
  fi
fi
mv -f "$tmp_output" "$OUTPUT"
tmp_output=""

echo "Wrote $OUTPUT ($(file_size "$OUTPUT") bytes, sha256=$(sha256_file "$OUTPUT"))"
