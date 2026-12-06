# AIS 本地伴侣

**v1.0.0 正式版**完成 **Windows 桌面端、Android 移动端与 SillyTavern 扩展**三端统一视觉语言与现代 UI 架构重构——以 **Mineral Bloom Futurism / 矿花未来主义**（灰黑哑光陶瓷、舒俱来紫、柔性一体成型与功能化仿生符号体系）重塑全端交互体验，并完整保留经 v0.5.x 全链路打磨的在线 SpiderMonkey WAA 运行时、出口地区时区/语言自动探测与热切自愈、9 态服务生命周期、Android 合规保活与 Deep Doze 恢复、6 层零探活健康检查、有界 FIFO 队列及双端硬件级加密与安全更新体系。

## 快速导航

- 用户上手与排障教程：[使用教程（1.0.0）](docs/GUIDE.md)
- 本版本详细报告与验收记录：[1.0.0 版本报告与验收记录](docs/1.0.0.md)
- 统一设计系统规范：[Mineral Bloom Futurism 设计规范](design-system/mineral-bloom.md)
- 独立 UI 对接契约：[独立 UI 业务接口对接文档](docs/ui-contract.md)
- 安装、签名更新与卸载：[安装、更新和卸载](docs/updates.md)
- 正式发行签名与迁移规划：[正式发行签名与密钥迁移方案](docs/signing-and-migration.md)
- 上游依赖与长期维护：[上游适配层与长期维护指南](docs/upstream-maintenance.md)
- 酒馆宿主配置与原生构建参考：[宿主配置](docs/hosts.md)、[Android 原生构建](docs/android-native.md)

## 版本演进

- **1.0.0**（当前正式版）：建立跨三端统一设计系统 `design-system/`（Mineral Bloom Futurism / 矿花未来主义）；Windows 桌面端重构为 React 19 + TypeScript + Vite 单文件嵌入 + `.NET 10` WebView2 单文件宿主（保留完整 DPAPI / 托盘 / 自启 / 热更新逻辑与宽中窄三态自适应）；Android 移动端重构为 Kotlin + Jetpack Compose Material 3 与原生 Canvas 仿生图形（支持竖屏底栏 / 横屏左侧导航轨自适应与全量 6 层诊断/代理/模型矩阵能力）；SillyTavern 扩展重构为宿主主题自适应、零全局污染的轻量面板。详见 [1.0.0 版本报告](docs/1.0.0.md)。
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
| `design-system` | 三端统一设计令牌（`tokens.json`）、仿生图形语法（`bionic-symbols.json`）与跨端生成脚本 |
| `desktop-ui` | Windows 桌面端 React 19 + TypeScript + Vite 单文件前端工程（5 级页面与 WebView2 桥接） |
| `internal/core` | 统一生成接口、Mag Client 装配、出口环境探测、重试策略、多账户与代理拨号核心 |
| `internal/localapi` | 环回监听、配对认证、有界 FIFO 调度、9 态生命周期、健康检查、更新引擎与 SSE |
| `internal/fixture`、`internal/receive` | 合成离线夹具与接收侧对照解码器 |
| `cmd/service`、`windows` | Windows 工作进程、`.NET 10` WebView2 单文件宿主（`windows/desktop`）、共享控制器与安装/更新/卸载脚本 |
| `cmd/android`、`android` | c-shared JNI 桥接、Jetpack Compose Material 3 界面（`android/app`）、前台保活服务、Keystore 加密与 APK 校验器 |
| `extension` | SillyTavern 宿主自适应前端扩展（含自定义本地端口同步与状态检测） |
| `native`、`scripts` | 上游 Mag 覆盖层、构建门禁、发行审计、压测与真实宿主回归脚本 |
| `evidence`、`dist` | 脱敏验收证据与发行产物校验清单（`SHA256SUMS`） |

## 运行与交付产物（1.0.0）

