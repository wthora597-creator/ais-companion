# AIS 本地伴侣 1.3.0 · 候选版

将同机 SillyTavern 或 TauriTavern 连接到本地 OpenAI 兼容接口。默认地址为 `http://127.0.0.1:41891/v1`，由伴侣生成配对密钥。在线模式通过你的 Google AI Studio 会话发送请求。

## 从哪里开始

- [使用教程](docs/GUIDE.md) · [1.3.0 工程审查与验收范围](docs/1.3.0-review.md)
- Windows x64 解压后运行 `AIS Companion.exe`，在「账号」页管理浏览器保活。浏览器扩展需要 Google 网站权限。只在可信的本地环境使用。
- 酒馆插件提供独立管理界面和按需唤醒。Android ARM64 提供独立测试 APK。浏览器保活与额度切号面向 Windows 独立桌面端。
- [升级与卸载](docs/updates.md) · [UI 契约](docs/ui-contract.md) · [Android 构建](docs/android-native.md) · [上游维护](docs/upstream-maintenance.md) · [1.2.0 历史报告](docs/1.2.0.md)

## 本版变更

授权整合 [ve-Wu 的保活与多账号改动](https://github.com/ve-Wu/ais-companion-keepalive/commit/94c16e814a6366477966742129b51ef4a28c14b4)。保留原有流式聊天、工具调用和图片输入。Windows 可导入同一 Google 登录环境下的多个账号，按邮箱匹配，逐个启停。请求开始输出后不再自动切号重发。

扩展后台仅在内存比较 Cookie。首次启动会覆盖旧扩展的同名存储记录。请实际更新每份浏览器配置中的扩展。该操作不会销毁历史备份，也不影响浏览器自身的登录 Cookie 或 Windows 加密账号库。Firefox 包未签名，仅供临时调试。默认容器支持周期同步，其他容器仅手动导入。

## 验证

使用锁文件安装 desktop-ui 依赖并构建页面。Windows 完整构建需要 Go 1.27.4、LLVM-MinGW、.NET 10、Node 和 pnpm。脚本会校验上游源码版本和原生依赖摘要。

```powershell
node --test scripts/keepalive-worker.test.mjs
python -X utf8 scripts/build.py windows --go (Get-Command go).Source --mingw <llvm-mingw目录>
node --test server-plugin/test/*.test.mjs
python -X utf8 scripts/smoke.py --service dist/windows-1.3.0/ais-service.exe --port 41894
```

完整发行审计需要先生成各端产物、源码包和校验清单。见 [审查记录](docs/1.3.0-review.md)。
