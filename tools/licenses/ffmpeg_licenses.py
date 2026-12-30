#!/usr/bin/env python3
"""Collect license notices and the Corresponding Source manifest for the
static jellyfin-ffmpeg binaries bundled in macOS release archives.

Subcommands:
  collect <license-dir> <jellyfin-source-dir> [--cache-dir DIR]
      Copies FFmpeg's own license files from a checked-out jellyfin-ffmpeg
      source tree and writes pinned third-party license texts into
      <license-dir>.
  manifest <output-file> <license-dir>
      Writes a human-readable manifest of bundled license files.
  verify <license-dir>
      Verifies every required license file exists and is non-empty.

The script only depends on the Python standard library so it can run both on
macOS CI (build-deps) and on Linux release packaging/verification.
"""

import argparse
import hashlib
import os
import sys
import time
import urllib.request

# Pinned third-party license URLs for components statically linked into the
# bundled jellyfin-ffmpeg binaries (the exact refs are those used by
# jellyfin-ffmpeg v8.1.4-1's macarm64 build scripts). Keys are output file
# names inside the license directory.
THIRD_PARTY_LICENSES = [
    ("zlib-LICENSE.txt", "https://raw.githubusercontent.com/madler/zlib/3a4e51569cbdf19726935cd308e69d395d051935/LICENSE"),
    ("brotli-LICENSE.txt", "https://raw.githubusercontent.com/google/brotli/v1.2.0/LICENSE"),
    ("libpng-LICENSE.txt", "https://raw.githubusercontent.com/glennrp/libpng/v1.6.58/LICENSE"),
    ("gettext-COPYING.txt", "https://raw.githubusercontent.com/autotools-mirror/gettext/v1.0/COPYING"),
    ("freetype-LICENSE.TXT", "https://raw.githubusercontent.com/freetype/freetype/696b5265ec9a5c8015d5def6ad46b6472446b76a/LICENSE.TXT"),
    ("fribidi-COPYING.txt", "https://raw.githubusercontent.com/fribidi/fribidi/15393e4937aa95bcf865d92143735746aeb654fa/COPYING"),
    ("gmp-COPYINGv2.txt", "https://raw.githubusercontent.com/BtbN/gmplib/f9095918ead819c0a2340232891b5acac24b8085/COPYINGv2"),
    ("gmp-COPYINGv3.txt", "https://raw.githubusercontent.com/BtbN/gmplib/f9095918ead819c0a2340232891b5acac24b8085/COPYINGv3"),
    ("gmp-COPYING.LESSERv3.txt", "https://raw.githubusercontent.com/BtbN/gmplib/f9095918ead819c0a2340232891b5acac24b8085/COPYING.LESSERv3"),
    ("ogg-COPYING.txt", "https://raw.githubusercontent.com/xiph/ogg/06a5e0262cdc28aa4ae6797627a783b5010440f0/COPYING"),
    ("openssl-LICENSE.txt", "https://raw.githubusercontent.com/openssl/openssl/openssl-3.6.5/LICENSE.txt"),
    ("xz-COPYING.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING"),
    ("xz-COPYING.GPLv2.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.GPLv2"),
    ("xz-COPYING.GPLv3.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.GPLv3"),
    ("xz-COPYING.LGPLv2.1.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.LGPLv2.1"),
    ("fontconfig-COPYING.txt", "https://gitlab.freedesktop.org/fontconfig/fontconfig/-/raw/6d0a98982ec351c165c9224c8b7dbdfca3010e47/COPYING"),
    ("harfbuzz-COPYING.txt", "https://raw.githubusercontent.com/harfbuzz/harfbuzz/ed51d202cfd0c29372d3ee056eb0dc715688a410/COPYING"),
    ("Ne10-LICENSE.txt", "https://raw.githubusercontent.com/gnattu/Ne10/502bbc4ab65fe83114d618363510fd4ffb7a8c46/LICENSE"),
    ("libudfread-COPYING.txt", "https://code.videolan.org/videolan/libudfread/-/raw/8394f9d70c83138e87a688b65af07f4caa6119ec/COPYING"),
    ("libunibreak-LICENCE.txt", "https://raw.githubusercontent.com/adah1972/libunibreak/ff24f284a567a006c183b3507b6c650d6ec68b94/LICENCE"),
    ("vorbis-COPYING.txt", "https://raw.githubusercontent.com/xiph/vorbis/1b75110b5a2754ba1931d82dd83cb822b266a21d/COPYING"),
    ("chromaprint-LICENSE.md", "https://raw.githubusercontent.com/acoustid/chromaprint/3b38c100022bdfb49be7797c4828a476f1621d55/LICENSE.md"),
    ("dav1d-COPYING.txt", "https://code.videolan.org/videolan/dav1d/-/raw/fea5342874fecce9020b0580073962b1e4999b15/COPYING"),
    ("libass-COPYING.txt", "https://raw.githubusercontent.com/libass/libass/4a05d8127f525943ebf45fdc6497c9e665947f0d/COPYING"),
    ("libbluray-COPYING.txt", "https://code.videolan.org/videolan/libbluray/-/raw/c0aaaab2150192aa329dd11c5531db545e5d902b/COPYING"),
    ("lame-COPYING.txt", "https://svn.code.sf.net/p/lame/svn/!svn/bc/6531/trunk/lame/COPYING"),
    ("opus-COPYING.txt", "https://raw.githubusercontent.com/xiph/opus/02ba31e11009478dfde4a0604f2e56a8cefd7548/COPYING"),
    ("theora-COPYING.txt", "https://raw.githubusercontent.com/xiph/theora/28fd5ec77f0ad0e07a371cef1047828116f6bd8a/COPYING"),
    ("theora-LICENSE.txt", "https://raw.githubusercontent.com/xiph/theora/28fd5ec77f0ad0e07a371cef1047828116f6bd8a/LICENSE"),
    ("libvpx-LICENSE.txt", "https://raw.githubusercontent.com/webmproject/libvpx/6df3ec34557879fff673706f4a1d9fbd0f3a6f0e/LICENSE"),
    ("libwebp-COPYING.txt", "https://raw.githubusercontent.com/webmproject/libwebp/4fa21912338357f89e4fd51cf2368325b59e9bd9/COPYING"),
    ("openmpt-LICENSE.txt", "https://raw.githubusercontent.com/OpenMPT/openmpt/dc4ddcf682763d55c33dcf6c874a3153dea7b304/LICENSE"),
    ("srt-LICENSE.txt", "https://raw.githubusercontent.com/Haivision/srt/899348d8318eb9a3c5a5b6ec43c4a1114288773a/LICENSE"),
    ("svtav1-LICENSE.md", "https://raw.githubusercontent.com/AOMediaCodec/SVT-AV1/462771f87694e959cc1d3f9addde23d7015662e3/LICENSE.md"),
    ("x264-COPYING.txt", "https://code.videolan.org/videolan/x264/-/raw/0480cb05fa188d37ae87e8f4fd8f1aea3711f7ee/COPYING"),
    ("x265-COPYING.txt", "https://raw.githubusercontent.com/Multicorewareinc/x265/8a37c0476b0399002f45c371bfafaea1c3176838/COPYING"),
    ("zimg-COPYING.txt", "https://raw.githubusercontent.com/sekrit-twc/zimg/61d7ab240bcb28a8f3161d36a7d27fb1a0576167/COPYING"),
    ("graphengine-COPYING.txt", "https://raw.githubusercontent.com/sekrit-twc/graphengine/d75930072c16c4165403ddcbf40d901617daea38/COPYING"),
    ("zvbi-COPYING.md", "https://raw.githubusercontent.com/zapping-vbi/zvbi/34bb6f660c5c1bacd4a66cc7b22311e4ca3c1ab5/COPYING.md"),
]

