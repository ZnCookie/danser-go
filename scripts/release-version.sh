#!/bin/bash
# Shared release version validation for dist-win.sh, dist-linux.sh, and
# dist-macos.sh.
#
# Bounds match build.MaxVersionPart (4095) and build.MaxSnapshot (32766) in
# build/version.go (enforced by app/utils/update.go and cross-checked by
# scripts/releasebounds).

RELEASE_MAX_VERSION_PART=4095
RELEASE_MAX_SNAPSHOT=32766

validate_version_part() {
  local name=$1
  local val=$2
  local max=$3
  if [[ ! $val =~ ^[0-9]+$ ]]; then
    echo "Error: invalid $name '$val' (must be an integer in 0..$max)" >&2
    exit 1
  fi
  local normalized=${val#"${val%%[!0]*}"}
  normalized=${normalized:-0}
  if (( ${#normalized} > 5 || 10#$normalized > max )); then
    echo "Error: invalid $name '$val' (must be an integer in 0..$max)" >&2
    exit 1
  fi
}

# parse_release_version <version> [snapshot]
# Validates inputs and populates exec, build, verParts, verMajor, verMinor,
# verPatch, verBuild, and ver (comma-separated 4-part Windows PE FILEVERSION).
parse_release_version() {
  if [[ $# -lt 1 || $# -gt 2 ]]; then
    echo "Usage: $0 <version> [snapshot]" >&2
    exit 1
  fi

  exec=$1
  build=$1

  if [[ ! $1 =~ ^[0-9]+(\.[0-9]+){0,3}$ ]]; then
    echo "Error: version '$1' must have 1 to 4 dot-separated numeric parts" >&2
    exit 1
  fi

  IFS='.' read -ra verParts <<< "$1"
  if [[ ${#verParts[@]} -lt 1 || ${#verParts[@]} -gt 4 ]]; then
    echo "Error: version '$1' must have 1 to 4 dot-separated numeric parts" >&2
    exit 1
  fi

  if [[ $# -gt 1 && ${#verParts[@]} -ge 4 ]]; then
    echo "Error: cannot combine a 4-part version '$1' with snapshot '$2'" >&2
    exit 1
  fi

  local part
  for part in "${verParts[@]}"; do
    validate_version_part "version segment" "$part" "$RELEASE_MAX_VERSION_PART"
  done

  verMajor=$((10#${verParts[0]:-0}))
  verMinor=$((10#${verParts[1]:-0}))
  verPatch=$((10#${verParts[2]:-0}))
  verBuild=$((10#${verParts[3]:-0}))

  if [[ $# -gt 1 ]]; then
    validate_version_part "snapshot number" "$2" "$RELEASE_MAX_SNAPSHOT"
    exec+='-s'$2
    build+='-snapshot'$2
    verBuild=$((10#$2))
  fi

  ver="${verMajor},${verMinor},${verPatch},${verBuild}"
}
