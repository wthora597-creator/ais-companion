# 安装、更新和卸载（v0.5.4）

## 一、应用内更新检测与下载（双端共享核心）

v0.5.4 在共享 Go 核心（`internal/localapi/update.go`）与双端 `CompanionController` 中补齐完整的应用内更新业务接口（无视觉耦合）：

- **能力范围**：当前版本查询、最新可用版本查询、稳定版（`stable`）与测试版（`prerelease`）通道区分、语义化版本比较、更新日志读取、平台发行资产识别（Windows x64 ZIP / Android ARM64 Mag APK）、带进度与可取消的流式下载、网络中断清理恢复、手动检查与可配置的低频自动检查（默认关闭，周期 1–168 小时）。
- **安全约束**：
  - 默认**不强制更新**；
  - 存在正在执行的生成请求（`queue.running > 0`）时，拒绝自动重启或安装（返回 `update_busy_generating`）；
  - 同源获取的 `SHA256SUMS` 仅用于传输完整性校验，**绝不宣称等价于发行者身份验证**，安装前必须通过独立可信签名验证。

## 二、Windows 安装、更新、中断恢复与卸载

- **初次安装（`Install.ps1`）**：核对 `payload.json` SHA-256 后暂存同卷目录原子切换至 `%LocalAppData%\Programs\AIS Companion Prototype`，写入 `version.txt`（`0.5.4`），注册开始菜单与 `ais-companion://` 协议。
- **签名更新与中断恢复（`Update.ps1`）**：
  - 接收解包目录与独立可信签名证书 SHA-256 指纹 Pin（v0.5.4 支持逗号分隔多指纹以实现证书轮转）。
  - 校验内嵌 CMS 签名（`update.p7m`）、证书有效期、产品标识、协议版本、防降级版本比较及全部 5 个核心文件的 SHA-256。
  - 在临时环回端口预检新 `ais-service.exe` 启动与正常退出后，优雅关闭当前伴侣与工作进程、原子切换安装目录、复验安装文件哈希与版本。
  - **断电 / 异常中断恢复**：在同卷维护原子更新日志 `AIS Companion Update Journal.json`（阶段 `swapping → verifying → committed`）；若在目录交换窗口内遭遇断电或进程强杀导致安装目录缺失，下次运行自动从 `prior` 回滚恢复并清理残留 staging 目录。
  - **数据完整保留**：更新与回滚全程保留 v2 加密多账户库、活动账户选择、配对密钥、代理加密配置、监听端口、调度器参数与托盘/开机自启设置。
- **卸载（`Uninstall.ps1`）**：优雅退出该安装目录的伴侣及工作进程，清除安装文件、回滚/暂存目录、更新日志、快捷方式、URL 协议、当前用户开机自启注册表项（`HKCU\...\Run\AISCompanion`）以及 v1/v2 账户和配置数据；传 `-KeepPairing` 可仅保留配对密钥。

## 三、Android 覆盖升级与应用内安装验证

- **同签名覆盖升级**：v0.5.4 使用与 v0.2.0–v0.5.3 相同的开发签名证书，并将 `versionName` 升级至 `0.5.4`、`versionCode` 由 `9` 递增至 `10`，支持无损同签名覆盖安装，完整保留 Android Keystore 配对密钥与多账户加密数据。
- **应用内 APK 预检与合规安装（`UpdateApkValidator` + `UpdateApkProvider`）**：
  - 核对文件 SHA-256、包名（`app.ais.local.companion`）、版本号、`versionCode` 严格递增、APK 签名证书与当前已安装证书完全一致、CPU ABI 兼容；
  - 校验通过后仅通过只读 `ContentProvider` 临时授权 `content://` URI 唤起 Android 系统安装确认界面，**绝不绕过系统安装确认及系统签名校验**。

详细正式签名资质现状与未来正式密钥迁移方案见 [正式发行签名与密钥迁移方案](signing-and-migration.md)。
