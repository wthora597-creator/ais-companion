# AIS 本地伴侣（1.1.0）使用教程

**AIS 本地伴侣**在你的本机运行，通过你本人的 Google AI Studio 账户凭据直连 AI Studio，并在本机环回地址（默认 `http://127.0.0.1:41891/v1`，支持自定义本地端口）提供标准 OpenAI 兼容接口，供同设备上的 **SillyTavern（ST）** 或 **TauriTavern（TT）** 聊天使用。

> **1.1.0 正式版亮点**：
> 1. **新增全平台 SillyTavern 服务端插件（零 npm 依赖）**：在 Windows、Linux、macOS 以及 **Android Termux（无需再安装独立 APK）** 上直接作为酒馆服务端插件运行！提供常驻轻网关 + Single-Flight 请求懒唤醒、空闲休眠省内存、Termux 按请求 `termux-wake-lock` 软保活、内嵌完整 Web 控制面板（`/api/plugins/ais-companion/ui`）、SHA-256 强校验引擎自动下载与 `bin/` 离线直放。
> 2. **双模 SillyTavern 前端扩展**：自动识别是否已安装服务端插件——检测到插件即进入「托管模式」（支持手机/平板经局域网或 Tailscale 访问同机酒馆时直接启停与打开控制台，非管理员自动隐藏控件）；未安装插件时无缝回退「独立模式」配合 Windows 桌面端或 Android APK 使用。
> 3. **既有双端同步升级**：Windows x64 桌面端（Mineral Bloom React 19 + `.NET 10` WebView2）与 Android ARM64 APK（`v13` Jetpack Compose，同签名覆盖升级）同步升级至 `1.1.0`。

> **安全说明**：你的 Google Cookie / 会话文件与代理认证信息仅加密保存在本机（Windows DPAPI / Android Keystore / 服务端插件 AES-256-GCM 独立加密库 `master.key` + `vault.enc.json`），绝不上传到任何第三方服务器，也不会泄露给酒馆聊天日志或写入诊断报告。**请勿将自己的 Cookie 或插件 `.data/` 目录分享给他人。**

---

## 一、准备工作

### 1. 准备网络环境
- 伴侣需要直连 Google AI Studio（`aistudio.google.com` 等域名）。
- **Windows / macOS / Linux**：如访问 Google 需要代理，开启代理软件的**系统代理**或 **TUN 模式**即可，伴侣默认自动跟随系统代理；也可在 **「04 拓扑」** 手动配置 HTTP / HTTPS / SOCKS5 代理。
- **Android（Termux 服务端插件或独立 APK）**：开启手机上的 VPN / 代理软件（TUN 模式或本地 HTTP/SOCKS5 代理）；伴侣支持在 **「04 拓扑」** 手动配置上游代理，或跟随系统网络切换自动恢复。

