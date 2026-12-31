# AIS 本地伴侣 1.3.0

在运行酒馆的设备上启动伴侣，用已有的 Google AI Studio 账号连接 SillyTavern 或 TauriTavern。支持流式聊天、图片输入和工具调用。

**[下载 1.3.0](https://github.com/wthora597-creator/ais-companion/releases/tag/v1.3.0) · [安装和连接教程](docs/GUIDE.md) · [更新说明](docs/1.3.0.md) · [工程验证记录](docs/1.3.0-review.md)**

## 我该下载哪个包？

| 使用场景 | 下载 | 说明 |
| --- | --- | --- |
| Windows 上希望自动续期、管理多个 Google 账号 | [Windows x64 桌面版](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-windows-x64-1.3.0.zip) | 内含 Chrome、Edge 和 Firefox 扩展。先解压整个目录 |
| 想让服务跟着 Windows 酒馆运行 | [Windows x64 内置引擎插件](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-windows-amd64-1.3.0.zip) | 无需同时运行桌面版 |
| Android 用 Termux 运行 SillyTavern | [Termux ARM64 内置引擎插件](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-android-arm64-1.3.0.zip) | 免装 APK，可离线安装引擎 |
| Android 用 TauriTavern 或需要独立应用 | [Android ARM64 APK](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-android-arm64-mag-v15-debug.apk) | v15 调试签名，与 1.2.0 v14 的发布证书相同 |
| Linux、macOS 或自选引擎 | [轻量服务端插件](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-1.3.0.zip) | 首次在管理页选择「一键下载安装」 |
| 想在 SillyTavern 页面操作伴侣 | [酒馆前端扩展](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-extension-1.3.0.zip) | 可选，需搭配上面一种服务 |

## Windows 新版怎么用

1. 运行 `AIS Companion.exe`，在「首页」点「启动服务」。前往「账号」页，选择「安装 Chrome/Edge 扩展」或「安装 Firefox 扩展」。
2. Chrome / Edge 选择解压后的 `extensions/chrome-edge` **文件夹**。Firefox 使用「临时载入附加组件」，选 `extensions/firefox/manifest.json` **文件**。Firefox 退出重启后需再次加载，保留签名验证开启。[详细步骤与路径](docs/GUIDE.md#browser)
3. 在同一浏览器配置中登录 [AI Studio](https://aistudio.google.com/)，确认可用后点「从浏览器一键导入」。登录完成后可关闭 AI Studio 标签页，保持浏览器后台运行。
4. 在「首页」复制接口地址和连接密钥，填入酒馆的 OpenAI 兼容连接。可先用 `ais-offline` 检查接口，再切换到账号实际可用的模型。[连接示例](docs/GUIDE.md#connect)

**账号与隐私**　保活扩展需要 Google 网站权限，可读取登录 Cookie。仅在可信设备使用。额度切换默认开启，可能把尚未开始输出的同一请求交给另一个已启用账号。需要隔离个人、工作账号时，请关闭自动切换或仅启用一个账号。升级时也要[更新浏览器扩展](docs/GUIDE.md#upgrade)。

## 致谢

特别感谢 [ve-Wu](https://github.com/ve-Wu) 开发并授权本项目整合 [ais-companion-keepalive 的保活与多账号实现](https://github.com/ve-Wu/ais-companion-keepalive/commit/94c16e814a6366477966742129b51ef4a28c14b4)。Windows 版的浏览器后台续期、同浏览器多账号识别、账号启停以及回复开始前的登录恢复与额度切换均基于这份工作。1.3.0 在此基础上补充了凭据处理、宿主隔离、安装更新和回归验证。

感谢 [Mag1cFall](https://github.com/Mag1cFall) 和 [AIStudio2API](https://github.com/Mag1cFall/AIStudio2API) 项目提供上游引擎与原生运行时构建支持。感谢 [SillyTavern](https://github.com/SillyTavern/SillyTavern) 和 TauriTavern 社区。依赖来源与许可见 [第三方声明](THIRD_PARTY_NOTICES.md)。

## 开发与核验

[源码包](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-source-1.3.0.zip) · [SHA-256 校验清单](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/SHA256SUMS-1.3.0) · [上游维护](docs/upstream-maintenance.md) · [Android 构建](docs/android-native.md) · [安装与更新](docs/updates.md) · [UI 契约](docs/ui-contract.md) · [1.2.0 历史报告](docs/1.2.0.md)

Windows 构建使用 Go 1.27.4、LLVM-MinGW、.NET 10、Node 和 pnpm。完整构建参数见 [Windows 工作流](.github/workflows/build-windows-desktop.yml)，复验步骤及局限见 [审查记录](docs/1.3.0-review.md)。
