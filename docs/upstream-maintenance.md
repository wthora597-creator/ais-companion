# AIS Companion 上游适配层与长期维护指南（v0.5.4）

本文件固定 AIS Companion v0.5.4 的上游源码版本、工具链版本、覆盖层清单、五层架构边界与可重复 CI/回归入口，确保未来上游协议或运行时演进时能够低成本审计、升级与回归验证。

---

## 一、版本与依赖锁定清单

| 组件 | 锁定版本 / 标签 | 固定修订 / SHA-256 | 来源 |
|---|---|---|---|
| Mag (`AIStudio2API`) | `v0.3.16` | Commit `3a85bded75697e23025a9ac7875b27005d7732e2` | `https://github.com/Mag1cFall/AIStudio2API` |
| SpiderMonkey (`firefox`) | `v158.0.1-aistudio2api.2` | Commit `3fcda79339ccf7a674f7048c0bf129998cb5ba20` | `https://github.com/Mag1cFall/firefox` |
| SpiderMonkey Windows 预编译包 | `spidermonkey-v158.0.1-aistudio2api.2-windows-amd64.tar.gz` | `017bc187ca2f77bfa44783ebb8dbbfcbea5f69850198e701e47c4c418da6f50d` | Mag1cFall Releases |
| SpiderMonkey Linux ARM64 预编译包 | `spidermonkey-v158.0.1-aistudio2api.2-linux-arm64.tar.gz` | `a29715fd332d767e6b27f08efeb5a24ff261cc5e0b84927dbaef5044c97ebba2` | Mag1cFall Releases |
| `libwebp` | `v1.6.0-aistudio2api.1` | Commit `4fa21912338357f89e4fd51cf2368325b59e9bd9` / Windows pkg `ca38ca4cfae9bfe5808dbcfa11707d81efd534d723d2b7622cd32ef1114dea1d` | `https://github.com/Mag1cFall/libwebp` |
| Go（Mag 构建链） | `go1.27.4` | Linux tarball `7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840` | `go.dev/dl` |
| Go（便携版 / 基线模块） | `go1.26.6` | `go.mod` | `go.dev/dl` |
| Windows CGO 工具链 | `llvm-mingw-20261020-ucrt-x86_64` | 本地 `.work/` 固定路径 | llvm-mingw |
| Android NDK（Mag + SpiderMonkey） | `android-ndk-r30` | `scripts/fetch-ndk-r30.sh` 校验 | Android NDK |
| Android SDK / Build Tools | `platforms/android-36`, `build-tools/36.0.0`, JDK 21 | 本地构建机固定配置 | Android SDK |

> v0.5.4 继续沿用经过 Windows/Android 双端实网充分验证的 Mag `v0.3.16` 与 SpiderMonkey `v158.0.1-aistudio2api.2`，未在无明确稳定性/安全收益时强行升级上游。

---

## 二、补丁与构建覆盖层（Overlay）清单

所有对 Mag 上游的最小适配均通过构建期 overlay 与独立文件注入实现，**不污染上游 Git 树**：

| 覆盖文件 / 机制 | 注入位置 | 作用与安全边界 |
|---|---|---|
| `scripts/mag_overlay.py`（由 `build.py` 与 `build-android-mag.sh` 统一调用） | Go `-overlay` 映射 `.work/mag/internal/aistudio/generate.go`、`schema.go`、`runtime_native.go`、`proxydial.go` 等上游文件 | 以严格单次匹配（`replace_once`）实施双端共享的构建期最小补丁：控制单次尝试/有界重试边界（`generate.go`）、完善 JSON Schema `$defs`/`$ref` 与可空类型展开及确定性遍历（`schema.go`）、收敛上游原生运行时与统一代理拨号行为（`runtime_native.go`、`proxydial.go`）；上游源码漂移时立即阻断构建，不污染 `.work/mag` 工作树 |
| `native/mag/companion_offline.go.txt` | `.work/mag/internal/aistudio/companion_offline.go` | 为离线夹具测试注册本地模型目录 |
| `native/mag/companion_online.go.txt` | `.work/mag/internal/aistudio/companion_online.go` | 内存态 `StorageState` 读写（确保明文 Cookie 永不落盘）、在线请求归一化、`$defs`/`$ref` 展开、`modelTurnHistory` 清理、以及细粒度错误分类（Auth / Restricted 含 `ErrRegionNotSupported` / Transient 403 RPC 7 / Definitive Model Permission / 5xx / WAA Runtime） |
| `native/mag/ais_r3_offline_lifecycle_test.go.txt` | `.work/mag/internal/aistudio/ais_r3_offline_lifecycle_test.go` | SpiderMonkey 生命周期与内存清理回归测试 |
| `auth.go` overlay (`build.py` & `build-android-mag.sh`) | 替换 `.work/mag/internal/aistudio/auth.go` | 在 `LoadStorageState` / `WriteStorageState` 入口拦截内存路径，杜绝任何明文 Cookie 磁盘写入 |
| `mozjs.go` Android overlay (`build-android-mag.sh`) | 替换 `.work/mag/internal/waa/mozjs/mozjs.go` | 隔离 `linux,!android` CGO 指令并静态链接 Bionic `libjs_static.a` / `libjsrust.a` / `libc++_static` |

---

