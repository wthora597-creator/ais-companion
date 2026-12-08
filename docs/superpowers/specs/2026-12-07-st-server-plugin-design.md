# AIS 本地伴侣全平台 SillyTavern 服务端插件设计方案

**日期**：2026-12-07  
**版本目标**：`v1.1.0`（Android `versionCode = 13`，完整保留 `1.0.0` 既有工件与校验清单）  
**状态**：已批准（2026-12-07）  
**适用范围**：`server-plugin/`、`desktop-ui/`、`extension/`、`scripts/`、`.github/workflows/`、版本元数据同步（`internal/core/core.go`、`windows/`、`android/`、`docs/`）

---

## 1. 背景与目标意图

当前 AIS 本地伴侣（v1.0.0）已提供 Windows 桌面端（`AIS Companion.exe`）、Android 原生端（APK）以及 SillyTavern 轻量前端扩展（仅负责端口同步与一键填表）。但在 **Android 手机用 Termux 运行 SillyTavern** 的场景下，用户必须额外安装并长期挂载一个独立 APK 伴侣；在 Linux / NAS / macOS / 服务器部署 SillyTavern 时，也需要单独管理一个伴侣进程。

本次建设目标是提供一个**全平台通用的 SillyTavern 服务端插件（Server Plugin，`id: "ais-companion"`）**，核心解决两件事：
1. **免挂额外 APK / EXE**：让 `ais-service` 原生引擎直接作为 SillyTavern 的托管子进程随 ST 运行，并在 ST 浏览器内直接提供完整的五区管理控制台（复用现有 Mineral Bloom Futurism 单文件前端）。
2. **移动端优先的“软保活”与自愈体验**：通过插件内置的环回网关实现**请求级懒唤醒、崩溃有限退避重启、断网去抖动恢复、Termux 流式期按需 WakeLock**，在不强依赖原生 APK 前台服务的前提下，尽可能提供“发消息即在线”的稳定体验。

---

## 2. 目标、非目标与反目标

### 2.1 目标（Goals）
- **零外部 npm 运行时依赖**：`server-plugin/` 仅使用 Node.js 18+ 内置标准库（ESM），放到 `SillyTavern/plugins/ais-companion` 即可加载，支持 ST 的 `enableServerPluginsAutoUpdate`（`git pull` 后无需执行 `npm install` 或原生编译，尤其对 Android Termux 友好）。
- **全平台原生引擎适配**：支持 `android-arm64`（Termux Bionic PIE）、`windows-amd64`、`linux-amd64`、`linux-arm64`、`darwin-amd64`、`darwin-arm64`（以及可选 `android-x86_64`）；按方案 A 交付——轻量插件本体 + 首次运行按平台自动从 GitHub Release 拉取并校验 SHA-256 + 离线手动放入 `bin/` + 可选单平台整合 ZIP。
- **双层环回网关与软保活**：
  - 插件对外在 `127.0.0.1:<listenPort>`（默认 `41891`，可热切 `1024–65535`）运行轻量 OpenAI 兼容网关；
  - 子进程 `ais-service` 监听内部临时环回端口 `127.0.0.1:0`（Go 核心已原生支持 `port=0` 并在 `ready <baseURL>` 输出真实端口）；
  - 当 ST 发起 `/v1/models` 或 `/v1/chat/completions` 请求时，若 `ais-service` 已休眠或被系统回收，网关透明拉起引擎、重载活动账户并透传请求；流式 SSE 零缓冲转发并完整透传取消信号。
- **全功能控制台零重写**：给 `desktop-ui/src/bridge/host.ts` 增加 `WebPluginBridge`（HTTP POST JSON-RPC + SSE 事件流 + ST CSRF 令牌），打包后的单文件 `index.html` 直接由服务端插件托管在 `/api/plugins/ais-companion/ui`，保持三端 Mineral Bloom Futurism 统一体验与冻结版 `docs/ui-contract.md` 契约一致。
- **前端扩展双模共存**：升级 `extension/` 为双模——自动探测同源 `/api/plugins/ais-companion/meta`；检测到服务端插件时进入「服务端托管模式」（即使浏览器通过局域网/Tailscale 远程访问 ST 也可用，支持快捷启停、直达完整控制台、一键填入本地 Custom 连接）；未检测到服务端插件时 100% 保持原独立 EXE/APK 伴侣兼容模式。
- **本机加密与最小权限边界**：凭据（Google Cookie / StorageState）与代理密码采用 AES-256-GCM 加密落盘，绝不明文写入磁盘、日志或诊断报告；多用户 ST 下管理接口限制为 ST 管理员。

### 2.2 非目标（Non-Goals）
- 不移除或削弱现有 Windows 桌面端、Android 原生 APK 或 TauriTavern（TT）支持。
- 不用纯 JavaScript 重写 Mag Client / SpiderMonkey WAA 运行时；严格复用既有 Go + SpiderMonkey 核心 `cmd/service`。
- 不尝试绕过 Google Chrome DBSC（`__Secure-1PSIDRTS`）设备绑定 Cookie 的约 2 小时硬件签名有效期。
- 不在本机 Windows/WSL 环境伪造 macOS 二进制：本机实编实测 `windows-amd64`、`linux-amd64`、`linux-arm64`、`android-arm64`；`darwin-amd64` / `darwin-arm64` 由配套构建脚本与 GitHub Actions `macos` runner 产出，但插件运行时和单测完整覆盖 macOS 识别与下载路径。

