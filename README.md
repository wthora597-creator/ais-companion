# AIS 本地伴侣

0.5.4 为 v0.6.0 完整产品发行前的核心功能冻结版，重点补齐长期运行稳定性、异常恢复与发行工程：统一 9 态可观测服务生命周期状态机与双端幂等启停/受控恢复；Android 合规后台保活、Deep Doze/网络切换去抖动恢复与零探活 6 层健康检查；精细化 HTTP 403 / RPC 7 错误分类与单点有界重试策略及脱敏重试遥测；双端应用内更新检查/下载/SHA-256 校验、Windows 多指纹证书轮转与断电恢复日志（`Update Journal`）、Android APK 签名与版本强检；以及冻结版 UI 业务契约与长期签名/上游维护规范。详见 [0.5.4 版本报告与验收记录](docs/0.5.4.md)、[独立 UI 业务接口对接文档](docs/ui-contract.md)、[正式发行签名与密钥迁移方案](docs/signing-and-migration.md) 与 [上游适配层与长期维护指南](docs/upstream-maintenance.md)。

0.5.3 在保留 0.5.2 全部 OpenAI 工具调用、结构化输出、思考签名与 Token 统计协议的基础上，升级为具备完整多账户独立管理与 v0.5.2→v0.5.3 自动加密迁移、有界 FIFO 请求调度器、动态模型可用性管理、统一代理配置（跟随系统/直连/HTTP/HTTPS/SOCKS5）、自定义本地监听端口热切换与回滚、统一 22 项中文错误目录与有界请求历史、Windows 系统托盘/当前用户开机自启，以及面向独立 UI 开发人员的双端统一业务接口的本地伴侣服务。详见 [0.5.3 版本报告与验收记录](docs/0.5.3.md) 与 [独立 UI 业务接口对接文档](docs/ui-contract.md)。

0.5.2 补齐 OpenAI 核心协议层以提升 SillyTavern / TauriTavern 实际预设兼容性：双端共享完整函数工具调用（`tools`、`tool_choice`、`parallel_tool_calls`、旧式 `functions`/`function_call`、UTF-8 安全流式参数分片、多轮工具结果合并与思考签名/轮次恢复）、结构化输出（`response_format` 含 `json_object` 与 `$defs`/`$ref` `json_schema`）、真实上游 Token `usage`（含 `stream_options.include_usage`）及准确的 `finish_reason`/异常终态映射。详见 [0.5.2 协议补全与兼容性报告](docs/0.5.2.md)。

0.5.1 在 0.5.0 真机实测基础上，放行现代 Chrome 导出的设备绑定 Cookie（含 `__Secure-1PSIDRTS`）并在导入弹窗、账户状态栏与诊断中给出醒目的短期失效提醒；同时修复 Android 10+ 后台 60 秒剪贴板自动清理被系统拒绝的问题，并为上游生成失败补充脱敏 RPC/HTTP 诊断码。详见 [0.5.1 更新说明与真机复验](docs/0.5.1.md)。

0.5.0 接通 Mag1cFall/AIStudio2API v0.3.16 的完整 SpiderMonkey WAA 在线链路，支持本机导入本人 Google AI Studio Cookie/会话文件、在线验证账户、拉取真实模型目录并在 SillyTavern / TauriTavern 中进行流式多轮对话。详见 [0.5.0 完整在线版说明与验收步骤](docs/0.5.0.md)。

0.4.0 增加本机账户导入、加密保存及 Mag 账户运行时的模拟传输验证。Windows x64 与 Android ARM64 开发包、校验、适用范围和真机步骤见 [0.4.0 本地账户集成验证](docs/0.4.0.md)。

0.3.0 正在推进账户接入。账户联调包可验证受本地测试会话保护的 `ais-session-fixture`，并继续提供 `ais-offline`。当前真实 Cookie 路线等待获准的接口和授权说明。 [0.3.0 账户联调](docs/0.3.0.md)

0.2.0 是四端离线候选版。Windows x64 和 Android ARM64 完整包使用 Mag1cFall/AIStudio2API v0.3.16 和 SpiderMonkey。`ais-offline` 启动时验证 SpiderMonkey，文本请求走 Mag Client 的编解码链并由进程内合成服务响应。0.2.0 已在一台实体 ARM64 Android 13 设备跑通连续离线请求、长历史、取消重试和核心启停。更多证据、候选版验收和待测项见 [0.2.0 验收记录](docs/0.2.0.md)。

| 路径 | 内容 |
|---|---|
| `internal/core` | 统一生成接口、Mag Client 装配与接收侧夹具 |
| `internal/localapi` | 环回监听、配对认证、模型发现、文本和 SSE、关闭屏障 |
| `internal/fixture`、`internal/receive` | 合成 wire 夹具和上一轮提取的 Mag 解码器 |
| `cmd/service`、`windows` | Windows 工作进程、WinForms 管理界面和当前用户安装/卸载 |
| `cmd/android`、`android` | c-shared JNI、原生 UI、前台服务和 Android Keystore |
| `extension` | SillyTavern 普通前端扩展 |
| `native`、`scripts` | 前轮复用探针、真宿主联调与构建脚本 |
| `evidence`、`dist` | 本轮原始证据与发行物哈希 |

## 运行

