# SillyTavern 和 TauriTavern 接入

在酒馆所在设备启动 AIS 本地伴侣（**SillyTavern 服务端插件**、Windows 桌面端或 Android APK）并复制配对密钥。未导入真实 Google 账户时，可通过内置合成夹具模型 `ais-offline` 验证接入、流式输出和取消流程。

0.4.0 虚拟账户导入后，也可刷新模型并选择 `ais-account-mock`。该模型走本机构建的 Mag 模拟传输。验证材料、失效和退出步骤见 [0.4.0 真机账户验收](0.4.0.md#真机账户验收)。

0.3.0 账户联调版增加 `ais-session-fixture`。先在伴侣创建测试会话，再刷新酒馆模型列表。对应的到期和退出检查见 [账户联调步骤](0.3.0.md)。

| 字段 | 值 |
|---|---|
| API 类型 | Chat Completion |
| Source | Custom (OpenAI-compatible) |
| Custom Endpoint | `http://127.0.0.1:41891/v1` |
| API Key | 伴侣程序或服务端插件控制台显示的配对密钥 |
| Model | `ais-offline`（或真实 Gemini 模型） |
| Streaming | 开启 |

## SillyTavern 服务端插件（v1.1.0 托管模式）

1. 在 SillyTavern `config.yaml` 中设置 `enableServerPlugins: true`。
2. 将 `ais-companion-st-server-plugin-1.1.0.zip`（或 Android Termux 离线全量包 `ais-companion-st-server-plugin-android-arm64-1.1.0.zip`）解压至 ST 根目录 `plugins/` 下，使入口位于 `plugins/ais-companion/index.mjs`。重启 SillyTavern（零 npm 依赖，无需 `npm install`）。
3. 插件挂载的 Express 路由（均位于 `/api/plugins/ais-companion`，多用户模式下仅管理员可访问，普通用户返回 403）：
   - `GET /api/plugins/ais-companion/meta`：返回脱敏状态、监听端口、引擎安装状态与保活元数据（供双模前端扩展自动识别）。
   - `GET /api/plugins/ais-companion/ui`：提供与桌面端一致的单文件 Mineral Bloom 控制面板（严格 `Content-Security-Policy`）。
   - `POST /api/plugins/ais-companion/rpc`：管理控制 RPC（账户、模型、代理、端口、引擎下载、启停与保活策略）。
   - `GET /api/plugins/ais-companion/events`：SSE 实时事件流（支持 `Last-Event-ID` 断点补发与心跳）。
   - `GET /api/plugins/ais-companion/diagnostics/download`：导出脱敏 JSON 诊断报告。
4. **常驻轻网关与内部端口隔离**：插件在公开端口 `127.0.0.1:41891`（可配置 `1024-65535`）运行轻量 HTTP 环回网关，原生 `ais-service` 仅绑定系统分配的内部临时端口 `127.0.0.1:0` 且不对外暴露。未携带有效 Bearer 配对密钥的请求在网关层即返回 `401`，**绝不触发引擎懒唤醒或获取 Termux WakeLock**；授权请求触发 Single-Flight 懒唤醒，流式响应零缓冲透传并支持中止信号即时级联。
5. **引擎查找与离线直放优先级**：`AIS_SERVICE_BINARY` 环境变量 > `plugins/ais-companion/bin/<binaryName>` > `<dataDir>/bin/<binaryName>`（数据目录默认 `plugins/ais-companion/.data`，可通过 `AIS_PLUGIN_DATA_DIR` 覆盖）。使用在线下载时，插件强制从 Release `SHA256SUMS-1.1.0` / `engine-manifest.json` 校验 `.gz` 的 64 位 SHA-256 哈希，校验失败自动清理临时文件且不覆盖既有引擎。
6. **Android Termux 免 APK 软保活**：插件自动检测 `platform === 'android'`、`TERMUX_VERSION` 或 `PREFIX` 含 `com.termux`，当系统具备 `termux-wake-lock` / `termux-wake-unlock` 时按 `wakeLockMode`（`auto` / `always` / `off`）自动管理唤醒锁，配合 `lazyWakeEnabled` 与可选 `idleSleepMinutes` 兼顾后台恢复与内存回收。

## SillyTavern 前端扩展（双模自适应）

1. 在 ST 当前用户目录的 `extensions/` 下解压 `ais-companion-st-extension-1.1.0.zip`，使 `ais-companion/manifest.json` 位于该目录下。重新载入页面。
2. 扩展加载时自动探测 `GET /api/plugins/ais-companion/meta`：
   - **托管模式（200）**：检测到服务端插件后，即使通过局域网或 Tailscale（非 `127.0.0.1` 浏览器地址）打开 ST，也可通过带 CSRF 头的同源插件接口安全启停服务、打开控制面板、复制配对密钥（支持非 HTTPS 下的安全降级复制）并一键写入 Custom 连接配置。
   - **权限隔离（403）**：多用户非管理员账号仅看到清晰的管理员权限提示，不暴露控制按钮。
   - **独立模式（404）**：未安装服务端插件时自动回退至环回直连模式，与 Windows 桌面端或 Android APK 100% 兼容。
3. 点击「配置本地连接」写入非密钥设置；前往「API 连接」，将配对密钥粘贴到 `Custom API Key`，点击「连接」后即可刷新模型列表并流式测试 `ais-offline`（收到 `本地响应🙂`）或真实 Gemini 模型。

如果已有其他 Custom 地址、自定义参数或待确认的密钥，扩展会提示手动配置并保留现有设置。扩展只通过主动点击写入非密钥设置。ST 将配对密钥保留在本地 `secrets.json`，请按密钥处理该文件及备份。Windows 安装脚本和 Android APK 注册了「打开伴侣程序」的系统入口，浏览器可能要求确认。 [ST Chat Completions 文档](https://docs.sillytavern.app/usage/api-connections/openai/) · [连接配置](https://docs.sillytavern.app/usage/core-concepts/connection-profiles/)

实际移动浏览器回归可在独立 Android 模拟器运行 `native/st/mobile-browser.cjs`。准备上述原版 Termux ST 的空白配置、端口 `18751` 和 Android Chrome，并用 ADB 转发 `localabstract:chrome_devtools_remote` 到临时桌面端口。设置 `AIS_ANDROID_SERIAL`、`AIS_MOBILE_CHROME_CDP` 和包含 Playwright 的 `NODE_PATH`。`AIS_ANDROID_START=1` 可让测试点击伴侣的启动按钮。测试通过系统剪贴板在模拟器内粘贴测试配对密钥，输出仅包含配置与请求结果。

## TauriTavern

1. 打开 TT 自带的「API 连接」，选择 `Chat Completion` → `Custom (OpenAI-compatible)`。
2. 填入 `http://127.0.0.1:41891/v1` 和配对密钥，点击「连接」。原生授权弹窗出现时，核对 `127.0.0.1:41891` 后确认。
3. 选择 `ais-offline`（或真实 Gemini 模型），启用流式输出，然后在原生聊天或临时聊天中发送一条测试消息。可在 TT 的端点授权设置撤销许可。 [TT v2.5.1 端点权限](https://github.com/Darkatse/TauriTavern/blob/v2.5.1/docs/CurrentState/UserEndpointAccess.md)

## v0.5.2 酒馆预设与协议兼容说明

- **工具调用预设**：支持标准 `tools` / `tool_choice`（`auto` / `none` / `required` / 指定工具 / `allowed_tools`）/ `parallel_tool_calls` 与旧式 `functions` / `function_call`，流式与非流式均可返回完整 `tool_calls` 与 `finish_reason: "tool_calls"`。
- **SillyTavern 工具调用设置**：建议在 ST 的 Chat Completion 设置中开启 Function Calling，并将 Prompt Post-Processing 设为 `None` 或带工具保留的模式（`Semi-strict (with tools)` / `Strict (with tools)`），避免历史 `tool_calls` 与 `role: tool` 消息被前端剥离。
- **思考签名与多轮历史**：伴侣自动兼容 ST 回传的 `signature`、Google 扩展 `extra_content.google.thought_signature`，并在进程内自动恢复被客户端省略的思考签名与上游 `turnToken`。
- **结构化输出与 Token 统计**：支持 `response_format`（`text` / `json_object` / `json_schema`）与 `stream_options.include_usage`；诊断与历史统一区分 `upstream`、`estimated`、`unavailable`。当前版本仅支持文本与工具协议，发送图片/音频等多模态内容块会返回明确的 HTTP 400 `unsupported_content_type`。

## v0.5.3 自定义端口与请求队列说明

- **默认与自定义本地端口**：默认端点保持 `http://127.0.0.1:41891/v1`（旧版配置与旧版扩展零改动兼容）。若在伴侣中修改监听端口，请同步更新 ST 扩展中的「本地端口」栏位并重新点击「配置本地连接」，或在 TT 中更新 Custom Endpoint（Host 校验会自动跟随新端口）。
- **请求队列调度**：伴侣内置有界 FIFO 等待队列（默认最多等待 4 条、超时 60 秒），短时间内连发请求会自动排队顺序执行；超出容量时返回 HTTP `429 queue_full`，超时返回 HTTP `504 queue_timeout`。

## 故障与信任边界

- 模型列表为空或连接被拒绝时，确认伴侣正在运行（或服务端插件已开启自动启动/懒唤醒且核心引擎已安装），地址含 `/v1`，宿主后端与伴侣位于同一设备。TT 上还可检查原生端点授权。
- 401 表示请求未带有效配对密钥。重新复制伴侣密钥，替换宿主保存值。删除或轮换配对密钥后，请同步更新酒馆中的 `Custom API Key`。
- 429 可由已有生成占用服务或 `[ais-test:quota]` 夹具触发。取消当前生成并等待结束后可重试。
- 可以发送 `[ais-test:hold]`，等首片出现后停止，再发送普通文本检查恢复。发送 `[ais-test:truncate]` 可验证中途失败提示。部分宿主会把错误显示在流中。
- 服务重启后保留配对密钥的情况下，点击宿主「连接」或直接重新发送即可验证恢复。持续不可达时，先用伴侣的脱敏诊断报告核对服务、引擎安装状态与最近错误。
- 本机端点适用于同一设备上受信的宿主和扩展。远程、云端或容器中的酒馆拥有各自的环回地址；使用 ST 服务端插件时，请务必配合 SillyTavern 自身的鉴权与管理员权限边界，切勿在未授权公网裸奔酒馆端口。
