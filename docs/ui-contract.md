# AIS Companion v0.5.3 独立 UI 业务接口对接文档

> 本文档面向独立负责 Windows / Android 视觉与交互层开发的 UI 开发人员，说明 AIS Companion v0.5.3 全部业务能力的数据结构、控制通道、方法签名、返回值、错误码、事件模型与线程约束。

---

## 一、架构与安全边界

1. **严格隔离公私通道**：
   - OpenAI 兼容 HTTP 端点（默认 `http://127.0.0.1:41891/v1`）**仅**提供 `/health`、`/v1/models`、`/v1/chat/completions`、`/v1/diagnostics`，且强制 `127.0.0.1` 环回监听、动态端口 Host 校验与 Bearer 配对认证。
   - **严禁**将账户管理、凭据导入、代理密码、监听端口或控制操作暴露在 OpenAI HTTP API 上。
2. **统一私有控制通道**：
   - **Windows**：通过 `CompanionController`（`windows/CompanionController.cs`）封装私有子进程管道 `ctrl <JSON>\n` → `ctrl_reply <JSON>\n` + `ctrl_event <JSON>\n`，并与 DPAPI 加密存储（`ManagedAccountVault`、`AppSettingsStore`、`AutoStartManager`）解耦整合。
   - **Android**：通过 `CompanionController`（`android/.../CompanionController.java`）封装应用内 `CompanionService.LocalBinder` / JNI `controlNative(byte[])` + `pollEventsNative()`，并与 Android Keystore AES-GCM 加密存储（`ManagedAccountVault`、`ConfigVault`）解耦整合。
3. **双端一致语义**：
   - Windows 与 Android 共用同一套 Go 核心（`internal/localapi/control.go`），方法名、JSON 参数、返回结构、状态枚举、错误码与事件类型完全一致。
4. **敏感信息边界**：
   - 任何状态查询、事件推送、请求历史与诊断导出接口均**不会**返回原始 Cookie、StorageState、配对密钥、代理用户名/密码、提示词、模型正文、思考内容或工具调用参数。

---

## 二、统一核心控制协议（JSON-RPC 信封）

### 请求结构（`ControlRequest`）

```json
{
  "id": "c1",
  "method": "service.status",
  "params": {}
}
```

### 响应结构（`ControlResponse`）

```json
{
  "id": "c1",
  "ok": true,
  "result": {},
  "error_code": "",
  "error": "",
  "explanation": {
    "code": "...",
    "http_status": 400,
    "category": "account",
    "title": "...",
    "message": "...",
    "suggestion": "..."
  }
}
```

### 事件推送结构（`ControlEvent`）

- Windows：通过 `CompanionController.ControlEvent` 事件在 UI 线程触发（底层来自工作进程 `ctrl_event <JSON>`）。
- Android：通过 `CompanionService.listen(...)` 监听服务生命周期变化，并通过 `CompanionController.pollEvents(...)` 拉取核心状态事件队列（最多缓冲最近 64 条）。

```json
{
  "type": "account_state_changed",
  "timestamp_ms": 1764739200000,
  "payload": {}
}
```

| 事件 `type` | 触发时机 | `payload` 结构 |
|---|---|---|
| `service_state_changed` | 服务启动完成、停止完成 | `{ state, base_url, listen_port }` |
| `account_state_changed` | 活动账户切换、验证中/就绪/失效/受限/限流/清空 | `AccountSnapshot` |
| `model_state_changed` | 目录刷新、单模型成功/权限不足/限流/隐藏/重置 | `{ account_id, models: ModelRecord[] }` |
| `queue_state_changed` | 请求入队、开始执行、完成、取消、超时、满队拒绝 | `QueueSnapshot` |
| `config_changed` | 监听端口热切换、代理变更、调度器参数变更 | `{ listen_port?, base_url?, reconfigure_client_hint?, proxy?, scheduler? }` |

---

## 三、核心数据结构

### 1. 账户元数据（`AccountRecord` — 平台加密存储与列表展示）

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | `string` | 本地随机稳定 ID（如 `acct_a1b2c3d4e5f60708`），绝非邮箱或 Cookie |
| `displayName` | `string` | 用户自定义显示名称（与凭据分离存储） |
| `createdAtMs` | `int64` | 创建时间（Unix 毫秒） |
| `lastUsedAtMs` | `int64` | 最后一次用于生成的时间 |
| `lastVerifiedAtMs` | `int64` | 最后一次验证成功时间 |
| `state` | `string` | 账户状态机值（见下表） |
| `deviceBound` | `bool` | 是否含设备绑定 Cookie（`__Secure-1PSIDRTS`） |
| `lastError` | `string` | 最近一次脱敏错误码 |
| `modelCount` | `int` | 最近目录可用模型数 |
| `active` | `bool` | 是否为当前选中活动账户 |

