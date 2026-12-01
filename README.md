# AIS 本地伴侣

[下载离线原型工件](https://github.com/wthora597-creator/ais-companion/releases/tag/v0.1.0-prototype) · [四轮研究与复现材料](research/研究结果索引.md) · [第三方许可及对应源码](THIRD_PARTY_NOTICES.md)

0.1.0 是面向四端联调的离线原型。Windows 和 Android x86_64 运行固定的 Mag1cFall/AIStudio2API v0.3.16 `Client.Generate` 和 SpiderMonkey。Android ARM64 交付经过模拟器验证的 JNI 接收侧联调包，以及用于进一步验收的完整引擎诊断包。ARM64 诊断包完成了 Bionic 链接及安装，在 x86_64 模拟器的 ARM 翻译层中启动崩溃。所有模型输出都是合成文本。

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

- Windows x64。解压 `ais-companion-windows-x64-prototype.zip`，可直接运行同目录下的 `AIS Companion.exe`。可选执行同目录的 `Install.ps1`，安装到当前用户、创建开始菜单入口和 `ais-companion://open`。关闭窗口和服务后执行 `Uninstall.ps1`，默认删除配对密钥。原型 ZIP 未做发行签名。
- Android ARM64 联调。安装 `ais-companion-android-arm64-debug.apk`，打开应用并点击「启动服务」。通知含停止入口。双 ABI 接收侧 APK 也可供 x86_64 模拟器使用。
- Android 完整引擎。x86_64 模拟器使用 `ais-companion-android-x86_64-mag-debug.apk`。ARM64 完整引擎工件 `ais-companion-android-arm64-mag-debug.apk` 用于排障和真机复验，当前 ARM 翻译模拟器测试在初始化前触发 SIGILL。
- 两端使用相同的本地端点 `http://127.0.0.1:41891/v1`，模型 `ais-offline`。在伴侣应用复制配对密钥到同设备宿主的 Custom API Key 字段。详见 [宿主配置](docs/hosts.md)。
- 普通提示词收到「本地响应🙂」。输入 `[ais-test:hold]` 可测试首片后取消，`[ais-test:quota]` 返回 429，`[ais-test:truncate]` 在首片后结束并发送一个错误终态。原型仅使用合成内容和配对令牌。

## 构建和复验

以下在 Windows PowerShell 中执行。工具链只在开发机使用。

```powershell
python -X utf8 scripts/build.py windows --go <go.exe> --mingw <llvm-mingw-20261020-ucrt-x86_64>
python -X utf8 scripts/build.py android --go <go.exe> --sdk <sdk> --java <jdk21>
python -X utf8 scripts/build.py android --emulator
python -X utf8 scripts/build.py extension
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

查看 [架构、安全、验证矩阵和预算](docs/prototype.md) 及 [离线更新和卸载验证](docs/updates.md)。