## 三、五层模块边界

1. **上游协议实现层**：`.work/mag/internal/aistudio`、`.work/mag/internal/camoufoxnative`、`.work/mag/internal/waa/mozjs`、`internal/receive/`（离线接收侧对照实现）。
2. **本地兼容转换层**：`native/mag/companion_online.go.txt`、`internal/core/mag.go`、`internal/core/mag_request.go`、`internal/core/protocol.go`、`internal/core/thoughtsig.go`、`internal/localapi/openai_request.go`、`internal/localapi/openai_response.go`。负责 OpenAI Chat Completions ↔ AI Studio 协议转换、流式工具调用与思考签名恢复、结构化输出模式判定与错误映射。
3. **伴侣业务核心层**：`internal/core/retry.go`、`internal/core/proxy*.go`、`internal/core/account*.go`、`internal/localapi/server.go`、`scheduler.go`、`account.go`、`models.go`、`lifecycle.go`、`update.go`、`history.go`、`errors.go`、`diagnostics.go`、`control.go`。负责严格 127.0.0.1 环回安全边界、有界 FIFO 单槽调度、多账户运行隔离、统一有界重试、去抖动网络恢复、分层健康检查与更新下载校验。
4. **平台适配层**：`cmd/service/main.go`、`cmd/android/main.go`、`cmd/android/bridge.c`、`windows/AppConfig.cs`、`windows/ManagedAccount.cs`、`windows/Companion.cs`、`windows/Install.ps1`、`Update.ps1`、`Uninstall.ps1`、`android/.../CompanionService.java`、`ManagedAccountVault.java`、`ConfigVault.java`、`PairingVault.java`、`UpdateApkValidator.java`、`UpdateApkProvider.java`、`BootRecoveryReceiver.java`。负责 DPAPI / Android Keystore 加密存储、进程/前台服务生命周期、系统网络/休眠/Doze 事件监听与平台安装更新。
5. **独立 UI 控制接口层**：`windows/CompanionController.cs`、`android/.../CompanionController.java`、`docs/ui-contract.md`。供独立 UI 开发人员零耦合对接。

---

## 四、自动化构建与 CI 分层任务划分

| 层级 | 执行内容 | 凭据要求 | 典型入口 |
|---|---|---|---|
| **Tier 1：纯自动化无凭据 CI** | Go 便携版单测 + `-race`、1000/100 离线压测、更新引擎离线测试、错误分类测试、敏感信息与版本/许可审计 | 零凭据 | `go test -race ./internal/... ./cmd/service`、`python -X utf8 scripts/build.py audit-release` |
| **Tier 2：本地平台构建与专项测试** | Windows x64 + Mag 构建与 `-race`、Android ARM64 Mag `libais.so` + APK 16 KiB 对齐与签名校验、Windows DPAPI/自启/托盘/UI 回归、Windows 签名更新与中断回滚测试、ST 扩展打包、SHA256SUMS | 零 Google 凭据 | `python -X utf8 scripts/build.py windows`、`scripts/build-android-mag.sh`、`scripts/windows-v054-test.ps1`、`scripts/windows-v053-test.ps1`、`scripts/windows-update-test.ps1` |
| **Tier 3：实体设备测试（ADB）** | Sony XQ-BQ52（Android 13 ARM64）同签名覆盖升级、`v054-stability`（幂等/健康/JNI 并发/网络恢复/APK 校验）、Doze/锁屏/后台保活与 30m–8h 长期资源曲线 | 零或本机 Keystore 已存会话 | `adb install -r` + `am instrument -e mode v054-stability` |
| **Tier 4：真实在线协议回归** | 双端真实在线 Google AI Studio 模型目录、正常完成 (`stop`) 与长度截断 (`length`) 分离验收、流式工具调用、省略签名多轮回传、结构化输出、取消恢复、在线 FIFO 排队、瞬态错误遥测 | 本地本机加密会话（绝不入仓/日志） | 本机在线回归脚本 + Android `online-protocol` |
| **Tier 5：真实宿主交互验收** | Windows SillyTavern 1.19.1、Windows TauriTavern 2.5.1、Android SillyTavern、Android TauriTavern | 需宿主环境（TT 端点授权需人工确认） | `scripts/st-test.cjs` + 宿主端到端验证 |

---

## 五、上游升级后协议回归检查清单

升级 Mag 或 SpiderMonkey 版本时，按以下顺序执行回归：
1. 更新 `scripts/build.py` 与 `scripts/build-android-mag.sh` 锁定提交号与校验哈希。
2. 核对 `auth.go` 签名与 `companion_online.go.txt` 调用的 Mag 内部符号（`RPCError.accessDenial`、`RestrictionDenial`、`DefinitiveAuthenticationFailure`、`DefinitiveWAARuntimeFailure`、`normalizeTurns`、`inlineSchemaRefs` 等）。
3. 运行 `go test -race -tags=mag ./internal/core ./internal/localapi` 与 `TestAISPluginOfflineLifecycle`。
4. 重点复测 `TestMag403AndUpstreamErrorClassification` 与 `TestMagToolCallMultiTurnSignatureAndUsage`。
5. 双端实机执行真实在线协议回归（确认正常完成、长度截断、工具调用、多轮回传、结构化输出与零凭据泄漏）。
