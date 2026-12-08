# AIS 本地伴侣

**v1.1.0 正式版**在保留完整的 **Windows 桌面端、Android 移动端（ARM64 APK）与 SillyTavern 前端扩展**基础上，正式推出 **全平台零依赖 SillyTavern 服务端插件（`server-plugin/`）**——在 Windows、Linux、macOS 与 Android Termux（免安装独立 APK）上直接随酒馆托管原生 SpiderMonkey WAA 引擎，提供常驻轻网关 + Single-Flight 请求懒唤醒、AES-256-GCM 本地加密凭据库、内嵌矿花未来主义 Web 控制台（`/api/plugins/ais-companion/ui`）、Android Termux 软保活与按请求 `termux-wake-lock`、SHA-256 强校验引擎自动下载与离线 `bin/` 免联网直放，以及双模自适应 SillyTavern 前端扩展（托管模式支持局域网/远程安全管理，独立模式无缝兼容桌面端与 APK）。

## 快速导航

- 用户上手与排障教程：[使用教程（1.1.0）](docs/GUIDE.md)
- 本版本详细报告与验收记录：[1.1.0 版本报告与验收记录](docs/1.1.0.md)
- 历史版本报告：[1.0.0 三端统一 UI 重构报告](docs/1.0.0.md)
- 统一设计系统规范：[Mineral Bloom Futurism 设计规范](design-system/mineral-bloom.md)
- 独立 UI 对接契约：[独立 UI 业务接口对接文档](docs/ui-contract.md)
- 安装、签名更新与卸载：[安装、更新和卸载](docs/updates.md)
- 正式发行签名与迁移规划：[正式发行签名与密钥迁移方案](docs/signing-and-migration.md)
- 上游依赖与长期维护：[上游适配层与长期维护指南](docs/upstream-maintenance.md)
- 酒馆宿主配置与原生构建参考：[宿主配置](docs/hosts.md)、[Android 原生构建](docs/android-native.md)

## 版本演进

- **1.1.0**（当前正式版）：新增零运行时依赖 **SillyTavern 服务端插件**（`server-plugin/`，支持 Windows / Linux / macOS / Android Termux 免 APK 运行），内置常驻 `127.0.0.1` 轻网关与 Single-Flight 请求懒唤醒、空闲休眠、Termux 按请求 `termux-wake-lock` 软保活、AES-256-GCM 加密凭据库（`master.key` + `vault.enc.json`）、SHA-256 强校验引擎下载器与 `bin/` 离线直放，以及复用同一套 React 单文件控制台的 Web 宿主桥接；**SillyTavern 前端扩展**升级为双模自动识别（优先托管模式并支持非环回局域网控制与管理员边界隔离，无服务端插件时无损回退独立模式）；**Windows 桌面端与 Android v13 APK** 同步升级至 `1.1.0` 并保持同签名无损覆盖升级；新增 3 平台本地实编 `.gz` 引擎产物与 GitHub Actions 6 平台 CI 自动构建发布工作流（并预留 `android-x86_64`，见 `.github/workflows/release-server-plugin.yml`）。详见 [1.1.0 版本报告](docs/1.1.0.md)。
- **1.0.0**：建立跨三端统一设计系统 `design-system/`（Mineral Bloom Futurism / 矿花未来主义）；Windows 桌面端重构为 React 19 + TypeScript + Vite 单文件嵌入 + `.NET 10` WebView2 单文件宿主；Android 移动端重构为 Kotlin + Jetpack Compose Material 3 与原生 Canvas 仿生图形；SillyTavern 扩展重构为宿主主题自适应、零全局污染的轻量面板。详见 [1.0.0 版本报告](docs/1.0.0.md)。
- **0.5.5**：修复 WAA/BotGuard 因硬编码 `UTC` 导致的 403（按出口自动探测并规范地区时区与语言、拒绝裸 `UTC`、支持刷新/403 重试热切节点自愈、脱敏诊断新增 `account_environment`）。详见 [0.5.5 版本报告](docs/0.5.5.md)。
- **0.5.4**：9 态生命周期状态机、Android 合规保活与 Doze 恢复、6 层零探活健康检查、403/RPC 7 细粒度分类与有界重试遥测、双端应用内更新与断电恢复日志、冻结版 UI 契约与发行审计门禁。详见 [0.5.4 版本报告](docs/0.5.4.md)。
- **0.5.3**：多账户独立加密管理与自动迁移、有界 FIFO 请求队列、动态模型可用性管理、统一代理配置、自定义本地端口热切换、Windows 系统托盘与开机自启。详见 [0.5.3 版本报告](docs/0.5.3.md)。
- **0.5.2**：OpenAI 核心协议补全（流式工具调用、`response_format` 结构化输出、`thought_signature`、真实 Token `usage` 与 `finish_reason`）。详见 [0.5.2 协议报告](docs/0.5.2.md)。
- **0.5.1**：放行现代 Chrome 设备绑定 Cookie（含 `__Secure-1PSIDRTS`）并给出短期失效提醒、修复 Android 10+ 剪贴板清理与脱敏诊断码。详见 [0.5.1 更新说明](docs/0.5.1.md)。
- **0.5.0**：接通 Mag1cFall/AIStudio2API v0.3.16 的完整 SpiderMonkey WAA 在线链路。详见 [0.5.0 说明](docs/0.5.0.md)。
- 早期里程碑：[0.4.0 本地账户集成](docs/0.4.0.md)、[0.3.0 账户联调](docs/0.3.0.md)、[0.2.0 离线候选版](docs/0.2.0.md)、[0.1.0 原型架构](docs/prototype.md)。

