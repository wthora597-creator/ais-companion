# AIS 本地伴侣全平台 SillyTavern 服务端插件（v1.1.0）实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 构建全平台通用的零 npm 依赖 SillyTavern 服务端插件（`server-plugin/`）、复用单文件 `desktop-ui` 网页控制台、双模升级 `extension/` 前端扩展、跨平台 `ais-service` 原生引擎构建链（Android Termux ARM64 PIE / Windows x64 / Linux x64 & ARM64 / macOS CI），并以 `v1.1.0` 完整接入构建与发行审计门禁。

**Architecture:** SillyTavern 加载纯 Node 18+ ESM 插件 `server-plugin/index.mjs`（id: `ais-companion`），在受 ST 登录与 CSRF 保护的 `/api/plugins/ais-companion/*` 下提供管理 RPC、SSE 事件流和复用自 `desktop-ui` 的单文件 Mineral Bloom 控制台；同时插件内部独立监听严格环回网关 `127.0.0.1:<listenPort>`，面向 ST Custom OpenAI 后端提供 Bearer 认证、零缓冲 SSE 透传、Single-Flight 请求懒唤醒、有限退避恢复、空闲休眠与 Termux 按需 WakeLock，后台托管监听于 `127.0.0.1:0` 的原生 `ais-service` 子进程。

**Tech Stack:** Node.js 18+ 内置标准库（ESM、`node:http`/`https`/`crypto`/`child_process`/`zlib`/`test`）、React 19 + TypeScript + Vite (`vite-plugin-singlefile`)、Go 1.27.4 + Mag v0.3.16 + SpiderMonkey v158 + Android NDK r30、Python 3 (`scripts/build.py`)、Playwright（真实 SillyTavern E2E）。

**Spec:** [docs/superpowers/specs/2026-12-07-st-server-plugin-design.md](../specs/2026-12-07-st-server-plugin-design.md)

## Global Constraints

- `server-plugin/` 必须保持 **零第三方 npm 运行时依赖**（`package.json` 无 `dependencies`），Node 18+ 原生 ESM 直接运行。
- 仓库整体升级为 `VERSION = "1.1.0"`、`ANDROID_VERSION_CODE = 13`；**严禁修改或删除** `dist/` 中既有 `1.0.0` 工件及 `evidence/SHA256SUMS-1.0.0.txt`。
- 环回网关严格绑定 `127.0.0.1:<listenPort>`（`1024–65535`，默认 `41891`），强制 Host 校验与常量时间 Bearer 配对校验；仅暴露 `/health`、`/v1/models`、`/v1/chat/completions`、`/v1/diagnostics`。
- 控制面挂载在 `/api/plugins/ais-companion/*`，多用户 ST 下强制管理员权限（`req.user?.profile?.admin !== false`）。
- 凭据与代理密码必须 AES-256-GCM 加密存于 `.data/vault.enc.json`（主密钥 `.data/master.key` 权限 `0o600`），绝不明文落盘或写入日志、`/health`、脱敏诊断。
- 自动下载的引擎资产统一为单文件 `.gz`（`ais-service-<platformId>-1.1.0.gz`），必须强制 SHA-256 校验（未校验或哈希不匹配绝不落盘），原子替换，且 Android/Unix 上 `chmod 0o755`。
- 对外分发面向独立镜像仓 `wthora597-creator/ais-companion-st-server-plugin`，因此 `server-plugin/ui/index.html` 必须与 `desktop-ui/dist/index.html` 同步并受 `audit-release` 哈希一致性检查。
- 严格保留现有 Windows EXE / Android APK 独立伴侣与 `extension/` 独立模式 100% 向后兼容。

## Review Focus

1. **Termux `process.platform === 'linux'` + `TERMUX_VERSION` 识别与不可写临时目录**：部分 Termux Node 构建上报 `linux` 而非 `android`，`detectPlatform()` 必须结合 `TERMUX_VERSION` / `PREFIX` 准确判定为 `android-arm64`，并且 `worker-supervisor` 必须显式向 `ais-service` 传入可写的 `cacheDir`（`<dataDir>/cache`）。（Task 1 & Task 3 测试覆盖）
2. **未授权请求绝不触发懒唤醒与 WakeLock**：携带错误或缺失 Bearer Key 的 `/v1/chat/completions` 或 `/v1/models` 必须立即返回 HTTP 401，绝不拉起休眠中的 `ais-service` 或调用 `termux-wake-lock`。（Task 4 测试覆盖）
3. **并发懒唤醒单飞合并与流式中途取消释放**：两个请求同时撞上休眠/已死亡的 `ais-service` 时只能派生 1 个子进程；客户端中途断连/Abort 必须立即销毁上游内部 HTTP 连接并把 WakeLock 引用计数准确归零。（Task 4 测试覆盖）
4. **损坏/篡改 `.gz` 下载与路径穿越防护**：网络中断、非 gzip 载荷、SHA-256 不匹配或清单中含 `../` 非法文件名时，下载器必须拒绝安装、清理临时文件且不得破坏既有可用二进制。（Task 2 测试覆盖）
5. **ST CSRF 令牌过期自动重签与多用户非管理员拦截**：控制台长开导致 ST CSRF 令牌失效返回 403 时，`WebPluginBridge` 必须自动重新拉取 `/csrf-token` 并透明重试一次；多用户 ST 中 `req.user.profile.admin === false` 调用 `/rpc` 或 `/events` 必须返回 403。（Task 5 & Task 6 测试覆盖）

---

### Task 1: `server-plugin` 骨架、全平台识别与 AES-256-GCM 加密存储

**Files:**
- Create: `server-plugin/package.json`
- Create: `server-plugin/engine-manifest.json`
- Create: `server-plugin/src/platform.mjs`
- Create: `server-plugin/src/storage.mjs`
- Modify: `.gitignore`（追加 `server-plugin/.data/` 与 `server-plugin/bin/`）
- Test: `server-plugin/test/platform-storage.test.mjs`

