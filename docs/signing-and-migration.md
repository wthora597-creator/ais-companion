# AIS Companion 正式发行签名与密钥迁移方案（v0.5.4）

> **当前真实签名资质声明**：截至 v0.5.4，本项目**尚未采购或配置商业代码签名证书（Windows Authenticode）及正式独立发布用 Android Release Keystore**。本方案完整落实现有可信校验机制、证书轮转代码支持与未来正式迁移路径，**严禁在未完成迁移验证前擅自更换现有 Android 签名**。

---

## 一、现状审计（v0.2.0 – v0.5.4 基线）

| 平台 | 当前构建与签名现状 | 实际用途与局限 |
|---|---|---|
| Windows EXE / PS1 | 无 Authenticode 签名（本地 `csc.exe` + `go build` 开发产物） | 首次运行可能触发 SmartScreen 提示；正式公开发行需引入可信 Authenticode 证书与 RFC 3161 时间戳 |
| Windows 更新包 (`update.p7m`) | 内嵌 CMS (`SignedCms`) + 独立可信证书 SHA-256 指纹 Pin 校验（`windows/Update.ps1`） | 已在本地测试中验证完整签名校验、错误指纹拒绝、篡改拒绝、防降级与回滚；v0.5.4 已升级支持逗号分隔多指纹列表以支持证书轮转 |
| Android APK | 本地开发签名密钥库 `.work/android/debug.jks`（`CN=AIS Local Development`，RSA 2048，APK Signature Scheme v2/v3，已安装证书指纹一致） | 保持 v0.2.0 → v0.5.4 连续同签名覆盖升级能力，所有 Android Keystore 加密凭据与配对密钥均无缝保留；**绝不可提交至 Git 仓库** |

---

## 二、Windows 正式发行签名体系

### 1. 双层签名分工

1. **PE 与脚本 Authenticode 签名（操作系统与 SmartScreen 信任）**
   - 签名对象：`AIS Companion.exe`、`ais-service.exe`、`Install.ps1`、`Update.ps1`、`Uninstall.ps1`。
   - 推荐凭证：受 Microsoft Trusted Root 信任的 EV/OV 代码签名证书（硬件 HSM / YubiKey / Azure Trusted Signing / AWS KMS）。
   - **时间戳要求**：所有 Authenticode 签名必须附加 RFC 3161 SHA-256 时间戳（如 `http://timestamp.digicert.com` 或 `http://timestamp.sectigo.com`），确保证书到期后历史发行版仍然有效。
2. **更新包内嵌 CMS 签名（应用内安全升级信任根）**
   - 签名对象：`update.p7m`（内容内嵌 UTF-8 JSON 清单：`product`, `protocol`, `version`, 以及 5 个核心安装文件的 SHA-256）。
   - **安全边界**：绝不以同源下载的 `SHA256SUMS` 冒充发行者身份验证；`SHA256SUMS` 仅用于传输完整性预检，真正触发安装前必须通过独立可信来源绑定的证书 SHA-256 指纹 Pin 与 `SignedCms.CheckSignature($true)` 校验。

### 2. 可信证书指纹来源与轮转机制

- **可信指纹来源**：发行版内置固定可信指纹常量（编译入已签名的 `AIS Companion.exe` / `Update.ps1` 中），绝不从待下载的同一个 HTTP 响应动态信任新指纹。
- **证书轮转（v0.5.4 已实现）**：
  - `windows/Update.ps1` 的 `-SignerSha256` 参数现已支持逗号分隔多个 64 位 SHA-256 指纹（例如 `"<OLD_PIN>,<NEW_PIN>"`）。
  - 过渡版本（例如 v0.6.x）内置旧+新双指纹并用旧证书签发；下一个版本改用新证书签发；待所有活跃客户端跨过过渡版后移除旧指纹。
