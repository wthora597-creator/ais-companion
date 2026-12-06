# AIS Companion v0.5.4 独立 UI 业务接口对接文档（v0.6.0 集成前冻结契约）

> 本文档为 AIS Companion 核心功能冻结版（v0.5.4）的稳定业务契约，面向独立负责 Windows / Android 视觉与交互层开发的 UI 开发人员。本文档完全向后兼容 v0.5.3，未破坏任何既有方法名、字段含义、事件结构或调用线程约束，并补齐了长期运行状态机、分层健康检查、网络/核心自动恢复、重试遥测、事件缓冲溢出同步及应用内更新业务能力。

---

## 一、架构与安全边界

1. **严格隔离公私通道**：
   - OpenAI 兼容 HTTP 端点（默认 `http://127.0.0.1:41891/v1`）**仅**提供 `/health`、`/v1/models`、`/v1/chat/completions`、`/v1/diagnostics`，强制 `127.0.0.1` 环回监听、动态端口 Host 校验与 Bearer 配对认证。
   - **严禁**将账户管理、凭据导入、代理密码、监听端口、更新控制或生命周期控制暴露在 OpenAI HTTP API 上。
2. **统一私有控制通道**：
   - **Windows**：通过 `CompanionController`（`windows/CompanionController.cs`）封装私有子进程管道 `ctrl <JSON>\n` → `ctrl_reply <JSON>\n` + `ctrl_event <JSON>\n`，并与 DPAPI 加密存储解耦整合。
   - **Android**：通过 `CompanionController`（`android/.../CompanionController.java`）封装应用内 `CompanionService` / JNI `controlNative(byte[])` + `pollEventsNative()`，并与 Android Keystore AES-GCM 加密存储及 `UpdateApkValidator` 解耦整合。
3. **双端一致语义**：
   - Windows 与 Android 共用同一套 Go 核心（`internal/localapi/control.go`），RPC 方法名、参数、返回结构、状态枚举、错误码与事件模型双端一致。
4. **敏感信息边界**：
   - 任何状态查询、事件推送、请求历史与诊断导出接口均**绝不**返回原始 Cookie、StorageState、配对密钥、代理用户名/密码、提示词、模型正文、思考内容或工具调用参数。

---

## 二、统一核心控制协议与事件同步模型

### 请求 / 响应信封

```json
// ControlRequest
{ "id": "c1", "method": "service.status", "params": {} }

// ControlResponse
{
  "id": "c1",
  "ok": true,
  "result": {},
  "error_code": "",
  "error": "",
  "explanation": {
    "code": "...", "http_status": 400, "category": "account",
    "title": "...", "message": "...", "suggestion": "..."
  }
}
```

### 事件推送结构（`ControlEvent`）与溢出/重订阅同步策略

```json
{
  "seq": 42,
  "type": "recovery_state_changed",
  "timestamp_ms": 1764739200000,
  "payload": {}
}
```

- **非阻塞缓冲与溢出保护**：
  - Windows 工作进程事件缓冲容量 `128`，Android JNI 事件缓冲容量 `128`。
  - **UI 未订阅、消费过慢或异常退出时绝不阻塞 Go 核心请求调度与服务生命周期**；缓冲满时按最旧丢弃策略丢弃并累加 `dropped_events`。
- **事件遗漏检测与无损重同步（Resync）方案**：
  1. 每条 `ControlEvent` 携带单调递增 `seq`（从 `1` 开始）。UI 若观察到 `seq > lastSeenSeq + 1`，或收到 `type == "events_overflow"`（`payload: { dropped_count, resync_required: true, latest_seq }`），或在页面重新挂载/重连订阅时，执行一次轻量全量同步：
     - 调用 `service.status`（一次返回最新服务态、账户态、队列态、代理态、恢复态、更新态及 `latest_event_seq`）
     - 按需调用 `models.list` 与 `history.list`
  2. 可随时调用 `events.status` 查询 `{ latest_seq, dropped_events, resync_required }`。

### 事件类型完整清单