**Interfaces:**
- Consumes: Node 18+ 内置 `node:fs`, `node:path`, `node:os`, `node:crypto`
- Produces:
  - `server-plugin/src/platform.mjs`:
    - `SUPPORTED_PLATFORMS`: `Record<string, { platformId, binaryName, assetNameTemplate }>`
    - `detectPlatform(env?: { platform?: string, arch?: string, envVars?: NodeJS.ProcessEnv }): { platformId: string | null, supported: boolean, isTermux: boolean, binaryName: string, osLabel: string }`
    - `resolveDataDir(pluginDir: string, envVars?: NodeJS.ProcessEnv): string`
    - `ensureExecutable(filePath: string, platform?: string): Promise<void>`
  - `server-plugin/src/storage.mjs`:
    - `class EncryptedStore` (constructor `(dataDir: string)`):
      - `init(): Promise<void>`
      - `getPairingKey(): string`, `rotatePairingKey(): Promise<string>`
      - `getSettings(): PluginSettings`, `updateSettings(patch: Partial<PluginSettings>): Promise<PluginSettings>`
      - `getProxyConfig(): ProxyConfig`, `getRedactedProxyConfig(): RedactedProxyConfig`, `updateProxyConfig(cfg: ProxyConfig, preserveExistingCredentials?: boolean): Promise<RedactedProxyConfig>`, `resetProxyConfig(): Promise<RedactedProxyConfig>`
      - `listAccounts(): AccountRecord[]`, `getActiveAccount(): AccountRecord | null`, `getAccountCredential(id: string): Buffer | null`
      - `addAccount(displayName: string, rawBytes: Buffer, setActive?: boolean, meta?: { state?: string, deviceBound?: boolean }): Promise<AccountRecord>`
      - `updateAccountCredentials(id: string, rawBytes: Buffer, meta?: { state?: string, deviceBound?: boolean }): Promise<AccountRecord>`
      - `updateAccountRuntimeMeta(id: string, patch: Partial<AccountRecord>): Promise<AccountRecord | null>`
      - `setActiveAccount(id: string): Promise<AccountRecord | null>`, `renameAccount(id: string, displayName: string): Promise<AccountRecord | null>`, `deleteAccount(id: string): Promise<boolean>`, `clearAllAccounts(): Promise<void>`
      - `getOfflineSession(): { state: string, expires_at_ms: number }`, `setOfflineSession(expiresAtMs: number): Promise<{ state: string, expires_at_ms: number }>`

- [ ] **Step 1: 编写平台识别与加密存储失败测试**

在 `server-plugin/test/platform-storage.test.mjs` 编写 `node:test` 测试，覆盖：
1. `detectPlatform`：覆盖 `win32/x64 → windows-amd64`、`linux/x64 → linux-amd64`、`linux/arm64 → linux-arm64`、`darwin/arm64 → darwin-arm64`、`darwin/x64 → darwin-amd64`、`android/arm64 → android-arm64 (isTermux=true)`、**以及 Review Focus #1：`linux/arm64` + `TERMUX_VERSION='0.118.1'` → `android-arm64 (isTermux=true)`**、未知架构返回 `supported: false`。
2. `EncryptedStore`：初始化生成 32 字节 `master.key` 与配对密钥；写入含模拟 Cookie 与代理密码的凭据后，断言磁盘上 `vault.enc.json` 与 `settings.json` 原始文本均不包含明文 Cookie、配对密钥或代理密码；重新实例化后完整解密恢复；篡改 `vault.enc.json` 的密文或 authTag 后抛出可识别校验错误；`updateProxyConfig(..., preserveExistingCredentials=true)` 保留原加密密码。

- [ ] **Step 2: 运行测试确认失败**

Run: `node --test server-plugin/test/platform-storage.test.mjs`
Expected: FAIL (`ERR_MODULE_NOT_FOUND`)

- [ ] **Step 3: 创建 `server-plugin/package.json`、`engine-manifest.json`、`.gitignore` 规则并实现 `platform.mjs` 与 `storage.mjs`**

- `server-plugin/package.json`：`"name": "ais-companion-st-server-plugin"`, `"version": "1.1.0"`, `"type": "module"`, `"main": "index.mjs"`, 无 `dependencies`。
- `server-plugin/engine-manifest.json`：`version: "1.1.0"`, `releaseRepo: "wthora597-creator/ais-companion"`, `releaseTag: "v1.1.0"`, `checksumsAsset: "SHA256SUMS-1.1.0"`, `platforms` 映射 7 个平台的 `binaryName`、`assetName` (`ais-service-<platformId>-1.1.0.gz`)、`sha256`（空字符串表示从同 Release `SHA256SUMS` 校验）。
- `platform.mjs`：纯函数平台检测、`resolveDataDir` 优先读 `AIS_PLUGIN_DATA_DIR` 否则 `<pluginDir>/.data`。
- `storage.mjs`：AES-256-GCM（随机 12 字节 IV + 16 字节 authTag），原子写盘（写 `.tmp.<rand>` → `fs.rename`），Unix 下强制 `0o700` 目录与 `0o600` 文件；默认 `PluginSettings` 含 `listenPort: 41891`, `queueMaxSize: 4`, `queueTimeoutSec: 60`, `autoStartService: true`, `lazyWakeEnabled: true`, `idleSleepMinutes: 0`, `wakeLockMode: 'auto'`。
- `.gitignore`：追加 `server-plugin/.data/`、`server-plugin/bin/`。

- [ ] **Step 4: 运行测试确认全部通过**

Run: `node --test server-plugin/test/platform-storage.test.mjs`
Expected: PASS（0 failed）

- [ ] **Step 5: 提交本阶段变更（如当前目录为独立 git 仓则提交，否则保持清晰工作区记录）**

---

### Task 2: Termux 按需 WakeLock 控制器与跨平台引擎下载/校验管理器

**Files:**
- Create: `server-plugin/src/wakelock.mjs`
- Create: `server-plugin/src/engine-manager.mjs`
- Test: `server-plugin/test/wakelock-engine.test.mjs`

**Interfaces:**
- Consumes: `detectPlatform`, `ensureExecutable` from `platform.mjs`
- Produces:
  - `server-plugin/src/wakelock.mjs`:
    - `class WakeLockController` (constructor `{ isTermux, mode, releaseDelayMs?, maxHoldMs?, spawnFn?, commandExistsFn? }`):
      - `getStatus(): { supported: boolean, mode: 'auto'|'always'|'off', held: boolean, activeRequests: number }`
      - `setMode(mode: 'auto'|'always'|'off'): void`
      - `onServiceRunning(running: boolean): void`
      - `beginRequest(): () => void`（返回幂等 release 回调，引用计数降为 0 时延迟 `releaseDelayMs` 默认 15000ms 释放；单次持有上限 `maxHoldMs` 默认 1200000ms）
      - `dispose(): void`（强制立即释放并清理定时器）
  - `server-plugin/src/engine-manager.mjs`:
    - `class EngineManager` (constructor `{ pluginDir, dataDir, manifestPath, platformInfo?, getProxyConfig?, onProgress? }`):
      - `getStatus(): EngineStatusSnapshot`（含 `platformId`, `supported`, `installed`, `source`, `binaryPath`, `expectedBinaryName`, `manualBinDir`, `version`, `downloadState`, `bytesDownloaded`, `totalBytes`, `progressPercent`, `error`, `errorCode`）
      - `rescan(): Promise<EngineStatusSnapshot>`
      - `downloadEngine(options?: { releaseBaseUrl?: string }): Promise<EngineStatusSnapshot>`
      - `cancelDownload(): { cancelled: boolean }`

