# SillyTavern 和 TauriTavern 接入

先在同一台设备启动伴侣并复制配对密钥。填写以下值。

| 字段 | 值 |
|---|---|
| API 类型 | Chat Completion |
| Source | Custom (OpenAI-compatible) |
| Custom Endpoint | `http://127.0.0.1:41891/v1` |
| API Key | 伴侣程序显示的配对密钥 |
| Model | `ais-offline` |
| Streaming | 开启 |

## SillyTavern

在本机 ST 用户目录的 `extensions/` 下解压扩展 ZIP，使 `ais-companion/manifest.json` 位于该目录下，重载页面。在「扩展」面板可检测伴侣和复制端点。Windows 安装脚本或 Android APK 注册了打开入口，浏览器可能要求确认。扩展健康检查可能触发浏览器本地网络权限，需要通过正常提示授权。

聊天使用 ST 原有 Custom 连接。请在 API 连接面板粘贴配对令牌，扩展本身无权变更凭据或宿主 API 设置。Windows 1.19.1 测试中 ST 在其本地 `secrets.json` 保留测试令牌，管理该文件与备份时按密钥处理。Android 上 ST 自身仍按其官方 Termux 安装方式运行，伴侣 APK 独立安装。 [ST Chat Completions 文档](https://docs.sillytavern.app/usage/api-connections/openai/)

## TauriTavern

在 TT 自带的 API 连接面板填写相同信息。首次请求时核对原生端点授权对话框，确认目标为本机显示的环回地址和端口。使用原生聊天入口，用户可在 TT 的端点授权设置里撤销许可。 [TT v2.5.1 端点权限](https://github.com/Darkatse/TauriTavern/blob/v2.5.1/docs/CurrentState/UserEndpointAccess.md)

## 故障与信任边界

- 模型列表空时，先确认伴侣正在运行，宿主与伴侣位于同一设备，地址使用 `127.0.0.1` 且含 `/v1`。
- 401 表示配对令牌失效或未带令牌。重新复制伴侣令牌并替换宿主保存值。删除配对密钥会先停止服务。
- 第三方云酒馆的后端拥有自己的环回地址，远程服务无法连接到设备上的伴侣。配对只适用于本机受信的宿主配置和扩展。
- 429 可能是当前原型只允许一个生成请求，或命中 429 测试夹具。取消后可再次提交。
