# SillyTavern 和 TauriTavern 接入

在酒馆所在设备打开 AIS 本地伴侣，启动服务并复制配对密钥。0.2.0 离线候选通过合成夹具响应 `ais-offline`，可用来验证接入和取消流程。

0.4.0 虚拟账户导入后，也可刷新模型并选择 `ais-account-mock`。该模型走本机构建的 Mag 模拟传输。验证材料、失效和退出步骤见 [0.4.0 真机账户验收](0.4.0.md#真机账户验收)。

0.3.0 账户联调版增加 `ais-session-fixture`。先在伴侣创建测试会话，再刷新酒馆模型列表。对应的到期和退出检查见 [账户联调步骤](0.3.0.md)。

| 字段 | 值 |
|---|---|
| API 类型 | Chat Completion |
| Source | Custom (OpenAI-compatible) |
| Custom Endpoint | `http://127.0.0.1:41891/v1` |
| API Key | 伴侣程序显示的配对密钥 |
| Model | `ais-offline` |
| Streaming | 开启 |

## SillyTavern

1. 在 ST 当前用户目录的 `extensions/` 下解压扩展 ZIP，使 `ais-companion/manifest.json` 位于该目录下。重新载入页面。
2. 在本机环回地址打开 ST，进入「扩展」→「AIS 本地伴侣」。点击「检测服务」，确认伴侣已运行。浏览器若提示访问本地网络，请按正常权限提示处理。
3. 点击「配置本地连接」。扩展填入 API 类型、来源、地址、模型并开启流式输出。前往「API 连接」，将配对密钥粘贴到 `Custom API Key`，点击「连接」。模型列表应出现 `ais-offline`。
4. 测试一条中文消息，确认流式收到 `本地响应🙂`。可将此连接保存在 ST 的连接配置中。

如果已有其他 Custom 地址、自定义参数或待确认的密钥，扩展会提示手动配置并保留现有设置。可先保存原连接，再直接按上表配置。扩展只通过主动点击写入非密钥设置。ST 1.19.1 将配对密钥保留在本地 `secrets.json`，请按密钥处理该文件及备份。Android 上继续在 Termux 中运行原版 ST 并用浏览器打开本机地址。Windows 安装脚本和 Android APK 注册了「打开伴侣程序」的系统入口，浏览器可能要求确认。 [ST Chat Completions 文档](https://docs.sillytavern.app/usage/api-connections/openai/) · [连接配置](https://docs.sillytavern.app/usage/core-concepts/connection-profiles/)

实际移动浏览器回归可在独立 Android 模拟器运行 `native/st/mobile-browser.cjs`。准备上述原版 Termux ST 的空白配置、端口 `18751` 和 Android Chrome，并用 ADB 转发 `localabstract:chrome_devtools_remote` 到临时桌面端口。设置 `AIS_ANDROID_SERIAL`、`AIS_MOBILE_CHROME_CDP` 和包含 Playwright 的 `NODE_PATH`。`AIS_ANDROID_START=1` 可让测试点击伴侣的启动按钮。测试通过系统剪贴板在模拟器内粘贴测试配对密钥，输出仅包含配置与请求结果。

## TauriTavern

1. 打开 TT 自带的「API 连接」，选择 `Chat Completion` → `Custom (OpenAI-compatible)`。
2. 填入 `http://127.0.0.1:41891/v1` 和配对密钥，点击「连接」。原生授权弹窗出现时，核对 `127.0.0.1:41891` 后确认。
3. 选择 `ais-offline`，启用流式输出，然后在原生聊天或临时聊天中发送一条测试消息。可在 TT 的端点授权设置撤销许可。 [TT v2.5.1 端点权限](https://github.com/Darkatse/TauriTavern/blob/v2.5.1/docs/CurrentState/UserEndpointAccess.md)

## v0.5.2 酒馆预设与协议兼容说明

- **工具调用预设**：支持标准 `tools` / `tool_choice`（`auto` / `none` / `required` / 指定工具 / `allowed_tools`）/ `parallel_tool_calls` 与旧式 `functions` / `function_call`，流式与非流式均可返回完整 `tool_calls` 与 `finish_reason: "tool_calls"`。
- **SillyTavern 工具调用设置**：建议在 ST 的 Chat Completion 设置中开启 Function Calling，并将 Prompt Post-Processing 设为 `None` 或带工具保留的模式（`Semi-strict (with tools)` / `Strict (with tools)`），避免历史 `tool_calls` 与 `role: tool` 消息被前端剥离。
- **思考签名与多轮历史**：伴侣自动兼容 ST 回传的 `signature`、Google 扩展 `extra_content.google.thought_signature`，并在进程内自动恢复被客户端省略的思考签名与上游 `turnToken`。
- **结构化输出与 Token 统计**：支持 `response_format`（`text` / `json_object` / `json_schema`）与 `stream_options.include_usage`；诊断与历史统一区分 `upstream`、`estimated`、`unavailable`。当前版本仅支持文本与工具协议，发送图片/音频等多模态内容块会返回明确的 HTTP 400 `unsupported_content_type`。

## v0.5.3 自定义端口与请求队列说明

- **默认与自定义本地端口**：默认端点保持 `http://127.0.0.1:41891/v1`（旧版配置与旧版扩展零改动兼容）。若在伴侣中修改监听端口，请同步更新 ST 扩展中的「本地端口」栏位并重新点击「配置本地连接」，或在 TT 中更新 Custom Endpoint（Host 校验会自动跟随新端口）。
- **请求队列调度**：伴侣内置有界 FIFO 等待队列（默认最多等待 4 条、超时 60 秒），短时间内连发请求会自动排队顺序执行；超出容量时返回 HTTP `429 queue_full`，超时返回 HTTP `504 queue_timeout`。

## 故障与信任边界

- 模型列表为空或连接被拒绝时，确认伴侣正在运行，地址含 `/v1`，宿主后端与伴侣位于同一设备。TT 上还可检查原生端点授权。
- 401 表示请求未带有效配对密钥。重新复制伴侣密钥，替换宿主保存值。删除伴侣的配对密钥会停止服务，先重启服务再连接。
- 429 可由已有生成占用服务或 `[ais-test:quota]` 夹具触发。取消当前生成并等待结束后可重试。
- 可以发送 `[ais-test:hold]`，等首片出现后停止，再发送普通文本检查恢复。发送 `[ais-test:truncate]` 可验证中途失败提示。部分宿主会把错误显示在流中。
- 服务重启后保留配对密钥的情况下，点击宿主「连接」或直接重新发送即可验证恢复。持续不可达时，先用伴侣的诊断报告核对服务和最近错误。
- 本机端点适用于同一设备上受信的宿主和扩展。远程、云端或容器中的酒馆拥有各自的环回地址。