- [ ] **Step 1: 编写 WakeLock 与 EngineManager 失败测试**

在 `server-plugin/test/wakelock-engine.test.mjs` 编写测试：
1. `WakeLockController`：
   - 非 Termux 环境 `supported === false`，绝不调用外部命令；
   - Termux `auto` 模式：并发两次 `beginRequest()` 仅触发 1 次 `termux-wake-lock`；第一次释放后仍保持持有；第二次释放后在 `releaseDelayMs`（测试设为 40ms）后触发 1 次 `termux-wake-unlock`；重复调用同一个 release 回调幂等不减负；
   - `always` 模式：`onServiceRunning(true)` 立即加锁，`dispose()` 立即解锁；`off` 模式永不加锁。
2. `EngineManager`（启动本地 `node:http` 测试服务器模拟 GitHub Release）：
   - 优先级查找：`AIS_SERVICE_BINARY` > `<pluginDir>/bin/<binaryName>` > `<dataDir>/bin/<binaryName>`；
   - 正常下载 `.gz` + 从远端 `SHA256SUMS-1.1.0` 读取期望哈希 → 校验通过 → 解压至 `<dataDir>/bin/<binaryName>` → 原子落盘且内容字节一致；
   - **Review Focus #4**：
     - 远端返回被篡改的 `.gz`（SHA-256 不匹配）→ 拒绝安装、返回 `engine_verify_failed`、清理临时文件且**保留既有可用二进制不被覆盖**；
     - 远端返回非 gzip 垃圾数据 → 拒绝安装并清理临时文件；
     - 清单含非法 `../evil` 文件名 → 直接拒绝并报 `invalid_input`；
     - `cancelDownload()` 中断进行中下载并清理 `.part` 临时文件；
     - 配置 HTTP 代理时通过代理 CONNECT/转发完成下载。

- [ ] **Step 2: 运行测试确认失败**

Run: `node --test server-plugin/test/wakelock-engine.test.mjs`
Expected: FAIL

- [ ] **Step 3: 实现 `server-plugin/src/wakelock.mjs` 与 `server-plugin/src/engine-manager.mjs`**

- `engine-manager.mjs` 使用纯 Node 内置 `node:http` / `node:https` + `node:net`（HTTP 代理支持直连转发与 HTTPS CONNECT 隧道，SOCKS5 代理用原生 40 行 RFC 1928 握手实现零依赖支持）+ `node:zlib.createGunzip()` + `node:crypto.createHash('sha256')`；校验 `.gz` 资产哈希（支持清单内嵌哈希或同 Release `SHA256SUMS` 哈希，二者皆无时严格拒绝安装，绝不跳过校验）；校验通过后在 `<dataDir>/bin/` 写 `.tmp.<rand>` → `chmod 0o755` → `rename` 原子替换；严格校验 `path.basename(binaryName) === binaryName` 防路径穿越。

- [ ] **Step 4: 运行测试确认全部通过**

Run: `node --test server-plugin/test/wakelock-engine.test.mjs`
Expected: PASS

---

### Task 3: `ais-service` 子进程监管器（控制通道、事件流、9 态生命周期与空闲休眠）

**Files:**
- Create: `server-plugin/src/worker-supervisor.mjs`
- Test: `server-plugin/test/worker-supervisor.test.mjs`

**Interfaces:**
- Consumes: `EncryptedStore` (`storage.mjs`), `EngineManager` (`engine-manager.mjs`), `WakeLockController` (`wakelock.mjs`)
- Produces:
  - `server-plugin/src/worker-supervisor.mjs`:
    - `class WorkerSupervisor` (extends `EventEmitter`):
      - `getState(): { state: string, internalBaseUrl: string, internalPort: number, uptimeMs: number, sleeping: boolean, manuallyStopped: boolean, recoveryAttempt: number, maxRecoveryAttempts: number, lastError: string, accountSnapshot: object, latestEventSeq: number, droppedEvents: number }`
      - `getBufferedEvents(): ControlEventMessage[]`, `subscribeEvents(fn): () => void`
      - `start(options?: { reason?: string, waitForAccountMs?: number }): Promise<{ ok: boolean, state: string, error_code?: string, error?: string }>`
      - `stop(options?: { manual?: boolean, sleeping?: boolean }): Promise<void>`
      - `ensureRunning(options?: { allowFromManualStop?: boolean, waitForAccountMs?: number }): Promise<{ ok: boolean, internalBaseUrl?: string, state: string, error_code?: string, error?: string }>`（Single-Flight 并发合并）
      - `sendControl(method: string, params?: object, timeoutMs?: number): Promise<RpcResult<any>>`
      - `validateAccountRaw(rawBytes: Buffer): Promise<{ state: string, deviceBound: boolean }>`（调用 `ais-service --check-account`）
      - `validateProxyRaw(proxyCfg: object): Promise<boolean>`（调用 `ais-service --validate-proxy`）
      - `syncActiveAccount(options?: { forceCancel?: boolean }): Promise<RpcResult<any>>`
      - `notifyActivity(): void`（重置空闲休眠计时器）
      - `notifyNetworkChanged(reason: string): Promise<void>`
      - `dispose(): Promise<void>`（关闭子进程与所有定时器，超时 5s 兜底强杀）

- [ ] **Step 1: 编写 WorkerSupervisor 失败测试（使用可控 Node mock worker + 真实 `ais-service.exe` 冒烟）**