### 2.3 反目标（Anti-Goals）
- **禁止**在 Termux 安装插件时要求用户安装 Python/GCC/node-gyp 或执行 `npm install`。
- **禁止**在 ST 关闭/重启时遗留孤儿 `ais-service` 进程。
- **禁止**在 Node 环回网关缓冲 SSE 分片，或丢弃客户端 `Abort`/断连取消信号。
- **禁止**对 `reauth_required`、端口冲突、配置无效或引擎缺失执行无限自动重启循环（防止 Android 耗电风暴或触发上游风控）。
- **禁止**把 OpenAI 接口挂在受 ST CSRF 中间件保护的 `/api/plugins/...` 下导致 ST 自身后端调用被 403 拦截。
- **禁止**把任何真实 Google Cookie、配对密钥、代理密码或聊天正文输出到 ST 控制台日志、`/health` 或脱敏诊断中。

---

## 3. 方案对比与选型（Approaches）

| 维度 | 方案 A（已选定）：轻量插件 + 按平台按需拉取引擎（兼容离线 `bin/` 与单平台整合包） | 方案 B：仅按平台发完整整合 ZIP | 方案 C：单仓库内嵌全平台二进制 |
|---|---|---|---|
| 插件仓库体积 | ~300–500 KB（Node 代码 + 单文件 UI） | 每平台 ~25–65 MB ZIP | ~350–400 MB（不可行） |
| ST Git 自动更新 | 完整支持（`enableServerPluginsAutoUpdate`） | 不支持 | 极慢且 GitHub 单文件超限 |
| 离线 / 国内弱网 | 支持手动下载单引擎放入 `bin/`，且支持代理拉取和单平台整合包 | 开箱即用 | — |
| 实现复杂度 | 中（需内置平台检测、代理下载、SHA-256 校验、原子落盘） | 低 | 不可行 |

**选定结论**：采用 **方案 A + 独立轻量化插件镜像仓 + `v1.1.0` 统一发版**：
- 主仓库在 `server-plugin/` 目录维护源码及同步产出的预编译单文件 `server-plugin/ui/index.html`（直接纳入 Git 跟踪，确保零编译即用）。
- 参照现有 `ais-companion-st-extension` 惯例，对外通过独立轻量 Git 镜像仓 `wthora597-creator/ais-companion-st-server-plugin`（仓库根目录即为 `server-plugin/` 内容）分发，用户在 `SillyTavern/plugins/ais-companion` 直接 `git clone` 即可加载并随 ST `enableServerPluginsAutoUpdate` 自动更新，免 `npm install`、免 `pnpm build`。
- 引擎二进制按运行平台自动从 `wthora597-creator/ais-companion` 的 `v1.1.0` Release 下载单文件 `.gz` 资产并强制 SHA-256 校验；同时支持离线手动放入 `bin/` 目录，且 `scripts/build.py` 额外提供单平台整合 ZIP 与轻量插件 ZIP 打包。

---

## 4. 关键环境与约束

1. **SillyTavern 插件加载与中间件链**（已核对本机 ST `src/plugin-loader.js` 与 `src/server-main.js`）：
   - ST 扫描 `plugins/<dir>/package.json` 的 `main`（或 `index.mjs` / `index.js`），动态 `import()` 并校验导出 `info: { id, name, description }`、`init(router)`、`exit()`。
   - `loadPlugins` 在 `csrfSyncProtection` 与 `requireLoginMiddleware` **之后**挂载 `/api/plugins/${id}`：
     - **优势**：`/api/plugins/ais-companion/*` 天然具备 ST 登录态 + CSRF 保护，可直接安全承载账户、代理、诊断与引擎管理接口。
     - **约束**：ST 自身 `Custom (OpenAI-compatible)` 后端发起请求时**不带 ST Session 和 CSRF 令牌**，因此 OpenAI 端点必须由插件单独监听在 `127.0.0.1:<listenPort>` 上，只依赖 Bearer 配对密钥 + Host 环回校验。
   - 多用户模式下 `req.user.profile.admin` 标识管理员（单用户默认 `default-user` 为 `true`）。
2. **原生引擎体量与工具链**：
   - `ais-service.exe`（含 SpiderMonkey + libwebp）未压缩约 `64.6 MiB`。
   - 上游 `Mag1cFall/firefox` (`v158.0.1-aistudio2api.2`) 与 `Mag1cFall/libwebp` (`v1.6.0-aistudio2api.1`) 提供 `windows-amd64`、`linux-amd64`、`linux-arm64`、`darwin-amd64`、`darwin-arm64` 预编译库；本地 WSL `Ubuntu-24.04` 已有编译完备的 Android NDK r30 Bionic ARM64 SpiderMonkey 与 libwebp（`/home/developer/ais-companion-work`）。