| 事件 `type` | 触发时机 | `payload` 结构 |
|---|---|---|
| `service_state_changed` | 服务启动、运行、网络恢复、核心恢复、需重认证、停止、致命故障 | `{ state, reason?, base_url?, listen_port?, attempt?, max_attempts? }` |
| `account_state_changed` | 活动账户切换、验证中/就绪/失效/受限/限流/清空 | `AccountSnapshot` |
| `model_state_changed` | 目录刷新、单模型成功/权限不足/限流/隐藏/重置 | `{ account_id, models: ModelRecord[] }` |
| `queue_state_changed` | 请求入队、执行、完成、取消、超时、满队拒绝 | `QueueSnapshot` |
| `config_changed` | 监听端口热切换、代理变更、调度器参数变更 | `{ listen_port?, base_url?, reconfigure_client_hint?, proxy?, scheduler? }` |
| `recovery_state_changed` *(v0.5.4)* | 网络切换、睡眠/Doze 唤醒、代理变化触发去抖动恢复及完成/停止 | `RecoverySnapshot` |
| `update_state_changed` *(v0.5.4)* | 更新检查、发现新版本、下载进度、校验、就绪、取消、失败 | `UpdateStatusSnapshot` |
| `events_overflow` *(v0.5.4)* | 慢消费者导致事件缓冲发生丢弃 | `{ dropped_count, resync_required: true, latest_seq }` |

---

## 三、核心数据结构

### 1. 统一服务生命周期状态（`ServiceState` — 9 态）

| 状态值 | 含义 | UI 建议展示与交互 |
|---|---|---|
| `not_started` | 未启动 | 显示「启动服务」主按钮 |
| `starting` | 启动中 | 禁用重复启动，允许取消/停止 |
| `running` | 运行正常 | 展示环回端点、模型数与队列状态 |
| `network_recovering` | 网络恢复中（断网/切网/VPN/休眠唤醒去抖动恢复） | 展示非阻塞恢复提示；不强制用户重启 |
| `runtime_recovering` | 核心运行时恢复中（工作进程退避重启/系统代理重建） | 展示当前尝试次数 `attempt/max_attempts`，允许用户点击停止取消恢复 |
| `stopping` | 停止中（正在排空在途请求并释放引擎） | 禁用启停按钮直至停止完成 |
| `stopped` | 已停止 | 恢复「启动服务」按钮 |
| `reauth_required` | 需要用户重新认证（会话过期或账户受限，已停止自动重试） | 高亮提示重新导入 Cookie 或切换其他账户 |
| `fatal_error` | 不可自动恢复故障（端口冲突、配置无效或恢复次数耗尽） | 展示中文错误解释与「导出诊断报告」入口 |

### 2. 分层健康检查（`HealthSnapshot` — `service.health_check`）

```json
{
  "service_state": "running",
  "local_listener": "ok",
  "go_core": "ok",
  "control_channel": "ok",
  "upstream_network": "assumed_ready",
  "active_account_auth": "online_ready",
  "generation_runtime": "healthy",
  "upstream_verified_live": false,
  "network_available": true,
  "uptime_ms": 3600000,
  "checked_at_ms": 1764739200000,
  "detail": ""
}
```

> `upstream_verified_live` 固定为 `false`（除非由真实模型生成或主动在线验证确认），防止将本地健康探活误展示为上游真实生成就绪；健康检查**绝不发送模型生成请求**。

### 3. 去抖动恢复状态（`RecoverySnapshot` — `service.recover` / `network.changed`）

```json
{
  "state": "running",
  "in_progress": false,
  "network_available": true,
  "reason": "android_doze_exit",
  "attempt": 1,
  "max_attempts": 3,
  "last_started_ms": 1764739200000,
  "last_completed_ms": 1764739201200,
  "last_outcome": "recovered",
  "last_error": "",
  "effective_proxy": "http://127.0.0.1:7890",
  "rebuild_recommended": false,
  "consecutive_failures": 0
}
```

### 4. 重试与错误分类遥测（`RetryTelemetry` — 附于诊断 `last_retry` 与请求历史）

```json
{
  "raw_error_category": "transient_permission_403",
  "retried": true,
  "attempts": 2,
  "recovery_outcome": "recovered",
  "final_error_code": ""
}
```

- `raw_error_category` 枚举：`none` / `local_auth_failed` / `google_session_expired` / `account_restricted` / `model_permission_denied` / `transient_permission_403` / `upstream_transient_network` / `proxy_error` / `upstream_rate_limited` / `upstream_runtime_error` / `content_policy_blocked` / `client_cancelled` / `queue_timeout` / `invalid_input` / `unsupported_feature` / `upstream_error`。
- `recovery_outcome` 枚举：`none` / `recovered` / `exhausted` / `non_retryable` / `aborted_after_output` / `budget_exceeded` / `cancelled`。

### 5. 更新状态与可用信息（`UpdateStatusSnapshot` & `UpdateInfo`）