在 `server-plugin/test/worker-supervisor.test.mjs` 编写测试：
1. 正常启动：`ais-service` 以 `listen: "127.0.0.1:0"` 和显式 `cacheDir: <dataDir>/cache`（**Review Focus #1**）启动，解析 `ready http://127.0.0.1:<port>/v1`，转发 `ctrl` RPC 收到匹配 `id` 的 `ctrl_reply`，接收 `ctrl_event` 并分配/传递单调 `seq`（超 128 条溢出时发射 `events_overflow`）。
2. 意外崩溃退避重启：mock worker 意外以退出码 1 退出 → 进入 `runtime_recovering` → 按可注入短退避（测试注入 `[20, 40, 80]` ms，默认生产为 `[1000, 3000, 8000]` ms）最多自动重启 3 次 → 第 3 次仍失败进入 `fatal_error`；稳定运行超过复位窗口后重置计数。
3. 禁止自动重启边界：收到 `reauth_required`、或用户 `stop({ manual: true })`、或 `start_error port_unavailable` / `core_initialization_failed` 时，绝不自动重启。
4. 空闲自动休眠：设置 `idleSleepMinutes`（测试注入短 `idleSleepMs: 80`）且无活动请求时，自动优雅停止子进程并标记 `sleeping = true`；调用 `ensureRunning()` 时立即重新拉起。
5. 真实二进制冒烟：当 `dist/windows-1.0.0/ais-service.exe` 存在时，用真实 `ais-service.exe` 启动 → 调用 `service.status` 与 `service.health_check` → `dispose()` 验证进程干净退出零残留。

- [ ] **Step 2: 运行测试确认失败**

Run: `node --test server-plugin/test/worker-supervisor.test.mjs`
Expected: FAIL

- [ ] **Step 3: 实现 `server-plugin/src/worker-supervisor.mjs`**

- 复用 `cmd/service/main.go` 既有 stdin/stdout 行协议：首行 JSON settings（带 `pairingKey`、`listen: "127.0.0.1:0"`、`cacheDir`、`proxyConfig`、`maxQueueSize`、`queueTimeoutMs`、`fixtureSessionExpiry`、`eventsSubscribe: true`），后续发 `ctrl <JSON>\n`，解析 `ready` / `ctrl_reply` / `ctrl_event` / `account_status`。
- `ensureRunning` 内部维护单一 `inFlightStart` Promise，合并所有并发启动与懒唤醒调用。
- 启动后若 `storage.getActiveAccount()` 存在，自动通过 `account.set_active`（base64 raw bytes，发送后立即 `Buffer.fill(0)` 清零）装载活动账户。
- 所有向 stdout/stderr 的诊断日志严格脱敏，永不打印 stdin 载荷或 Cookie。

- [ ] **Step 4: 运行测试确认全部通过**

Run: `node --test server-plugin/test/worker-supervisor.test.mjs`
Expected: PASS

---

### Task 4: 环回 OpenAI 网关（鉴权、Single-Flight 懒唤醒、零缓冲 SSE 透传与取消传播）

**Files:**
- Create: `server-plugin/src/gateway.mjs`
- Test: `server-plugin/test/gateway.test.mjs`

**Interfaces:**
- Consumes: `EncryptedStore` (`storage.mjs`), `WorkerSupervisor` (`worker-supervisor.mjs`), `WakeLockController` (`wakelock.mjs`), `EngineManager` (`engine-manager.mjs`)
- Produces:
  - `server-plugin/src/gateway.mjs`:
    - `class LoopbackGateway`:
      - `start(port: number): Promise<{ port: number, baseUrl: string }>`
      - `switchPort(newPort: number): Promise<{ ok: boolean, port: number, baseUrl: string, error_code?: string, error?: string }>`（先绑新端口，成功再关旧端口，失败无损回滚）
      - `stop(): Promise<void>`
      - `getListenInfo(): { listening: boolean, port: number, baseUrl: string, activeProxyRequests: number }`

- [ ] **Step 1: 编写环回网关与软保活失败测试**

在 `server-plugin/test/gateway.test.mjs` 编写测试（配合真实 `ais-service.exe` 或轻量内部 HTTP worker）：
1. **严格安全边界 & Review Focus #2**：
   - 非法 `Host` 头（如 `evil.example:41891`）返回 403；
   - 缺失或错误 Bearer Key 调用 `/v1/models`、`/v1/chat/completions` 返回 401，**且断言未调用 `ensureRunning()`、未触发 WakeLock**；
   - 未暴露任何管理路由（`/rpc` 等返回 404）；
   - `/health` 无认证可访问，返回 `service: "ais-companion"`, `protocol: 1`, `host_mode: "st-server-plugin"`, `worker_alive`, `lazy_wake_enabled`, `engine_ready`。
2. **Single-Flight 懒唤醒 & Review Focus #3**：
   - 处于 `sleeping` 或子进程被强杀后，并发发起 2 个带合法 Bearer Key 的 `/v1/models` 请求 → 断言只执行 1 次启动、两条请求均返回 200；
   - 用户手动 `stop({ manual: true })` 后，请求返回 503 `service_not_running` 且**不偷偷拉起**；
   - `reauth_required` 状态下返回 401 `reauth_required` 且**不重启**。
3. **零缓冲 SSE 透传与中途取消（Review Focus #3）**：
   - 发起流式 `/v1/chat/completions`（如 `[ais-test:hold]` 或可控流式 mock）→ 收到首片立即到达客户端（验证非整包缓冲）→ 客户端 Abort 断连 → 断言上游内部连接在 500ms 内被销毁，且 `WakeLockController.getStatus().activeRequests === 0`。
4. **端口热切换与失败回滚**：
   - 切换到新空闲端口 → 新端口响应 `/health`，旧端口关闭；
   - 切换到已被占用的端口 → 返回 `port_unavailable`，原端口继续正常服务。

- [ ] **Step 2: 运行测试确认失败**

Run: `node --test server-plugin/test/gateway.test.mjs`
Expected: FAIL

- [ ] **Step 3: 实现 `server-plugin/src/gateway.mjs`**

- 使用 `node:http.createServer` 严格绑定 `'127.0.0.1'`。
- 常量时间比对 `Authorization: Bearer <token>`（`crypto.timingSafeEqual` 对 SHA-256 摘要比对避免长度侧信道）。
- 请求流式透传时调用 `res.flushHeaders()`、透传 `Content-Type: text/event-stream`、附加 `X-Accel-Buffering: no`，`upstreamRes.pipe(res)`；注册 `req.on('aborted')` 与 `res.on('close')` 立即 `upstreamReq.destroy()` 并确保 `wakeRelease()` 在 `finally` 精确调用一次。
- 遇到 `ECONNREFUSED` 且 `!res.headersSent` 时，在 `lazyWakeEnabled && !manuallyStopped` 下允许最多 1 次重唤醒并重放请求。

- [ ] **Step 4: 运行测试确认全部通过**

Run: `node --test server-plugin/test/gateway.test.mjs`
Expected: PASS

---

