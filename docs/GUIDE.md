# AIS 本地伴侣 1.3.0 使用教程

第一次使用建议先跑通离线对话，再接入自己的 Google 账号。已经在用旧版的用户先看[升级与回退](#upgrade)。

| 我的环境 | 从哪里开始 |
| --- | --- |
| Windows 电脑，希望关闭 AI Studio 标签页后继续续期 | [桌面版与浏览器扩展](#browser) |
| Android 里的 Termux 酒馆 | [Termux 安装](#termux) |
| Windows、Linux、macOS 上的 SillyTavern，希望随酒馆启动 | [服务端插件](#server) |
| Android 上的 TauriTavern | [独立 APK](#android) |
| 伴侣已经启动 | [填写连接参数，发第一条消息](#connect) |

在**运行酒馆后端的设备**上选一种方式启动伴侣。例如手机浏览器访问电脑上的 SillyTavern，伴侣就装在电脑上。不要同时让桌面版和服务端插件占用同一端口。

<a id="browser"></a>
## Windows 桌面版与浏览器保活

1. 下载 [Windows x64 完整包](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-windows-x64-1.3.0.zip)，将整个 ZIP 解压到一个准备长期保留的目录。不要只拖出 EXE。若系统提示缺少运行环境，安装 [.NET 10 Desktop Runtime x64](https://dotnet.microsoft.com/download/dotnet/10.0) 和 [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)。
2. 打开 `AIS Companion.exe`，在「首页」点「启动服务」。只想确认酒馆能否连上时，可以直接跳到[离线自检](#connect)。
3. 在日常使用的浏览器配置中登录自己的 [Google AI Studio](https://aistudio.google.com/)，确认能进入对话页。回到伴侣的「账号」页，找到「浏览器扩展持续保活」。安装按钮会提供本地文件和操作指引，最后一步需要在浏览器里完成。

**授权之前**　扩展有权访问 Google 网站及登录 Cookie，并向本机伴侣同步会话。只在可信的电脑与浏览器配置中加载。希望把工作账号和私人账号隔开时，建议单独建立浏览器配置，只登录要导入的账号。

### Chrome 和 Edge

1. 点「安装 Chrome/Edge 扩展」。Chrome 地址栏输入 `chrome://extensions/`，Edge 输入 `edge://extensions/`。
2. 打开「开发者模式」或「开发人员模式」，点「加载已解压的扩展程序」。
3. 选择完整包里的 **`extensions/chrome-edge` 文件夹**。选到能看到 `manifest.json` 的这一层。保留这个文件夹，移动或删除它会影响下次加载。[Chrome 官方步骤](https://developer.chrome.com/docs/extensions/get-started/tutorial/hello-world)

### Firefox 正式版

1. 点「安装 Firefox 扩展」。在 Firefox 地址栏输入 `about:debugging#/runtime/this-firefox` 并回车。
2. 在「此 Firefox」中点「临时载入附加组件」，选 **`extensions/firefox/manifest.json` 文件**。看到扩展出现在「临时扩展」列表后，可关闭调试页。
3. **每次完全退出 Firefox 再打开，都要重新执行前两步**。本版没有 Mozilla 签名，直接双击随包的 XPI 可能被拒绝。请保留签名验证开启。[Mozilla 临时安装说明](https://extensionworkshop.com/documentation/develop/temporary-installation-in-firefox/)

Firefox 只有默认容器支持周期同步，其他容器可手动导入。需要长期后台运行且不想每次重载时，优先用 Chrome 或 Edge。

### 导入账号并检查续期

1. 回到「账号」。如果状态一直是「等待扩展连接」，确认服务、浏览器和刚才装扩展的用户配置都已打开。
2. 显示已连接后点「从浏览器一键导入」，也可以点扩展弹窗的「导入浏览器账号」。核对识别出的账号，选择要使用的账号，停用不希望参与请求的账号。
3. 点「立即免开网页续期」，查看同步时间与结果。以后可关闭 AI Studio 标签页，保持浏览器和伴侣运行。默认约每 30 分钟尝试一次。自动启动浏览器默认关闭。系统休眠、浏览器退出、Google 要求重新登录时，续期可能中断。

**多账号行为**　回复开始前遇到 401 时，伴侣可尝试恢复登录。遇到 429 时默认允许改用其他已启用账号重试，同一段对话内容可能因此发给另一个账号。若要求隔离，请关闭额度自动切换或只启用一个账号。回复已经开始后不会自动换号续写。停用只影响请求分配，同一浏览器会话内的账号仍可能同步。要停止同步，请在对应浏览器配置里停用或移除扩展，必要时退出 Google 登录。

<a id="termux"></a>
## Android 上的 Termux 酒馆

先停止 SillyTavern，备份 `config.yaml` 和现有 `plugins/ais-companion/`，包括隐藏的 `.data/`。在 Termux 的 `$HOME` 下运行酒馆，避免共享存储 `/sdcard` 阻止执行。

先下载本版脚本并阅读内容。

```bash
curl -fL https://raw.githubusercontent.com/wthora597-creator/ais-companion/v1.3.0/scripts/install-termux.sh -o install-ais-130.sh
cat install-ais-130.sh
```

确认路径后执行，下面假定酒馆在 `$HOME/SillyTavern`。

```bash
ST_DIR="$HOME/SillyTavern" AIS_VERSION=1.3.0 bash install-ais-130.sh
```

脚本会下载并校验安装包，替换插件目录，迁回原有 `.data/`，备份并修改配置以启用服务端插件。ARM64 可提前下载[内置引擎 ZIP](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-android-arm64-1.3.0.zip)，自行校验后在上面命令的 `bash` 前加 `LOCAL_ZIP="$HOME/ais-companion-st-server-plugin-android-arm64-1.3.0.zip"`。本地文件模式需保证路径与实际文件一致。

重新启动酒馆，到下一节第 3 步打开控制台。

<a id="server"></a>
## SillyTavern 服务端插件

1. 停止酒馆，下载 [Windows x64 内置引擎包](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-windows-amd64-1.3.0.zip) 或 [轻量包](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-server-plugin-1.3.0.zip)。将 ZIP 中的 `ais-companion` 目录解压到酒馆根目录的 `plugins/` 下，确认入口是 `plugins/ais-companion/index.mjs`。
2. 备份并编辑酒馆根目录的 `config.yaml`，将已有的 `enableServerPlugins` 设为 `true`。这会允许酒馆执行服务端插件代码，请检查目录内其他插件的来源。
3. 启动酒馆并用管理员账号登录。在酒馆地址后加 `/api/plugins/ais-companion/ui`，例如 `http://127.0.0.1:8000/api/plugins/ais-companion/ui`。按实际端口调整。
4. 内置包可直接启动。轻量包先点「一键下载安装」，等引擎就绪再启动。Linux 与 macOS 分别提供 x64 和 ARM64。离线安装可在[发布页](https://github.com/wthora597-creator/ais-companion/releases/tag/v1.3.0)下载对应的 `ais-service-平台-1.3.0.gz`，校验、解压并去掉版本后缀，按 [binaryName](../server-plugin/engine-manifest.json) 放入 `plugins/ais-companion/bin/`。例如 Linux x64 的文件名是 `ais-service-linux-amd64`。在 Linux、macOS、Termux 下给对应可执行文件 `chmod 755` 权限，再重启酒馆。
5. 在「账号」导入自己的会话，回到「首页」启动服务并复制连接信息。托管模式可按需开启自动启动或请求唤醒。

<a id="android"></a>
## Android 独立应用

下载 [ARM64 v15 APK](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-android-arm64-mag-v15-debug.apk)。本版使用调试签名。安装后打开「AIS 本地伴侣」，在「账号」导入自己的会话，回到「首页」启动服务。允许前台服务通知，遇到切后台后断开时再检查系统电池限制。使用 TauriTavern 时保留伴侣在后台运行。

### 手动导入与隐私

浏览器持续保活是 Windows 桌面版功能。其他方式可在「账号」使用本人已有的 Cookie JSON、Playwright `storage_state.json`、Netscape `cookies.txt` 或会话文本。设备绑定会话可能提前过期，必要时在原浏览器重新登录后更新。不要把会话文件上传给在线转换网站或发到群里。

Windows 使用当前用户的 DPAPI，Android 使用 Keystore，服务端插件使用本机密钥保护凭据。导出的原文件、剪贴板、历史备份需要自行保护。在线对话会发送给 Google。不要公开监听端口、配对密钥、Cookie 或插件数据目录。

<a id="connect"></a>
## 连接 SillyTavern 或 TauriTavern

从伴侣「首页」分别点「复制地址」和「复制密钥」。在酒馆「API 连接」中按下表填写。

| 项目 | 填什么 |
| --- | --- |
| API / 来源 | `Chat Completion` → `Custom (OpenAI-compatible)` |
| 服务器地址 | 默认 `http://127.0.0.1:41891/v1`，以首页为准，只保留一个 `/v1` |
| Custom API Key | 伴侣生成的连接密钥，切勿粘贴 Google Cookie |
| 流式传输 | 建议开启 |

点击「连接」。TauriTavern 首次弹出端点授权时，先核对主机和端口。若酒馆已有其他自定义服务，请先保存原连接配置。

1. **验证本机链路**。选择 `ais-offline`，发一句「你好」。收到「本地响应🙂」说明酒馆已经能通过本机接口聊天。这一步不能验证 Google 登录和额度。
2. **验证在线账号**。确认「账号」中有可用账号，在酒馆刷新模型列表，选择账号可用的 Gemini 模型，再发一条短消息。在线请求会使用该账号的额度。

**可选的酒馆前端扩展**　将[前端扩展包](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/ais-companion-st-extension-1.3.0.zip)解压到当前酒馆用户目录的 `extensions/` 中，确认文件位于 `extensions/ais-companion/manifest.json`。刷新酒馆，打开扩展面板。托管模式能打开控制台和启停服务，独立模式可通过「检测服务」和「配置本地连接」辅助填写。它与 Windows 浏览器保活扩展用途不同，不能单独提供模型服务。

<a id="upgrade"></a>
## 从旧版升级与回退

- **Windows**　退出旧程序及后台服务，保留旧目录和本机账号数据。将新 ZIP 完整解压到另一个目录，手动启动新 EXE。确认版本、账号和连接正常后再改快捷方式。本次提供便携 ZIP，勿拿它当作签名自动更新包。保留旧版本期间不要同时运行两份服务。
- **浏览器**　逐一处理使用过的浏览器配置。Chrome / Edge 若仍指向旧目录，先移除旧扩展，再加载新目录并检查设置。Firefox 重新选择新目录的清单。新版把 Cookie 比较值留在内存，启动时会清理当前扩展存储中的旧比较缓存，无法清理其他配置或历史备份。若怀疑曾泄露，请在 Google 账号安全设置中撤销相关会话。
- **服务端插件**　停止酒馆，备份插件目录和自定义的 `AIS_PLUGIN_DATA_DIR`。手动升级时替换程序文件并保留 `.data/`，不要混用不同版本的引擎。失败时停服，恢复备份的目录和配置。前端扩展另行替换并刷新页面。
- **Android**　v15 与本仓库 1.2.0 v14 已核对为同一签名证书，尚未真机验证覆盖升级。优先直接更新，提示签名冲突时先核对旧包来源，避免卸载丢失数据。

### 校验下载

在下载目录用 PowerShell 执行 `Get-FileHash .\ais-companion-windows-x64-1.3.0.zip -Algorithm SHA256`，或在 Termux / Linux 使用 `sha256sum 文件名`，macOS 使用 `shasum -a 256 文件名`。逐字比对 [SHA256SUMS-1.3.0](https://github.com/wthora597-creator/ais-companion/releases/download/v1.3.0/SHA256SUMS-1.3.0) 中同名文件的值。不一致时先停止安装并重新下载。

## 常见问题

| 现象 | 先检查 |
| --- | --- |
| 浏览器一直未连接 | 桌面服务是否已经启动，扩展是否启用，是否打开了正确配置，Firefox 重启后是否重新加载 |
| 酒馆连接失败或本机返回 401 | 核对后端和伴侣是否同机，重新复制当前实例的地址和密钥，检查端口占用 |
| 离线能聊，在线提示 `reauth_required` | 在原浏览器确认 AI Studio 可用，然后更新登录。若网络变化，先查「网络」页和系统代理 |
| 429 或切换后仍失败 | 检查模型和账号额度，等待恢复。自动切换需要其他已启用且可用的账号 |
| 控制台 403 或 `engine_not_installed` | 使用管理员登录，确认已安装对应平台引擎 |
| Termux 报 `not_executable` | 确认文件在 Termux 内部存储，核对可执行权限 |

仍有问题时到「诊断」页导出报告。分享前自行检查并删去账号、密钥、网络地址和聊天内容。更多细节见[审查与验证记录](1.3.0-review.md)。