- **CI 密钥隔离**：
  - 签名步骤仅在受保护的 Release Environment（需维护者人工审批 + Protected Tag `v*`）执行；PR 构建与普通分支工作流**完全无法访问**签名凭据或 HSM Token。
  - 私钥材料永不写入代码仓、构建缓存或构建日志。

---

## 三、Android 正式发行签名与 Keystore 迁移方案

### 1. Android 签名与 Keystore 数据绑定关系（关键约束）

- Android 系统以 **包名 + 签名证书公钥** 共同决定应用升级身份与 UID；Android Keystore（`AndroidKeyStore`）中的所有密钥别名（`ais-companion-pairing`、`ais-companion-managed-account-v2`、`ais-companion-network-config-v1`）**强绑定于应用 UID 与安装生命周期**。
- **直接更换签名密钥的后果**：系统会拒绝覆盖安装（`INSTALL_FAILED_UPDATE_INCOMPATIBLE`）；若用户卸载重装，Android Keystore 中的全部加密主密钥将被系统永久销毁，导致：
  - 配对密钥失效（酒馆需重新粘贴新密钥）；
  - 已保存的多账户加密凭据与代理加密配置不可解密。
- **安全红线**：**绝不为方便迁移而将 Google Cookie / StorageState 导出到明文文件！**

### 2. 正式发行密钥生成、保管与轮转路径

1. **当前阶段（v0.5.4）策略**：
   - **严禁擅自更换现有开发签名**，继续使用同一密钥签名 `versionCode=10`，保证所有内测设备（含 Sony XQ-BQ52 真机）直接同签名覆盖升级且 100% 保留 Keystore 账户与配对密钥。
2. **正式版（v0.6.0+）密钥方案**：
   - 在离线受控环境生成独立 4096-bit RSA 或 ECDSA P-256 Release Keystore（有效期 25 年），加密备份至至少两处离线介质，CI 通过受保护 Secret 注入且禁止在 PR 任务暴露。
   - **路线 A（首选：APK Signature Scheme v3 密钥轮转，Android 9+ / API 28+）**：
     - 如果历史用户安装源自同一受控根密钥（需离线妥善保管旧密钥），使用 `apksigner rotate` 生成 `lineage` 证明链，以 `apksigner sign --ks old.jks --next-signer --ks release.jks --lineage lineage.bin` 签发，实现 Android 9+ 无损同 UID 覆盖升级并保留全部 Keystore 密钥。
   - **路线 B（面向从开发预览版迁移到全新独立正式签名的场景）**：
     - 若出于密钥隔离要求不将开发私钥纳入正式签名链，则开发版与正式版需明确公告为独立安装（或使用不同 applicationId 如 `.preview` 与正式包名区分），并在引导文档中告知用户：
       1. 安装正式版后重新从浏览器导出最新 Google AI Studio Cookie 导入（零明文导出、零凭据落盘）；
       2. 在酒馆更新新的配对密钥。
     - 本方案在 v0.6.0 正式版发布前须在实体机上单独完成实测验证后再切换。

### 3. Android 应用内更新校验边界（v0.5.4 已落地）

`UpdateApkValidator.java` 在唤起 Android 系统安装确认界面前强制执行 5 项核对：
1. 下载文件 SHA-256 完整性校验；
2. APK 包名必须等于 `app.ais.local.companion`；
3. 候选 `versionCode` 必须严格大于当前已安装 `longVersionCode`（防降级）；
4. APK 当前签名证书必须一致。单签名 APK 可使用 Android 已验证的正向签名轮转链，其中必须包含当前已安装版本的签名证书。[Android APK v3 签名](https://source.android.com/docs/security/features/apksigning/v3)
5. APK 必须包含与设备架构兼容的 `lib/<abi>/libais.so`。
6. 最终通过只读 `UpdateApkProvider` 授权 `content://` URI 交由 Android 系统安装器弹窗确认，**绝不绕过系统安装确认或系统签名检查**。
