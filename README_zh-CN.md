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

danser-go 是一款面向 osu!standard 谱面的图形界面（GUI）/ 命令行（CLI）可视化工具，同时支持将 osu!（stable 与 lazer）回放录制导出为 MP4 等视频格式。

> [!IMPORTANT]
> 本仓库是 [Wieku/danser-go](https://github.com/Wieku/danser-go) 的**非官方分支（Fork）**（提供简体中文本地化与 CJK 字体支持），并非官方版本的 danser。如果在使用本分支版本时遇到问题，**请在[本仓库的 Issues](https://github.com/ZnCookie/danser-go/issues) 中反馈，不要直接向上游原仓库报告**（除非已确认该问题在官方原版中同样存在）。

由于 danser 仍处于持续开发阶段，部分功能可能会出现问题。如遇异常，请尽量提供详细信息并提交 Issue。

**警告**：由于 macOS 对 OpenGL 的支持较差，danser-go 无法在 macOS 上运行，请使用 Windows 或 Linux 系统。

## 语言设置与中文字体支持

danser-go 内置完整的**简体中文**与**英文**双语支持：

* **启动器界面**：默认自动检测系统语言；你也可以随时点击右上角「**启动器设置 (Launcher settings)**」→「**界面语言 (Language)**」在「跟随系统 (Auto) / 简体中文 / English」之间实时切换，选择会立即生效并保存在启动器设置中。
* **设置编辑器搜索**：支持同时使用中文和英文关键词搜索配置项（例如搜索「帧率」或 `fps`）。
* **命令行界面**：通过 `-lang=zh-CN` / `-lang=en` / `-lang=auto` 参数或 `DANSER_LANG` 环境变量（例如 `DANSER_LANG=zh-CN`）指定语言。默认使用 `auto`：当 `DANSER_LANG` 设为非 `auto` 值时优先采用它，否则回退到系统/区域设置。
* **中文字体加载**：启动器会自动尝试系统常见中文字体（Windows 微软雅黑/等线/黑体、Linux Noto Sans CJK/文泉驿及 `fontconfig`）。如需自定义字体，可将字体命名为 `cjk.ttf` / `cjk.otf` / `cjk.ttc` / `cjk.otc`（前缀也支持大写 `CJK`）放入程序旁的 `assets/fonts/` 或数据目录下的 `fonts/` 文件夹中。普通便携/源码构建中，数据目录就是可执行文件所在目录。

## 效果示例
* [Omoi - Chiisana Koi no Uta (Synth Rock Cover) [Kroytz's EX EX] - TAG2 Mirror Collage](https://youtu.be/Vo0Pbpu113Y)
* [Sex Whales & Fraxo - Dead To Me (feat. Lox Chatterbox) [extrad1881 (ar 10)] Mirror Collage](https://youtu.be/KCHqrVGdXrk)
* [Nightcore - Flower Dance [Amachoco ARX.7] Mandala Mirror Collage](https://youtu.be/HBC89S-UwFc)
* [Flower Dance (osu! cursordance)](https://youtu.be/lcnnz3fN3bs)
* [osu! top 50 replays knockout | xi - FREEDOM DiVE [ENDLESS DiMENSiONS]](https://youtu.be/kzr_Sr0Shuc)
* [osu! top 50 knockout | YURRY CANNON - Suicide Parade [Sakase]](https://youtu.be/GS_yoq5MJMU)
* [osu! top 50 replays knockout | Kobaryo - Bookmaker [Corrupt The World]](https://youtu.be/SJqkP1IDUq0)

## 运行 Danser

你可以从 [Releases](https://github.com/ZnCookie/danser-go/releases) 页面下载最新的 Windows / Linux 64 位二进制包（上游英文原版请参阅 [Wieku/danser-go Releases](https://github.com/Wieku/danser-go/releases)）。

解压到目标目录后，可直接运行启动器（`danser` 可执行文件），或在命令行终端中运行 CLI 版本：

##### Windows 命令提示符 (cmd)：
```bash
danser-cli <参数>
```

##### Linux / Unix / Git Bash / PowerShell：
```bash
./danser-cli <参数>
```

如果你不带任何参数运行 *danser-cli*，会有小彩蛋等着你 ;)

## 命令行运行参数
* `-lang=zh-CN` - 指定命令行帮助与消息语言（`auto`、`en`、`zh-CN`）；默认为 `auto`（`DANSER_LANG` 非 `auto` 时优先使用，否则跟随系统/区域设置）
* `-artist="NOMA"` 或 `-a="NOMA"` - 指定歌曲艺术家
* `-title="Brain Power"` 或 `-t="Brain Power"` - 指定歌曲标题
* `-difficulty="Overdrive"` 或 `-d="Overdrive"` - 指定谱面难度名称
* `-creator="Skystar"` 或 `-c="Skystar"` - 指定谱面作者
* `-md5=hash` - 覆盖其他谱面搜索参数，按指定 MD5 哈希值查找 `.osu` 文件
* `-id=433005` - 覆盖其他谱面搜索参数，按指定 BeatmapID（注意不是 BeatmapSetID）查找 `.osu` 文件
* `-lazerRealm="/path/to/osu!lazer/client.realm"` - 从 osu!lazer 的只读 `client.realm` 数据库加载谱面，不使用 Stable 的 `Songs` 目录及 danser 自身的谱面数据库（需配合 `-md5` 或 `-id` 查找谱面，也可配合 `-replay` 按回放中的 MD5 查找）。会直接读取 `client.realm` 同级的 `files/` 目录，并将所选谱面集（及所选 Lazer 皮肤）按需缓存到 `<danser 数据目录>/lazer-cache` 下的临时会话目录，在程序退出时自动清理（不会写回 Lazer 目录、Stable 目录或 danser 数据库）。在启动器主界面勾选「显示 Lazer 谱面」（或通过「选择 Lazer 回放」选择回放）时会自动传递此参数。
  在启动器中配置了 `client.realm` 路径并勾选「显示 Lazer 谱面」时，danser **不会**在启动阶段扫描 Stable 谱面数据库；仅在切回 Stable 谱面或在已加载谱面中未找到回放对应谱面时按需加载（从而避免纯 Lazer 模式下写 Stable 数据库）。请**不要**手动修改 `lazer-cache/` 目录内的文件：物化后的媒体文件可能是与 osu!lazer 只读源 `files/` 共用同一 inode 的硬链接（原地修改会写穿 Lazer 源文件），且 `lazer-cache` 内容会由 danser 自动驱逐和回收清理。
* `-cursors=2` - 镜像拼贴（Mirror Collage）使用的镜像光标数量
* `-tag=2` - 接力（TAG）模式使用的光标数量
* `-speed=1.5` - 音乐播放速度；设为 1.5 等同于 DoubleTime 效果（在 `-play` 模式下若同时启用变速模组则会忽略此项）
* `-pitch=1.5` - 音乐音调；与 `-speed=1.5` 配合设为 1.5 可模拟 Nightcore 效果
* `-settings=name` - 指定配置文件名（例如加载 `settings/name.json` 而非默认的 `settings/default.json`）
* `-debug` - 运行时显示谱面与渲染调试信息，覆盖 `Graphics.ShowFPS` 设置
* `-gldebug` - 开启 OpenGL 调试日志（可能大幅降低性能）
* `-play` - 进入 osu!standard 游玩练习模式
* `-skip` - 跳过谱面开头空白部分
* `-start=20.5` - 从指定时间点开始（单位：秒）
* `-end=30.5` - 在指定时间点结束（单位：秒）
* `-knockout` - 启用经典淘汰赛（Knockout）模式
* `-knockout2="[\"replay1.osr\",\"replay2.osr\"]"` - 新版淘汰赛模式，直接传入回放文件路径的 JSON 数组（此时会忽略 `Knockout.MaxPlayers` 与 `Knockout.ExcludeMods` 设置）
* `-record` - 将画面录制输出为视频文件，需要可用的 [FFmpeg](https://github.com/Wieku/danser-go/wiki/FFmpeg)
* `-out=abcd` - 覆盖 `-record` 参数并指定输出文件名（扩展名由配置文件决定）；配合 `-ss` 使用时指定截图文件名
* `-replay="path_to_replay.osr"` 或 `-r="path_to_replay.osr"` - 播放指定的 `.osr` 回放文件（请将 `\` 替换为 `\\` 或 `/`），会覆盖所有谱面选择参数
* `-mods=HDHR` - 使用指定经典模组播放谱面；`-mods=AT` 会启用带回放界面的光标舞蹈；不会覆盖 `-replay` 中的模组（如需覆盖回放模组请使用 `-mods2`）
* `-mods2="[{\"acronym\":\"DT\",\"settings\":{\"speed_change\":1.2}},{\"acronym\":\"HD\"}]"` - 使用 Lazer 格式指定模组及模组细分设置；指定后会覆盖 `-replay` 中的模组，同样支持添加 `AT`
* `-skin` - 临时覆盖配置文件中的 `Skin.CurrentSkin`（也支持 `lazer:<ID>`，需配合 `-lazerRealm` 或 `General.OsuLazerRealmPath` 使用，且在启用「显示 Lazer 皮肤」后会出现在启动器设置下拉框中；仅支持 osu!lazer 的旧式用户皮肤，不支持 Lazer 新布局皮肤）
* `-cs`、`-ar`、`-od`、`-hp` - 覆盖谱面难度参数（支持超出 osu! 常规范围的值）；若在 `-mods2` 中指定了 DA（Difficulty Adjust）则会忽略这些参数
* `-nodbcheck` - 跳过完整数据库校验，仅导入新增曲包（适合机械硬盘提速）
* `-noupdatecheck` - 跳过启动时从 GitHub 检查更新（默认已关闭自动更新检查；传入 `-noupdatecheck=false` 可手动开启）
* `-ss=20.5` - 在指定时间点截取单帧 PNG 截图
* `-quickstart` - 等同于启用 `-skip` 并将 `LeadInTime` 和 `LeadInHold` 临时设为 0
* `-offset=20` - 局部音频偏移（单位：毫秒），与 `Audio.Offset` 不同，此项对视频录制同样生效
* `-preciseprogress` - 以 1% 为步长输出录制渲染进度
* `-sPatch="{\"Cursor\":{\"CursorSize\":50}}"` - 使用传入的 JSON 字符串临时修补当前加载的配置（重载配置时仍会保留，方便第三方工具微调参数）

以下示例均可匹配到同一张谱面：

```bash
<可执行文件> -d="Overdrive" -tag=2 // 假设谱面库中只有一张名为 "Overdrive" 的难度

<可执行文件> -t="Brain Power" -d="Overdrive" -tag=2

<可执行文件> -t "Brain Power" -d Overdrive -tag 2

<可执行文件> -t="ain pow" -difficulty="rdrive" -tag=2

<可执行文件> -md5=59f3708114c73b2334ad18f31ef49046 -tag=2

<可执行文件> -id=933228 -tag=2
```

更多配置说明与淘汰赛用法请参阅 [Wiki](https://github.com/Wieku/danser-go/wiki)。

## 从源码构建

请先克隆本仓库或下载 `.zip` 源码包并解压。

#### 环境依赖

* 64 位 [Go](https://go.dev/dl/)，版本以 [go.mod](go.mod) 为准（当前为 Go `1.27.0`、工具链 `go1.27.2`；保持默认 `GOTOOLCHAIN=auto` 时，首次构建可由 Go 自动下载所需工具链）
* `gcc` / `g++`（Linux/Unix），Windows 请使用 [WinLibs](http://winlibs.com/) MSVCRT+POSIX（TDM-GCC 不可用，旧版 mingw-w64 已过时）
* OpenGL 开发库（通常随显卡驱动提供；在 Linux 服务器上构建可安装 `libgl1-mesa-dev`）
* `xorg-dev`、`libgtk-3` 与 `libgtk-3-dev`（Linux）

#### 编译与运行

进入源码目录后，首次运行或修改代码后执行：

```bash
go build
```

该命令会按 `go.mod` 解析（必要时下载）所需 Go 工具链并编译依赖。随后即可运行：

```bash
./danser-go <参数>
```

直接不带参数运行 `./danser-go` 将打开图形化启动器（但无法直接将回放文件拖放到可执行文件上预加载；如需拖放支持，请使用 `dist-linux.sh` / `dist-win.sh` 打包脚本构建）。

## 致谢与许可证

本软件由 Sebastian Krajewski ([@Wieku](https://github.com/Wieku)) 及各位[贡献者](https://github.com/Wieku/danser-go/graphs/contributors)共同开发。

除非另有说明，源代码均依据 GNU General Public License v3.0 协议分发。

第三方资源的完整致谢与许可证信息请参阅 [CREDITS.md](CREDITS.md)。