### Task 5: 统一宿主控制器、Express 路由与 SillyTavern 插件入口

**Files:**
- Create: `server-plugin/src/diagnostics.mjs`
- Create: `server-plugin/src/controller.mjs`
- Create: `server-plugin/src/routes.mjs`
- Create: `server-plugin/index.mjs`
- Test: `server-plugin/test/plugin-routes.test.mjs`

**Interfaces:**
- Consumes: `platform.mjs`, `storage.mjs`, `wakelock.mjs`, `engine-manager.mjs`, `worker-supervisor.mjs`, `gateway.mjs`
- Produces:
  - `server-plugin/index.mjs`（SillyTavern Server Plugin 规范导出）：
    - `export const info = { id: 'ais-companion', name: 'AIS 本地伴侣', description: '...' }`
    - `export async function init(router): Promise<void>`
    - `export async function exit(): Promise<void>`
  - `server-plugin/src/controller.mjs`:
    - `class PluginController`：实现 `desktop-ui` 全部 RPC Action（`host.bootstrap`, `service.*`, `pairing.*`, `offline.*`, `accounts.*`, `models.*`, `queue.*`, `history.*`, `errors.explain`, `diagnostics.*`, `config.*`, `engine.*`, `config.update_plugin_keepalive`, `update.status` 安全桩）与 `getMeta()`、`getRedactedDiagnostics()`、`dispose()`。
  - `server-plugin/src/routes.mjs`:
    - `mountRoutes(router, controller, options)`: 挂载 `GET /meta`, `GET /ui`, `POST /rpc`, `GET /events` (SSE), `GET /diagnostics/download` 与多用户管理员校验中间件。

- [ ] **Step 1: 编写控制面路由、权限与生命周期失败测试**

在 `server-plugin/test/plugin-routes.test.mjs` 编写测试（使用轻量模拟 Express-like router 或直接启动 `http.Server` 包装 Express/ST 路由）：
1. ST 插件导出检查：`info.id === 'ais-companion'`，`typeof init === 'function'`，`typeof exit === 'function'`。
2. **Review Focus #5（多用户权限隔离）**：
   - `req.user = { profile: { admin: false } }` 访问 `POST /rpc`、`GET /events`、`GET /diagnostics/download` → 返回 403；
   - `req.user = { profile: { admin: true } }` 或单用户模式（`req.user` 未设置或 `admin: true`）→ 正常返回 200。
3. 完整 RPC 闭环：`host.bootstrap` 返回 `hostCapabilities.kind === 'st-server-plugin'`、`supportsTray: false`、`supportsAppUpdater: false`、`engine` 状态与 `keepalive` 配置；`offline.sign_in` / `service.start` / `config.update_plugin_keepalive` / `diagnostics.get`（断言无 Cookie/配对密钥/代理密码泄漏）/ `GET /events` 推送实时 SSE 事件 / `GET /diagnostics/download` 返回附件头。
4. `exit()` 钩子：干净关闭环回网关、终止 `ais-service` 子进程并释放 WakeLock。

- [ ] **Step 2: 运行测试确认失败**

Run: `node --test server-plugin/test/plugin-routes.test.mjs`
Expected: FAIL

- [ ] **Step 3: 实现 `diagnostics.mjs`、`controller.mjs`、`routes.mjs`、`index.mjs`**

- `routes.mjs` 兼容 ST Express 的 JSON body parser（如果 `req.body` 已被 ST 的 `express.json()` 解析则直接复用，否则内部受限 512 KiB 流式读取解析，确保单独测试和 ST 环境均稳健）。
- `GET /ui` 返回 `server-plugin/ui/index.html`（注入轻量 CSP 响应头与 `Cache-Control: no-store`）；若尚未构建则返回清晰中文提示页。
- `index.mjs` 中 `init(router)` 启动环回网关；若 `settings.autoStartService && engineInstalled` 且未手动停止，则异步非阻塞拉起 `ais-service`（绝不阻塞 ST 启动流程！）；同时监听 `SIGINT`/`SIGTERM` 兜底配合 ST 的 `exit()` 钩子防孤儿进程。

- [ ] **Step 4: 运行测试确认全部通过**

Run: `node --test server-plugin/test/plugin-routes.test.mjs`
Expected: PASS

---

### Task 6: `desktop-ui` 双宿主适配（`WebPluginBridge` + 引擎引导 + 移动端保活面板）与单文件同步

**Files:**
- Modify: `desktop-ui/src/bridge/types.ts`
- Modify: `desktop-ui/src/bridge/host.ts`
- Modify: `desktop-ui/src/App.tsx`
- Modify: `desktop-ui/src/pages/OverviewPage.tsx`
- Modify: `desktop-ui/src/pages/NetworkPage.tsx`
- Modify: `desktop-ui/src/pages/DiagnosticsPage.tsx`
- Create: `server-plugin/ui/index.html`（由 `desktop-ui` 构建产出并同步）
- Test: `desktop-ui` TypeScript 编译 + Vite 构建 + Node 侧桥接逻辑测试 `server-plugin/test/web-bridge-contract.test.mjs`

**Interfaces:**
- Consumes: `server-plugin` `/api/plugins/ais-companion/rpc` & `/events` & `/diagnostics/download`
- Produces:
  - `desktop-ui/src/bridge/types.ts` 新增：`EngineStatusSnapshot`, `PluginKeepaliveSettings`, `HostCapabilities` 及 `BootstrapPayload.hostCapabilities?`
  - `desktop-ui/src/bridge/host.ts` 新增方法：`get hostKind()`, `getEngineStatus()`, `downloadEngine()`, `cancelEngineDownload()`, `rescanEngine()`, `updatePluginKeepalive(...)`；在 `st-server-plugin` 模式下自动走 HTTP POST + ST CSRF token（**Review Focus #5**：遇 403 自动刷新 `/csrf-token` 重试一次）+ `EventSource` SSE 订阅 + 浏览器 `<input type="file">` 选文件 + 浏览器剪贴板复制/兜底 + 诊断 JSON 触发下载。

- [ ] **Step 1: 编写前后端 RPC 契约一致性测试（防字段漂移）**

在 `server-plugin/test/web-bridge-contract.test.mjs` 编写测试：验证 `desktop-ui/src/bridge/host.ts` 中调用的每一个 RPC action（除浏览器本地处理的 `clipboard.*`/`shell.open_url`/`accounts.import_file` 外）都在 `server-plugin/src/controller.mjs` 中有对应处理，且 `host.bootstrap` 返回结构满足 `BootstrapPayload`（含 `hostCapabilities`）。