## 目录结构

| 路径 | 内容 |
|---|---|
| `server-plugin` | 零运行时依赖 SillyTavern 服务端插件（Node.js ESM、AES-256-GCM 加密库、常驻轻网关与懒唤醒、引擎校验下载器、Termux WakeLock、内嵌单文件 Web 控制台与 77 项单元测试） |
| `design-system` | 跨端统一设计令牌（`tokens.json`）、仿生图形语法（`bionic-symbols.json`）与生成脚本 |
| `desktop-ui` | React 19 + TypeScript + Vite 单文件控制面板工程（同时服务于 Windows WebView2 宿主与 ST 服务端插件 Web 宿主） |
| `internal/core` | 统一生成接口、Mag Client 装配、出口环境探测、重试策略、多账户与代理拨号核心 |
| `internal/localapi` | 环回监听、配对认证、有界 FIFO 调度、9 态生命周期、健康检查、更新引擎与 SSE |
| `internal/fixture`、`internal/receive` | 合成离线夹具与接收侧对照解码器 |
| `cmd/service`、`windows` | 原生工作进程（Windows / Linux / Android Termux / macOS）、`.NET 10` WebView2 单文件宿主（`windows/desktop`）、共享控制器与安装/更新/卸载脚本 |
| `cmd/android`、`android` | c-shared JNI 桥接、Jetpack Compose Material 3 界面（`android/app`）、前台保活服务、Keystore 加密与 APK 校验器 |
| `extension` | SillyTavern 双模前端扩展（自动识别托管服务端插件 / 独立桌面或 APK 伴侣、自定义本地端口同步与状态检测） |
| `native`、`scripts`、`.github` | 上游 Mag 覆盖层、多平台构建脚本（Windows / Linux / Android JNI & Termux PIE / macOS）、发行审计门禁与 GitHub Actions 发布工作流 |
| `evidence`、`dist` | 脱敏验收证据与发行产物校验清单（`SHA256SUMS` / `SHA256SUMS-1.1.0`） |

## 运行与交付产物（1.1.0）

- **SillyTavern 服务端插件（推荐全平台 / Termux 免 APK）**：
  - 轻量跨平台包：`ais-companion-st-server-plugin-1.1.0.zip`（约 173 KB，零 npm 依赖，解压至 ST 的 `plugins/ais-companion/` 并在 `config.yaml` 开启 `enableServerPlugins: true` 后重启 ST 即可）。启动后访问 `/api/plugins/ais-companion/ui` 打开完整控制面板，支持从 GitHub Release 自动下载并校验当前平台 `.gz` 引擎，或将引擎手动放入 `plugins/ais-companion/bin/` 离线即用。
  - Android Termux 离线全量包与一键安装脚本：`ais-companion-st-server-plugin-android-arm64-1.1.0.zip`（已内置 `bin/ais-service-android-arm64`，解压即用无需额外联网下载引擎，免装独立 APK）；推荐使用 [scripts/install-termux.sh](scripts/install-termux.sh) 一键安装（兼容酒馆自启动 Termux 的 `Failsafe` 会话，自动找酒馆目录、校验解压并开启 `enableServerPlugins: true`，全程免动文件管理器，详见 [使用教程](docs/GUIDE.md)）。
  - 单文件原生引擎（确定性 `mtime=0` `.gz`）：本机已实编并回填 SHA-256 的 3 平台包为 `ais-service-windows-amd64-1.1.0.gz`、`ais-service-android-arm64-1.1.0.gz`、`ais-service-linux-amd64-1.1.0.gz`；其余平台（`linux-arm64`、`darwin-arm64`、`darwin-amd64`）由 GitHub Actions（`.github/workflows/release-server-plugin.yml`）在打 `v1.1.0` 标签时构建并发布至同一 Release 供插件按 `SHA256SUMS-1.1.0` 强校验拉取。
