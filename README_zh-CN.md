<p align="center">
  <img width="500px" src="assets/textures/coinbig.png"/>
</p>

<p align="center">
  <a href="README.md">English</a> | <strong>简体中文</strong>
</p>

# danser-go

[![GitHub release](https://img.shields.io/github/release/ZnCookie/danser-go.svg)](https://github.com/ZnCookie/danser-go/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/ZnCookie/danser-go/total?label=Downloads)](https://github.com/ZnCookie/danser-go/releases)
[![上游社区 Discord](https://img.shields.io/discord/713705871758065685.svg?label=%E4%B8%8A%E6%B8%B8%20Discord&logo=discord&logoColor=ffffff&color=7389D8&labelColor=6A7EC2)](https://discord.gg/UTPvbe8)

danser-go 是一款 osu!standard 谱面的 GUI/CLI 可视化工具，也可将 osu!（stable 与 lazer）回放录制为 MP4。

> [!IMPORTANT]
> 本仓库是 [Wieku/danser-go](https://github.com/Wieku/danser-go) 的**非官方分支**，问题请到[本仓库 Issues](https://github.com/ZnCookie/danser-go/issues) 反馈，请勿报告给上游。

由于 danser 仍处于持续开发阶段，部分功能可能会出现问题。如遇异常，请尽量提供详细信息并提交 Issue。

## 与上游的区别

* **语言与字体**：简体中文界面、`-lang` / `DANSER_LANG` 语言切换与 CJK 字体支持。
* **Lazer 集成**：只读读取 `client.realm`（`-lazerRealm`、启动器内 Lazer 谱面/回放/皮肤及 `tools/lazerinspect`）。
* **更新与发布**：默认关闭自动更新，发布包位于 `ZnCookie/danser-go`。
* **macOS 支持（实验性）**：Apple Silicon macOS 26+，支持 VideoToolbox 编码。仅做 ad-hoc 签名（被 Gatekeeper 拦截时运行 `xattr -dr com.apple.quarantine <目录>`）。

## 效果示例
* [Omoi - Chiisana Koi no Uta (Synth Rock Cover) [Kroytz's EX EX] - TAG2 Mirror Collage](https://youtu.be/Vo0Pbpu113Y)
* [Sex Whales & Fraxo - Dead To Me (feat. Lox Chatterbox) [extrad1881 (ar 10)] Mirror Collage](https://youtu.be/KCHqrVGdXrk)
* [Nightcore - Flower Dance [Amachoco ARX.7] Mandala Mirror Collage](https://youtu.be/HBC89S-UwFc)
* [Flower Dance (osu! cursordance)](https://youtu.be/lcnnz3fN3bs)
* [osu! top 50 replays knockout | xi - FREEDOM DiVE [ENDLESS DiMENSiONS]](https://youtu.be/kzr_Sr0Shuc)
* [osu! top 50 knockout | YURRY CANNON - Suicide Parade [Sakase]](https://youtu.be/GS_yoq5MJMU)
* [osu! top 50 replays knockout | Kobaryo - Bookmaker [Corrupt The World]](https://youtu.be/SJqkP1IDUq0)

## 运行 Danser

你可以从 [Releases](https://github.com/ZnCookie/danser-go/releases) 下载 Windows / Linux 64 位二进制包（以及可用的 macOS arm64 实验性构建）。

解压到目标目录后，需要使用启动器（`danser` 可执行文件）或命令行应用程序/终端来运行：

##### Windows cmd：
```bash
danser-cli <参数>
```

##### Linux / Unix / Git Bash / PowerShell：
```bash
./danser-cli <参数>
```

如果你尝试不带任何参数运行 *danser-cli*，会有惊喜等着你 ;)

## 命令行运行参数
* `-lang=zh-CN` - CLI 语言（`auto`、`en`、`zh-CN`，默认 `auto` 或 `DANSER_LANG`）
* `-artist="NOMA"` 或 `-a="NOMA"` - 指定歌曲艺术家
* `-title="Brain Power"` 或 `-t="Brain Power"` - 指定歌曲标题
* `-difficulty="Overdrive"` 或 `-d="Overdrive"` - 指定谱面难度名称
* `-creator="Skystar"` 或 `-c="Skystar"` - 指定谱面作者
* `-md5=hash` - 覆盖所有谱面选择参数，尝试查找匹配指定 MD5 哈希值的 `.osu` 文件
* `-id=433005` - 覆盖所有谱面选择参数，尝试查找匹配 BeatmapID（不是 BeatmapSetID！）的 `.osu` 文件
* `-lazerRealm="/path/to/osu!lazer/client.realm"` - 只读加载 osu!lazer 谱面（配合 `-md5`/`-id`/`-replay` 或启动器）。勿修改 `lazer-cache/` 内文件（可能硬链接自 Lazer 源文件）。
* `-cursors=2` - 镜像拼贴（mirror collage）中使用的光标数量
* `-tag=2` - TAG 模式中的光标数量
* `-speed=1.5` - 音乐速度。1.5 等同于 osu! 的 DoubleTime mod。在 `-play` 模式下若使用变速 mod 则会忽略
* `-pitch=1.5` - 音乐音调。1.5 等同于 osu! 的 Nightcore 音调。如需复现 osu! 的 Nightcore mod，请配合 speed 1.5 使用
* `-settings=name` - 配置文件名，例如 `settings/name.json` 而非 `settings/default.json`
* `-debug` - 运行 Danser 时显示额外信息，覆盖 `Graphics.ShowFPS` 设置
* `-gldebug` - 开启 OpenGL 调试日志（影响性能）
* `-play` - 以 osu!standard 模式游玩谱面
* `-skip` - 像 osu! 一样跳过谱面开头
* `-start=20.5` - 从指定时间点开始谱面（单位：秒）
* `-end=30.5` - 在指定时间点结束谱面（单位：秒）
* `-knockout` - 淘汰赛（knockout）模式
* `-knockout2="[\"replay1.osr\",\"replay2.osr\"]"` - 淘汰赛模式，但从给定的 JSON 数组读取回放而非 danser 的 replays 文件夹。会忽略 `Knockout.MaxPlayers` 与 `Knockout.ExcludeMods` 设置。
* `-record` - 将 danser 的输出录制为视频文件。需要可访问的 [FFmpeg](https://github.com/Wieku/danser-go/wiki/FFmpeg)。
* `-out=abcd` - 覆盖 `-record` 参数，录制到指定文件名而非自动生成。文件扩展名在设置中指定。配合 `-ss` 使用时也会设置输出文件名。
* `-replay="path_to_replay.osr"` 或 `-r="path_to_replay.osr"` - 播放指定回放文件。请务必将 `\` 替换为 `\\` 或 `/`。覆盖所有谱面选择参数
* `-mods=HDHR` - 使用指定模组显示谱面。`-mods=AT` 会触发带回放 UI 的光标舞蹈。不会覆盖 `-replay` 的模组（使用 `-mods2` 覆盖回放模组）
* `-mods2="[{\"acronym\":\"DT\",\"settings\":{\"speed_change\":1.2}},{\"acronym\":\"HD\"}]"` - 使用指定模组显示谱面，采用 lazer 模组结构以支持模组设置。指定后会覆盖 `-replay` 的模组（传 `[]` 可清除回放模组；不能与 `-mods` 同时使用）。与上面相同，添加 AT 会触发带回放 UI 的光标舞蹈
* `-skin` - 覆盖设置中的 `Skin.CurrentSkin`（配合 `-lazerRealm` 也支持旧式 Lazer 皮肤的 `lazer:<ID>`）
* `-cs`、`-ar`、`-od`、`-hp` - 覆盖谱面难度设置（允许超出 osu! 常规范围的值）。如果在 `-mods2` 中指定了 DA（Difficulty Adjust）模组则会忽略
* `-nodbcheck` - 跳过完整数据库校验，仅导入新增曲包
* `-noupdatecheck` - 跳过更新检查（默认；传 `-noupdatecheck=false` 开启）
* `-ss=20.5` - 在指定时间点创建 `.png` 格式截图
* `-quickstart` - 跳过开头（`-skip` 参数），并将 `LeadInTime` 和 `LeadInHold` 设为 0。
* `-offset=20` - 局部音频偏移（单位：ms），与 `Audio.Offset` 不同，此项会作用于录制。~~与 stable 相反~~ 已不再如此。
* `-preciseprogress` - 以 1% 的增量输出录制进度。
* `-sPatch="{\"Cursor\":{\"CursorSize\":50}}"` - 用提供的 JSON 字符串修补当前加载的配置。重载配置文件时补丁会保留。方便第三方开发者避免为小幅调整去解析和修改配置文件。

以下示例应产生相同的结果：

```bash
<可执行文件> -d="Overdrive" -tag=2 // 假设只有一张难度名为 "Overdrive" 的谱面

<可执行文件> -t="Brain Power" -d="Overdrive" -tag=2

<可执行文件> -t "Brain Power" -d Overdrive -tag 2

<可执行文件> -t="ain pow" -difficulty="rdrive" -tag=2

<可执行文件> -md5=59f3708114c73b2334ad18f31ef49046 -tag=2

<可执行文件> -id=933228 -tag=2
```

设置与淘汰赛用法详见 [wiki](https://github.com/Wieku/danser-go/wiki)。

## 从源码构建
你需要克隆本仓库或下载为 `.zip`（并解压到目标目录）

#### 环境依赖

* 64 位 [Go](https://go.dev/dl/)，版本以 [go.mod](go.mod) 为准（`1.27.0` / 工具链 `go1.27.2`）
* `gcc`/`g++`（Linux/Unix）、[WinLibs](http://winlibs.com/) MSVCRT+POSIX（Windows；TDM-GCC 不可用，mingw-w64 已过时）
* OpenGL 库（随驱动提供；在 Linux 服务器上构建需安装 `libgl1-mesa-dev`）
* `xorg-dev`、`libgtk-3` 与 `libgtk-3-dev`（Linux）
* macOS（实验性）：Apple Silicon macOS 26+、Xcode CLT（`clang`）、Homebrew（`meson ninja cmake bison flex llvm libclc spirv-llvm-translator spirv-tools pkg-config`）及 [scripts/build-deps-macos-arm64.sh](scripts/build-deps-macos-arm64.sh)（使用 `dist-macos.sh` 打包）

#### 编译与运行

首先，进入克隆/解压后的仓库目录。

首次运行或修改代码后输入：

```bash
go build
```

这将自动下载并构建所需依赖。

之后输入：

```bash
./danser-go <参数>
```

不带参数运行（与[运行 Danser](#运行-danser) 不同）会打开启动器，但无法直接将回放拖放到可执行文件上预加载。如果需要该功能，请使用打包脚本构建 danser（macOS 请在启动器窗口内拖放回放，或通过 CLI 传入）。


## 致谢与许可证

本软件由 Sebastian Krajewski ([@Wieku](https://github.com/Wieku)) 与[贡献者](https://github.com/Wieku/danser-go/graphs/contributors)创作。

除非另有说明，源文件均依据 GNU General Public License v3.0 分发。

第三方资源的完整致谢与许可证信息见[此处](CREDITS.md)。