# Verified SHA-256 digests for the pinned third-party license texts above.
THIRD_PARTY_LICENSE_SHA256 = {
    "zlib-LICENSE.txt": "e32ff4e00d9d94930537635291da39e7e612703334bf6fde8c7f1686fe8a45a2",
    "brotli-LICENSE.txt": "3d180008e36922a4e8daec11c34c7af264fed5962d07924aea928c38e8663c94",
    "libpng-LICENSE.txt": "bdb0a645ea18c60507d0368379b1ac5474b92255fcc2d115e07486a7672ba526",
    "gettext-COPYING.txt": "e79e9c8a0c85d735ff98185918ec94ed7d175efc377012787aebcf3b80f0d90b",
    "freetype-LICENSE.TXT": "bd36c8b474855fa294c2ec5c184544478ef3720aad37d65a6296a4f264fd2d3b",
    "fribidi-COPYING.txt": "20e50fe7aae3e56378ebf0417d9de904f55a0e61e4df315333e632a4d3555d95",
    "gmp-COPYINGv2.txt": "8177f97513213526df2cf6184d8ff986c675afb514d4e68a404010521b880643",
    "gmp-COPYINGv3.txt": "e6037104443f9a7829b2aa7c5370d0789a7bda3ca65a0b904cdc0c2e285d9195",
    "gmp-COPYING.LESSERv3.txt": "a853c2ffec17057872340eee242ae4d96cbf2b520ae27d903e1b2fef1a5f9d1c",
    "ogg-COPYING.txt": "d2ab5758336489da61c12cc5bb757da5339c4ae9001f9bb0562b4370249af814",
    "openssl-LICENSE.txt": "7d5450cb2d142651b8afa315b5f238efc805dad827d91ba367d8516bc9d49e7a",
    "xz-COPYING.txt": "616a3ad264ce29b8f1cb97e53037b139d406899ca8d1f799651e17bfa09830b8",
    "xz-COPYING.GPLv2.txt": "edaef632cbb643e4e7a221717a6c441a4c1a7c918e6e4d56debc3d8739b233f6",
    "xz-COPYING.GPLv3.txt": "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986",
    "xz-COPYING.LGPLv2.1.txt": "20e50fe7aae3e56378ebf0417d9de904f55a0e61e4df315333e632a4d3555d95",
    "fontconfig-COPYING.txt": "51a51aa9823704fd90bccc616cdd17ebabb5b2b3e9cbde886ca02c7002288067",
    "harfbuzz-COPYING.txt": "ba8f810f2455c2f08e2d56bb49b72f37fcf68f1f4fade38977cfd7372050ad64",
    "Ne10-LICENSE.txt": "9a40649de0720a8700fba810b2d1f1b97900f43f3f1cd646df36b99cfc51e54c",
    "libudfread-COPYING.txt": "dc626520dcd53a22f727af3ee42c770e56c97a64fe3adb063799d8ab032fe551",
    "libunibreak-LICENCE.txt": "0c57e2ec42ece17791a75d2f9b2f8e0663181be008667a507f765b3ef22522db",
    "vorbis-COPYING.txt": "ec1815db59fcd302846df949d7424876cb2e2dc5ed1606c5fb0b36787b1cf43a",
    "chromaprint-LICENSE.md": "562cfe59627e0c4e8e3b066f3ff2e9736f83811ffe4c6c2c7796595aa7595ebd",
    "dav1d-COPYING.txt": "dd92c3c2247c5651606fc23a5e2d6a1ebc5ace9a3e49cbde0e12f05ad1cb1ee5",
    "libass-COPYING.txt": "f7e30699d02798351e7f839e3d3bfeb29ce65e44efa7735c225464c4fd7dfe9c",
    "libbluray-COPYING.txt": "b3aa400aca6d2ba1f0bd03bd98d03d1fe7489a3bbb26969d72016360af8a5c9d",
    "lame-COPYING.txt": "e64f9c5a18f56828c10a575df13ade641aa3af4512a7afe6c411256943b57aaf",
    "opus-COPYING.txt": "01e1167d54a096d123cf6dfbbeb19587278845c6481d2d66d545669846079551",
    "theora-COPYING.txt": "8417fad7da775735564e209484a2e011e0fa201e94f01fdbee6e4977e478e6fc",
    "theora-LICENSE.txt": "2c902950c73a63cd285dc0c36573de9c5fefe66d49312949c51d941f33e92932",
    "libvpx-LICENSE.txt": "8267348d5af1262c11d1a08de2f5afc77457755f1ac658627dd9acf71011d615",
    "libwebp-COPYING.txt": "5aec868f669e384a22372a4e8a1a6cd7d44c64cd451f960ca69cc170d1e13acf",
    "openmpt-LICENSE.txt": "2c999e99533c10a347916a72e075bacf10fcedeff793bd90d41d812b46161da2",
    "srt-LICENSE.txt": "fab3dd6bdab226f1c08630b1dd917e11fcb4ec5e1e020e2c16f83a0a13863e85",
    "svtav1-LICENSE.md": "0acc2fcb27472bdc9aaf8b71f37055bbdac4f54671b7d922f241bd7fcd0dd3e6",
    "x264-COPYING.txt": "32b1062f7da84967e7019d01ab805935caa7ab7321a7ced0e30ebe75e5df1670",
    "x265-COPYING.txt": "d8afb1bcc7a2cfc603683b168d6987ef0a48e59e0da3693bf55c5d33b67e2b49",
    "zimg-COPYING.txt": "7637386b5f81e8a719ca336233149005e5fa28b5e6054ea7b67de49355b0ad40",
    "graphengine-COPYING.txt": "7637386b5f81e8a719ca336233149005e5fa28b5e6054ea7b67de49355b0ad40",
    "zvbi-COPYING.md": "6d679539253897582d38fcd1eabfa670c01c0ece73d8cd3dc97869fcf723f106",
}

