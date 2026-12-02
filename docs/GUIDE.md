# AIS 本地伴侣（0.5.1）使用教程

**AIS 本地伴侣**在你的本机运行，通过你本人的 Google AI Studio 账户凭据直连 AI Studio，并在本机 `http://127.0.0.1:41891/v1` 提供标准 OpenAI 兼容接口，供同设备上的 **SillyTavern（ST）** 或 **TauriTavern（TT）** 聊天使用。

> **安全说明**：你的 Google Cookie / 会话文件仅加密保存在本机（Windows DPAPI / Android Keystore），绝不上传到任何第三方服务器，也不会泄露给酒馆或写入诊断报告。**请勿将自己的 Cookie 分享给他人。**

---

## 一、准备工作

### 1. 准备网络环境
- 伴侣需要直连 Google AI Studio（`aistudio.google.com` 等域名）。
- **Windows**：如访问 Google 需要代理，开启代理软件的**系统代理**或 **TUN 模式**即可，伴侣会自动识别系统代理。
- **Android**：开启手机上的 VPN / 代理软件（TUN 模式或 Wi-Fi HTTP 代理）。

### 2. 导出本人 Google AI Studio 凭据（任选其一）
用浏览器登录 [Google AI Studio](https://aistudio.google.com/) 并确认能正常打开对话页后，导出以下任意一种格式（大小上限 256 KiB）：
- **Cookie-Editor 等扩展导出的 JSON**（推荐，导出 `.json` 文件或复制全部 JSON）
- **Playwright `storage_state.json`**
- **Netscape `cookies.txt`**
- **单行 `Cookie:` 请求头文本**（需包含 `__Secure-1PSID`、`SAPISID`、`__Secure-1PAPISID`、`__Secure-3PAPISID`）

> **设备绑定会话说明（0.5.1 起支持放行）**：现代 Chrome 导出的 Cookie 常含设备绑定字段 `__Secure-1PSIDRTS`。0.5.1 起伴侣会**直接放行导入并显示提醒**，但此类会话绑定原浏览器设备，通常约 **2 小时后可能失效**，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 AI Studio 后导出普通会话。

---

## 二、安装并启动伴侣程序

下载地址（GitHub Release v0.5.1）：https://github.com/wthora597-creator/ais-companion/releases/tag/v0.5.1

### 方式 A：Windows（x64）

1. 解压 `ais-companion-windows-x64-0.5.1.zip`：
   - **便携运行**：直接双击 `AIS Companion.exe`。
   - **安装到当前用户**（可选，会创建开始菜单快捷方式并注册 `ais-companion://open`）：右键使用 PowerShell 运行 `Install.ps1`。
2. **导入账户凭据**：
   - 在「本机账户」区域点击 **「导入会话文件」** 选择 `.json` / `.txt` 文件；
   - 或点击 **「输入 Cookie」** 粘贴文本后点「导入」。
3. **启动并验证**：
   - 点击 **「启动服务」**。
   - 等待本机账户状态从「正在在线验证 Google 账户并获取真实模型列表…」变为 **「账户已在线就绪（已获取 N 个真实模型）」**。
4. 点击 **「复制配对密钥」**，准备粘贴到酒馆（剪贴板 60 秒后自动清空）。

### 方式 B：Android（ARM64）

1. 安装 `ais-companion-android-arm64-mag-v7-debug.apk`（允许安装未知来源应用；如装过 0.4.0 / 0.5.0 同签名测试版可直接覆盖）。
2. 打开「AIS 本地伴侣」：
   - 点击 **「导入会话文件」** 选择手机上的 `.json` / `.txt` 文件；
   - 或点击 **「输入 Cookie」** 粘贴后导入。
3. 点击 **「启动服务」**，在系统弹窗时允许通知权限（用于保持前台服务在后台运行）。
4. 等待状态变为 **「账户已在线就绪（已获取 N 个真实模型）」**，点击 **「复制配对密钥」**。
   - 建议在系统电池设置中将「AIS 本地伴侣」设为**不限制后台电量**，防止切回酒馆后被系统杀后台。

---

## 三、连接酒馆

> 伴侣与酒馆必须运行在**同一台设备**上。

### 核心连接参数（通用）

| 配置项 | 填写内容 |
|---|---|
| API 类型 | `Chat Completion` |
| Source（来源） | `Custom (OpenAI-compatible)` |
| Custom Endpoint（API 地址） | `http://127.0.0.1:41891/v1` |
| Custom API Key（密钥） | 伴侣中复制的**配对密钥**（不是 Google Cookie） |
| 流式输出（Streaming） | **开启** |
| 模型（Model） | 刷新后选择真实模型（如 `gemini-2.5-pro`、`gemini-2.5-flash` 等） |

---

### 1. SillyTavern（ST）接入（含配套扩展）

1. **一键链接安装扩展（推荐）**：
   - 在 ST 顶部点击 **「扩展（Extensions）」** → **「安装扩展（Install Extension）」**。
   - 直接粘贴以下链接（无需填写分支名）并点击安装：
     ```
     https://github.com/wthora597-creator/ais-companion-st-extension
     ```
   - 安装完成后刷新 ST 页面。
   - *（离线备选：也可下载 `ais-companion-st-extension-0.5.1.zip` 解压到 ST 用户目录 `extensions/ais-companion/`；Android 请在 Termux 启动原版 ST 并用手机浏览器打开 `http://127.0.0.1:8000`。）*
2. **检测并一键配置**：
   - 在 ST 顶部进入 **「扩展」** → 展开 **「AIS 本地伴侣」**。
   - 点击 **「检测服务」**，看到「伴侣已在线就绪（共 N 个真实模型）」即正常。
   - 点击 **「配置本地连接」**，扩展会自动填好 Custom 地址并开启流式。
   - *（如果之前已有其他 Custom 配置，扩展会提示保留原配置，此时请手动按上表填写。）*
3. **填入配对密钥并选模型**：
   - 切到 ST 顶部 **「API 连接」** 面板，把伴侣的 **配对密钥** 粘贴到 `Custom API Key`。
   - 点击 **「连接」**，在模型下拉框刷新并选择真实 Gemini 模型，即可开始流式聊天。

### 2. TauriTavern（TT）接入

1. 打开 TT（Windows 或 Android 原版）的 **「API 连接」**，选择 `Chat Completion` → `Custom (OpenAI-compatible)`。
2. 地址填写 `http://127.0.0.1:41891/v1`，API Key 粘贴伴侣的 **配对密钥**，点击 **「连接」**。
3. 首次连接若弹出 TT 原生端点授权提示，核对地址为 `127.0.0.1:41891` 后确认同意。
4. 刷新模型列表，选择真实 Gemini 模型并开启流式输出，即可聊天。

> **离线快速自检**：在未导入账户或排查连通性时，可先选内置模型 `ais-offline` 发任意中文；若流式返回「本地响应🙂」，说明酒馆与伴侣的本地连接完全正常。

---

## 四、日常操作

- **重启自动恢复**：关闭或重启伴侣后，再次点击「启动服务」会自动从本机加密存储恢复账户并重新验证，无需重新导入 Cookie。
- **刷新真实模型 / 网络重试**：Google 上新模型或网络恢复后，在伴侣中点击 **「验证 / 刷新模型」**，再回酒馆刷新模型列表。
- **退出并清除账户**：点击 **「退出并清除本机账户」** 会立即终止当前生成、关闭引擎并删除加密凭据与运行时缓存（你电脑/手机里原来的导出文件需自行保管或删除）。
- **卸载（Windows）**：安装版可运行程序目录下的 `Uninstall.ps1` 一并清理程序与本地数据。

---

## 五、常见问题排查

| 现象 / 报错 | 原因 | 解决方法 |
|---|---|---|
| **在线验证失败（网络或代理异常）** | 伴侣连不上 `aistudio.google.com` | 确认代理已开启（Windows 需系统代理或 TUN；Android 需 VPN），点击「验证 / 刷新模型」重试。 |
| **账户登录状态已失效 / 401** | Google Cookie 已过期或被撤销 | 在浏览器重新登录 AI Studio 导出新 Cookie，回伴侣重新导入。 |
| **当前构建不支持此会话类型** | 导入了含外部浏览器自动续签扩展（`aistudio2api`）的会话文件 | 请直接导出普通 Cookie JSON / Playwright `storage_state.json` 或 `Cookie:` 文本导入。 |
| **提示：当前为设备绑定会话** | 导出的 Chrome Cookie 含 `__Secure-1PSIDRTS` | 0.5.1 已放行可直接使用，但约 2 小时后可能失效，失效后重新导出导入即可；长期使用建议改用 Firefox 或无痕窗口导出。 |
| **429 配额/限流或忙碌** | ① 上一条生成尚未结束；② Google 账户触发上游频率/额度限制 | 等上一条结束或点停止后再发；若是上游额度限制，稍等片刻或更换模型重试（账户不会被注销）。 |
| **模型列表只有 `ais-offline`** | 账户仍在验证中，或验证未成功 | 切回伴侣查看「本机账户」状态，等显示「账户已在线就绪」后再在酒馆点刷新模型。 |
| **伴侣不可达 / 端口 41891 被占用** | 服务未启动，或已有其他进程占用 41891 端口 | 确认伴侣显示「本地服务运行中」；关闭重复运行的伴侣或占用 41891 端口的程序后重启。 |
| **ST 提示 `reasoning_effort` 参数错误** | 预设里的思考强度填了非标准值（如 `auto`）或连到了其他外部 API | 确认 API 地址确为 `http://127.0.0.1:41891/v1`；在酒馆预设中关闭思考强度参数，或改为 `none`/`minimal`/`low`/`medium`/`high`。 |