**账户状态机枚举**：
`empty`（未配置） / `unverified` 或 `stored_offline`（尚未验证） / `verifying`（验证中） / `online_ready`（在线就绪） / `mock_ready`（虚拟就绪） / `expired`（会话失效） / `restricted`（访问受限） / `rate_limited`（暂时限流） / `network_error`（网络异常） / `runtime_error`（运行时异常） / `stopped`（已停止）。

> `AccountSnapshot` 额外提供 `session_risk_hint`：当 `device_bound == true` 时为 `"device_bound_session_may_expire"`，仅作风险提醒，**不**硬编码 2 小时强制过期。

### 2. 模型可用性记录（`ModelRecord`）

```json
{
  "id": "gemini-2.5-pro",
  "display_name": "Gemini 2.5 Pro",
  "owned_by": "google",
  "account_id": "acct_0123456789abcdef",
  "capabilities": {
    "tools": true,
    "structured_output": true,
    "thinking": true
  },
  "status": "available",
  "last_refreshed_ms": 1764739200000,
  "last_success_ms": 1764739215000,
  "last_error": "",
  "hidden": false,
  "cooldown_until_ms": 0
}
```

**模型状态枚举**：`unverified` / `available` / `temporarily_unavailable` / `permission_denied` / `rate_limited` / `retired` / `hidden`。

### 3. 请求调度状态（`QueueSnapshot`）

```json
{
  "running": 1,
  "queued": 2,
  "max_queue_size": 4,
  "queue_timeout_ms": 60000,
  "current_request_id": "req-1a2b3c4d5e6f",
  "current_account_id": "acct_0123456789abcdef",
  "current_model_id": "gemini-2.5-flash",
  "current_run_duration_ms": 1840,
  "oldest_wait_duration_ms": 920,
  "completed": 42,
  "cancelled": 3,
  "timed_out": 0,
  "rejected_full": 1
}
```

### 4. 请求历史元数据（`RequestHistoryEntry` — 内存有界默认 100 条）

```json
{
  "request_id": "req-1a2b3c4d5e6f",
  "timestamp_ms": 1764739200000,
  "model_id": "gemini-2.5-flash",
  "account_id": "acct_0123456789abcdef",
  "request_type": "chat_tools_stream",
  "queue_wait_ms": 120,
  "first_byte_ms": 640,
  "total_ms": 2310,
  "status": "completed",
  "finish_reason": "tool_calls",
  "error_code": "",
  "usage_source": "upstream",
  "prompt_tokens": 1240,
  "completion_tokens": 186,
  "total_tokens": 1426,
  "reasoning_tokens": 64,
  "cached_tokens": 512
}
```

> `usage_source` 统一严格区分三个枚举值：`upstream`（上游真实 `usageMetadata`）、`estimated`（本地分词估算）、`unavailable`（不可用，不伪造数值）。

### 5. 代理配置（`ProxyConfig` / `RedactedProxyConfig`）

- 写入参数支持四种模式：
  1. `system`：跟随系统（Windows 读取系统代理，Android 传入系统 HTTP 代理提示；环境变量次之）
  2. `direct`：不使用应用层代理（忽略环境变量与系统代理；不影响 Android VPN/TUN）
  3. `http`：手动 HTTP / HTTPS 代理（`scheme` 为 `http` 或 `https`，必填 `host`、`port`，可选 `username`、`password`）
  4. `socks5`：手动 SOCKS5 代理（`scheme` 为 `socks5`，必填 `host`、`port`，可选 `username`、`password`）
- 读取与诊断仅返回脱敏结构 `RedactedProxyConfig`（含 `has_auth`、`effective_mode`、`redacted_endpoint`，绝不回显凭据）。

---

## 四、业务接口完整清单