# Pinned license texts for Homebrew packages dynamically bundled by
# scripts/build-deps-macos-arm64.sh (ALLOWED_HOMEBREW_PACKAGES). The text is
# copied from the pinned Homebrew Cellar prefix by the build script; dist-macos.sh
# verifies its SHA-256 here so the license cannot vary with the build machine.
# The URL records the upstream ref matching the pinned source version in
# scripts/macos-source-archives.txt (for ncurses, the source tarball containing
# COPYING).
HOMEBREW_LICENSES = [
    ("homebrew-llvm-LICENSE.TXT", "https://raw.githubusercontent.com/llvm/llvm-project/llvmorg-23.1.8/LICENSE.TXT"),
    ("homebrew-libclc-LICENSE.TXT", "https://raw.githubusercontent.com/llvm/llvm-project/llvmorg-23.1.8/LICENSE.TXT"),
    ("homebrew-spirv-tools-LICENSE", "https://raw.githubusercontent.com/KhronosGroup/SPIRV-Tools/vulkan-sdk-1.4.370.0/LICENSE"),
    ("homebrew-spirv-llvm-translator-LICENSE.TXT", "https://raw.githubusercontent.com/KhronosGroup/SPIRV-LLVM-Translator/v23.1.4/LICENSE.TXT"),
    ("homebrew-z3-LICENSE.txt", "https://raw.githubusercontent.com/Z3Prover/z3/z3-5.5.0/LICENSE.txt"),
    ("homebrew-zstd-LICENSE", "https://raw.githubusercontent.com/facebook/zstd/v1.6.0/LICENSE"),
    ("homebrew-zstd-COPYING", "https://raw.githubusercontent.com/facebook/zstd/v1.6.0/COPYING"),
    ("homebrew-zlib-LICENSE", "https://raw.githubusercontent.com/madler/zlib/v1.4/LICENSE"),
    ("homebrew-expat-COPYING", "https://raw.githubusercontent.com/libexpat/libexpat/R_2_11_0/COPYING"),
    ("homebrew-xz-COPYING", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING"),
    ("homebrew-xz-COPYING.GPLv2.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.GPLv2"),
    ("homebrew-xz-COPYING.GPLv3.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.GPLv3"),
    ("homebrew-xz-COPYING.LGPLv2.1.txt", "https://raw.githubusercontent.com/tukaani-project/xz/v5.8.5/COPYING.LGPLv2.1"),
    ("homebrew-lz4-LICENSE", "https://raw.githubusercontent.com/lz4/lz4/v1.12.0/LICENSE"),
    ("homebrew-ncurses-COPYING", "https://ftp.gnu.org/gnu/ncurses/ncurses-6.6.tar.gz"),
]

HOMEBREW_LICENSE_SHA256 = {
    "homebrew-llvm-LICENSE.TXT": "8d85c1057d742e597985c7d4e6320b015a9139385cff4cbae06ffc0ebe89afee",
    "homebrew-libclc-LICENSE.TXT": "8d85c1057d742e597985c7d4e6320b015a9139385cff4cbae06ffc0ebe89afee",
    "homebrew-spirv-tools-LICENSE": "7d52847928f607914a1218a7afd40d8d0fe1570dcf094205c276c8aa52d5a816",
    "homebrew-spirv-llvm-translator-LICENSE.TXT": "e3bc36440fc927c62d5cc24efeefe225a14d4e34ffeb0c92e430625cce9ee444",
    "homebrew-z3-LICENSE.txt": "e617cad2ab9347e3129c2b171e87909332174e17961c5c3412d0799469111337",
    "homebrew-zstd-LICENSE": "7055266497633c9025b777c78eb7235af13922117480ed5c674677adc381c9d8",
    "homebrew-zstd-COPYING": "f9c375a1be4a41f7b70301dd83c91cb89e41567478859b77eef375a52d782505",
    "homebrew-zlib-LICENSE": "e32ff4e00d9d94930537635291da39e7e612703334bf6fde8c7f1686fe8a45a2",
    "homebrew-expat-COPYING": "73cc92f80889ab23c7287b1a11dd50fdec190c3f26ebe5938c579043817d651e",
    "homebrew-xz-COPYING": "616a3ad264ce29b8f1cb97e53037b139d406899ca8d1f799651e17bfa09830b8",
    "homebrew-xz-COPYING.GPLv2.txt": "edaef632cbb643e4e7a221717a6c441a4c1a7c918e6e4d56debc3d8739b233f6",
    "homebrew-xz-COPYING.GPLv3.txt": "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986",
    "homebrew-xz-COPYING.LGPLv2.1.txt": "20e50fe7aae3e56378ebf0417d9de904f55a0e61e4df315333e632a4d3555d95",
    "homebrew-lz4-LICENSE": "4bc9c403f6b679cc076dee210e0e21c27b4e8f6d3fb43d85364c76657bfaaac5",
    "homebrew-ncurses-COPYING": "708999f95527e1ffa670c6fce288c6c600cb477dd04afcc1171422b3dd4ee226",
}

# License files copied verbatim from the jellyfin-ffmpeg source tree.
FFMPEG_SOURCE_LICENSES = [
    "COPYING.GPLv2",
    "COPYING.GPLv3",
    "COPYING.LGPLv2.1",
    "COPYING.LGPLv3",
    "LICENSE.md",
    "CREDITS",
]


def strip_utf8_bom(data):
    return data[3:] if data.startswith(b"\xef\xbb\xbf") else data


def is_valid_license_data(data):
    if not data:
        return False
    without_bom = strip_utf8_bom(data)
    if not without_bom.strip():
        return False
    stripped = without_bom.lstrip()[:256].lower()
    if stripped.startswith((b"<!doctype", b"<html", b"<head", b"<body", b"<?xml", b"{", b"[")):
        return False
    if without_bom.strip() == b"404: Not Found":
        return False
    return True


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def matches_expected_sha256(name, data):
    expected = THIRD_PARTY_LICENSE_SHA256.get(name)
    if not expected:
        raise KeyError(f"missing pinned sha256 for third-party license: {name}")
    return sha256_bytes(data) == expected


MAX_LICENSE_DOWNLOAD_BYTES = 16 * 1024 * 1024


def fetch(url, timeout=60, retries=3, expected_sha256=None):
    if not url.startswith("https://"):
        raise ValueError(f"refusing non-https license URL: {url}")
    last_err = None
    for attempt in range(1, retries + 1):
        try:
            req = urllib.request.Request(url, headers={"User-Agent": "danser-go-license-collector"})
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                if hasattr(resp, "geturl") and not resp.geturl().startswith("https://"):
                    raise ValueError(f"refusing non-https redirect for {url}: {resp.geturl()}")
                data = resp.read(MAX_LICENSE_DOWNLOAD_BYTES + 1)
            if len(data) > MAX_LICENSE_DOWNLOAD_BYTES:
                raise ValueError(f"license response exceeds {MAX_LICENSE_DOWNLOAD_BYTES} bytes for {url}")
            if not is_valid_license_data(data):
                raise ValueError(f"invalid or non-text license response from {url}")
            if expected_sha256:
                got = sha256_bytes(data)
                if got != expected_sha256:
                    raise ValueError(f"sha256 mismatch for {url}: got {got}, expected {expected_sha256}")
            return data
        except Exception as exc:  # network, timeout, or invalid payload
            last_err = exc
            if attempt < retries:
                time.sleep(2 * attempt)
    raise RuntimeError(f"failed to fetch license from {url} after {retries} attempts: {last_err}") from last_err


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def atomic_write_bytes(path, data):
    parent = os.path.dirname(os.path.abspath(path))
    os.makedirs(parent, exist_ok=True)
    tmp_path = f"{path}.tmp.{os.getpid()}"
    try:
        with open(tmp_path, "wb") as f:
            f.write(data)
        os.replace(tmp_path, path)
    except Exception:
        if os.path.exists(tmp_path):
            os.unlink(tmp_path)
        raise


def collect(license_dir, source_dir, cache_dir=None):
    os.makedirs(license_dir, exist_ok=True)

    for name in FFMPEG_SOURCE_LICENSES:
        src = os.path.join(source_dir, name)
        if not os.path.isfile(src) or os.path.islink(src):
            raise FileNotFoundError(f"missing FFmpeg source license file: {src}")
        dst = os.path.join(license_dir, f"FFmpeg-{name}")
        with open(src, "rb") as f:
            data = f.read()
        if not is_valid_license_data(data):
            raise ValueError(f"invalid or empty FFmpeg source license file: {src}")
        atomic_write_bytes(dst, data)

    for name, url in THIRD_PARTY_LICENSES:
        dst = os.path.join(license_dir, name)
        expected_sha = THIRD_PARTY_LICENSE_SHA256.get(name)
        if not expected_sha:
            raise KeyError(f"missing pinned sha256 for third-party license: {name}")
        data = None
        if cache_dir:
            cached = os.path.join(cache_dir, name)
            if os.path.isfile(cached) and not os.path.islink(cached):
                with open(cached, "rb") as f:
                    cached_data = f.read()
                if is_valid_license_data(cached_data) and matches_expected_sha256(name, cached_data):
                    data = cached_data
        if data is None:
            data = fetch(url, expected_sha256=expected_sha)
            if cache_dir:
                atomic_write_bytes(os.path.join(cache_dir, name), data)
        atomic_write_bytes(dst, data)


def required_names():
    return [f"FFmpeg-{n}" for n in FFMPEG_SOURCE_LICENSES] + [n for n, _ in THIRD_PARTY_LICENSES]


def verify_manifest(license_dir, manifest_path, require_homebrew=False):
    bad = []
    seen = set()
    with open(manifest_path, "r", encoding="utf-8") as f:
        for raw_line in f:
            line = raw_line.strip()
            if not line or " sha256=" not in line:
                continue
            name, expected = line.rsplit(" sha256=", 1)
            name = name.strip()
            expected = expected.strip().lower()
            if not name or name in (".", "..") or os.path.basename(name) != name or "/" in name or "\\" in name:
                bad.append(f"{name} (invalid name)")
                continue
            seen.add(name)
            path = os.path.join(license_dir, name)
            if os.path.islink(path) or not os.path.isfile(path) or os.path.getsize(path) == 0:
                bad.append(f"{name} (missing)")
                continue
            if sha256_file(path) != expected:
                bad.append(f"{name} (sha256 mismatch)")
    if not seen:
        bad.append("MANIFEST.txt (empty)")
        return bad
    for req in required_names():
        if req not in seen:
            bad.append(f"{req} (missing from manifest)")
    if require_homebrew:
        for name in sorted(os.listdir(license_dir)):
            if name.startswith("homebrew-") and name not in seen:
                bad.append(f"{name} (missing from manifest)")
    return bad


def verify_homebrew_licenses(license_dir):
    bad = []
    for name in sorted(os.listdir(license_dir)):
        if not name.startswith("homebrew-"):
            continue
        path = os.path.join(license_dir, name)
        if os.path.islink(path) or not os.path.isfile(path) or os.path.getsize(path) == 0:
            bad.append(f"{name} (missing or not a regular file)")
            continue
        expected = HOMEBREW_LICENSE_SHA256.get(name)
        if not expected:
            bad.append(f"{name} (unpinned Homebrew license)")
            continue
        with open(path, "rb") as f:
            data = f.read()
        if not is_valid_license_data(data) or sha256_bytes(data) != expected:
            bad.append(f"{name} (sha256 mismatch)")
    return bad


def verify(license_dir, require_homebrew=False):
    missing = []
    mismatched = []
    third_party_names = {n for n, _ in THIRD_PARTY_LICENSES}
    for name in required_names():
        path = os.path.join(license_dir, name)
        if os.path.islink(path) or not os.path.isfile(path) or os.path.getsize(path) == 0:
            missing.append(name)
            continue
        with open(path, "rb") as f:
            data = f.read()
        if not is_valid_license_data(data):
            missing.append(name)
            continue
        if name in third_party_names:
            try:
                ok = matches_expected_sha256(name, data)
            except KeyError as exc:
                print(str(exc), file=sys.stderr)
                return 1
            if not ok:
                mismatched.append(name)
    if missing:
        print("Missing or empty license files:", ", ".join(missing), file=sys.stderr)
        return 1
    if mismatched:
        print("Third-party license SHA-256 mismatch:", ", ".join(mismatched), file=sys.stderr)
        return 1
    if require_homebrew:
        homebrew_bad = verify_homebrew_licenses(license_dir)
        if homebrew_bad:
            print("Homebrew license verification failed:", ", ".join(homebrew_bad), file=sys.stderr)
            return 1
    manifest_path = os.path.join(license_dir, "MANIFEST.txt")
    if os.path.islink(manifest_path):
        print(f"License manifest must not be a symlink: {manifest_path}", file=sys.stderr)
        return 1
    if os.path.lexists(manifest_path) and not os.path.isfile(manifest_path):
        # Reject directories, FIFOs, and other non-regular entries without
        # opening them (opening a FIFO here could block forever).
        print(f"License manifest must be a regular file: {manifest_path}", file=sys.stderr)
        return 1
    if os.path.isfile(manifest_path):
        bad = verify_manifest(license_dir, manifest_path, require_homebrew=require_homebrew)
        if bad:
            print("License manifest verification failed:", ", ".join(bad), file=sys.stderr)
            return 1
    return 0


def manifest(output, license_dir, header="Third-party license texts bundled from jellyfin-ffmpeg:"):
    output_abs = os.path.realpath(output)
    lines = [header]
    for name in sorted(os.listdir(license_dir)):
        path = os.path.join(license_dir, name)
        if os.path.islink(path) or os.path.realpath(path) == output_abs:
            continue
        if os.path.isfile(path):
            lines.append(f"  {name} sha256={sha256_file(path)}")
    atomic_write_bytes(output, ("\n".join(lines) + "\n").encode("utf-8"))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)

    p_collect = sub.add_parser("collect")
    p_collect.add_argument("license_dir")
    p_collect.add_argument("source_dir")
    p_collect.add_argument("--cache-dir", default=None)

    p_manifest = sub.add_parser("manifest")
    p_manifest.add_argument("output")
    p_manifest.add_argument("license_dir")
    p_manifest.add_argument("--header", default="Third-party license texts bundled from jellyfin-ffmpeg:")

    p_verify = sub.add_parser("verify")
    p_verify.add_argument("license_dir")
    p_verify.add_argument("--require-homebrew", action="store_true")

    sub.add_parser("list-cache-names")

    args = parser.parse_args(argv)
    if args.command == "collect":
        collect(args.license_dir, args.source_dir, args.cache_dir)
        return 0
    if args.command == "manifest":
        manifest(args.output, args.license_dir, args.header)
        return 0
    if args.command == "verify":
        return verify(args.license_dir, require_homebrew=args.require_homebrew)
    if args.command == "list-cache-names":
        for name, _ in THIRD_PARTY_LICENSES:
            print(name)
        return 0
    return 2


if __name__ == "__main__":
    sys.exit(main())