- **Windows x64**：解压 `ais-companion-windows-x64-1.0.0.zip`，可直接便携运行单文件 `AIS Companion.exe`（需系统内置 Edge WebView2 运行时与 .NET Desktop Runtime，Windows 11 默认自带 WebView2），或运行 `Install.ps1` 安装到当前用户并注册开始菜单快捷方式与 `ais-companion://open`；已安装 `0.4.0–0.5.5` 的用户可通过 `Update.ps1` 执行运行中优雅关闭、多指纹证书轮转与带断电恢复日志的安全更新；`Uninstall.ps1` 可关闭伴侣并清理程序与本地数据。当前开发发行包为未商业代码签名的测试安装包，正式签名迁移方案见 [签名与迁移方案](docs/signing-and-migration.md)。
- **Android ARM64**：安装 `ais-companion-android-arm64-mag-v12-debug.apk`（`versionName=1.0.0`，`versionCode=12`，16 KiB ELF/ZIP 对齐，同本地开发密钥签名，支持从 `0.4.0–0.5.5` 同签名无损覆盖升级并自动保留/迁移账户与配对密钥）。打开应用导入账户后在「01 枢纽」点击「启动服务」，通知栏常驻并支持停止入口；建议在系统电池设置中设为不限制后台电量。
- **SillyTavern 扩展**：解压 `ais-companion-st-extension-1.0.0.zip` 至用户目录 `extensions/ais-companion/`（或直接从 [ais-companion-st-extension](https://github.com/wthora597-creator/ais-companion-st-extension) 安装/更新），自动继承当前酒馆深浅主题，支持检测伴侣在线、恢复与重新认证状态，同步自定义本地端口并一键填写 Custom 连接。
- **在线账户与多账户管理**：支持导入本人 Google AI Studio 凭据（Playwright `storage_state.json`、Cookie-Editor JSON、Netscape `cookies.txt` 或单行 `Cookie:` 请求头，上限 256 KiB），并在本机加密保存（Windows DPAPI / Android Keystore），绝不上传第三方或写入诊断报告。支持多账户独立管理、重命名、手动切换与单模型可用性控制；放行现代 Chrome 导出的设备绑定 Cookie（含 `__Secure-1PSIDRTS`）并持续提示约 2 小时可能失效。
- **自定义本地端口与代理**：两端默认监听严格环回端点 `http://127.0.0.1:41891/v1`（仅 `127.0.0.1`），支持 `1024-65535` 自定义本地端口热切换与失败回滚，支持统一代理模式（跟随系统 / 直连 / HTTP / HTTPS / SOCKS5，代理凭据加密存储）以及有界 FIFO 请求队列。在伴侣复制配对密钥粘贴至同设备酒馆的 Custom API Key 即可使用，详细步骤见 [使用教程](docs/GUIDE.md)。
- **离线调试模式与诊断导出**：在未导入真实账户或排查连通性时，可直接使用内置 `ais-offline` 模型（普通提示返回「本地响应🙂」，`[ais-test:hold]` 测试首片后取消，`[ais-test:quota]` 返回 429，`[ais-test:truncate]` 测试异常截断）及虚拟「离线测试账户」（`ais-session-fixture`，24 小时有效期）。应用内「05 断层 → 导出脱敏诊断」可导出生命周期、6 层健康检查、出口环境与重试遥测快照（Windows 保存到「文档 / AIS Companion」，Android 通过系统文件选择器保存）。

## 构建和复验

以下构建与门禁命令主要在 Windows PowerShell 中执行（Android Mag 原生 `.so` 编译在 Linux / WSL2 中使用 NDK r30 执行）。

```powershell
# 1. Windows x64 完整构建（含 Go -race 测试、Mag 生命周期回归、design-system、desktop-ui 与 .NET 10 单文件打包）
python -X utf8 scripts/build.py windows --go <go.exe> --mingw <llvm-mingw-20261020-ucrt-x86_64>

# 2. Android ARM64 Mag 原生库构建（Linux / WSL2，NDK r30）与 Jetpack Compose APK 打包（Windows）
# bash scripts/build-android-mag.sh <ndk-r30> <deps> <moz-obj> <out/libais.so> aarch64
python -X utf8 scripts/build.py android --go <go.exe> --sdk <sdk> --java <jdk21> --mag-library <out/libais.so>

# 3. ST 扩展、源码归档、校验和与发行审计门禁
python -X utf8 scripts/build.py extension
python -X utf8 scripts/build.py source
python -X utf8 scripts/build.py checksums
python -X utf8 scripts/build.py audit-release --require-artifacts

# 4. 核心测试、烟雾与 Windows 专项回归
go test -race -count=1 ./internal/... ./cmd/service
python -X utf8 scripts/smoke.py --service dist/windows-1.0.0/ais-service.exe --port 41892
pwsh -File scripts/windows-v054-test.ps1
pwsh -File scripts/windows-update-test.ps1 -BaselineVersion 0.5.5 -CandidateVersion 1.0.0 -Live
pwsh -File scripts/windows-ui-test.ps1 -PackageDirectory dist/windows-1.0.0
pwsh -File scripts/windows-v053-test.ps1 -PackageDirectory dist/windows-1.0.0
```

### 工具链说明

- **Windows 完整链**：Go 1.27.4 + llvm-mingw 20261020 UCRT（[llvm-mingw 发布页](https://github.com/mstorsjo/llvm-mingw/releases/tag/20261020)）+ Node.js / pnpm（构建 `desktop-ui` 单文件前端）+ `.NET 10 SDK`（发布单文件 WebView2 宿主 `AIS Companion.exe`），锁定 Mag `v0.3.16`、SpiderMonkey `v158.0.1-aistudio2api.2` 与 `libwebp` `v1.6.0-aistudio2api.1` 的 Git 提交号及发布资产 SHA-256。构建工作树与依赖缓存在 `.work/`；`scripts/build.py windows` 会先跑通 Go 竞态测试与 Mag 离线生命周期测试，再生成 `dist/ais-companion-windows-x64-1.0.0.zip`（加 `--legacy-ui` 可回退至传统 WinForms 编译）。
- **Android Mag 完整链**：Go 1.27.4 + NDK r30（`scripts/build-android-mag.sh` 静态链接 Bionic SpiderMonkey 与 `libwebp` 并强制断言所有 `PT_LOAD` 对齐 `0x4000` 且零 `libc++_shared.so` 依赖）+ JDK 21 + Gradle 8.7（AGP 8.5.2 / Kotlin 2.0.21 / Jetpack Compose）+ Android SDK 平台 36 / Build Tools 36.0.0（`scripts/build.py android` 打包并校验 ELF Machine/16 KiB 对齐、ZIP 16 KiB 对齐与本地开发密钥 v2/v3 签名）。复用 `.work/android/debug.jks` 可保证同签名覆盖升级。详情见 [Android 原生构建](docs/android-native.md)。
- **离线便携回退链（可选）**：纯 Go（`go.mod` 基线 `go 1.26.6`）可直接运行无 CGO 便携版测试；`scripts/build.py android` 在不传 `--mag-library` 时可构建轻量离线接收侧夹具 APK，`scripts/build.py probe-android-runtime` 用于复验上游 Linux ARM64 静态库在 Bionic 下的链接负例。

### 专项验收与真宿主联调

- **发行门禁**：`python -X utf8 scripts/build.py audit-release --require-artifacts` 自动校验版本全链路一致（Go 核心、桌面端程序集与常量、`Install.ps1`、扩展清单、文档与默认 APK Manifest/DEX/签名/16 KiB 对齐）、ZIP/payload 内容一致、校验和一致以及零凭据/私钥/Keystore 泄漏。
- **Windows 专项回归**：
  - `pwsh -File scripts/windows-v054-test.ps1`：验证断电恢复日志（`Update Journal`）、多指纹证书轮转、实时工作进程 6 层健康检查、网络状态恢复、事件序号与更新状态。
  - `pwsh -File scripts/windows-update-test.ps1 -BaselineVersion 0.5.5 -CandidateVersion 1.0.0 -Live`：验证运行中升级自动优雅关闭并恢复服务、错误指纹/篡改/降级/坏 worker 预检拒绝、交换失败回滚与运行中卸载。
  - `pwsh -File scripts/windows-ui-test.ps1`：验证桌面端启停、DPAPI v2 账户恢复、仅环回 TCP 零 UDP 与脱敏诊断导出（占用端口 `41891`）。
  - `pwsh -File scripts/windows-v053-test.ps1`：验证 DPAPI v1→v2 迁移、多账户 CRUD、加密代理、HKCU 开机自启与端口热切换。
- **Android 实机探针**：使用 `python -X utf8 scripts/build.py android-test` 构建同签名测试 APK（`.work/android/test.apk`），安装后通过 `adb shell am instrument -w -r -e mode v054-stability app.ais.local.companion.test/app.ais.local.companion.OfflineProbe` 复验幂等启停、6 层健康检查、JNI 并发、网络恢复与 APK 校验器（返回 `INSTRUMENTATION_CODE: -1`）。
- **Windows ST / TT 真宿主联调**：
  - SillyTavern（隔离 data root，端口 `18751`）：设置 `ST_PROBE_DATA`、`PROBE_CHROMIUM`、`NODE_PATH`（含 Playwright）后运行 `node scripts/st-test.cjs`（默认指向 `dist/windows-1.0.0/ais-service.exe`）。
  - TauriTavern 2.5.1 portable（隔离数据目录，测试专用环回 CDP 端口 `19235`）：运行 `node scripts/tt-test.cjs` 并在原生弹窗确认本地测试端点 `127.0.0.1:41893`。
- **Android ST / TT 真宿主联调**：Android ST 在 Termux 下启动并解压扩展，可配合 `native/st/android-st.mjs` 与 `native/st/android-st-check.sh` 复验；Android TT 使用官方 ARM64 APK 连接 `http://127.0.0.1:41891/v1` 完成配对与聊天验证。