| 模块 | 核心 RPC `method` | Windows `CompanionController` | Android `CompanionController` | 说明 |
|---|---|---|---|---|
| 服务状态 | `service.status` | `ServiceState` / `BaseUrl` / `ListenPort` | `getServiceState()` / `getBaseUrl()` / `getListenPort()` | 获取运行状态与真实端点 |
| 服务启停 | 平台生命周期 | `StartService()` / `StopService()` | `startService()` / `stopService()` | 启动/停止本地伴侣服务 |
| 账户列表 | 平台 Vault | `ListAccounts()` / `GetActiveAccount()` | `listAccounts()` / `getActiveAccount()` | 获取多账户元数据与活动项 |
| 新增/更新/改名 | 平台 Vault | `AddAccount(...)` / `UpdateAccountCredentials(...)` / `RenameAccount(...)` | `ManagedAccountVault` / `renameAccount(...)` | 兼容 v0.5.2 四种凭据格式；改非活动账户不影响活动账户 |
| 切换活动账户 | `account.set_active` | `SwitchActiveAccount(id, forceCancel)` | `switchActiveAccount(id, forceCancel, cb)` | 忙碌时返回 `error_code: "busy"`；`forceCancel=true` 取消原请求并切换 |
| 删除账户 | `account.clear_active` | `DeleteAccount(id, forceCancel)` | `deleteAccount(id, forceCancel, cb)` | 删活动账户时释放运行时、清理队列与敏感内存 |
| 验证指定账户 | `account.verify` | `VerifyAccount(id)` | `verifyAccount(id, cb)` | 可验证非活动账户（临时运行时即验即关，不干扰活动账户） |
| 刷新活动目录 | `account.refresh` | `RefreshActiveAccount()` | `refreshActiveAccount(cb)` | 仅刷新目录元数据，不逐模型发送探针请求，自动去重 |
| 清除会话缓存 | `account.clear_cache` | `ClearAccountCache(id)` | `clearAccountCache(id, cb)` | 清除思考签名、`modelTurnHistory`、`turnToken` 与临时模型失败态 |
| 模型列表与状态 | `models.list` | `ListModels(accountId)` | `listModels(accountId, cb)` | 返回按账户隔离的 `ModelRecord[]` |
| 模型隐藏/重置 | `models.set_hidden` / `models.reset_states` | `SetModelHidden(...)` / `ResetModelStates(...)` | `setModelHidden(...)` / `resetModelStates(...)` | 隐藏模型不出现在 `/v1/models`；支持恢复与状态重置 |
| 队列状态与取消 | `queue.status` / `queue.cancel_active` / `queue.cancel_queued` | `GetQueueStatus()` / `CancelActiveRequest()` / `CancelQueuedRequest(id)` | `getQueueStatus(cb)` / `cancelActiveRequest(cb)` / `cancelQueuedRequest(id, cb)` | 查询队列统计与主动取消 |
| 调度配置 | `config.update_scheduler` | `UpdateSchedulerConfig(maxSize, timeoutSec)` | `updateSchedulerConfig(maxSize, timeoutSec, cb)` | 调整队列容量（0-32，默认 4）与超时（默认 60s） |
| 监听端口配置 | `config.update_port` | `UpdateListenPort(port)` | `updateListenPort(port, cb)` | 热切换 `127.0.0.1:<port>`，冲突自动回滚；返回 `reconfigure_client_hint: true` |
| 代理配置 | `config.update_proxy` / `config.test_proxy` / `config.reset_proxy` | `GetProxyConfigRedacted()` / `UpdateProxyConfig(...)` / `TestProxyConfig(...)` / `ResetProxyConfig()` | `getProxyConfigRedacted()` / `updateProxyConfig(...)` / `testProxyConfig(...)` / `resetProxyConfig(...)` | 加密存储认证信息；变更自动重建活动在线运行时 |
| 请求历史 | `history.list` / `history.clear` | `ListRequestHistory(limit)` / `ClearRequestHistory()` | `listRequestHistory(limit, cb)` / `clearRequestHistory(cb)` | 内存有界（默认 100 条），仅元数据 |
| 错误解释 | `errors.catalog` / `errors.explain` | `GetErrorCatalog()` / `ExplainError(code)` | `getErrorCatalog(cb)` / `explainError(code, cb)` | 获取 22 项机器可读错误码与中文建议 |
| 脱敏诊断导出 | `diagnostics.get` / `diagnostics.export` | `ExportDiagnostics()` | `getDiagnostics(cb)` / `exportDiagnostics(cb)` | 返回含诊断、模型状态、请求历史的脱敏对象 |
| Windows 托盘/自启 | 平台设置 | `GetAppSettings()` / `UpdateBackgroundSettings(minTray, closeTray, autoStart, autoSvc)` | N/A | 持久化配置并同步 `HKCU\...\Run\AISCompanion` |

---

## 五、统一错误码字典（22 项）