```json
{
  "state": "available",
  "channel": "stable",
  "auto_check_enabled": false,
  "check_interval_hours": 24,
  "current_version": "0.5.4",
  "last_checked_ms": 1764739200000,
  "bytes_downloaded": 0,
  "total_bytes": 24500000,
  "progress_percent": 0,
  "downloaded_path": "",
  "verified_sha256": "",
  "busy_generation_deferred": false,
  "error_code": "",
  "error": "",
  "info": {
    "current_version": "0.5.4",
    "latest_version": "0.6.0",
    "release_tag": "v0.6.0",
    "prerelease": false,
    "published_at": "2026-12-10T00:00:00Z",
    "release_notes": "...",
    "platform": "windows-x64",
    "asset_name": "ais-companion-windows-x64-0.6.0.zip",
    "asset_url": "https://...",
    "asset_size": 24500000,
    "asset_sha256": "...",
    "update_available": true,
    "publisher_auth_required": true
  }
}
```

> `state` 枚举：`idle` / `checking` / `up_to_date` / `available` / `downloading` / `verifying` / `ready_to_install` / `failed` / `cancelled`。

### 6. 既有核心数据结构（100% 向后兼容 v0.5.3）

- **账户元数据（`AccountRecord` / `AccountSnapshot`）**：含 `id`, `displayName`, `createdAtMs`, `lastUsedAtMs`, `lastVerifiedAtMs`, `state`, `deviceBound`, `session_risk_hint`, `lastError`, `modelCount`, `active`。
- `models.set_hidden` 控制 `/v1/models` 的目录展示。已知模型 ID 的调用继续遵循现有账户权限和可用状态。
- **模型记录（`ModelRecord`）**：含 `id`, `display_name`, `owned_by`, `account_id`, `capabilities`, `status`, `last_refreshed_ms`, `last_success_ms`, `last_error`, `hidden`, `cooldown_until_ms`。
- **队列快照（`QueueSnapshot`）**：含 `running`, `queued`, `max_queue_size`, `queue_timeout_ms`, `current_*`, `completed`, `cancelled`, `timed_out`, `rejected_full`。
- **请求历史（`RequestHistoryEntry`，内存上限 100 条）**：在 v0.5.3 全量字段基础上向后兼容新增 `raw_error_category`, `retried`, `attempts`, `recovery_outcome`。
- **代理配置（`ProxyConfig` / `RedactedProxyConfig`）**：支持 `system` / `direct` / `http` / `socks5`。

---

## 四、业务接口完整清单（含 v0.5.4 新增扩展）

| 模块 | 核心 RPC `method` | Windows `CompanionController` | Android `CompanionController` | 说明 |
|---|---|---|---|---|
| 服务状态 | `service.status` | `ServiceState` / `BaseUrl` / `ListenPort` | `getServiceState()` / `getBaseUrl()` / `getListenPort()` | 新增 `service_state`, `uptime_ms`, `recovery`, `update`, `latest_event_seq`, `dropped_events` |
| 服务启停 | 平台生命周期 | `StartService()` / `StopService()` | `startService()` / `stopService()` | 幂等操作；停止立即取消任何后台自动恢复 |
| 分层健康检查 *(新)* | `service.health_check` | `HealthCheck(probeNetwork)` | `healthCheck(probeNetwork, cb)` | 区分 6 层状态；绝不发送生成请求 |
| 手动/事件恢复 *(新)* | `service.recover` / `network.changed` | `RecoverService(...)` / `NotifyNetworkChanged(...)` | `recoverService(...)` / `notifyNetworkChanged(...)` | 去抖动、合并执行、认证失效自动停试 |
| 事件流同步 *(新)* | `events.status` | `GetEventStreamStatus()` | `getEventStreamStatus(cb)` | 查询 `latest_seq`、`dropped_events` 与 `resync_required` |
| 更新检测与配置 *(新)* | `update.status` / `update.check` / `update.config` | `GetUpdateStatus()` / `CheckForUpdates(channel)` / `ConfigureUpdates(...)` | `getUpdateStatus(cb)` / `checkForUpdates(...)` / `configureUpdates(...)` | 区分稳定/测试版、默认不强制更新 |
| 更新下载与取消 *(新)* | `update.download` / `update.cancel` | `DownloadUpdate(...)` / `CancelUpdateDownload()` | `downloadUpdate(...)` / `cancelUpdateDownload(cb)` | 带进度、可取消、SHA-256 校验、断网清理 |
| 安全安装执行 *(新)* | 平台安装器 | `ApplyDownloadedUpdate(dir, trustedPin, force)` | `validateDownloadedApk(...)` / `installDownloadedApk(...)` | Windows 强制独立 CMS Pin 且生成中默认拦截；Android 强制同签名/防降级校验并走系统安装确认 |
| 账户管理（v0.5.3） | `account.set_active` / `verify` / `refresh` / `clear_active` / `clear_cache` | `ListAccounts` / `AddAccount` / `UpdateAccountCredentials` / `RenameAccount` / `SwitchActiveAccount` / `DeleteAccount` / `VerifyAccount` / `RefreshActiveAccount` / `ClearAccountCache` | 对应同名异步方法 | 保持 100% 兼容 |
| 模型管理（v0.5.3） | `models.list` / `set_hidden` / `reset_states` | `ListModels` / `SetModelHidden` / `ResetModelStates` | 同名异步方法 | 保持 100% 兼容 |
| 调度与配置（v0.5.3） | `queue.*` / `config.*` | `GetQueueStatus` / `UpdateSchedulerConfig` / `CancelActiveRequest` / `CancelQueuedRequest` / `UpdateListenPort` / `UpdateProxyConfig` / `TestProxyConfig` / `ResetProxyConfig` | 同名异步方法 | 保持 100% 兼容 |
| 历史/错误/诊断（v0.5.3） | `history.*` / `errors.*` / `diagnostics.*` | `ListRequestHistory` / `ClearRequestHistory` / `GetErrorCatalog` / `ExplainError` / `ExportDiagnostics` | 同名异步方法 + `pollEvents` | 诊断新增 `last_retry`, `recovery`, `dropped_events` 及 Android 资源/电源字段 |
| Windows 托盘/自启 | 平台设置 | `GetAppSettings()` / `UpdateBackgroundSettings(...)` | N/A | 保持 100% 兼容 |