3. **Android Termux 平台约束**：
   - Node.js 在 Termux 中 `process.platform` 通常为 `'android'`，部分发行版可能为 `'linux'`，需联合 `TERMUX_VERSION` / `PREFIX` 精确识别。
   - Android 外部存储（`/sdcard`）挂载 `noexec`，引擎二进制与临时解压路径必须严格位于插件自身目录或 `$PREFIX/tmp` 等内部可执行分区，执行前 `chmod 0o755`。
   - Android NDK 可执行文件默认 `os.TempDir()` 可能指向不可写的 `/data/local/tmp`，启动 `ais-service` 时必须显式传入可写的 `cacheDir`。
   - Termux 下无法访问 Android Keystore 与系统网络/Doze 广播，凭据存储采用本地软件 AES-256-GCM 加密，网络恢复依靠网关故障感知与主动触发 `network.changed`。
4. **Go 核心能力确认**：
   - `internal/localapi/server.go` 的 `validateLoopbackListen("127.0.0.1:0")` 已支持端口 `0`；`cmd/service/main.go` 启动成功后通过 stdout 输出 `ready http://127.0.0.1:<boundPort>/v1`，并且支持 `EventsSubscribe: true` 推送 `ctrl_event` 及完整 `ctrl <JSON>` 控制协议。
   - 无需破坏现有 Windows/Android 客户端与 Go 核心的既有行为；`cmd/service` 只需确认对 `android` 平台的 `GOOS=android` PIE 编译干净通过。

---

## 5. 系统架构设计

```
+-----------------------------------------------------------------------------+
| Browser (Mobile / Desktop, Loopback or LAN/Tailscale)                       |
|  +---------------------------+     +-------------------------------------+  |
|  | ST Frontend Extension     |     | Full Console UI (/api/plugins/.../ui)|  |
|  | (Dual-Mode: Managed /     |---->| Reused desktop-ui Single-File HTML  |  |
|  |  Standalone EXE & APK)    |     | (WebPluginBridge: HTTP RPC + SSE)   |  |
|  +-------------+-------------+     +------------------+------------------+  |
+----------------|--------------------------------------|---------------------+
                 | X-CSRF-Token + ST Session            |
                 v                                      v
+-----------------------------------------------------------------------------+
| SillyTavern Node.js Process                                                 |
|  +-----------------------------------------------------------------------+  |
|  | Server Plugin: server-plugin/ (id: "ais-companion", zero npm deps)    |  |
|  |                                                                       |  |
|  |  [1] Express Router (/api/plugins/ais-companion/*) [ST Auth + CSRF]   |  |
|  |      - GET  /meta        (mode detection, version, port, platform)    |  |
|  |      - GET  /ui          (serves compiled desktop-ui single-file)     |  |
|  |      - POST /rpc         (unified Control/Host actions)               |  |
|  |      - GET  /events      (SSE stream of ControlEvent + heartbeat)     |  |
|  |      - GET  /diagnostics/download (redacted JSON attachment)          |  |
|  |                                                                       |  |
|  |  [2] Encrypted Vault & Config Store (AES-256-GCM + master.key 0600)   |  |
|  |  [3] Engine Manager (platform detect, bin/ lookup, proxy download,    |  |
|  |      SHA-256 verify, atomic install, chmod 0755)                      |  |
|  |  [4] Worker Supervisor (spawn ais-service on 127.0.0.1:0, stdin/out   |  |
|  |      ctrl RPC + ctrl_event, finite 1s/3s/8s backoff, idle sleep,      |  |
|  |      Termux ref-counted WakeLock)                                     |  |
|  |  [5] Loopback OpenAI Gateway (127.0.0.1:<listenPort>, Bearer auth,    |  |
|  |      Host check, transparent lazy-wake, zero-buffer SSE proxy,        |  |
|  |      abort propagation)                                               |  |
|  +---------------------------------+-------------------------------------+  |
|                                    |                                        |
|  ST Chat Completions Backend ------+ (http://127.0.0.1:<listenPort>/v1)     |
+------------------------------------|----------------------------------------+
                                     | internal loopback 127.0.0.1:<ephemeral>
                                     | + private stdin/stdout ctrl pipe
                                     v
+-----------------------------------------------------------------------------+
| Child Process: ais-service-<platform> (Go + Mag + SpiderMonkey WAA)         |
|  - Strictly 127.0.0.1:<ephemeral>, explicit cacheDir, in-memory cookies     |
+-----------------------------------------------------------------------------+
```

---

## 6. 核心模块详细设计