- Windows x64。解压 `ais-companion-windows-x64-0.2.0.zip`，运行 `AIS Companion.exe`，或执行 `Install.ps1` 安装到当前用户并创建开始菜单入口。`Uninstall.ps1` 可关闭已安装的伴侣并清理程序与本地账户数据，默认一并删除配对密钥。ZIP 是未签名的开发安装包。
- Android ARM64。安装 `ais-companion-android-arm64-mag-v3-debug.apk`，打开应用并点击「启动服务」。通知包含停止入口。Android x86_64 模拟器可使用 `ais-companion-android-x86_64-mag-v3-debug.apk`。两个 APK 均为本地开发签名。
- 两端使用相同的本地端点 `http://127.0.0.1:41891/v1`，模型 `ais-offline`。在伴侣应用复制配对密钥到同设备宿主的 Custom API Key 字段。详见 [宿主配置](docs/hosts.md)。
- 「离线测试账户」使用应用生成的虚拟会话，24 小时后到期，可退出和清除。离线生成可独立于测试账户运行。使用应用内「诊断」查看核心、请求与回收状态。Windows 一键保存到「文档 / AIS Companion」，Android 通过系统文件选择器保存。
- 普通提示词收到「本地响应🙂」。输入 `[ais-test:hold]` 可测试首片后取消，`[ais-test:quota]` 返回 429，`[ais-test:truncate]` 在首片后结束并发送一个错误终态。

## 构建和复验

以下在 Windows PowerShell 中执行。工具链只在开发机使用。

```powershell
python -X utf8 scripts/build.py windows --go <go.exe> --mingw <llvm-mingw-20261020-ucrt-x86_64>
python -X utf8 scripts/build.py android --go <go.exe> --sdk <sdk> --java <jdk21>
python -X utf8 scripts/build.py android --emulator
python -X utf8 scripts/build.py extension
python -X utf8 scripts/build.py source
python -X utf8 scripts/build.py checksums
go test -count=1 -v ./...
python -X utf8 scripts/smoke.py --port 41892
```

- Windows 使用 llvm-mingw 20261020 UCRT、Go 1.27.4、Windows 自带的 .NET Framework C# 编译器、固定 Mag Git 提交和发布资产。构建脚本校验 Git 版本及 SpiderMonkey/WebP 的 SHA-256，复用 R3 对照测试，已下载的工作树和依赖留在 `.work/`。Go 入口默认取本机 `~/go-sdk/go/bin/go.exe`，也可传参。固定编译器从 [llvm-mingw 发布页](https://github.com/mstorsjo/llvm-mingw/releases/tag/20261020) 取得。固定版本 Go 自动解析受校验的工具链。
- Android 使用 Go 1.26.6、NDK r28c、SDK 平台 36、Build Tools 36.0.0、JDK 21。构建脚本使用本地开发密钥，并验证 APK 签名、ZIP 16 KiB 对齐和 ELF program header。复用已生成的调试 keystore 才能覆盖升级同一测试包。
- Android 模拟器验证使用 API 35 Google APIs x86_64 镜像，镜像同时声明 ARM64 翻译 ABI。可用 `adb install -r --abi arm64-v8a dist/ais-companion-android-arm64-debug.apk`，再运行 `python scripts/build.py android-test`、`adb install -r .work/android/test.apk` 和 `adb shell am instrument -w -r app.ais.local.companion.test/app.ais.local.companion.OfflineProbe`。单独的 instrumentation APK 与同一开发密钥签名，无需修改产品 APK。测试应返回 `INSTRUMENTATION_CODE: -1`。测试机上的连续请求和撤销会重置该原型的测试配对。
- 固定 Mag Linux ARM64 静态库的 Android 链接负例以 `python scripts/build.py probe-android-runtime` 复验。独立原生引擎 configure 入口见 `scripts/android-spidermonkey.sh`。
- 完整 Mag 和 SpiderMonkey 独立 Bionic 链接、APK 打包与启动探针见 [Android 原生构建](docs/android-native.md)。
- 在干净 Windows 测试用户执行 `pwsh -File scripts/windows-ui-test.ps1` 可复验安装、界面启停、DPAPI 和卸载。该测试占用固定端口 41891。
- Windows ST 用未改的 1.19.1 和隔离 data root。安装 ST 依赖后运行 `node server.js --dataRoot <isolated-profile> --port 18751 --browserLaunchEnabled false`。设 `ST_PROBE_DATA`、`PROBE_CHROMIUM`、`NODE_PATH`（含 Playwright），运行 `node scripts/st-test.cjs`。
- Windows TT 用未改的 2.5.1 官方 portable 产物和独立数据目录。测试专用 WebView2 CDP 仅在隔离 Windows 测试进程开到环回端口 19235，运行 `node scripts/tt-test.cjs`。在 TT 的原生弹窗核对并同意本次虚拟端点 `127.0.0.1:41893`。测试结束后退出该 TT 进程。日常启动无须开启调试。
- Android ST 后端使用原版 1.19.1，Termux 下使用 Node 24.22.3。先更新 Termux 的依赖，启动隔离的 ST data root 并将扩展解压至该 profile。将 `native/st/android-st.mjs` 和 `native/st/android-st-check.sh` 分别复制为 `/sdcard/Download/ais-android-st.mjs` 和 `/sdcard/Download/ais-android-st-check.sh`。在 Termux 运行后者并粘贴同一模拟器的测试配对密钥，脚本以隐藏终端输入读取，向真实 ST 后端发起测试并将结果保存到 Downloads。
- Android TT 使用官方 2.5.1 ARM64 APK、Custom 连接与临时聊天。本机配对后在聊天中发送普通文本，再分别发送 `[ais-test:hold]` 并点击停止、发送 `[ais-test:quota]` 检查错误。

查看 [0.2.0 验收、性能和真机清单](docs/0.2.0.md)、[安装和更新](docs/updates.md) 及 [0.1.0 架构与历史证据](docs/prototype.md)。