---

## 五、统一错误码字典（31 项：v0.5.3 全量 22 项 + v0.5.4 新增 9 项）

- **保留 v0.5.3 全部 22 项**：`service_not_running`, `port_unavailable`, `unauthorized`, `account_not_configured`, `account_auth_expired`, `account_restricted`, `model_permission_denied`, `model_not_found`, `unsupported_feature`, `quota`, `queue_full`, `queue_timeout`, `network_error`, `proxy_config_error`, `proxy_connect_error`, `request_timeout`, `upstream_stream_interrupted`, `content_filter`, `tool_call_error`, `structured_output_unsupported`, `core_initialization_failed`, `cancelled`。
- **v0.5.4 向后兼容新增 9 项**：

| `code` | HTTP | 中文标题 | 分类 |
|---|---|---|---|
| `reauth_required` | 401 | 需要重新认证账户 | `account` |
| `network_recovering` | 503 | 网络恢复中 | `network` |
| `runtime_recovering` | 503 | 核心运行时恢复中 | `runtime` |
| `update_check_failed` | 502 | 检查更新失败 | `update` |
| `update_download_failed` | 502 | 更新下载失败 | `update` |
| `update_verify_failed` | 400 | 更新包校验失败 | `update` |
| `update_signature_invalid` | 403 | 更新签名验证失败 | `update` |
| `update_busy_generating` | 409 | 正在生成中暂缓升级 | `update` |
| `fatal_error` | 500 | 不可自动恢复故障 | `runtime` |

---

## 六、线程约束与重同步集成规范

- **Windows（C#）**：
  - `CompanionController.ControlEvent` 均在主 UI 线程派发。
  - 网络/I/O 相关控制方法（`SwitchActiveAccount`、`VerifyAccount`、`TestProxyConfig`、`HealthCheck(true)`、`CheckForUpdates`、`DownloadUpdate`）应在后台任务线程调用，避免阻塞 UI 消息循环。
- **Android（Java / Kotlin）**：
  - 所有带 `Consumer<T>` 回调的 `CompanionController` 方法均在后台线程执行并在 `Looper.getMainLooper()` 主线程回调；传入的敏感 `byte[]` 均在底层使用完毕后立即清零。
- **UI 重新订阅 / 断线恢复规范**：
  - Activity 重建或前端视图重新挂载时，先注册监听器，再立即调用 `service.status` 同步权威快照并记录 `latest_event_seq`，之后对所有 `seq <= lastSeenSeq` 的旧事件去重，遇到 `events_overflow` 或 `seq` 跳号时重新拉取快照即可实现零状态漂移。