### 6.1 目录结构与打包形态
在仓库根目录新增 `server-plugin/`：
```
server-plugin/
  package.json               # "type": "module", "main": "index.mjs", zero dependencies
  index.mjs                  # ST Server Plugin entry: info, init(router), exit()
  engine-manifest.json       # Version, GitHub release repo/tag, per-platform asset names & SHA-256
  src/
    platform.mjs             # OS/arch/Termux detection, binary naming, executable path checks
    storage.mjs              # AES-256-GCM encrypted vault (accounts, pairingKey, proxy, settings)
    wakelock.mjs             # Termux ref-counted wake-lock controller (auto / always / off)
    engine-manager.mjs       # Local bin/ discovery, GitHub Release download (with proxy), SHA-256 verify
    worker-supervisor.mjs    # ais-service child process, ctrl RPC, ctrl_event, 9-state machine, backoff, idle sleep
    gateway.mjs              # 127.0.0.1:<listenPort> OpenAI proxy, Bearer auth, lazy-wake, SSE streaming
    controller.mjs           # High-level host actions implementing desktop-ui bridge contract
    routes.mjs               # Express router (/meta, /ui, /rpc, /events, /diagnostics/download)
    diagnostics.mjs          # Redacted diagnostic snapshot & error explanation fallback
  ui/
    index.html               # Built from desktop-ui (single-file bundle)
  test/
    *.test.mjs               # Node built-in `node --test` unit & integration suite
```

数据目录解析优先级（支持多实例隔离测试）：
1. `process.env.AIS_PLUGIN_DATA_DIR`（测试或 Docker 自定义）
2. ST 传入或默认同插件目录下的 `.data/`（受 `.gitignore` 忽略，目录权限 `0o700`）

运行态目录内文件：
- `master.key`（32 字节随机密钥，权限 `0o600`）
- `vault.enc.json`（AES-256-GCM 加密的账户凭据、配对密钥、代理密码，原子临时文件 + rename 落盘，权限 `0o600`）
- `settings.json`（非敏感配置：端口、队列参数、代理非敏感字段、WakeLock 模式、空闲休眠、懒唤醒开关、自动启动开关、账户元数据索引）
- `cache/`（显式作为 `cacheDir` 传入 `ais-service`，目录权限 `0o700`）
- 引擎二进制查找优先级：
  1. `process.env.AIS_SERVICE_BINARY`（调试/测试覆盖）
  2. `<pluginDir>/bin/<binaryName>`（离线手动放入或预打包整合包）
  3. `<dataDir>/bin/<binaryName>`（插件自动下载并经 SHA-256 校验落盘的位置）

### 6.2 平台识别与二进制命名规范

| 运行环境 | 检测条件 | 平台标识 (`platformId`) | 二进制文件名 | 压缩发行资产名（单文件 gzip） |
|---|---|---|---|---|
| Android Termux ARM64 | `(platform==='android' \|\| TERMUX_VERSION \|\| PREFIX含com.termux)` 且 `arch==='arm64'` | `android-arm64` | `ais-service-android-arm64` | `ais-service-android-arm64-<ver>.gz` |
| Android 模拟器 x86_64 | 同上且 `arch==='x64'` | `android-x86_64` | `ais-service-android-x86_64` | `ais-service-android-x86_64-<ver>.gz` |
| Windows x64 | `platform==='win32'` 且 `arch==='x64'` | `windows-amd64` | `ais-service-windows-amd64.exe` | `ais-service-windows-amd64-<ver>.gz` |
| Linux x64 | `platform==='linux'` 非 Termux 且 `arch==='x64'` | `linux-amd64` | `ais-service-linux-amd64` | `ais-service-linux-amd64-<ver>.gz` |
| Linux ARM64 | `platform==='linux'` 非 Termux 且 `arch==='arm64'` | `linux-arm64` | `ais-service-linux-arm64` | `ais-service-linux-arm64-<ver>.gz` |
| macOS Apple Silicon | `platform==='darwin'` 且 `arch==='arm64'` | `darwin-arm64` | `ais-service-darwin-arm64` | `ais-service-darwin-arm64-<ver>.gz` |
| macOS Intel | `platform==='darwin'` 且 `arch==='x64'` | `darwin-amd64` | `ais-service-darwin-amd64` | `ais-service-darwin-amd64-<ver>.gz` |

> **离线/无依赖解压策略**：考虑到零 npm 依赖要求，自动下载的引擎资产可采用 **直接单文件 gzip（`.gz`）或未压缩二进制 + `.sha256`**（优先 `.gz`：Node 内置 `node:zlib.createGunzip()` 在所有平台 100% 原生解压，无需外部 `tar`/`unzip` 命令，也不会受 Windows/Termux 不同 tar 版本差异影响！）。发布资产命名：`ais-service-<platformId>-<version>.gz`（单文件 gzip，约 20–25 MB，校验解压前和/或解压后 SHA-256）。同时支持用户把裸二进制直接放到 `bin/` 目录。

### 6.3 环回网关、懒唤醒与保活状态机

