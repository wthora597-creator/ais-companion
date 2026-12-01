# 安装、更新和卸载

## Windows

初次安装可从 Windows ZIP 执行 `Install.ps1`。脚本核对包内 SHA-256 后复制到当前用户程序目录，注册开始菜单和打开链接。常规启动可直接打开 ZIP 解包后的伴侣。当前 ZIP 采用本地开发构建，正式分发还需要可信的发行入口和 Authenticode 签名。

离线更新由已安装的 `Update.ps1` 执行。它接收解包目录和从独立可信渠道取得的签名证书 SHA-256 指纹。目录中的 `update.p7m` 必须是内容内嵌的 CMS，内容是 UTF-8 JSON，包含 `product` 为 `ais-companion-windows-x64`、`protocol` 为 `1`、递增的版本和五个固定文件的 SHA-256。签名验证将证书指纹与调用时提供的可信值匹配，随后验证实际 CMS 签名与文件哈希。 [Microsoft SignedCms 文档](https://learn.microsoft.com/en-us/dotnet/api/system.security.cryptography.pkcs.signedcms.checksignature?view=netframework-4.8.1)

验证通过后，在同一卷暂存新文件。应用退出时切换目录，保留上个目录。第二次改名失败时尝试将旧目录移回。每次更新同时重新验证版本，避免过期更新覆盖更新版本。配对密钥与二进制目录独立。断电恢复、自动更新提示、证书轮转和正式证书发布仍需发布测试。 `Uninstall.ps1` 处理当前安装，默认同时删除配对密钥，返回的历史目录可按测试结果路径处理。

`pwsh -File scripts/windows-update-test.ps1` 使用工作区内的隔离程序目录和临时签名者，检查错误签名者、损坏签名、文件篡改、版本重放、DPAPI 数据存留和旧版目录保留。开发测试无需向系统证书库注册根证书。先前的当前用户更新测试完成后，卸载驱动在删除 EXE 时遇到访问拒绝，自动审批拒绝后续清理动作。 [升级结果](../evidence/windows-update.json) · [测试残留记录](../evidence/windows-test-install-cleanup.txt)

## Android

APK 依赖 Android 系统的签名更新规则，原型使用同一开发证书和递增 versionCode。已在隔离模拟器测试同签名覆盖升级、错误签名者拒绝、版本回退拒绝、Keystore 数据保留和卸载后数据移除。正式发行使用正式签名密钥与受信发行渠道。 [Android 应用签名](https://developer.android.com/studio/publish/app-signing) · [原始结果](../evidence/android-update.txt)

`dist/ais-companion-android-arm64-v2-debug.apk` 是更新验证包，无需单独安装体验常规功能。复验用 `pwsh -File scripts/android-update-test.ps1`，仅对指定的隔离模拟器运行。该测试会卸载伴侣测试包并删除其中的测试数据。
