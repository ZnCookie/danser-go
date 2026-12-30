#!/bin/bash
set -euo pipefail

for tool in go clang otool install_name_tool codesign file lipo python3; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Error: required tool '$tool' not found in PATH." >&2
    exit 1
  fi
done

if [[ $# -lt 1 || $# -gt 2 ]]; then
  echo "Usage: $0 <version> [snapshot]" >&2
  exit 1
fi

if [[ "$(uname -s)" != "Darwin" || "$(uname -m)" != "arm64" ]]; then
  echo "Error: this script must run on Apple Silicon macOS (Darwin arm64); got $(uname -s) $(uname -m)." >&2
  exit 1
fi

export GOOS=darwin
export GOARCH=arm64
export CGO_ENABLED=1
export MACOSX_DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-26.0}"
export CC=clang
export CXX=clang++
export BUILD_DIR=./dist/build-macos
export TARGET_DIR=./dist/artifacts
export DEPS_DIR="${DEPS_DIR:-./native/darwin-arm64}"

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

if [[ ! -d "$DEPS_DIR" ]]; then
  echo "Error: native dependencies directory '$DEPS_DIR' not found; run scripts/build-deps-macos-arm64.sh first" >&2
  exit 1
fi

required_deps=(
  libbass.dylib
  libbass_fx.dylib
  libbassmix.dylib
  libyuv.dylib
  libSDL3.dylib
  libEGL.dylib
  libvulkan.1.dylib
  libvulkan_kosmickrisp.dylib
  kosmickrisp_mesa_icd.json
  ffmpeg/bin/ffmpeg
  ffmpeg/bin/ffprobe
  ffmpeg/LICENSES/MANIFEST.txt
)
for dep in "${required_deps[@]}"; do
  if [[ ! -f "$DEPS_DIR/$dep" || ( "$dep" == *.dylib && -L "$DEPS_DIR/$dep" ) ]]; then
    echo "Error: missing or symlinked native dependency '$DEPS_DIR/$dep'; rebuild with scripts/build-deps-macos-arm64.sh" >&2
    exit 1
  fi
  case "$dep" in
    ffmpeg/bin/*)
      if [[ ! -x "$DEPS_DIR/$dep" ]]; then
        echo "Error: native dependency '$DEPS_DIR/$dep' is not executable; rebuild with scripts/build-deps-macos-arm64.sh" >&2
        exit 1
      fi
      ;;
  esac
done

has_mesa_zink_driver=false
if [[ -f "$DEPS_DIR/dri/zink_dri.so" ]]; then
  has_mesa_zink_driver=true
fi
if compgen -G "$DEPS_DIR/libgallium-*.dylib" >/dev/null; then
  has_mesa_zink_driver=true
fi
if [[ "$has_mesa_zink_driver" != true ]]; then
  echo "Error: missing Mesa Zink driver: expected '$DEPS_DIR/dri/zink_dri.so' or '$DEPS_DIR/libgallium-*.dylib'; rebuild with scripts/build-deps-macos-arm64.sh" >&2
  exit 1
fi

REPO_ROOT_ABS="$(cd "$PWD" && pwd -P)"
if [[ "$REPO_ROOT_ABS" =~ [[:space:]] ]]; then
  echo "Error: repository path '$REPO_ROOT_ABS' contains whitespace, which breaks unquoted cgo \${SRCDIR} linker flags." >&2
  exit 1
fi
DEPS_DIR_ABS="$(cd "$DEPS_DIR" && pwd -P)"
if [[ "$DEPS_DIR_ABS" =~ [[:space:]] ]]; then
  echo "Error: DEPS_DIR path '$DEPS_DIR_ABS' contains whitespace, which breaks linker flags." >&2
  exit 1
fi
default_deps_abs="$REPO_ROOT_ABS/native/darwin-arm64"
if [[ "$DEPS_DIR_ABS" != "$default_deps_abs" && -d "$default_deps_abs" ]]; then
  echo "Error: DEPS_DIR ($DEPS_DIR_ABS) differs from '$default_deps_abs' while the latter exists; cgo -L/-rpath flags may link the wrong libraries. Remove '$default_deps_abs' or use DEPS_DIR=./native/darwin-arm64." >&2
  exit 1
fi
source_archive_name=""
source_archive_sha256=""
source_archive_ref="${SOURCE_ARCHIVE_REF:-}"
if [[ -n "${SOURCE_ARCHIVE:-}" ]]; then
  if [[ ! -s "$SOURCE_ARCHIVE" ]]; then
    echo "Error: SOURCE_ARCHIVE '$SOURCE_ARCHIVE' does not exist or is empty." >&2
    exit 1
  fi
  if ! tar -tf "$SOURCE_ARCHIVE" >/dev/null 2>&1; then
    echo "Error: SOURCE_ARCHIVE '$SOURCE_ARCHIVE' is not a valid tar archive." >&2
    exit 1
  fi
  source_archive_name="$(basename "$SOURCE_ARCHIVE")"
  source_archive_sha256="$(python3 - "$SOURCE_ARCHIVE" <<'PY'
import hashlib
import sys

digest = hashlib.sha256()
with open(sys.argv[1], "rb") as f:
    for chunk in iter(lambda: f.read(1024 * 1024), b""):
        digest.update(chunk)
print(digest.hexdigest())
PY
)"
elif [[ -z "$source_archive_ref" ]]; then
  echo "Warning: SOURCE_ARCHIVE is not set; do not redistribute this zip without the matching Corresponding Source archive (GPLv3 section 6(d))." >&2
fi
export CGO_LDFLAGS="${CGO_LDFLAGS:+$CGO_LDFLAGS }-L$DEPS_DIR_ABS"

trap 'if [[ -n "${BUILD_DIR:-}" ]]; then rm -rf "$BUILD_DIR"; fi' EXIT
trap 'exit 1' INT TERM

rm -rf "$BUILD_DIR"
mkdir -p "$BUILD_DIR" "$BUILD_DIR/ffmpeg/bin"

echo "=== Building assets.dpak ==="
go run tools/assets/assets.go ./ "$BUILD_DIR/"

echo "=== Building danser-core dylib ==="
go build -trimpath \
  -ldflags "-s -w -X 'github.com/wieku/danser-go/build.VERSION=$build' -X 'github.com/wieku/danser-go/build.Stream=Release' -extldflags '-Wl,-rpath,@loader_path -Wl,-rpath,@executable_path -Wl,-headerpad_max_install_names'" \
  -buildmode=c-shared \
  -o "$BUILD_DIR/danser-core.dylib" \
  -v -x \
  -tags "exclude_cimgui_glfw exclude_cimgui_sdli"

mv "$BUILD_DIR/danser-core.dylib" "$BUILD_DIR/libdanser-core.dylib"
install_name_tool -id @rpath/libdanser-core.dylib "$BUILD_DIR/libdanser-core.dylib"

echo "=== Removing non-relocatable rpaths from core dylib ==="
core_dylib="$BUILD_DIR/libdanser-core.dylib"
read_non_at_rpaths() {
  local otool_out rpath
  otool_out="$(otool -arch arm64 -l "$core_dylib")" || return 1
  non_at_rpaths=()
  while IFS= read -r rpath; do
    if [[ -n "$rpath" ]]; then
      non_at_rpaths+=("$rpath")
    fi
  done <<< "$(printf '%s\n' "$otool_out" | awk '
    /cmd LC_RPATH/ { in_rpath = 6; next }
    in_rpath > 0 {
      if (/path /) {
        sub(/^[[:space:]]*path /, "")
        sub(/ \(offset.*/, "")
        if ($0 !~ /^@/) print
        in_rpath = 0
      } else {
        in_rpath--
      }
    }
  ')"
}
while true; do
  read_non_at_rpaths || { echo "Error: failed to read LC_RPATH entries from '$core_dylib'" >&2; exit 1; }
  ((${#non_at_rpaths[@]} > 0)) || break
  count_before=${#non_at_rpaths[@]}
  rpath="${non_at_rpaths[0]}"
  echo "Removing rpath: $rpath"
  install_name_tool -delete_rpath "$rpath" "$core_dylib"
  read_non_at_rpaths || { echo "Error: failed to read LC_RPATH entries from '$core_dylib'" >&2; exit 1; }
  if (( ${#non_at_rpaths[@]} >= count_before )); then
    echo "Error: failed to delete LC_RPATH '$rpath' from '$core_dylib'" >&2
    exit 1
  fi
done

echo "=== Building C launchers ==="
clang -O3 -mmacosx-version-min="$MACOSX_DEPLOYMENT_TARGET" -o "$BUILD_DIR/danser-cli" -I. cmain/main_danser.c -I"$BUILD_DIR/" -Wl,-rpath,@loader_path -L"$BUILD_DIR/" -ldanser-core
clang -O3 -mmacosx-version-min="$MACOSX_DEPLOYMENT_TARGET" -D LAUNCHER -o "$BUILD_DIR/danser" -I. cmain/main_danser.c -I"$BUILD_DIR/" -Wl,-rpath,@loader_path -L"$BUILD_DIR/" -ldanser-core
rm -f "$BUILD_DIR/danser-core.h"

echo "=== Copying native dependencies ==="
for dep in "${required_deps[@]}"; do
  case "$dep" in
    ffmpeg/*|*.dylib|kosmickrisp_mesa_icd.json) continue ;;
    *) cp -fL "$DEPS_DIR/$dep" "$BUILD_DIR/$dep" ;;
  esac
done
for f in "$DEPS_DIR"/*.dylib; do
  [[ -f "$f" && ! -L "$f" ]] || continue
  cp -f "$f" "$BUILD_DIR/"
done
if [[ -d "$DEPS_DIR/dri" ]] && compgen -G "$DEPS_DIR/dri/*" >/dev/null; then
  mkdir -p "$BUILD_DIR/dri"
  for f in "$DEPS_DIR"/dri/*; do
    [[ -f "$f" && ! -L "$f" ]] || continue
    cp -f "$f" "$BUILD_DIR/dri/"
  done
fi
cp -fL "$DEPS_DIR/kosmickrisp_mesa_icd.json" "$BUILD_DIR/"
cp -fL "$DEPS_DIR/ffmpeg/bin/ffmpeg" "$BUILD_DIR/ffmpeg/bin/ffmpeg"
cp -fL "$DEPS_DIR/ffmpeg/bin/ffprobe" "$BUILD_DIR/ffmpeg/bin/ffprobe"
cp -f LICENSE "$BUILD_DIR/LICENSE"
cp -f CREDITS.md "$BUILD_DIR/CREDITS.md"

echo "=== Copying third-party license texts ==="
mkdir -p "$BUILD_DIR/LICENSES"
python3 - "$BUILD_DIR/LICENSES" <<'LICENSES_PY'
import os
import sys

lic_dir = sys.argv[1]
texts = {
    "Apache-2.0-Vulkan-Loader.txt": 'Apache License\n                           Version 2.0, January 2004\n                        http://www.apache.org/licenses/\n\n   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION\n\n   1. Definitions.\n\n      "License" shall mean the terms and conditions for use, reproduction,\n      and distribution as defined by Sections 1 through 9 of this document.\n\n      "Licensor" shall mean the copyright owner or entity authorized by\n      the copyright owner that is granting the License.\n\n      "Legal Entity" shall mean the union of the acting entity and all\n      other entities that control, are controlled by, or are under common\n      control with that entity. For the purposes of this definition,\n      "control" means (i) the power, direct or indirect, to cause the\n      direction or management of such entity, whether by contract or\n      otherwise, or (ii) ownership of fifty percent (50%) or more of the\n      outstanding shares, or (iii) beneficial ownership of such entity.\n\n      "You" (or "Your") shall mean an individual or Legal Entity\n      exercising permissions granted by this License.\n\n      "Source" form shall mean the preferred form for making modifications,\n      including but not limited to software source code, documentation\n      source, and configuration files.\n\n      "Object" form shall mean any form resulting from mechanical\n      transformation or translation of a Source form, including but\n      not limited to compiled object code, generated documentation,\n      and conversions to other media types.\n\n      "Work" shall mean the work of authorship, whether in Source or\n      Object form, made available under the License, as indicated by a\n      copyright notice that is included in or attached to the work\n      (an example is provided in the Appendix below).\n\n      "Derivative Works" shall mean any work, whether in Source or Object\n      form, that is based on (or derived from) the Work and for which the\n      editorial revisions, annotations, elaborations, or other modifications\n      represent, as a whole, an original work of authorship. For the purposes\n      of this License, Derivative Works shall not include works that remain\n      separable from, or merely link (or bind by name) to the interfaces of,\n      the Work and Derivative Works thereof.\n\n      "Contribution" shall mean any work of authorship, including\n      the original version of the Work and any modifications or additions\n      to that Work or Derivative Works thereof, that is intentionally\n      submitted to Licensor for inclusion in the Work by the copyright owner\n      or by an individual or Legal Entity authorized to submit on behalf of\n      the copyright owner. For the purposes of this definition, "submitted"\n      means any form of electronic, verbal, or written communication sent\n      to the Licensor or its representatives, including but not limited to\n      communication on electronic mailing lists, source code control systems,\n      and issue tracking systems that are managed by, or on behalf of, the\n      Licensor for the purpose of discussing and improving the Work, but\n      excluding communication that is conspicuously marked or otherwise\n      designated in writing by the copyright owner as "Not a Contribution."\n\n      "Contributor" shall mean Licensor and any individual or Legal Entity\n      on behalf of whom a Contribution has been received by Licensor and\n      subsequently incorporated within the Work.\n\n   2. Grant of Copyright License. Subject to the terms and conditions of\n      this License, each Contributor hereby grants to You a perpetual,\n      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n      copyright license to reproduce, prepare Derivative Works of,\n      publicly display, publicly perform, sublicense, and distribute the\n      Work and such Derivative Works in Source or Object form.\n\n   3. Grant of Patent License. Subject to the terms and conditions of\n      this License, each Contributor hereby grants to You a perpetual,\n      worldwide, non-exclusive, no-charge, royalty-free, irrevocable\n      (except as stated in this section) patent license to make, have made,\n      use, offer to sell, sell, import, and otherwise transfer the Work,\n      where such license applies only to those patent claims licensable\n      by such Contributor that are necessarily infringed by their\n      Contribution(s) alone or by combination of their Contribution(s)\n      with the Work to which such Contribution(s) was submitted. If You\n      institute patent litigation against any entity (including a\n      cross-claim or counterclaim in a lawsuit) alleging that the Work\n      or a Contribution incorporated within the Work constitutes direct\n      or contributory patent infringement, then any patent licenses\n      granted to You under this License for that Work shall terminate\n      as of the date such litigation is filed.\n\n   4. Redistribution. You may reproduce and distribute copies of the\n      Work or Derivative Works thereof in any medium, with or without\n      modifications, and in Source or Object form, provided that You\n      meet the following conditions:\n\n      (a) You must give any other recipients of the Work or\n          Derivative Works a copy of this License; and\n\n      (b) You must cause any modified files to carry prominent notices\n          stating that You changed the files; and\n\n      (c) You must retain, in the Source form of any Derivative Works\n          that You distribute, all copyright, patent, trademark, and\n          attribution notices from the Source form of the Work,\n          excluding those notices that do not pertain to any part of\n          the Derivative Works; and\n\n      (d) If the Work includes a "NOTICE" text file as part of its\n          distribution, then any Derivative Works that You distribute must\n          include a readable copy of the attribution notices contained\n          within such NOTICE file, excluding those notices that do not\n          pertain to any part of the Derivative Works, in at least one\n          of the following places: within a NOTICE text file distributed\n          as part of the Derivative Works; within the Source form or\n          documentation, if provided along with the Derivative Works; or,\n          within a display generated by the Derivative Works, if and\n          wherever such third-party notices normally appear. The contents\n          of the NOTICE file are for informational purposes only and\n          do not modify the License. You may add Your own attribution\n          notices within Derivative Works that You distribute, alongside\n          or as an addendum to the NOTICE text from the Work, provided\n          that such additional attribution notices cannot be construed\n          as modifying the License.\n\n      You may add Your own copyright statement to Your modifications and\n      may provide additional or different license terms and conditions\n      for use, reproduction, or distribution of Your modifications, or\n      for any such Derivative Works as a whole, provided Your use,\n      reproduction, and distribution of the Work otherwise complies with\n      the conditions stated in this License.\n\n   5. Submission of Contributions. Unless You explicitly state otherwise,\n      any Contribution intentionally submitted for inclusion in the Work\n      by You to the Licensor shall be under the terms and conditions of\n      this License, without any additional terms or conditions.\n      Notwithstanding the above, nothing herein shall supersede or modify\n      the terms of any separate license agreement you may have executed\n      with Licensor regarding such Contributions.\n\n   6. Trademarks. This License does not grant permission to use the trade\n      names, trademarks, service marks, or product names of the Licensor,\n      except as required for reasonable and customary use in describing the\n      origin of the Work and reproducing the content of the NOTICE file.\n\n   7. Disclaimer of Warranty. Unless required by applicable law or\n      agreed to in writing, Licensor provides the Work (and each\n      Contributor provides its Contributions) on an "AS IS" BASIS,\n      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or\n      implied, including, without limitation, any warranties or conditions\n      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A\n      PARTICULAR PURPOSE. You are solely responsible for determining the\n      appropriateness of using or redistributing the Work and assume any\n      risks associated with Your exercise of permissions under this License.\n\n   8. Limitation of Liability. In no event and under no legal theory,\n      whether in tort (including negligence), contract, or otherwise,\n      unless required by applicable law (such as deliberate and grossly\n      negligent acts) or agreed to in writing, shall any Contributor be\n      liable to You for damages, including any direct, indirect, special,\n      incidental, or consequential damages of any character arising as a\n      result of this License or out of the use or inability to use the\n      Work (including but not limited to damages for loss of goodwill,\n      work stoppage, computer failure or malfunction, or any and all\n      other commercial damages or losses), even if such Contributor\n      has been advised of the possibility of such damages.\n\n   9. Accepting Warranty or Additional Liability. While redistributing\n      the Work or Derivative Works thereof, You may choose to offer,\n      and charge a fee for, acceptance of support, warranty, indemnity,\n      or other liability obligations and/or rights consistent with this\n      License. However, in accepting such obligations, You may act only\n      on Your own behalf and on Your sole responsibility, not on behalf\n      of any other Contributor, and only if You agree to indemnify,\n      defend, and hold each Contributor harmless for any liability\n      incurred by, or claims asserted against, such Contributor by reason\n      of your accepting any such warranty or additional liability.\n\n   END OF TERMS AND CONDITIONS\n\n   APPENDIX: How to apply the Apache License to your work.\n\n      To apply the Apache License to your work, attach the following\n      boilerplate notice, with the fields enclosed by brackets "[]"\n      replaced with your own identifying information. (Don\'t include\n      the brackets!)  The text should be enclosed in the appropriate\n      comment syntax for the file format. We also recommend that a\n      file or class name and description of purpose be included on the\n      same "printed page" as the copyright notice for easier\n      identification within third-party archives.\n\n   Copyright [yyyy] [name of copyright owner]\n\n   Licensed under the Apache License, Version 2.0 (the "License");\n   you may not use this file except in compliance with the License.\n   You may obtain a copy of the License at\n\n       http://www.apache.org/licenses/LICENSE-2.0\n\n   Unless required by applicable law or agreed to in writing, software\n   distributed under the License is distributed on an "AS IS" BASIS,\n   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n   See the License for the specific language governing permissions and\n   limitations under the License.\n',
    "MIT-Mesa-KosmicKrisp.txt": """The MIT License

Copyright (c) Mesa Project and KosmicKrisp contributors.
All Rights Reserved.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice (including the next
paragraph) shall be included in all copies or substantial portions of the
Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.  IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
""",
    "zlib-SDL3.txt": """This software is provided 'as-is', without any express or implied
warranty.  In no event will the authors be held liable for any damages
arising from the use of this software.

Permission is granted to anyone to use this software for any purpose,
including commercial applications, and to alter it and redistribute it
freely, subject to the following restrictions:

1. The origin of this software must not be misrepresented; you must not
   claim that you wrote the original software. If you use this software
   in a product, an acknowledgment in the product documentation would be
   appreciated but is not required.
2. Altered source versions must be plainly marked as such, and must not be
   misrepresented as being the original software.
3. This notice may not be removed or altered from any source distribution.
""",
    "BSD-3-Clause-libyuv.txt": """Copyright (c) 2011 The LibYuv Project Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

  * Redistributions of source code must retain the above copyright
    notice, this list of conditions and the following disclaimer.

  * Redistributions in binary form must reproduce the above copyright
    notice, this list of conditions and the following disclaimer in the
    documentation and/or other materials provided with the distribution.

  * Neither the name of Google nor the names of its contributors may be
    used to endorse or promote products derived from this software without
    specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE
LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
POSSIBILITY OF SUCH DAMAGE.
""",
}
for name, content in texts.items():
    with open(os.path.join(lic_dir, name), "w", encoding="utf-8") as f:
        f.write(content)
LICENSES_PY
if [[ -f "$DEPS_DIR/manifest.txt" ]]; then
  cp -fL "$DEPS_DIR/manifest.txt" "$BUILD_DIR/native-manifest.txt"
else
  : > "$BUILD_DIR/native-manifest.txt"
fi
{
  echo ""
  echo "--- Corresponding Source Archive ---"
  if [[ -n "$source_archive_name" ]]; then
    echo "Source-Archive: $source_archive_name"
    echo "Source-SHA256: $source_archive_sha256"
  elif [[ -n "$source_archive_ref" ]]; then
    echo "Source-Archive: $source_archive_ref (attached as companion release asset)"
  else
    echo "Source-Archive: unspecified (SOURCE_ARCHIVE not set; local build only)"
  fi
} >> "$BUILD_DIR/native-manifest.txt"
if [[ -d "$DEPS_DIR/LICENSES" ]]; then
  for lic in "$DEPS_DIR"/LICENSES/*; do
    [[ -f "$lic" && ! -L "$lic" ]] || continue
    cp -f "$lic" "$BUILD_DIR/LICENSES/"
  done
fi
if [[ -d "$REPO_ROOT_ABS/scripts/macos-homebrew-licenses" ]]; then
  # Pin the license texts of dynamically bundled Homebrew libraries so they
  # cannot vary with the build machine's Homebrew Cellar.
  for lic in "$REPO_ROOT_ABS"/scripts/macos-homebrew-licenses/*; do
    [[ -f "$lic" && ! -L "$lic" ]] || continue
    cp -f "$lic" "$BUILD_DIR/LICENSES/"
  done
fi
if [[ -f "$BUILD_DIR/LICENSES/Mesa-MIT.txt" ]]; then
  rm -f "$BUILD_DIR/LICENSES/MIT-Mesa-KosmicKrisp.txt"
fi
if [[ -f "$BUILD_DIR/LICENSES/SDL3-LICENSE.txt" ]]; then
  rm -f "$BUILD_DIR/LICENSES/zlib-SDL3.txt"
fi
if [[ -f "$BUILD_DIR/LICENSES/Vulkan-Loader-LICENSE.txt" ]]; then
  rm -f "$BUILD_DIR/LICENSES/Apache-2.0-Vulkan-Loader.txt"
fi
if [[ -f "$BUILD_DIR/LICENSES/libyuv-LICENSE.txt" ]]; then
  rm -f "$BUILD_DIR/LICENSES/BSD-3-Clause-libyuv.txt"
fi
if [[ -d "$DEPS_DIR/ffmpeg/LICENSES" ]]; then
  # Verify MANIFEST.txt against the source directory before renaming it to
  # FFmpeg-MANIFEST.txt inside $BUILD_DIR/LICENSES.
  python3 tools/licenses/ffmpeg_licenses.py verify "$DEPS_DIR/ffmpeg/LICENSES" || {
    echo "Error: FFmpeg license manifest verification failed in '$DEPS_DIR/ffmpeg/LICENSES'; rebuild native dependencies with scripts/build-deps-macos-arm64.sh" >&2
    exit 1
  }
  for lic in "$DEPS_DIR"/ffmpeg/LICENSES/*; do
    [[ -f "$lic" && ! -L "$lic" ]] || continue
    if [[ "$(basename "$lic")" == "MANIFEST.txt" ]]; then
      cp -f "$lic" "$BUILD_DIR/LICENSES/FFmpeg-MANIFEST.txt"
    else
      cp -f "$lic" "$BUILD_DIR/LICENSES/"
    fi
  done
fi
python3 tools/licenses/ffmpeg_licenses.py verify --require-homebrew "$BUILD_DIR/LICENSES" || {
  echo "Error: missing, empty, or unpinned third-party/Homebrew license texts in '$BUILD_DIR/LICENSES'; rebuild native dependencies with scripts/build-deps-macos-arm64.sh" >&2
  exit 1
}
python3 tools/licenses/ffmpeg_licenses.py manifest \
  --header "Bundled third-party license texts for macOS arm64 release:" \
  "$BUILD_DIR/LICENSES/MANIFEST.txt" \
  "$BUILD_DIR/LICENSES"

echo "=== Signing binaries (ad-hoc) ==="
while IFS= read -r -d '' macho; do
  if file -b "$macho" | grep -q "Mach-O"; then
    codesign --force --sign - "$macho"
    codesign --verify --strict "$macho"
  fi
done < <(find "$BUILD_DIR" -type f -print0)

echo "=== Auditing packaged Mach-O dependencies ==="
python3 - "$BUILD_DIR" <<'PY'
import glob
import os
import subprocess
import sys

build_dir = os.path.realpath(sys.argv[1])
required_targets = [
    "libdanser-core.dylib",
    "danser",
    "danser-cli",
    "libbass.dylib",
    "libbass_fx.dylib",
    "libbassmix.dylib",
    "libyuv.dylib",
    "libSDL3.dylib",
    "libEGL.dylib",
    "libvulkan.1.dylib",
    "libvulkan_kosmickrisp.dylib",
    "ffmpeg/bin/ffmpeg",
    "ffmpeg/bin/ffprobe",
]
targets = list(required_targets)
for entry in sorted(os.listdir(build_dir)):
    if entry.endswith(".dylib") and entry not in targets:
        targets.append(entry)
dri_dir = os.path.join(build_dir, "dri")
if os.path.isdir(dri_dir):
    for entry in sorted(os.listdir(dri_dir)):
        rel = os.path.join("dri", entry)
        if os.path.isfile(os.path.join(build_dir, rel)) and rel not in targets:
            targets.append(rel)
SYSTEM_PREFIXES = ("/System/Library/", "/usr/lib/")


def run(cmd):
    return subprocess.run(cmd, check=True, text=True, capture_output=True).stdout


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


def parse_deps(path):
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
    return deps


def parse_rpaths(path):
    out = run(["otool", "-arch", "arm64", "-l", path])
    rpaths = []
    lines = out.splitlines()
    for i, line in enumerate(lines):
        if line.strip() == "cmd LC_RPATH":
            for j in range(i + 1, min(i + 6, len(lines))):
                stripped = lines[j].strip()
                if stripped.startswith("path "):
                    rpaths.append(stripped[len("path "):].split(" (offset", 1)[0].strip())
                    break
    return rpaths


def executable_dir(binary_path):
    # Binaries in ffmpeg/bin resolve @executable_path to their own directory;
    # root-level binaries and dylibs (including dri/*) resolve it to build_dir.
    ffmpeg_bin = os.path.join(build_dir, "ffmpeg", "bin")
    if os.path.abspath(os.path.dirname(binary_path)) == ffmpeg_bin:
        return ffmpeg_bin
    return build_dir


def resolve_rpath_dir(rpath, binary_path):
    if rpath == "@loader_path":
        return os.path.dirname(binary_path)
    if rpath.startswith("@loader_path/"):
        return os.path.normpath(os.path.join(os.path.dirname(binary_path), rpath[len("@loader_path/"):]))
    if rpath == "@executable_path":
        return executable_dir(binary_path)
    if rpath.startswith("@executable_path/"):
        return os.path.normpath(os.path.join(executable_dir(binary_path), rpath[len("@executable_path/"):]))
    return None


def dependency_candidates(dep, binary_path, rpaths):
    if dep.startswith("@loader_path/"):
        return [os.path.normpath(os.path.join(os.path.dirname(binary_path), dep[len("@loader_path/"):]))]
    if dep.startswith("@executable_path/"):
        return [os.path.normpath(os.path.join(executable_dir(binary_path), dep[len("@executable_path/"):]))]
    if dep.startswith("@rpath/"):
        suffix = dep[len("@rpath/"):]
        candidates = []
        for rpath in rpaths:
            if not rpath.startswith("@"):
                continue
            rpath_dir = resolve_rpath_dir(rpath, binary_path)
            if rpath_dir is not None:
                candidates.append(os.path.normpath(os.path.join(rpath_dir, suffix)))
        return candidates
    return []


def is_within_build_dir(path):
    try:
        return os.path.commonpath([build_dir, os.path.realpath(path)]) == build_dir
    except ValueError:
        return False


violations = []
for rel in (
    "kosmickrisp_mesa_icd.json",
    "LICENSE",
    "CREDITS.md",
    "LICENSES/FFmpeg-COPYING.GPLv2",
    "LICENSES/FFmpeg-COPYING.GPLv3",
    "LICENSES/FFmpeg-COPYING.LGPLv2.1",
    "LICENSES/FFmpeg-COPYING.LGPLv3",
    "LICENSES/FFmpeg-LICENSE.md",
    "LICENSES/FFmpeg-CREDITS",
    "LICENSES/Vulkan-Headers-LICENSE.md",
    "LICENSES/MoltenVK-LICENSE.txt",
    "LICENSES/MANIFEST.txt",
):
    if not os.path.isfile(os.path.join(build_dir, rel)):
        violations.append(f"{rel}: missing required bundled file")
for label, candidates in (
    ("Vulkan-Loader license", ("LICENSES/Vulkan-Loader-LICENSE.txt", "LICENSES/Apache-2.0-Vulkan-Loader.txt")),
    ("Mesa/KosmicKrisp license", ("LICENSES/Mesa-MIT.txt", "LICENSES/MIT-Mesa-KosmicKrisp.txt")),
    ("SDL3 license", ("LICENSES/SDL3-LICENSE.txt", "LICENSES/zlib-SDL3.txt")),
    ("libyuv license", ("LICENSES/libyuv-LICENSE.txt", "LICENSES/BSD-3-Clause-libyuv.txt")),
):
    if not any(os.path.isfile(os.path.join(build_dir, rel)) for rel in candidates):
        violations.append(f"{label}: missing required bundled file (expected one of {', '.join(candidates)})")
if not (os.path.isfile(os.path.join(build_dir, "dri", "zink_dri.so")) or glob.glob(os.path.join(build_dir, "libgallium-*.dylib"))):
    violations.append("missing Mesa Zink driver (dri/zink_dri.so or libgallium-*.dylib)")

def parse_ver_tuple(text):
    parts = []
    for p in text.strip().split("."):
        if p.isdigit():
            parts.append(int(p))
        else:
            break
    while len(parts) < 3:
        parts.append(0)
    return tuple(parts[:3])

target_minos_raw = os.environ.get("MACOSX_DEPLOYMENT_TARGET", "26.0")
target_minos = parse_ver_tuple(target_minos_raw)

for rel in targets:
    path = os.path.join(build_dir, rel)
    if "moltenvk" in os.path.basename(rel).lower():
        violations.append(f"{rel}: MoltenVK runtime must not be bundled")
    if not os.path.isfile(path):
        violations.append(f"{rel}: missing required binary")
        continue
    if "Mach-O" not in run(["file", "-b", path]):
        violations.append(f"{rel}: not a Mach-O binary")
        continue
    archs = run(["lipo", "-archs", path]).split()
    if archs != ["arm64"]:
        violations.append(f"{rel}: expected sole arm64 slice, got {' '.join(archs) or 'unknown'}")
        continue

    load_cmds = run(["otool", "-arch", "arm64", "-l", path]).splitlines()
    for i, line in enumerate(load_cmds):
        if line.strip() == "cmd LC_BUILD_VERSION":
            for j in range(i + 1, min(i + 8, len(load_cmds))):
                s = load_cmds[j].strip()
                if s.startswith("minos "):
                    minos_str = s.split()[1]
                    if parse_ver_tuple(minos_str) > target_minos:
                        violations.append(f"{rel}: LC_BUILD_VERSION minos {minos_str} exceeds MACOSX_DEPLOYMENT_TARGET {target_minos_raw}")
                    break

    deps = parse_deps(path)
    rpaths = parse_rpaths(path)
    for dep in deps:
        if "moltenvk" in dep.lower():
            violations.append(f"{rel}: forbidden MoltenVK dependency {dep}")
        if dep.startswith(SYSTEM_PREFIXES):
            continue
        if not dep.startswith("@"):
            violations.append(f"{rel}: non-system dependency {dep}")
            continue
        candidates = dependency_candidates(dep, path, rpaths)
        if not candidates:
            violations.append(f"{rel}: unsupported dependency {dep}")
        elif not any(os.path.isfile(c) and is_within_build_dir(c) for c in candidates):
            violations.append(f"{rel}: unresolved dependency {dep} (tried {', '.join(candidates)})")
    for rpath in rpaths:
        if not rpath.startswith("@"):
            violations.append(f"{rel}: non-relocatable LC_RPATH {rpath}")

if violations:
    print("ERROR: packaged Mach-O audit found violations:", file=sys.stderr)
    for violation in violations:
        print("  " + violation, file=sys.stderr)
    sys.exit(1)

print(f"Packaged Mach-O audit passed for {len(targets)} binaries.")
PY

mkdir -p "$TARGET_DIR"
go run tools/pack2/pack.go "$TARGET_DIR/danser-$exec-macos-arm64.zip" "$BUILD_DIR/"

rm -rf "$BUILD_DIR"