- [ ] **Step 2: 扩展 `types.ts` 与 `host.ts` 支持双宿主（`webview2` + `st-server-plugin`）**

- 保持 Windows WebView2 分支 100% 原样不变。
- `st-server-plugin` 分支自动识别 `window.location.pathname.includes('/api/plugins/ais-companion')`：
  - `fetchCsrfToken()` 调用同源 `/csrf-token`，POST `/api/plugins/ais-companion/rpc` 时携带 `X-CSRF-Token` 与 `credentials: 'same-origin'`，若响应 HTTP 403 则清空缓存重新拉取 CSRF 令牌并重试一次；
  - `EventSource('/api/plugins/ais-companion/events')` 监听 `message` 派发 `ControlEventMessage`，断线重连后派发内部 resync 触发 `refreshAll()`；
  - `accounts.import_file` 在浏览器端创建临时 `<input type="file" accept=".json,.txt">`，检查大小 `<= 256 KiB` 后读文本调 `accounts.import_text`；
  - `clipboard.copy_endpoint` / `clipboard.copy_pairing_key` 先通过 `pairing.get`（或端点）取文本，用 `navigator.clipboard.writeText`（非安全上下文回退 `textarea + execCommand('copy')`），60 秒后仅在页签获焦且剪贴板匹配时尝试清理；
  - `diagnostics.save` 触发浏览器下载 `/api/plugins/ais-companion/diagnostics/download`。

- [ ] **Step 3: 按 `hostCapabilities` 条件适配 `App.tsx`、`OverviewPage.tsx`、`NetworkPage.tsx`、`DiagnosticsPage.tsx`**

- `App.tsx`：监听 `engine_state_changed` 事件实时更新 `data.hostCapabilities.engine`（下载进度条平滑刷新）；副标题在插件模式下显示 `ST 服务端插件 · <platformId>`。
- `OverviewPage.tsx`：在 `hostCapabilities?.kind === 'st-server-plugin'` 且 `!engine.installed` 时，在主操作台上方渲染**引擎引导卡**（展示当前识别平台、期望文件名、「一键下载引擎」按钮与进度条/取消按钮、以及离线放入路径 `manualBinDir` 与「重新扫描」按钮）；已安装时展示引擎状态标签。
- `NetworkPage.tsx`：当 `hostCapabilities?.supportsTray === false` 时，用 **`04.C 服务托管与移动端保活`** 替换 Windows 托盘/开机自启区块（提供：随 ST 启动自动运行服务、请求懒唤醒开关、空闲休眠时间选项 `关闭/15分/30分/60分`、Termux WakeLock 模式 `auto/always/off` 与状态指示；并调整代理说明文案为平台中立描述）。
- `DiagnosticsPage.tsx`：当 `hostCapabilities?.supportsAppUpdater === false` 时隐藏 `05.C 应用内版本检测与安全更新`；当 `hostCapabilities?.supportsOpenDiagnosticsDir === false` 时隐藏「打开报告目录」按钮。

- [ ] **Step 4: 构建 `desktop-ui` 单文件并同步到 `server-plugin/ui/index.html`，运行契约测试**

Run:
```powershell
pnpm --dir desktop-ui build
Copy-Item desktop-ui/dist/index.html server-plugin/ui/index.html -Force
node --test server-plugin/test/web-bridge-contract.test.mjs
```
Expected: TypeScript + Vite 构建零错误，`server-plugin/ui/index.html` 生成成功，契约测试 PASS。

---

### Task 7: `extension/` 前端扩展双模升级（服务端插件托管模式 + 独立伴侣兼容模式）

**Files:**
- Modify: `extension/index.js`
- Modify: `extension/style.css`
- Modify: `extension/manifest.json`（版本号同步至 `1.1.0`）
- Test: `server-plugin/test/extension-dualmode.test.mjs`

**Interfaces:**
- Consumes: `GET /api/plugins/ais-companion/meta`, `POST /api/plugins/ais-companion/rpc`（使用 `SillyTavern.getContext().getRequestHeaders()` 兼容 CSRF 与登录态）
- Produces: 保持 `#ais-companion-settings` DOM 锚点与既有选择器兼容（`scripts/st-test.cjs` 零破坏），并新增托管模式快捷操作与一键打开 `/api/plugins/ais-companion/ui`

- [ ] **Step 1: 编写扩展双模逻辑验证测试**

在 `server-plugin/test/extension-dualmode.test.mjs` 使用 Playwright（或 JSDOM/mock DOM）测试 `extension/index.js` 的两种运行模式：
1. **托管模式**（`/api/plugins/ais-companion/meta` 返回 200，哪怕 `location.hostname` 是局域网 IP `192.168.1.20` 而非 loopback）：
   - 不显示“仅限本机”阻断；
   - 显示插件托管状态、平台标识、端口、「打开完整控制台」（指向 `/api/plugins/ais-companion/ui`，`target="_blank"`）、快捷「启动/停止服务」、「配置本地连接」与「复制配对密钥」；
   - 点击「配置本地连接」保留既有防误覆盖检查并正确写入 ST `Custom` 端点与开启流式。
2. **独立伴侣模式**（`/api/plugins/ais-companion/meta` 返回 404）：
   - 100% 回退至现有逻辑：非 loopback 显示提示，loopback 下显示端口输入、「检测服务」、「配置本地连接」、「复制端点」、「打开伴侣程序」（`ais-companion://open`）。

- [ ] **Step 2: 升级 `extension/index.js`、`extension/style.css` 与 `extension/manifest.json`**

- 严格遵守零全局污染与宿主主题自适应（所有类名沿用 `ais-mb-*` 前缀）。
- 在「配置本地连接」中保持原有安全守卫（绝不覆盖用户已有的非 AIS Custom 配置）。
- 托管模式下通过 `SillyTavern?.getContext?.()?.getRequestHeaders?.()` 携带 ST CSRF 令牌调用 `/api/plugins/ais-companion/rpc`。

- [ ] **Step 3: 运行扩展双模测试确认通过**

Run: `node --test server-plugin/test/extension-dualmode.test.mjs`
Expected: PASS

---

### Task 8: `v1.1.0` 版本元数据先行同步与跨平台原生引擎构建链（Android Termux ARM64 PIE / Linux / macOS + CI）