1. **双层端口与安全边界**：
   - 网关严格监听 `127.0.0.1:<listenPort>`（默认 `41891`），校验 `Host` 头仅允许 `127.0.0.1:<listenPort>`、`localhost:<listenPort>`、`[::1]:<listenPort>`。
   - `/health`：允许同机回环无认证探测，返回与 `ais-service` 兼容的 JSON，额外附带 `host_mode: "st-server-plugin"`、`worker_alive: boolean`、`lazy_wake_enabled: boolean`、`engine_ready: boolean`、`platform_id`。即使 `ais-service` 当前处于休眠态，`/health` 仍能响应（不误报端口不可达）。
   - `/v1/models`、`/v1/chat/completions`、`/v1/diagnostics`：强制校验 `Authorization: Bearer <pairingKey>`（常量时间比较 `crypto.timingSafeEqual`），未通过直接返回 401，**绝不触发懒唤醒**（防止未授权请求消耗资源）。
   - 端口热切换：调用 `config.update_port` 时先尝试在 `127.0.0.1:<newPort>` 启动新网关 listener，成功后再平滑关闭旧 listener 并保存配置；失败则原端口无损保留并返回 `port_unavailable`。

2. **透明懒唤醒与并发合并（Single-Flight Wake）**：
   - 当已鉴权的 `/v1/models` 或 `/v1/chat/completions` 到达网关时：
     - 若 `worker` 处于 `running`：直接流式代理到内部 `127.0.0.1:<internalPort>`。
     - 若 `worker` 处于 `reauth_required` 或 `fatal_error`：直接返回对应 401/500 OpenAI 兼容错误体，绝不触发重启。
     - 若 `worker` 处于 `stopped` / `not_started`（例如被 Android 幽灵进程杀掉、或进入了空闲休眠）且 `lazyWakeEnabled === true` 且引擎二进制存在：
       - 合并并发唤醒 Promise（Single-Flight），启动 `ais-service`（`127.0.0.1:0`），自动注入活动账户加密凭据（如有），等待启动就绪（最长 25s；若有真实账户，等待账户脱离 `verifying` 或超时降级返回可解释状态）；
       - 就绪后直接转发原始请求，用户无感。
     - 若用户明确点击过「手动停止」：记录 `manuallyStopped = true`，此时默认遵循用户意图不偷偷自启（除非用户在设置中开启“停止后仍允许请求唤醒”，默认关闭：手动停止即真停，只有**意外退出或空闲休眠**才触发请求懒唤醒！这样语义清晰、不违背用户直觉）。
   - **流式零缓冲与取消透传**：
     - 使用 `node:http.request` 直接流式管接（`upstreamRes.pipe(res)` + `res.flushHeaders()` + 关闭缓冲头 `X-Accel-Buffering: no`）。
     - 监听下游 `req.on('close')` / `res.on('close')`：一旦 ST 取消生成或断连，立即 `upstreamReq.destroy()` 中断内部连接，确保 Go 核心立即收到 context cancellation 停止上游生成。
   - **断网感知触发恢复**：
     - 如果代理转发时遇到连接拒绝（`ECONNREFUSED`：说明子进程刚死）且尚未写出响应头，允许最多 **1 次**重新唤醒并重放非流式前置连接；若 `ais-service` 返回上游瞬态网络错误且距离上次恢复超过 5s，异步触发一次 `network.changed` 去抖动通知供后续请求恢复。

3. **崩溃有限退避重启与空闲休眠**：
   - `ais-service` 非预期退出时（非用户主动停、非空闲休眠、非 `reauth_required` / `port_unavailable` / `core_initialization_failed`）：进入 `runtime_recovering`，按 `1s → 3s → 8s` 最多自动重启 3 次；连续稳定运行 5 分钟重置计数；耗尽进入 `fatal_error`。
   - **空闲自动休眠**（默认关闭 `idleSleepMinutes = 0`，移动端推荐可在「04 拓扑」开启 `15 / 30 / 60` 分钟）：当连续 N 分钟无在途/排队请求时，优雅停止 `ais-service` 释放约 60–130 MB 内存（同时网关继续监听 `127.0.0.1:<listenPort>`），标记为 `sleeping`（对外展示为待唤醒就绪态），下一次请求到来即自动懒唤醒。

4. **Termux 按需 WakeLock**：
   - 仅在检测到 Termux 且 `termux-wake-lock` 可执行时生效（其他平台自动标记 `supported: false`）。
   - `wakeLockMode`:
     - `auto`（默认）：每个 `/v1/chat/completions` 请求开始时 `acquire()`（引用计数 +1），结束/取消后计数归零时启动 15 秒延迟定时器，若期间无新请求则调用 `termux-wake-unlock` 释放；并设单次最大持有保护（20 分钟兜底释放防泄漏）。
     - `always`：服务运行时持有，停止或插件退出时立即释放。
     - `off`：不调用 WakeLock。
   - 插件 `exit()` 时强制释放 WakeLock 并发送优雅停机指令给 `ais-service`（超时 5s 兜底 `SIGTERM`/`SIGKILL`），绝不留僵尸进程。

### 6.4 控制面 API 与安全策略