### 2. 导出本人 Google AI Studio 凭据（任选其一）
用浏览器登录 [Google AI Studio](https://aistudio.google.com/) 并确认能正常打开对话页后，导出以下任意一种格式（大小上限 256 KiB）：
- **Cookie-Editor 等扩展导出的 JSON**（推荐，导出 `.json` 文件或复制全部 JSON）
- **Playwright `storage_state.json`**
- **Netscape `cookies.txt`**
- **单行 `Cookie:` 请求头文本**（需包含 `__Secure-1PSID`、`SAPISID`、`__Secure-1PAPISID`、`__Secure-3PAPISID`）

> **设备绑定会话说明**：现代 Chrome 导出的 Cookie 常含设备绑定字段 `__Secure-1PSIDRTS`。伴侣会**直接放行导入并显示提醒**，但此类会话绑定原浏览器设备，通常约 **2 小时后可能失效**，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 AI Studio 后导出普通会话。

---

## 二、选择部署方式并启动伴侣

下载地址（GitHub Release v1.1.0）：https://github.com/wthora597-creator/ais-companion/releases/tag/v1.1.0

### 方式 A（推荐）：SillyTavern 服务端插件（Windows / Linux / macOS / Android Termux 免 APK）

适用场景：希望伴侣随 SillyTavern 自动启停、不想额外维护独立窗口或 Android 独立 APK、或需要在 Linux 服务器 / macOS / Android Termux 上一站式管理。

> **多用户权限说明**：若启用了 SillyTavern 多用户模式，仅**管理员账户**可访问伴侣管理面板与控制接口，普通用户会自动收到 403 提示且无法操作服务或读取配置。

#### 1. 一键安装（Android Termux / Linux / macOS 推荐，全程免动文件管理器）

> **无需打开文件管理器（MT 管理器等）**：一键脚本会自动找到酒馆目录、下载对应平台安装包并做 `SHA256SUMS-1.1.0` 强校验、解压至 `plugins/ais-companion/`（覆盖升级时自动保留 `.data/` 加密凭据）、自动赋可执行权限（`chmod 755`），并自动备份和修改 `config.yaml` 开启 `enableServerPlugins: true`。**跑完脚本后不需要再去文件管理器手动解压或改配置文件。**

1. **打开可用命令行（兼容被酒馆一键自启动脚本占用的 Termux）**：
   - 如果你的 Termux 一打开就自动启动酒馆或弹出菜单：在 Termux 屏幕**最左侧向右滑**拉出侧边栏 → **长按**底部的 **`NEW SESSION`** → 选择 **`Failsafe`**（跳过自启动脚本进入干净终端）；也可以按 `Ctrl + C` 退回命令行。
   - 粘贴并执行以下一行命令（Android ARM64 会自动下载内置原生引擎的离线全量包）：
     ```bash
     export PATH="/data/data/com.termux/files/usr/bin:$PATH"; curl -fsSL https://raw.githubusercontent.com/wthora597-creator/ais-companion/main/scripts/install-termux.sh | bash
     ```
   - 常用环境变量（仅在需要时加在 `bash` 前）：
     - 酒馆在冷门自定义路径（脚本未自动扫到）：`... | ST_DIR="$HOME/SillyTavern" bash`
     - 使用 GitHub 下载加速前缀：`... | GH_PROXY=https://gh-proxy.com/ bash`
     - 使用本地已下载 ZIP 离线安装：`LOCAL_ZIP=/path/to/ais-companion-st-server-plugin-android-arm64-1.1.0.zip bash scripts/install-termux.sh`
2. **跑完脚本后，剩下 4 步即可开始聊天（全部在浏览器完成）**：
   1. **重启 Termux / 酒馆**：彻底关闭 Termux 再重新打开，让酒馆重新读取 `config.yaml` 并加载服务端插件。
   2. **浏览器进控制台导入 Cookie 并启动**：
      - 打开 `http://127.0.0.1:8000/api/plugins/ais-companion/ui`（如果酒馆端口不是 `8000` 或通过局域网访问，替换为你的酒馆地址）。
      - 在 **「02 凭据」** 粘贴或导入本人 Google AI Studio Cookie（手机需保持 VPN / 代理开启，或在 **「04 拓扑」** 配置代理）。
      - 切回 **「01 枢纽」** 点击 **「启动服务」**，等待状态变为在线就绪后点击 **「复制配对密钥」**。
   3. **在酒馆连接**：切到酒馆 **「API 连接」**，选择 `Chat Completion` → `Custom (OpenAI-compatible)`，地址填 `http://127.0.0.1:41891/v1`，API Key 粘贴刚才复制的**配对密钥**（不是 Google Cookie），开启流式输出并刷新选择 Gemini 模型（详见下方 [第三节](#三连接酒馆)）。
      - *可选更省事*：在酒馆网页 **「扩展 → 安装扩展」** 粘贴 `https://github.com/wthora597-creator/ais-companion-st-extension` 安装配套前端扩展，之后可直接在酒馆扩展面板里一键打开控制台、复制配对密钥和填入本地连接。
   4. **设置后台保活（建议）**：在手机系统设置里将 **Termux** 设为 **「不限制后台电量」**，防止锁屏后被系统杀掉。

#### 2. 手动安装（Windows 或自行解压离线包时使用）

> 仅手动安装时需要自己修改 `config.yaml` 和解压文件；使用上方一键脚本可跳过本节。

1. **开启服务端插件支持**：编辑 SillyTavern 根目录下的 `config.yaml`，确保存在：
   ```yaml
   enableServerPlugins: true
   ```
2. **解压插件包（两种包任选）**：
   - **通用轻量包（约 173 KB，零 npm 依赖）**：
     1. 下载 `ais-companion-st-server-plugin-1.1.0.zip`，解压到 SillyTavern 根目录的 `plugins/` 下，确保路径结构为 `plugins/ais-companion/index.mjs`、`plugins/ais-companion/package.json`。
     2. 重启 SillyTavern（Node.js 需 `>= 18.18.0`，无需执行 `npm install`）。
     3. 浏览器打开 `http://<你的酒馆地址>/api/plugins/ais-companion/ui`，在「01 枢纽 / 引擎状态」点击 **「下载原生引擎」**——插件会自动按平台拉取对应 `ais-service-<platform>-1.1.0.gz` 并基于 `SHA256SUMS-1.1.0` 做严格 SHA-256 校验与原子解压安装（自动遵循「04 拓扑」的 HTTP / SOCKS5 代理）。
   - **离线直放 / Android Termux 免联网全量包**：
     - **Android Termux 手动安装**可下载 `ais-companion-st-server-plugin-android-arm64-1.1.0.zip`，解压至 `plugins/` 使二进制位于 `plugins/ais-companion/bin/ais-service-android-arm64`（确保 `chmod 755`），重启 ST 即刻就绪，无需额外联网下载引擎。
     - 其他平台如需离线安装：下载对应平台的 `ais-service-<platform>-1.1.0.gz`，解压出原生可执行文件放入 `plugins/ais-companion/bin/`（文件名与 `engine-manifest.json` 的 `binaryName` 一致，如 `ais-service-windows-amd64.exe`、`ais-service-linux-amd64`、`ais-service-android-arm64`），非 Windows 平台执行 `chmod 755` 即可。也可通过环境变量 `AIS_SERVICE_BINARY=/path/to/ais-service` 指定自定义路径。
3. **导入凭据并启动**：重启酒馆后打开 `http://<你的酒馆地址>/api/plugins/ais-companion/ui`，在 **「02 凭据」** 导入 Google AI Studio Cookie，切回 **「01 枢纽」** 启动服务并复制配对密钥。

#### 3. Android Termux 免 APK 软保活与 WakeLock 指南
在 Android Termux 中运行 SillyTavern + 伴侣服务端插件时，**无需再安装独立 Android APK**：
1. **将酒馆与插件放在 Termux 内部可执行目录（`$HOME`）**：切勿把插件数据目录或 `bin/` 放在 `/sdcard`（外部存储挂载为 `noexec`，会导致原生引擎无法执行；若需自定义数据路径可设置 `AIS_PLUGIN_DATA_DIR=$HOME/.ais-companion-data`）。
2. **建议启用 Termux WakeLock 支持**：在手机安装 Termux 后，如系统存在 `termux-wake-lock` / `termux-wake-unlock` 命令，插件会自动探测并在 **「04 拓扑 → 服务托管与移动端保活」** 提供三种模式：
   - `auto`（默认推荐）：仅在生成请求活跃期间自动获取唤醒锁，请求全部结束后延迟 15 秒自动释放（并内置 20 分钟最长持有保护，避免异常耗电）。
   - `always`：服务运行期间持续保持唤醒锁（适合长时间挂后台对话）。
   - `off`：关闭自动唤醒锁。
3. **请求懒唤醒与空闲休眠**：
   - 默认开启「请求懒唤醒（`lazyWakeEnabled`）」——即使你开启了「空闲休眠（如设为 10 分钟）」让 SpiderMonkey 引擎休眠释放内存，伴侣常驻环回轻网关仍在 `127.0.0.1:41891` 待命；下次酒馆发消息时会自动单飞（Single-Flight）唤醒引擎并透明流式返回。
4. **系统电量白名单**：仍建议在 Android 系统设置中将 **Termux** 设为「不限制后台电池用量」，防止锁屏后 Android 一次性杀死整个 Termux 进程。

---

### 方式 B：Windows（x64）独立桌面端

1. 解压 `ais-companion-windows-x64-1.1.0.zip`：
   - **便携运行**：直接双击 `AIS Companion.exe`（Windows 11 默认自带 WebView2；如提示缺少 .NET 10 Desktop Runtime 按系统提示安装即可）。
   - **安装到当前用户**（可选，会创建开始菜单快捷方式并注册 `ais-companion://open`）：右键使用 PowerShell 运行 `Install.ps1`。
   - **从旧版升级**：已安装 `0.4.0–1.0.0` 的用户可使用 `Update.ps1` 原地升级（支持运行中自动优雅关闭并恢复服务，保留全部加密账户、配对密钥与代理/端口配置）。
2. 在 **「02 凭据」** 导入/管理多账户，在 **「04 拓扑」** 可按需调整端口、FIFO 队列、代理与托盘/自启。
3. 回到 **「01 枢纽」** 点击 **「启动服务」**，等待活动账户变为 **「在线就绪（已获取 N 个模型）」**，并复制 **配对密钥**（剪贴板 60 秒后自动清空）。

---

### 方式 C：Android（ARM64）独立 APK

> 若你已经在 Android 上使用 Termux 运行 SillyTavern，可优先采用上面的「方式 A（ST 服务端插件）」免装独立 APK；若你使用 **TauriTavern Android 原版** 或偏好独立 App 前台通知常驻保活，可继续使用本 APK。

1. 安装 `ais-companion-android-arm64-mag-v13-debug.apk`（允许安装未知来源应用；如装过 `0.4.0–1.0.0` 同签名测试版可直接覆盖，旧账户与配对密钥会自动迁移并保留）。
2. 打开「AIS 本地伴侣」，切至底部 **「02 凭据」** 导入会话文件或粘贴 Cookie。
3. 切回 **「01 枢纽」** 点击 **「启动服务」**，允许通知权限；建议在系统电池设置中设为**不限制后台电量**。
4. 等待状态变为 **「运行正常」** 且活动账户验证就绪，点击 **「复制」** 获取配对密钥。横屏使用时自动切换为左侧陶瓷导航轨。

---

## 三、连接酒馆

> 伴侣服务（或服务端插件）与酒馆后端必须运行在**同一台设备**上。若使用 ST 服务端插件，你的手机/平板浏览器即使通过局域网或 Tailscale 访问远程 ST 页面，ST 后端与伴侣仍处于同一台机器的 `127.0.0.1` 上，可正常通信。

### 核心连接参数（通用）

| 配置项 | 填写内容 |
|---|---|
| API 类型 | `Chat Completion` |
| Source（来源） | `Custom (OpenAI-compatible)` |
| Custom Endpoint（API 地址） | `http://127.0.0.1:41891/v1`（若修改过端口，替换为自定义端口） |
| Custom API Key（密钥） | 伴侣中复制的**配对密钥**（不是 Google Cookie） |
| 流式输出（Streaming） | **开启** |
| 模型（Model） | 刷新后选择真实模型（如 `gemini-2.5-pro`、`gemini-2.5-flash` 等） |

---

### 1. SillyTavern（ST）接入（含双模配套扩展）

1. **安装随附的扩展 ZIP**：
   - 将 `ais-companion-st-extension-1.1.0.zip` 解压到 ST 用户目录，使 `manifest.json` 位于 `extensions/ais-companion/`；也可在 ST「安装扩展」中直接填入仓库地址 `https://github.com/wthora597-creator/ais-companion-st-extension`。
   - 刷新 ST 页面，展开顶部 **「扩展」→「AIS 本地伴侣」**。
2. **双模自动识别**：
   - **托管模式（已安装 ST 服务端插件）**：扩展自动读取插件运行状态、当前端口与引擎安装状态，即使通过局域网 IP 访问酒馆也能直接点击 **「启动服务」/「停止服务」**、**「打开完整控制台」**、**「复制配对密钥」** 与 **「配置本地连接」**。
   - **独立模式（使用 Windows 桌面端或 Android APK）**：扩展保持既有环回直连行为；若改过端口，请在 **「本地端口」** 填入新端口并点击 **「应用端口」**，再点 **「检测服务」** 与 **「配置本地连接」**。
   - *（如果之前已有其他 Custom 配置，扩展会安全提示并保留原配置，此时请手动按上表填写。）*
3. **填入配对密钥并选模型**：
   - 切到 ST 顶部 **「API 连接」** 面板，把伴侣的 **配对密钥** 粘贴到 `Custom API Key`。
   - 点击 **「连接」**，在模型下拉框刷新并选择真实 Gemini 模型，即可开始流式聊天。

### 2. TauriTavern（TT）接入

1. 打开 TT（Windows 或 Android 原版）的 **「API 连接」**，选择 `Chat Completion` → `Custom (OpenAI-compatible)`。
2. 地址填写 `http://127.0.0.1:41891/v1`（若修改过端口则填对应端口），API Key 粘贴伴侣的 **配对密钥**，点击 **「连接」**。
3. 首次连接若弹出 TT 原生端点授权提示，核对地址为 `127.0.0.1:<端口>` 后确认同意。
4. 刷新模型列表，选择真实 Gemini 模型并开启流式输出，即可聊天。

> **离线快速自检**：在未导入账户或排查连通性时，可先选内置模型 `ais-offline` 发任意中文；若流式返回「本地响应🙂」，说明酒馆与伴侣的本地连接完全正常。

---

## 四、日常操作与运行状态说明

- **重启自动恢复与懒唤醒**：关闭或重启伴侣/酒馆后，账户与设置均从本机加密存储自动恢复；ST 服务端插件在开启自动启动或请求懒唤醒时，无需手动反复启动。
- **网络恢复中（`network_recovering`）**：当设备切换 Wi-Fi / 蜂窝网络 / VPN、切换系统代理，或从 Windows 休眠 / Android Deep Doze 唤醒时，伴侣会自动释放失效连接并执行去抖动恢复。
- **需要重新认证（`reauth_required`）**：当上游明确返回 Cookie 失效、会话过期或账户/地区受限时，伴侣会精准进入 `reauth_required` 状态并停止后台自动重试（绝不死循环请求）。此时请在浏览器重新登录 AI Studio 导出最新 Cookie 并重新导入，或检查网络出口地区与账户权限。
- **模型目录与冷却管理（`03 矩阵`）**：在「03 矩阵」可按关键字筛选、切换可见性、查看单模型状态与重置限流冷却，再回酒馆刷新模型列表。
- **6 层健康诊断与导出（`05 断层`）**：排查异常或反馈问题时，在「05 断层」可查看 L1–L6 零探活健康矩阵、出口环境、最近请求遥测与错误诊断解释，并点击 **「导出诊断报告」**（Windows 保存到「文档 / AIS Companion」，Android 通过系统文件选择器保存，ST 服务端插件通过浏览器直接下载脱敏 JSON）。报告**已严格脱敏，绝不包含 Google Cookie、配对密钥、代理密码或聊天内容**。
- **退出并清除账户**：在「02 凭据」点击 **「退出并清除全部本机账户」** 会立即终止当前生成、关闭引擎并删除加密凭据与运行时缓存。
- **卸载（Windows / 服务端插件）**：Windows 安装版可运行程序目录下的 `Uninstall.ps1`；ST 服务端插件只需停止 ST 并删除 `plugins/ais-companion/`（及自定义的 `AIS_PLUGIN_DATA_DIR`）即可彻底移除。

---

## 五、常见问题排查

| 现象 / 报错 | 原因 | 解决方法 |
|---|---|---|
| **ST 插件提示 `engine_not_installed`（尚未安装核心引擎）** | 轻量插件包默认不含 60 MB 原生二进制 | 在控制台点击「下载原生引擎」（若需代理先在「04 拓扑」配置好代理），或手动将对应平台引擎放入 `plugins/ais-companion/bin/` 后点击重新扫描/启动服务。 |
| **ST 插件提示 `not_executable`（无法执行引擎）** | Android Termux 等环境下二进制被放在 `noexec` 分区（如 `/sdcard`）或缺少执行权限 | 将 ST 与插件数据目录放在 Termux 内部存储 `$HOME`（或设置 `AIS_PLUGIN_DATA_DIR=$HOME/.ais-companion-data`），对 `bin/` 下引擎执行 `chmod 755`。 |
| **ST 插件扩展显示「仅管理员可用」（HTTP 403）** | SillyTavern 开启了多用户模式且当前账号不是管理员 | 切换至 ST 管理员账号管理伴侣；普通用户仍可在获得管理员分享的端点配置下正常聊天（若允许）。 |
| **服务状态显示 `network_recovering`（网络恢复中）** | 正在从断网、Wi-Fi/蜂窝/VPN 切换、休眠或 Android Deep Doze 自动去抖动恢复 | 稍等数秒待系统网络与代理稳定；如持续未恢复，确认代理正常运行后在「02 凭据」点击验证/刷新。 |
| **服务状态显示 `reauth_required`（需要重新认证）或 401/403** | Google Cookie 已过期/被撤销，或账户/当前出口地区受 AI Studio 限制 | 在浏览器重新登录 AI Studio 导出新 Cookie 并重新导入；若是地区受限，切换支持 AI Studio 的网络节点后再验证。 |
| **在线验证失败（网络或代理异常）** | 伴侣连不上 `aistudio.google.com` | 确认代理已开启（桌面端需系统代理/TUN 或在「04 拓扑」配置自定义代理；Android 需 VPN），再点击验证/刷新重试。 |
| **当前构建不支持此会话类型** | 导入了含外部浏览器自动续签扩展（`aistudio2api`）的会话文件 | 请直接导出普通 Cookie JSON / Playwright `storage_state.json` 或 `Cookie:` 文本导入。 |
| **提示：当前为设备绑定会话** | 导出的 Chrome Cookie 含 `__Secure-1PSIDRTS` | 已放行可直接使用，但约 2 小时后可能失效，失效后重新导出导入即可；长期使用建议改用 Firefox 或无痕窗口导出。 |
| **429 配额/限流或排队超时** | ① 并发请求超过 FIFO 队列容量或等待超时；② Google 账户触发上游频率/额度限制 | 等待上一条回复完成或点停止后再发；若是上游额度限制，稍等片刻或在「03 矩阵」更换模型重试（账户不会被注销）。 |
| **扩展提示「当前可见模型数为 0」或模型列表只有 `ais-offline`** | ① 账户仍在验证中或未就绪；② 伴侣「03 矩阵」中将所有在线模型设为隐藏 | 切回伴侣查看「02 凭据」状态及「03 矩阵」可见性设置，确认在线就绪且至少开启一个模型后再在酒馆刷新。 |
| **伴侣不可达 / 端口被占用** | 服务未启动、伴侣修改了监听端口但酒馆/扩展未同步，或端口被其他程序占用 | 确认伴侣显示「运行正常」；若改过端口，请在 ST 扩展「本地端口」输入新端口并点「应用端口」，再重新配置连接。 |
| **ST 提示 `reasoning_effort` 参数错误** | 预设里的思考强度填了非标准值（如 `auto`）或连到了其他外部 API | 确认 API 地址确为 `http://127.0.0.1:<端口>/v1`；在酒馆预设中关闭思考强度参数，或改为 `none`/`minimal`/`low`/`medium`/`high`。 |