**Files:**
- Modify: `internal/core/core.go`（`Version = "1.1.0"`）
- Modify: `windows/Companion.cs`（`Version = "1.1.0"`, `AssemblyVersion("1.1.0.0")`）
- Modify: `windows/Install.ps1`（`version.txt` 写入 `'1.1.0'`）
- Modify: `desktop-ui/package.json`（`1.1.0`）
- Create: `scripts/build-service-android.sh`
- Create: `scripts/build-service-linux.sh`
- Create: `scripts/build-service-macos.sh`
- Create: `.github/workflows/release-server-plugin.yml`
- Test: 实编 `1.1.0` 版 `ais-service-android-arm64`（ELF PIE + 零 `libc++_shared.so` 验证）、`ais-service-linux-amd64`（WSL 实跑 `scripts/smoke.py`）与 `libais.so`（v13 Android APK 依赖）

**Interfaces:**
- Consumes: 现有 `scripts/mag_overlay.py`、`native/mag/*`、`cmd/service/main.go`、WSL `/home/developer/ais-companion-work`（NDK r30 + Bionic SpiderMonkey + libwebp + Go 1.27.4）
- Produces:
  - 全仓 Go / Windows / 前端元数据统一为 `1.1.0`（确保随后编译的所有原生二进制内部诊断版本均为 `1.1.0`）
  - `scripts/build-service-android.sh <ndk> <deps> <moz-obj> <out-bin> [aarch64|x86_64]` → Bionic PIE 可执行文件 `ais-service-android-arm64`
  - `scripts/build-service-linux.sh <go-dir> <work-dir> <out-bin> [amd64|arm64]` → Linux 可执行文件 `ais-service-linux-amd64` / `ais-service-linux-arm64`
  - `scripts/build-service-macos.sh <go-dir> <work-dir> <out-bin> [arm64|amd64]` → macOS 可执行文件
  - `.github/workflows/release-server-plugin.yml` → 6 平台引擎 `.gz` + `SHA256SUMS` + 轻量插件 ZIP + 镜像仓同步工作流

- [ ] **Step 1: 先行同步 Go / Windows / 前端版本号至 `1.1.0` 并重编同步 `server-plugin/ui/index.html`**

更新 `internal/core/core.go`、`windows/Companion.cs`、`windows/Install.ps1`、`desktop-ui/package.json` 为 `1.1.0`（确保后续所有 `ais-service` 与 APK 原生库都内嵌 `1.1.0` 版本号）。

- [ ] **Step 2: 编写 `scripts/build-service-android.sh` 并在 WSL 实编验证 Android Termux ARM64 PIE 引擎（及 v13 `libais.so`）**

- 复用 `scripts/build-android-mag.sh` 的 Mag 校验、overlay 生成与 NDK r30 链接参数，但改为 `-buildmode=pie` 编译 `./cmd/service`（而非 `-buildmode=c-shared ./cmd/android`）。
- 构建后使用 `llvm-readelf` 强制断言：
  - ELF Class = `ELF64`，Type = `DYN (Position-Independent Executable)`，Machine = `AArch64`；
  - `NEEDED` 列表仅含 Android Bionic 系统库（`libm.so`, `libdl.so`, `liblog.so`, `libandroid.so`, `libc.so`），**绝不含 `libc++_shared.so`**。
- 顺带执行一次 `scripts/build-android-mag.sh` 产出 `1.1.0` 对应的 `.work/out/libais-1.1.0-arm64.so` 供 Task 9 打包 v13 APK。

Run (in WSL Ubuntu-24.04):
```bash
bash scripts/build-service-android.sh \
  /home/developer/ais-companion-work/toolchain/android-ndk-r30 \
  /home/developer/ais-companion-work/deps \
  /home/developer/ais-companion-work/obj-android \
  dist/engines-1.1.0/ais-service-android-arm64 aarch64
```
Expected: 产出 `dist/engines-1.1.0/ais-service-android-arm64` 且所有 ELF 断言通过。

- [ ] **Step 3: 编写 `scripts/build-service-linux.sh` 并在 WSL 实编验证 `ais-service-linux-amd64`**

- 拉取并校验上游 `Mag1cFall/firefox` (`spidermonkey-v158.0.1-aistudio2api.2-linux-amd64-gnu.tar.gz`) 与 `Mag1cFall/libwebp` (`libwebp-v1.6.0-aistudio2api.1-linux-amd64-gnu.tar.gz`)，应用 `mag_overlay.py` 编译 `./cmd/service`。
- 在 WSL Ubuntu 中直接运行 `python3 scripts/smoke.py --service dist/engines-1.1.0/ais-service-linux-amd64 --port 41894` 实测原生引擎真实启动、离线对话与优雅退出，并断言其诊断 `version === "1.1.0"`。

Expected: `ais-service-linux-amd64` 产出且 `smoke.py` 在 WSL Linux 中全绿通过。

- [ ] **Step 4: 编写 `scripts/build-service-macos.sh` 与 `.github/workflows/release-server-plugin.yml`**

- `build-service-macos.sh` 完整对接上游 `darwin-arm64` / `darwin-amd64` SpiderMonkey 与 libwebp 资产并校验 SHA-256。
- `.github/workflows/release-server-plugin.yml` 配置 6 平台构建矩阵（`windows-latest`、`ubuntu-latest`、`macos-14` / `macos-15`）、压缩单文件 `.gz`、汇总 `SHA256SUMS`、打包 `ais-companion-st-server-plugin-<ver>.zip`，以及带安全门禁的可选镜像仓同步步骤（`wthora597-creator/ais-companion-st-server-plugin`）。

---

### Task 9: `scripts/build.py` 全量 `v1.1.0` 打包、发行审计门禁与文档更新

**Files:**
- Modify: `scripts/build.py`（`VERSION = "1.1.0"`, `ANDROID_VERSION_CODE = 13`, 新增 `server-plugin` / `engine-gz` 子命令，将 `ais-companion-st-server-plugin-1.1.0.zip` 纳入 `release_artifact_names()`，升级 `audit-release` 覆盖 `server-plugin/`、`server-plugin/ui/index.html` 哈希一致性与零泄漏扫描）
- Modify: `README.md`, `docs/GUIDE.md`, `docs/hosts.md`
- Create: `docs/1.1.0.md`（服务端插件与全平台构建说明、Termux 保活指南与验证记录）
- Preserve untouched: `dist/*1.0.0*`、`evidence/SHA256SUMS-1.0.0.txt`

- [ ] **Step 1: 扩展 `scripts/build.py` 支持 `v1.1.0`、`server-plugin`、`engine-gz` 与扩展版 `audit-release`**