所有控制接口挂载于 `/api/plugins/ais-companion`（天然位于 ST `csrfSyncProtection` 与 `requireLoginMiddleware` 之后）：
- 附加中间件 `requireAdminIfMultiUser`：若 `req.user?.profile?.admin === false`，管理接口返回 `403 Forbidden`（保障多用户 ST 安全）。
- 端点列表：
  - `GET /api/plugins/ais-companion/meta`：返回插件版本、平台信息、`listenPort`、环回 `baseUrl`、`engine` 状态（是否存在/版本/路径）、当前 `serviceState`、`isTermux`、`wakeLockSupported`。供 ST 前端扩展自动探测双模切换。
  - `GET /api/plugins/ais-companion/ui`：返回打包好的单文件 Mineral Bloom 控制台 HTML（带 `Content-Security-Policy` 安全响应头，禁止外部脚本加载，内联运行）。
  - `POST /api/plugins/ais-companion/rpc`：接收 `{ action, params }`，返回与 `desktop-ui` 完全一致的 `RpcResult<T>`（覆盖现有全部 `host.bootstrap`、`service.*`、`accounts.*`、`models.*`、`queue.*`、`history.*`、`config.*`、`diagnostics.*`、`pairing.*`、`offline.*`，并新增以下服务端插件专用动作）：
    - `engine.status`：查询当前平台、引擎安装状态、预期文件名、查找路径、校验摘要、下载进度。
    - `engine.download`：按平台从 GitHub Release 下载 `.gz` 引擎（自动走用户配置的代理或环境代理）、流式上报下载进度（通过 `engine_state_changed` 事件）、强制 SHA-256 校验、解压至 `<dataDir>/bin/`、`chmod 0o755` 并原子切换。
    - `engine.cancel_download`：取消进行中的引擎下载并清理临时文件。
    - `engine.rescan`：重新扫描手动放入 `bin/` 目录的离线引擎并验证可执行性。
    - `config.update_plugin_keepalive`：更新 `{ autoStartService, lazyWakeEnabled, idleSleepMinutes, wakeLockMode }`。
  - `GET /api/plugins/ais-companion/events`：SSE 事件流（`text/event-stream`），推送所有 `ControlEventMessage`（含单调递增 `seq`、128 条环形缓冲、慢消费者 `events_overflow` 通知、25s 心跳注释防代理断连）。
  - `GET /api/plugins/ais-companion/diagnostics/download`：以 `Content-Disposition: attachment; filename="ais-companion-diagnostics-<ts>.json"` 返回脱敏诊断 JSON 文件。

### 6.5 `desktop-ui` 复用与轻量化适配

