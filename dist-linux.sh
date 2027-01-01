#!/bin/bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 ]]; then
  echo "Usage: $0 <version> [snapshot]" >&2
  exit 1
fi

export GOOS=linux
export GOARCH=amd64
export CGO_ENABLED=1
export CC=gcc
export CXX=g++
export BUILD_DIR=./dist/build-linux
export TARGET_DIR=./dist/artifacts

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

# Match app/utils/update.go and dist-win.sh bounds (parts <= 4095, snapshot <= 32766)
# so packaged builds always parse cleanly in the updater.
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

for part in "${verParts[@]}"; do
  validate_version_part "version segment" "$part" 4095
done

if [[ $# -gt 1 ]]; then
  validate_version_part "snapshot number" "$2" 32766
  exec+='-s'$2
  build+='-snapshot'$2
fi

rm -rf "$BUILD_DIR"
mkdir -p "$BUILD_DIR"

go run tools/assets/assets.go ./ "$BUILD_DIR/"

go build -trimpath -ldflags "-s -w -X 'github.com/wieku/danser-go/build.VERSION=$build' -X 'github.com/wieku/danser-go/build.Stream=Release'" -buildmode=c-shared -o "$BUILD_DIR/danser-core.so" -v -x -tags "exclude_cimgui_glfw exclude_cimgui_sdli"

mv "$BUILD_DIR/danser-core.so" "$BUILD_DIR/libdanser-core.so"
cp {libbass.so,libbass_fx.so,libbassmix.so,libyuv.so,libSDL3.so} "$BUILD_DIR/"

gcc -no-pie --verbose -O3 -o "$BUILD_DIR/danser-cli" -I. cmain/main_danser.c -I"$BUILD_DIR/" -Wl,-rpath,'$ORIGIN' -L"$BUILD_DIR/" -ldanser-core

gcc -no-pie --verbose -O3 -D LAUNCHER -o "$BUILD_DIR/danser" -I. cmain/main_danser.c -I"$BUILD_DIR/" -Wl,-rpath,'$ORIGIN' -L"$BUILD_DIR/" -ldanser-core

rm -f "$BUILD_DIR/danser-core.h"

FFMPEG_ARCHIVE_REQUIRE_CHECKSUM=1 go run tools/ffmpeg/ffmpeg.go "$BUILD_DIR/"

mkdir -p "$TARGET_DIR"

go run tools/pack2/pack.go "$TARGET_DIR/danser-$exec-linux.zip" "$BUILD_DIR/"

rm -rf "$BUILD_DIR"