- `scripts/build.py` 新增：
  - `server-plugin` 子命令：调用 `pnpm --dir desktop-ui build` → 复制 `desktop-ui/dist/index.html` 到 `server-plugin/ui/index.html` → 打包轻量插件 ZIP `dist/ais-companion-st-server-plugin-1.1.0.zip`（根目录 `ais-companion/` 下放 `package.json`, `index.mjs`, `engine-manifest.json`, `src/*`, `ui/index.html`）；支持 `--bundle-platform <platformId> --bundle-binary <path>` 额外打出单平台开箱即用整合包 `dist/ais-companion-st-server-plugin-<platformId>-1.1.0.zip`；
  - `engine-gz` 子命令：将已编译好的各平台二进制压缩为确定性 `dist/ais-service-<platformId>-1.1.0.gz`（gzip `mtime=0` 可复现哈希），并输出/回填 `server-plugin/engine-manifest.json` 中已构建平台的 SHA-256（未在本地构建的 macOS 留空供 CI 填充）；
  - `audit-release`：加入 `server-plugin` 到 `scan_roots`（排除 `.data` 与 `bin`）、检查 `master.key`/`vault.enc.json` 不存在于源码树、核验 `server-plugin/package.json` 与 `engine-manifest.json` 版本为 `VERSION`、核验 `server-plugin/ui/index.html` 与 `desktop-ui/dist/index.html` SHA-256 完全一致。

- [ ] **Step 2: 执行 `v1.1.0` 全链路构建与打包（保留 `1.0.0` 工件无损）**

Run:
```powershell
python -X utf8 scripts/build.py windows --go C:/Users/developer\go-sdk\go\bin\go.exe --mingw .work\llvm-mingw-20261020-ucrt-x86_64
python -X utf8 scripts/build.py android --go C:/Users/developer\go-sdk\go\bin\go.exe --mag-library .work\out\libais-1.1.0-arm64.so
python -X utf8 scripts/build.py engine-gz --platform windows-amd64 --binary dist/windows-1.1.0/ais-service.exe
python -X utf8 scripts/build.py engine-gz --platform android-arm64 --binary dist/engines-1.1.0/ais-service-android-arm64
python -X utf8 scripts/build.py engine-gz --platform linux-amd64 --binary dist/engines-1.1.0/ais-service-linux-amd64
python -X utf8 scripts/build.py server-plugin
python -X utf8 scripts/build.py extension
python -X utf8 scripts/build.py source
python -X utf8 scripts/build.py checksums
python -X utf8 scripts/build.py audit-release --require-artifacts
```
Expected: 所有 `1.1.0` 核心发行包（含 Windows、Android v13 APK、ST 服务端插件、ST 扩展、源码包及 3 平台实编引擎 `.gz`）成功产出，`audit-release --require-artifacts` 返回 `passed: true`，且 `1.0.0` 旧文件及 `evidence/SHA256SUMS-1.0.0.txt` 完整无损。

- [ ] **Step 3: 更新文档 `README.md`、`docs/GUIDE.md`、`docs/hosts.md` 与 `docs/1.1.0.md`**

- 补充 SillyTavern 服务端插件全平台安装步骤（含 Termux 安装、保活建议、离线放引擎路径、独立伴侣并存说明）。

---

### Task 10: 真实 SillyTavern + 真实浏览器端到端验收（桌面 + 移动视口 + 强杀懒唤醒实测）

**Files:**
- Create: `scripts/st-plugin-test.cjs`
- Test: 真实 `C:/Users/developer\SillyTavern` + 真实 `ais-service.exe` + Playwright Chromium（桌面 + Pixel 7 移动视口）

- [ ] **Step 1: 编写真实 SillyTavern 服务端插件 E2E 脚本 `scripts/st-plugin-test.cjs`**

脚本在临时隔离目录中：
1. 配置独立 ST `config.yaml`（随机隔离端口如 `18761`，`enableServerPlugins: true`, `enableServerPluginsAutoUpdate: false`），通过环境变量 `AIS_PLUGIN_DATA_DIR` 和 `AIS_SERVICE_BINARY` 指向临时数据目录与真实 `dist/windows-1.1.0/ais-service.exe`，并将 `server-plugin/` 复制/链接至临时测试插件目录、将 `extension/` 复制到隔离用户扩展目录。
2. 启动真实 `C:/Users/developer\SillyTavern` 服务进程，验证 `/api/plugins/ais-companion/meta` 返回 200。
3. **浏览器控制台 E2E（桌面 1280×800 + 移动端 Pixel 7 390×844）**：
   - 打开 `/api/plugins/ais-companion/ui`，断言零 console error、零 pageerror、零 4xx/5xx；
   - 点击「启动服务」→ 状态变为 `running`；
   - 切到「04 拓扑」验证展示的是服务端插件保活区块而非 Windows 托盘项，修改懒唤醒/空闲休眠配置成功保存；
   - 切到「05 断层」验证 `05.C` 已隐藏、执行 6 层健康检查成功、导出脱敏诊断无敏感字段。
4. **ST 双模扩展 + 真实聊天流式 + 强杀进程懒唤醒实测**：
   - 打开 ST 主页，打开「扩展 → AIS 本地伴侣」，验证自动进入托管模式并显示实时状态；
   - 点击「配置本地连接」，填入配对密钥，在真实 ST 聊天界面用 `ais-offline` 完成流式对话（收到 `本地响应🙂`）；
   - 发送 `[ais-test:hold]` 并在首片返回后点击 ST 停止按钮，验证取消恢复正常；
   - **关键保活验收**：从外部找到并强杀 `ais-service.exe` 子进程（模拟 Android 幽灵进程被杀）→ 不操作任何重启按钮，直接从 ST 聊天框再发一条消息 → 断言环回网关透明懒唤醒新 `ais-service.exe` 并完整流式返回 `本地响应🙂`！
5. 关闭 ST 进程后，验证所有由插件派生的 `ais-service.exe` 子进程已全部退出（零孤儿进程）。
6. 回归测试独立伴侣模式：重新跑既有 `scripts/st-test.cjs` 验证未装服务端插件时独立 EXE 模式零回归。

- [ ] **Step 2: 运行全部单元测试、真实 ST 插件 E2E、独立模式回归与 `audit-release` 发行门禁**

Run:
```powershell
node --test server-plugin/test/*.test.mjs
node scripts/st-plugin-test.cjs
python -X utf8 scripts/build.py audit-release
```
Expected: 全部单元测试通过、真实 ST 桌面/移动端 E2E（含强杀懒唤醒与零孤儿进程）全部通过、发行审计 `passed: true`。