在 [desktop-ui/src/bridge/host.ts](file:///C:/workspace/ais-companion/desktop-ui/src/bridge/host.ts) 中新增 `WebPluginBridge`：
- 运行时自动判定宿主类型：
  1. `window.chrome?.webview?.postMessage` 存在 → `webview2`（Windows 原生宿主，行为 100% 不变）；
  2. 当前路径位于 `/api/plugins/ais-companion/`（或存在 `window.__AIS_PLUGIN_BASE__`） → `st-server-plugin`（自动先 `GET /csrf-token` 获取 ST CSRF 令牌，所有 `POST /rpc` 带 `X-CSRF-Token`，令牌失效 403 自动刷新重试一次；使用 `EventSource('/api/plugins/ais-companion/events')` 订阅实时事件，断线自动重连并同步 `service.status`）；
  3. `?preview=1` → 保持现有预览模式。
- 浏览器适配点（仅在 `hostKind === 'st-server-plugin'` 时激活，零破坏 Windows WebView2）：
  - **文件导入**：`accounts.import_file` 改为浏览器内隐藏 `<input type="file" accept=".json,.txt">` 读取文本（上限 256 KiB）后走 `accounts.import_text`，手机浏览器和桌面浏览器均可直接选文件导入。
  - **剪贴板**：复制端点 / 配对密钥走浏览器 `navigator.clipboard.writeText`（兼容非 HTTPS 局域网环境的 `textarea + execCommand('copy')` 回退 + 明文临时弹窗手动复制兜底），并在 60 秒后仅在页签获焦且内容匹配时尝试清空。
  - **诊断导出**：`diagnostics.save` 触发浏览器直接下载 `/api/plugins/ais-companion/diagnostics/download`。
  - **平台能力条件展示**：
    - `BootstrapPayload` 新增可选字段 `hostCapabilities`（`kind: 'windows-desktop' | 'st-server-plugin'`, `platformId`, `isTermux`, `wakeLockSupported`, `supportsTray`, `supportsAutoLaunch`, `supportsAppUpdater`, `supportsOpenDiagnosticsDir`, `engine` 状态与 `keepalive` 配置）。
    - 「01 枢纽」：若引擎尚未下载/放置，在顶部展示醒目的**引擎引导卡**（显示当前识别到的平台、一键下载按钮 + 进度条、或离线放入 `bin/<filename>` 路径提示与「重新扫描」按钮）。
    - 「04 拓扑」：服务端插件模式下隐藏 Windows 专属“托盘隐藏 / 开机自启”，改为展示**「服务托管与移动端保活」**区块（启动 ST 时自动启动服务、请求懒唤醒开关、空闲休眠时间选择、Termux WakeLock 模式选择）。
    - 「05 断层」*（架构裁决）*：服务端插件模式下（`supportsAppUpdater === false` / `supportsOpenDiagnosticsDir === false`）隐藏面向 Windows/APK 的 `05.C 应用内版本检测与安全更新` 与「打开报告目录」按钮——插件更新由 ST 的 Git 自动更新负责，原生引擎下载与更新统一由 `engine.*` 承担；同时服务端插件 `/rpc` 对 `update.status` 等调用返回安全无害的未启用状态以避免兼容问题。

### 6.6 `extension/` 前端扩展双模升级

保持 [extension/](file:///C:/workspace/ais-companion/extension/index.js) 精简、零全局污染、Mineral Bloom 宿主自适应风格：
1. 挂载时尝试静默探测同源 `GET /api/plugins/ais-companion/meta`（使用 ST 的 `getRequestHeaders()` 兼容鉴权）：
   - **若返回 200 且 `service === 'ais-companion-plugin'` → 进入「服务端插件托管模式」**：
     - **取消仅限 `isLoopback` 的阻断**：允许用户通过手机/远程浏览器操作 NAS/服务器上的 ST 托管伴侣。
     - 展示服务实时状态（运行中 / 休眠待唤醒 / 引擎未就绪 / 需重登 / 已停止）、当前平台与监听端口。
     - 操作按钮：
       - **打开控制台**：新标签页打开 `/api/plugins/ais-companion/ui`（手机端全屏触控体验最佳，零嵌套滚动冲突）。
       - **启动 / 停止服务**（快速切换）与 **检测状态**。
       - **配置本地连接**：自动同步插件监听端口到 ST `Custom (OpenAI-compatible)`（`http://127.0.0.1:<port>/v1`）并开启流式，同时保留防误覆盖其他 Custom 配置的安全守卫；提供一键「复制配对密钥」（从 `/rpc` 的 `pairing.get` 安全获取并复制，不常驻明文显示）。
   - **若返回 404 / 不可达 → 自动回退至「独立伴侣模式」**：
     - 100% 保持现有 Windows EXE / Android APK 行为不变（含 `isLoopback` 提示、自定义端口输入、检测 `http://127.0.0.1:<port>/health`、打开 `ais-companion://open`）。

### 6.7 跨平台原生引擎构建与 CI 流水线

1. **Android Termux ARM64 PIE 可执行文件**（新增 `scripts/build-service-android.sh`）：
   - 复用 `scripts/build-android-mag.sh` 的 Mag overlay、NDK r30、Bionic SpiderMonkey 与 `libwebp` 依赖；
   - 构建 `./cmd/service`（`GOOS=android GOARCH=arm64 CGO_ENABLED=1 -tags=mag -buildmode=pie -ldflags="-s -w -extldflags '-static-libstdc++'"`），输出可执行文件 `ais-service-android-arm64`；
   - 强制 `llvm-readelf` 校验：ELF Machine 为 `AArch64`、类型为 `DYN`（PIE）、零 `libc++_shared.so` 依赖、仅依赖 Android 系统 Bionic 库。
2. **Linux x64 / ARM64 可执行文件**（新增 `scripts/build-service-linux.sh`）：
   - 下载并校验上游 `Mag1cFall/firefox` (`linux-amd64-gnu` 或 `linux-amd64` / `linux-arm64`) 与 `Mag1cFall/libwebp` 静态库，在 WSL/Linux 下编译 `./cmd/service`（`-tags=mag`），验证可独立运行与离线生命周期测试。
3. **macOS x64 / ARM64 构建脚本与 GitHub Actions 工作流**：
   - 新增 `scripts/build-service-macos.sh`（使用上游 `darwin-amd64` / `darwin-arm64` SpiderMonkey + libwebp 编译 `./cmd/service`）。
   - 新增 `.github/workflows/release-server-plugin.yml`：触发于 `v*` Release Tag 或手动派发，矩阵构建 `windows-amd64`、`linux-amd64`、`linux-arm64`、`android-arm64`、`darwin-amd64`、`darwin-arm64` 六平台 `ais-service-<platform>-<ver>.gz` 与 `SHA256SUMS`，回填 `engine-manifest.json` 校验哈希，产出轻量插件包 `ais-companion-st-server-plugin-<ver>.zip`，并可选同步推送 `server-plugin/` 内容（含预编译 `ui/index.html` 与 `engine-manifest.json`）至独立镜像仓库 `wthora597-creator/ais-companion-st-server-plugin`。
4. **集成进 `scripts/build.py` 与 `v1.1.0` 版本同步**：
   - 全仓库统一升级至 `VERSION = "1.1.0"`（Android `ANDROID_VERSION_CODE = 13`），同步更新 `internal/core/core.go`、`windows/Companion.cs`、`windows/Install.ps1`、`extension/manifest.json`、`server-plugin/package.json`、`server-plugin/engine-manifest.json` 与文档；**严格保留 `dist/` 中既有 `1.0.0` 工件与 `evidence/SHA256SUMS-1.0.0.txt` 不变**。
   - `server-plugin/engine-manifest.json` 默认指向 `https://github.com/wthora597-creator/ais-companion/releases/download/v1.1.0/`（同时支持下载同 Release 的 `SHA256SUMS` 做实时核验，也支持环境变量 `AIS_ENGINE_RELEASE_BASE` 覆盖镜像源或本地测试源）。
   - `scripts/build.py` 新增子命令：`server-plugin`（构建 `desktop-ui` 并同步至 `server-plugin/ui/index.html`、打包轻量插件 ZIP `ais-companion-st-server-plugin-1.1.0.zip` 与可选单平台整合 ZIP `--bundle-binary <platform> <path>`）与 `engine-gz`（生成单文件 `.gz` 资产及 SHA-256）；更新 `audit-release` 校验 `server-plugin/` 版本一致、零敏感凭据泄漏，以及 `server-plugin/ui/index.html` 与 `desktop-ui/dist/index.html` 哈希一致。

---

## 7. 测试与分层验收标准

1. **构建与静态校验**：
   - `desktop-ui`：`pnpm build`（TypeScript 类型检查 + Vite 单文件构建零错误），确保 Windows WebView2 模式与 ST Server Plugin 模式均无回归。
   - Go 核心与跨平台原生二进制：
     - 复验 `ais-service-windows-amd64.exe`；
     - WSL 实编 `ais-service-android-arm64`（PIE，验证 ELF 头与零 `libc++_shared.so`）与 `ais-service-linux-amd64`（在 WSL Linux 中实际拉起并跑通 `scripts/smoke.py`！）。
   - 发行审计：`python -X utf8 scripts/build.py audit-release` 零告警、零凭据/密钥泄漏。
2. **服务端插件单元测试与集成测试（`node --test server-plugin/test/*.test.mjs`）**：
   - 平台识别（Windows / Linux / macOS / Android Termux `platform==='android'` 与 `linux + TERMUX_VERSION` 两种分支）。
   - AES-256-GCM 加密仓库读写、篡改检测、原子写盘、文件权限检查与零明文验证。
   - 引擎管理器：本地 `bin/` 优先发现、HTTP 模拟下载（含代理转发、进度事件、取消清理、SHA-256 校验通过与篡改拒绝、非法路径/目录穿越拦截）。
   - 环回网关与保活状态机：
     - 未授权请求 401 且**不触发懒唤醒**；
     - 子进程被强杀后，合法 `/v1/models` 与 `/v1/chat/completions` 请求触发 Single-Flight 懒唤醒并成功返回完整 SSE 流；
     - 客户端中途 Abort 立即中断上游生成且状态干净回落；
     - 意外退出 `1s/3s/8s` 有限退避重启；`reauth_required` 与手动停止**绝不自动重启**；
     - 空闲休眠自动回收子进程 + 下次请求自动唤醒；
     - 端口热切换成功与端口冲突回滚；
     - Termux WakeLock 引用计数获取、延迟释放、超时兜底与 `exit()` 强释放（用 mock 命令脚本验证）。
   - 多用户权限隔离：非 admin 用户访问 `/rpc` 返回 403，admin 用户正常访问。
3. **真实 SillyTavern + 真实浏览器端到端验收（Playwright，桌面 + 移动端视口）**：
   - 在隔离数据目录中启动本机真实 `C:/Users/developer\SillyTavern`（开启 `enableServerPlugins: true`），加载 `server-plugin` 与升级后的 `extension/`；
   - 验证 `/api/plugins/ais-companion/meta`、`/ui` 页面渲染（桌面端 + 移动端窄屏，零控制台错误、零 4xx/5xx）；
   - 通过浏览器控制台完成：启动服务 → 开启离线测试会话 / 导入模拟账户 → 查看模型矩阵 → 导出脱敏诊断；
   - 验证扩展双模：自动识别托管模式 → 一键配置本地连接 → 在真实 ST 聊天界面完成流式对话与中途取消；
   - **真实保活模拟验收**：在 ST 运行期间手工 kill 掉 `ais-service.exe` 子进程，直接从 ST 聊天框再次发送消息，验证环回网关自动懒唤醒并无感返回完整回复；随后关闭 ST，验证无孤儿 `ais-service` 进程残留；
   - 回归验证独立模式（关闭服务端插件时，扩展回退至原有独立伴侣流程零回归）。

---

## 8. 留给实施阶段的细节（Left to the Builder）

- 具体的 CSS 微调样式与移动端窄屏细节布局（遵循 `design-system/mineral-bloom.md` 令牌即可）。
- `engine-manifest.json` 初始默认占位哈希与从 GitHub Release 动态读取 `SHA256SUMS` 的回退细节（确保绝不跳过校验：若清单无目标哈希且未拉到远端校验清单则拒绝安装并提示手动放置）。
- Express 路由中内部错误码到中文 `ErrorExplanation` 的复用映射实现方式。
- WSL 编译 `linux-arm64` 时交叉编译器（如 `aarch64-linux-gnu-gcc`）的按需安装或文档说明。