- **Windows x64 独立桌面端**：解压 `ais-companion-windows-x64-1.1.0.zip`，可直接便携运行单文件 `AIS Companion.exe`（需系统内置 Edge WebView2 运行时与 .NET 10 Desktop Runtime，Windows 11 默认自带 WebView2），或运行 `Install.ps1` 安装到当前用户并注册开始菜单快捷方式与 `ais-companion://open`；已安装 `0.4.0–1.0.0` 的用户可通过 `Update.ps1` 执行运行中优雅关闭、多指纹证书轮转与带断电恢复日志的安全更新；`Uninstall.ps1` 可关闭伴侣并清理程序与本地数据。当前开发发行包为未商业代码签名的测试安装包，正式签名迁移方案见 [签名与迁移方案](docs/signing-and-migration.md)。
- **Android ARM64 独立客户端**：安装 `ais-companion-android-arm64-mag-v13-debug.apk`（`versionName=1.1.0`，`versionCode=13`，16 KiB ELF/ZIP 对齐，同本地开发密钥签名，支持从 `0.4.0–1.0.0` 同签名无损覆盖升级并自动保留/迁移账户与配对密钥）。打开应用导入账户后在「01 枢纽」点击「启动服务」，通知栏常驻并支持停止入口；建议在系统电池设置中设为不限制后台电量。
- **SillyTavern 前端扩展（双模）**：解压 `ais-companion-st-extension-1.1.0.zip` 至用户目录 `extensions/ais-companion/`（或直接从 [ais-companion-st-extension](https://github.com/wthora597-creator/ais-companion-st-extension) 安装/更新），自动继承当前酒馆深浅主题，启动时自动探测 `/api/plugins/ais-companion/meta` 切换「托管模式」（支持非环回局域网安全启停与打开内嵌控制台）或「独立模式」（兼容桌面端/APK 环回端点）。
- **在线账户、安全边界与离线自检**：支持导入本人 Google AI Studio 凭据（Playwright `storage_state.json`、Cookie-Editor JSON、Netscape `cookies.txt` 或单行 `Cookie:` 请求头，上限 256 KiB），并在本机加密保存（Windows DPAPI / Android Keystore / ST 服务端插件 AES-256-GCM 独立加密库），绝不上传第三方或写入诊断报告。默认监听严格环回端点 `http://127.0.0.1:41891/v1`（支持 `1024-65535` 热切换与回滚）、统一代理模式（跟随系统 / 直连 / HTTP / HTTPS / SOCKS5）、有界 FIFO 队列及内置 `ais-offline` 离线自检模型，详细步骤见 [使用教程](docs/GUIDE.md)。

## 构建和复验

以下构建与门禁命令主要在 Windows PowerShell 中执行（Android Mag JNI `.so`、Android Termux ARM64 PIE 与 Linux x64 原生引擎在 Linux / WSL2 中构建；macOS 原生引擎在 GitHub Actions `macos-*` Runner 中构建）。

```powershell
# 1. Windows x64 完整构建（含 Go -race 测试、Mag 生命周期回归、design-system、desktop-ui 与 .NET 10 单文件打包）
python -X utf8 scripts/build.py windows --go <go.exe> --mingw <llvm-mingw-20261020-ucrt-x86_64>

# 2. Android ARM64 Mag 原生库构建（Linux / WSL2，NDK r30）与 Jetpack Compose APK v13 打包（Windows）
# bash scripts/build-android-mag.sh <ndk-r30> <deps> <moz-obj> <out/libais-1.1.0-arm64.so> aarch64
python -X utf8 scripts/build.py android --go <go.exe> --sdk <sdk> --java <jdk21> --mag-library .work/out/libais-1.1.0-arm64.so

# 3. 多平台原生引擎确定性 .gz 压缩与 engine-manifest.json SHA-256 回填
# Linux / WSL2 原生引擎编译参考：
#   bash scripts/build-service-android.sh <ndk-r30> <deps> <moz-obj> dist/engines-1.1.0/ais-service-android-arm64 aarch64
#   bash scripts/build-service-linux.sh <goroot> <work-dir> dist/engines-1.1.0/ais-service-linux-amd64 amd64
python -X utf8 scripts/build.py engine-gz --platform windows-amd64 --binary dist/windows-1.1.0/ais-service.exe --update-manifest
python -X utf8 scripts/build.py engine-gz --platform android-arm64 --binary dist/engines-1.1.0/ais-service-android-arm64 --update-manifest
python -X utf8 scripts/build.py engine-gz --platform linux-amd64 --binary dist/engines-1.1.0/ais-service-linux-amd64 --update-manifest

# 4. ST 服务端插件、ST 前端扩展、源码归档、校验和与发行审计门禁
python -X utf8 scripts/build.py server-plugin --skip-ui-build --bundle-platform android-arm64 --bundle-binary dist/engines-1.1.0/ais-service-android-arm64
python -X utf8 scripts/build.py extension
python -X utf8 scripts/build.py source
python -X utf8 scripts/build.py checksums
python -X utf8 scripts/build.py audit-release --require-artifacts

# 5. 核心测试、服务端插件全套单测与烟雾回归
npm --prefix server-plugin test
go test -race -count=1 ./internal/... ./cmd/service
python -X utf8 scripts/smoke.py --service dist/windows-1.1.0/ais-service.exe --port 41894
pwsh -File scripts/windows-v054-test.ps1
pwsh -File scripts/windows-update-test.ps1 -BaselineVersion 1.0.0 -CandidateVersion 1.1.0 -Live
pwsh -File scripts/windows-ui-test.ps1 -PackageDirectory dist/windows-1.1.0
pwsh -File scripts/windows-v053-test.ps1 -PackageDirectory dist/windows-1.1.0
```

### 工具链说明

- **ST 服务端插件链**：仅需 Node.js `>=18.18.0`（零运行时第三方 npm 依赖，`node --test` 执行 77 项单元与集成测试）；控制台页面由 `desktop-ui` 构建为单文件 `index.html` 并同步至 `server-plugin/ui/index.html`；原生引擎在 Linux / WSL2 下由 `scripts/build-service-android.sh`（NDK r30 PIE 可执行文件，零 `libc++_shared.so`）与 `scripts/build-service-linux.sh`（静态 musl 或 glibc）编译，macOS 引擎由 `scripts/build-service-macos.sh` 在 GitHub Actions `macos-14` / `macos-15-intel` 编出。
- **Windows 完整链**：Go 1.27.4 + llvm-mingw 20261020 UCRT（[llvm-mingw 发布页](https://github.com/mstorsjo/llvm-mingw/releases/tag/20261020)）+ Node.js / pnpm（构建 `desktop-ui` 单文件前端）+ `.NET 10 SDK`（发布单文件 WebView2 宿主 `AIS Companion.exe`），锁定 Mag `v0.3.16`、SpiderMonkey `v158.0.1-aistudio2api.2` 与 `libwebp` `v1.6.0-aistudio2api.1` 的 Git 提交号及发布资产 SHA-256。构建工作树与依赖缓存在 `.work/`；`scripts/build.py windows` 会先跑通 Go 竞态测试与 Mag 离线生命周期测试，再生成 `dist/ais-companion-windows-x64-1.1.0.zip`（加 `--legacy-ui` 可回退至传统 WinForms 编译）。
- **Android Mag 完整链**：Go 1.27.4 + NDK r30（`scripts/build-android-mag.sh` 静态链接 Bionic SpiderMonkey 与 `libwebp` 并强制断言所有 `PT_LOAD` 对齐 `0x4000` 且零 `libc++_shared.so` 依赖）+ JDK 21 + Gradle 8.7（AGP 8.5.2 / Kotlin 2.0.21 / Jetpack Compose）+ Android SDK 平台 36 / Build Tools 36.0.0（`scripts/build.py android` 打包并校验 ELF Machine/16 KiB 对齐、ZIP 16 KiB 对齐与本地开发密钥 v2/v3 签名）。复用 `.work/android/debug.jks` 可保证同签名覆盖升级。详情见 [Android 原生构建](docs/android-native.md)。
- **离线便携回退链（可选）**：纯 Go（`go.mod` 基线 `go 1.26.6`）可直接运行无 CGO 便携版测试；`scripts/build.py android` 在不传 `--mag-library` 时可构建轻量离线接收侧夹具 APK，`scripts/build.py probe-android-runtime` 用于复验上游 Linux ARM64 静态库在 Bionic 下的链接负例。

### 专项验收与真宿主联调

- **发行门禁**：`python -X utf8 scripts/build.py audit-release --require-artifacts` 自动校验版本全链路一致（Go 核心、桌面端程序集/清单/常量、`Install.ps1`、前端扩展清单、服务端插件 `package.json` 零依赖与 `engine-manifest.json` 哈希一致、`server-plugin/ui/index.html` 与 `desktop-ui/dist/index.html` 字节一致、文档与默认 APK Manifest/DEX/签名/16 KiB 对齐）、ZIP/payload 内容一致、校验和一致以及零凭据/私钥/Keystore/`.data`/`master.key`/`vault.enc.json` 泄漏。
- **ST 服务端插件测试**：`npm --prefix server-plugin test` 覆盖 7 个测试套件共 77 项测试（平台探测、AES-256-GCM 加密与防篡改、WakeLock 引用计数与安全超时、引擎 SHA-256 强校验下载与代理隧道、Single-Flight 懒唤醒与零缓冲 SSE 流、多用户管理员权限边界、双模前端扩展与真实 `ais-service.exe` 冒烟闭环）。
- **Windows / Android / 宿主回归**：详见 [1.1.0 版本报告](docs/1.1.0.md) 与 [宿主配置](docs/hosts.md)。
