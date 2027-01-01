#!/bin/bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 ]]; then
  echo "Usage: $0 <version> [snapshot]" >&2
  exit 1
fi

export GOOS=windows
export GOARCH=amd64
export CGO_ENABLED=1
export CC=x86_64-w64-mingw32-gcc
export CXX=x86_64-w64-mingw32-g++
export CGO_LDFLAGS="-static-libstdc++ -static-libgcc -Wl,-Bstatic -lstdc++ -lpthread -Wl,-Bdynamic"
export WINDRESFLAGS="-F pe-x86-64"
export BUILD_DIR=./dist/build-win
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

# Windows PE FILEVERSION accepts 16-bit integers (0..65535), while
# app/utils/update.go enforces tighter bounds (parts <= 4095, snapshot <= 32766)
# for uint64 TransformVersion packing. Enforce the tighter bounds here so
# packaged builds always parse cleanly in the updater.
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

verMajor=$((10#${verParts[0]:-0}))
verMinor=$((10#${verParts[1]:-0}))
verPatch=$((10#${verParts[2]:-0}))
verBuild=$((10#${verParts[3]:-0}))

buildMode=${DANSER_BUILD_MODE:-"0"}
if [[ $buildMode != "0" && $buildMode != "1" && $buildMode != "2" ]]; then
  echo "Error: invalid DANSER_BUILD_MODE '$buildMode' (expected 0, 1, or 2)" >&2
  exit 1
fi

if [[ $# -gt 1 ]]; then
  validate_version_part "snapshot number" "$2" 32766
  exec+='-s'$2
  build+='-snapshot'$2
  verBuild=$((10#$2))
fi

ver="${verMajor},${verMinor},${verPatch},${verBuild}"

if [[ $buildMode == "0" || $buildMode == "1" ]]
then

preRC='#include "winuser.h"
          1 VERSIONINFO
          FILEVERSION '$ver'
          FILEFLAGSMASK 0x3fL
          FILEOS 0x40004L
          FILETYPE 0x1L
          FILESUBTYPE 0x0L
          BEGIN
            BLOCK "StringFileInfo"
            BEGIN
              BLOCK "040904b0"
              BEGIN
                VALUE "CompanyName", "Wieku"
                VALUE "FileDescription", "danser'

postRC='"
      VALUE "LegalCopyright", "Wieku 2018-2026"
      VALUE "ProductName", "danser"
      VALUE "ProductVersion", "'$build'"
    END
    END
    BLOCK "VarFileInfo"
    BEGIN
      VALUE "Translation", 0x409, 1200
    END
END
2 ICON assets/textures/favicon.ico
'

rm -rf "$BUILD_DIR"
mkdir -p "$BUILD_DIR"

run_windres() {
  windres -l 0 $WINDRESFLAGS -o "$BUILD_DIR/danser.syso"
}

resCore=$preRC'-core.dll'$postRC
resDanser=$preRC''$postRC
resLauncher=$preRC' launcher'$postRC

run_windres <<< "$resCore"

go run tools/assets/assets.go ./ "$BUILD_DIR/"

cleanup_syso() {
  rm -f danser.syso
}
trap cleanup_syso EXIT
trap 'cleanup_syso; exit 130' INT
trap 'cleanup_syso; exit 143' TERM
cp "$BUILD_DIR/danser.syso" danser.syso

go build -trimpath -ldflags "-s -w -X 'github.com/wieku/danser-go/build.VERSION=$build' -X 'github.com/wieku/danser-go/build.Stream=Release'" -buildmode=c-shared -o "$BUILD_DIR/danser-core.dll" -v -x -tags "exclude_cimgui_glfw exclude_cimgui_sdli"

rm -f danser.syso
trap - EXIT INT TERM

run_windres <<< "$resDanser"

cp {bass.dll,bass_fx.dll,bassmix.dll,libyuv.dll,SDL3.dll} "$BUILD_DIR/"

$CC --verbose -O3 -o "$BUILD_DIR/danser-cli.exe" -I. cmain/main_danser.c -I"$BUILD_DIR/" -L"$BUILD_DIR/" -ldanser-core "$BUILD_DIR/danser.syso" -municode

run_windres <<< "$resLauncher"

$CC --verbose -O3 -D LAUNCHER -o "$BUILD_DIR/danser.exe" -I. cmain/main_danser.c -I"$BUILD_DIR/" -L"$BUILD_DIR/" -ldanser-core "$BUILD_DIR/danser.syso" -municode

rm -f "$BUILD_DIR/danser.syso" "$BUILD_DIR/danser-core.h"

FFMPEG_ARCHIVE_REQUIRE_CHECKSUM=1 go run tools/ffmpeg/ffmpeg.go "$BUILD_DIR/"

fi

if [[ $buildMode == "0" || $buildMode == "2" ]]
then

mkdir -p "$TARGET_DIR"

go run tools/pack2/pack.go "$TARGET_DIR/danser-$exec-win.zip" "$BUILD_DIR/"

rm -rf "$BUILD_DIR"

fi
