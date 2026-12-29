# Credits

## Authors

Software created by **Sebastian Krajewski** ([@Wieku](https://github.com/Wieku))

Game concepts and designs are based on work by [**osu!**](https://osu.ppy.sh/) developer **Dean Herbert** ([@peppy](https://github.com/peppy)) and **ppy team/community** ([@ppy](https://github.com/ppy)), as well as **Osu! Tatakae! Ouendan** and **Elite Beat Agents**.

## Artists
* Most of the gameplay assets were made by [Haskorion](https://osu.ppy.sh/users/3252321): [Redd Glass HD](https://osu.ppy.sh/community/forums/topics/211396) and are used with their permission, consider doing so if you plan to redistribute your own danser-go's derivative.
* danser's logo created by Sebastian Krajewski ([@Wieku](https://github.com/Wieku)), based on [official osu! logo](https://osu.ppy.sh/wiki/en/Brand_identity_guidelines#full-colour). Don't use it outside danser's related usage and don't modify it.
* Default background image created by Sebastian Krajewski ([@Wieku](https://github.com/Wieku)), licensed under [CC-BY 4.0](https://creativecommons.org/licenses/by/4.0/).
* Santa hat created by Tetyana Illustrator, licensed under [Creazilla Open-Source License](https://creazilla.com/pages/11-creazilla-open-source-license)
* Snowflakes for the launcher's winter theme created by [Yonoke](https://osu.ppy.sh/users/7770510)

## Fonts

* Uses [Ubuntu](https://fonts.google.com/specimen/Ubuntu) font under [Ubuntu Font License](https://ubuntu.com/legal/font-licence).
* Uses [Quicksand](https://fonts.google.com/specimen/Quicksand) font under [SIL Open Font License](https://scripts.sil.org/cms/scripts/page.php?item_id=OFL_web).
* Uses [Font Awesome 6](https://fontawesome.com/) icon font under [SIL Open Font License](https://scripts.sil.org/cms/scripts/page.php?item_id=OFL_web)

## Third party (libraries/software not mentioned in [go.mod](go.mod))

* This software relies heavily on [**BASS**](https://www.un4seen.com/bass.html) audio library, which is a commercial product. As it's free for non-commercial use, you have to [buy appropriate licenses](http://www.un4seen.com/bass.html#license) if you plan to sell this software or its derivatives
* Uses [FFmpeg](https://ffmpeg.org/) command-line interface for offscreen recording feature (-record) and playback of beatmap background videos. Used under GPLv2 or later license.
* macOS release archives bundle static FFmpeg/FFprobe 8.1.4-1 from [jellyfin-ffmpeg](https://github.com/jellyfin/jellyfin-ffmpeg/releases/tag/v8.1.4-1) under GPLv3 or later, with statically linked codecs and libraries. Each archive includes `LICENSE`, this file, and third-party license texts under `LICENSES/` (including FFmpeg's COPYING/CREDITS files). Release assets attach the project Corresponding Source (`danser-macos-arm64-corresponding-source.tar.xz`) whose `SOURCES.txt` and release notes link to the pinned, content-addressed third-party dependency source archive (`danser-macos-arm64-deps-source-<hash>.tar.xz`) hosted on the same repository (GPLv3 section 6(d)); upstream FFmpeg 8.1.4 is also at [ffmpeg-8.1.4.tar.xz](https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.xz).
* Uses LibYuv library for pixel format conversion. License is available [here](https://chromium.googlesource.com/libyuv/libyuv/+/refs/heads/main/LICENSE).
* Uses [Mesa](https://www.mesa3d.org/) (Zink + KosmicKrisp) under the MIT license for OpenGL-over-Vulkan on macOS.
* Uses [Vulkan-Loader](https://github.com/KhronosGroup/Vulkan-Loader) under the Apache License 2.0. License texts for Vulkan-Loader (Apache-2.0), Vulkan-Headers (Apache-2.0/MIT), MoltenVK headers used at build time for Zink (Apache-2.0, `libMoltenVK.dylib` is not bundled), Mesa/KosmicKrisp (MIT), SDL3 (zlib), libyuv (BSD-3-Clause), and bundled transitive Homebrew runtime libraries are included under `LICENSES/` inside macOS release archives.
* Uses [SDL3](https://www.libsdl.org/) under the zlib License.
* Uses [stb](https://github.com/nothings/stb) libraries under Public Domain license.
