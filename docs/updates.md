# 安装、更新和卸载

## Windows

初次安装从 Windows ZIP 执行 `Install.ps1`。脚本把核对过 SHA-256 的文件暂存于同一卷，整体切换到当前用户的程序目录，再注册开始菜单和打开链接。解包后也可直接启动 `AIS Companion.exe`。Windows ZIP 为开发构建，正式分发还需要可信发行入口和 Authenticode 签名。

离线更新由已安装的 `Update.ps1` 执行。它接收解包目录和从独立可信渠道取得的签名证书 SHA-256 指纹。目录中的 `update.p7m` 必须是内容内嵌的 CMS，内容是 UTF-8 JSON，包含 `product` 为 `ais-companion-windows-x64`、`protocol` 为 `1`、递增的版本和五个固定文件的 SHA-256。签名验证将证书指纹与调用时提供的可信值匹配，随后验证实际 CMS 签名与文件哈希。 [Microsoft SignedCms 文档](https://learn.microsoft.com/en-us/dotnet/api/system.security.cryptography.pkcs.signedcms.checksignature?view=netframework-4.8.1)

验证通过后，更新脚本先在临时环回端口预检新工作进程的启动和正常退出，再等待当前伴侣和工作进程退出，切换目录并复验安装文件。切换失败时恢复上个目录。更新前应用处于运行态时尝试重新打开，之前运行的服务也会恢复。版本在交换前重新检查，配对密钥和测试账户数据独立保存。断电恢复、启动器自身故障、自动更新入口、证书轮转和正式证书仍需发行测试。

`Uninstall.ps1` 会退出安装目录、关闭该安装下的伴侣进程并重试短时 EXE 锁。它清除已知安装文件、更新留存目录和测试账户数据，默认也清除配对。可用 `-KeepPairing` 仅保留配对以备重装。0.2.0 隔离测试覆盖 0.1.0 迁移、运行中更新恢复、篡改签名/文件拒绝、错误签名者、版本重放/降级、注入目录交换失败后的回滚、短时 EXE 锁、运行中卸载、两类 DPAPI 文件的迁移和清理。当前用户遗留的 0.1.0 历史目录留存为独立记录。 [更新与锁文件数据](../evidence/windows-update-0.2.0.json) · [运行中更新数据](../evidence/windows-update-live-0.2.0.json) · [0.1.0 残留记录](../evidence/windows-test-install-cleanup.txt)

## Android

APK 依赖 Android 系统的签名更新规则。0.5.2 使用与 0.2.0–0.5.1 同一开发证书和 `versionCode=8`，已在实体 ARM64 Android 13 真机（Sony XQ-BQ52）验证从 0.5.1（`versionCode=7`）直接覆盖升级后 Keystore 配对密钥指纹与已保存的加密账户库完好保留。隔离模拟器覆盖同签名升级、拒绝不同签名和降级、Keystore 保留和卸载清除。开发签名只供测试，正式发行使用受信的发行渠道和发行密钥。 [Android 应用签名](https://developer.android.com/studio/publish/app-signing) · [0.2.0 原始结果](../evidence/android-020-update.json) · [0.5.2 验收与兼容性报告](0.5.2.md)

`dist/ais-companion-android-arm64-v2-debug.apk` 是更新验证包，无需单独安装体验常规功能。复验用 `pwsh -File scripts/android-update-test.ps1`，仅对指定的隔离模拟器运行。该测试会卸载伴侣测试包并删除其中的测试数据。
