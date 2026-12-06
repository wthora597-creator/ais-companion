# AIS 本地伴侣 0.5.4 第四轮排查交接

Antigravity 的「第四轮产品排查启动」停在第 4 步。工作区已有部分 Go、Android 事件缓冲、扩展和文档修复。此次接手续跑保留这些改动，补修了控制通道、Windows 客户端、Android 生命周期和 JNI，随后重建同版本号的本地候选包。

## 已完成的修复

- Go 控制通道保留最近事件并通知溢出。慢速账户、代理和更新操作与状态查询、队列取消独立调度。账户激活返回启动时的状态快照，随后由事件通知验证结果。
- Windows 修正工作进程退避期的在线判定，等 stderr 排空后读取启动错误。查询状态和接收溢出通知时保留事件消费位置。账户切换失败时保留原有本地活动账户。卸载可处理自启键存在但伴侣值缺失的情况。
- Android 将已接收的停止和清除配对操作排在后续启动之前。停止期间丢弃过期状态轮询结果。JNI 接收标准 UTF‑8 配置字节，释放临时数据。系统 APK 安装确认由可见 Activity 拉起。
- 发行审计比对源码 ZIP 与当前源码，并比对 Windows 安装、更新与卸载脚本。扩展使用随包 ZIP，当前入口指向与候选版一致的工件。

## 当前候选包的证据

- Windows `ais-service.exe` SHA‑256 为 `04e681b86c9df2ab68d5576ce5c0a20259459480a40280b3133dc337fa7e72c0`。四轮启动和 100 次离线流式请求通过。50 次持续请求、五次取消恢复和三轮启停的短时性能复验通过。[Windows 烟测](windows-smoke-0.5.4.json) · [Windows 性能记录](perf-windows-0.5.4.json)
- Windows 工作进程健康检查、事件、网络恢复、签名轮转和断电日志恢复通过。隔离目录测试覆盖了篡改和错误签名拒绝、中断回滚、坏工作进程预检，以及暂时占用 EXE 时的卸载。[Windows 稳定性](windows-v054-stability.json) · [Windows 更新和卸载](windows-update-0.5.4-r4.json)
- Android ARM64 APK SHA‑256 为 `3f79c6291b4e20ebdfcc571480ebce299f870356db6e2ca07bc99179f531f63a`。开发签名 v2/v3、ZIP 与 ELF 16 KiB 对齐和包版本检查通过。Sony XQ-BQ52（Android 13）以相同签名覆盖安装，手机上的 APK 哈希与候选包一致，Keystore 配对指纹前后相同。
- Android 真机通过稳定性和性能探针。共完成 127 次离线流式请求、10 次取消恢复、120 次 JNI 并发控制调用和五轮启停。后台连续采样三分钟。深度 Doze 前、中、后均保持同一前台服务进程，`/health` 均返回 200。应用记录了一次 Doze 退出恢复，后台采样时 WakeLock 为空闲。测试结束后已解除强制 Doze 并停止伴侣服务。[Android 真机复验](android-device-0.5.4-r4.json)
- Go 便携版与 Mag 版单元及集成测试通过竞态检查。Mag SpiderMonkey 离线生命周期测试通过。发行审计扫描 234 个文件，未报告问题。[四份发行工件校验和](SHA256SUMS-0.5.4.txt)

## 待验收

- 用本轮候选工件复跑 Windows 运行中升级与界面，以及 SillyTavern / TauriTavern 真宿主。隔离 SillyTavern 回归的启动命令被本地执行策略拦截，本轮无宿主测试结果。
- 用有效的 Google AI Studio 会话验证双端在线链路。Android 真机复验期间，现有保存会话的状态为 `expired`，没有可用在线模型。
- 第四轮审计仍有条目待关闭和复验，包括 Windows 的跨安装目录退出信号及控制器线程模型、Android 的 Keystore 失效恢复和更新文件交接。当前状态为候选包待验收。