| `code` | HTTP | 中文标题 | 分类 |
|---|---|---|---|
| `service_not_running` | 503 | 本地服务未启动 | `service` |
| `port_unavailable` | 503 | 本地监听端口被占用 | `service` |
| `unauthorized` | 401 | 配对认证失败 | `auth` |
| `account_not_configured` | 403 | 尚未配置活动账户 | `account` |
| `account_auth_expired` | 401 | 账户会话已失效 | `account` |
| `account_restricted` | 403 | 账户访问受限 | `account` |
| `model_permission_denied` | 403 | 模型权限不足 | `model` |
| `model_not_found` | 404 | 模型不存在 | `model` |
| `unsupported_feature` | 400 | 模型或协议能力不支持 | `model` |
| `quota` | 429 | 上游限流或配额不足 | `upstream` |
| `queue_full` | 429 | 本地请求队列已满 | `scheduler` |
| `queue_timeout` | 504 | 请求排队超时 | `scheduler` |
| `network_error` | 502 | 网络连接失败 | `network` |
| `proxy_config_error` | 400 | 代理配置错误 | `network` |
| `proxy_connect_error` | 502 | 代理连接失败 | `network` |
| `request_timeout` | 504 | 上游生成超时 | `upstream` |
| `upstream_stream_interrupted` | 502 | 流式连接中断 | `upstream` |
| `content_filter` | 400 | 内容策略终止 | `upstream` |
| `tool_call_error` | 502 | 工具调用异常 | `protocol` |
| `structured_output_unsupported` | 400 | 结构化输出不支持 | `protocol` |
| `core_initialization_failed` | 500 | 核心运行时异常 | `runtime` |
| `cancelled` | 499 | 用户主动取消 | `client` |

---

## 六、线程约束与调用示例

### 线程约束

- **Windows（C# WinForms / WPF / WinUI）**：
  - `CompanionController.ControlEvent` 在主 UI 线程回调。
  - `SwitchActiveAccount`、`VerifyAccount`、`TestProxyConfig`、`UpdateProxyConfig` 可能等待网络或排空当前请求，独立 UI 应在后台任务线程调用并在 UI 线程更新视图，避免阻塞消息循环。
- **Android（Java / Kotlin）**：
  - 所有带 `Consumer<T>` 回调的 `CompanionController` 方法均在内部单线程 `WORKER` 执行 JNI/Keystore I/O，并将结果自动切回 `Looper.getMainLooper()` 主线程回调。
  - 传入的敏感凭据 `byte[]` 在底层处理完毕后立即清零。

### Windows 调用示例（C#）

```csharp
var ctrl = companionForm.Controller;
ctrl.ControlEvent += (sender, e) => {
    // e.EventType: "account_state_changed" / "queue_state_changed" / ...
};

// 1. 切换活动账户（非强制；若忙碌则提示用户后传 forceCancel: true）
var switchReply = ctrl.SwitchActiveAccount(targetAccountId, forceCancel: false);
if (!switchReply.Ok && switchReply.ErrorCode == "busy") {
    switchReply = ctrl.SwitchActiveAccount(targetAccountId, forceCancel: true);
}

// 2. 配置并测试 SOCKS5 代理
var proxy = new NetworkProxyConfig {
    Mode = "socks5", Scheme = "socks5", Host = "127.0.0.1", Port = 1080,
    Username = "user", Password = "secret"
};
var testReply = ctrl.TestProxyConfig(proxy);
if (testReply.Ok) ctrl.UpdateProxyConfig(proxy, forceCancel: false);

// 3. 热切换监听端口
var portReply = ctrl.UpdateListenPort(41899);
```

### Android 调用示例（Java / Kotlin）

```java
CompanionController ctrl = new CompanionController(context);

// 1. 切换活动账户
ctrl.switchActiveAccount(targetAccountId, false, reply -> {
    if (!reply.optBoolean("ok") && "busy".equals(reply.optString("error_code"))) {
        // 提示用户是否取消当前请求并强制切换
        ctrl.switchActiveAccount(targetAccountId, true, forced -> { /* 更新 UI */ });
    }
});

// 2. 查询队列与历史
ctrl.getQueueStatus(reply -> { /* reply.optJSONObject("result") */ });
ctrl.listRequestHistory(50, reply -> { /* reply.optJSONArray("result") */ });

// 3. 修改本地监听端口
ctrl.updateListenPort(41899, reply -> {
    if (reply.optBoolean("ok")) {
        String nextEndpoint = ctrl.getBaseUrl(); // http://127.0.0.1:41899/v1
    }
});
```
