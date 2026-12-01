# 离线原型决策与首发预算

本文保留 0.1.0 构建和测试时的记录。其后用户在实体 ARM64 设备上完成了基础离线对话，见 [0.2.0 的调用链核验](0.2.0.md#arm64-完整核心)。

## 架构

共享 Go 服务拥有 HTTP、单生成并发、取消和关闭屏障。Windows 由 WinForms 主进程通过私有 stdin 管理 Go 工作进程。退出或 UI 崩溃会关闭 stdin，工作进程随后释放服务。工作进程失败后可从 UI 重启。Android 用薄原生界面和 JNI，前台服务在同一应用进程内管理 Go 生命周期。系统回收后保留配对数据，由用户重新启动服务。ST 与 TT 的聊天走宿主既有 Custom 路线。

| 外壳 | 资源与集成成本 | 决策 |
|---|---|---|
| Windows 原生 Win32 | 依赖最少，控件、DPI、辅助功能和安装处理需自己维护 | 暂留做后续体积对照 |
| Windows WinForms + Go | 复用系统 .NET Framework，独立工作进程可观测并隔离崩溃，系统 DPAPI 可直接调用 | 原型采用 |
| Android 原生 Java/Kotlin + Go JNI | 同一代原生平台服务、安全存储和后台策略，包体与冷启无需 WebView，JNI 边界窄 | 原型以 Java 验证，符合需要时追加 Kotlin |
| Tauri | 可复用 Web UI，仍需 Windows WebView2、Android 服务桥、安全存储及 Rust/C 工具链 | 作为 UI 规模扩大后的选项 |

这些取舍基于集成路径和实际原型数据。各外壳之间没有做重复性能横评。两个系统共享核心和接口，原生界面各自实现。Android 当前选用 JDK 编译的 Java，缩短了 APK/JNI 和前台服务验证路径。

## 安全与分发

- 环回地址仅绑定 IPv4 `127.0.0.1`，校验 `Host`。生成和模型接口要求随机 256 位 Bearer 令牌，拒绝带浏览器 Origin 的调用。状态探针仅返回协议与离线模式，允许本机环回页面读健康状态。请求体、活跃生成数、连接读写与 SSE 时间均有上限。
- Windows 以当前用户 DPAPI 加密配对密钥，密钥经私有 stdin 交给工作进程。Android 以 Android Keystore AES-GCM 密封配对令牌，关闭应用备份。密钥不会进入产品日志或服务命令行。宿主收到的令牌是可撤销的本地配对权限。ST 1.19.1 的普通配置链把令牌保存在宿主 `secrets.json`，扩展无权加强该文件的存储方式。
- 环回 HTTP 和固定端口对本机不受信软件仍有边界。服务停止时其他进程可尝试抢占端口，持有令牌的宿主、同一 Windows 用户的高权限进程及受信扩展均构成信任范围。正式接入真实账户前，应分别验证宿主支持的服务器身份绑定与本地密钥撤销，测试端口抢占、代理泄露、日志和备份。Google 会话材料仅由伴侣的生产账户持有层管理。
- 真实账户装配等待明确授权和获准的认证方式。已保留 Mag Client 与 SpiderMonkey，合成 transport 在进程内接收固定 wire 夹具。它没有真实账号录入、刷新或上游数据传输。
- Windows 已有离线更新验证，要求独立信任的证书指纹、CMS 签名、递增版本和实际工件哈希。旧安装目录会保留。Android 使用系统签名更新规则，已验同签名升级、拒绝不同签名和降级、保留配对及卸载清理。正式签名、分发和自动更新体验仍在发布关口。 [安装与更新证据](updates.md)
- Mag 固定提交带 MIT 版权和许可，代码提取保留通知。Windows 引擎来自固定 Mag Firefox 源码，应随正式发布核实 MPL 对应源码、Rust/ICU/WebP 和 Go 依赖通知。Cube 只借鉴生命周期与隔离设计，未打包 Cube 源码。在固定 Cube 提交的 README 可查到 MIT 声明，独立许可正文与继承通知仍待核验。ST 和 TT 按原发布物联调。 [Mag LICENSE](https://github.com/Mag1cFall/AIStudio2API/blob/3a85bded75697e23025a9ac7875b27005d7732e2/LICENSE) · [SpiderMonkey 固定源码](https://github.com/Mag1cFall/firefox/tree/3fcda79339ccf7a674f7048c0bf129998cb5ba20) · [Cube README](https://github.com/DeconstructedCube/aistudio-api/blob/c770aaf3c76a10dbcd6584d033bb76ffa80ccd27/README_EN.md#license)

## 验证矩阵

| 组合 | 端点与聊天 | 仍待验收 |
|---|---|---|
| Windows ST 1.19.1 | 原版 ST 加实际扩展。健康检查、模型发现、中文 SSE、首片后取消、再请求和 429 通过。Docker 或远程 ST 未测试。 | 获准真实会话和完整资源/安装体验 |
| Windows TT 2.5.1 | 官方 portable WebView2 与原生 Custom 请求。原生许可弹窗、模型、SSE、取消后恢复及 429 错误渲染通过。 | 首头前取消、长期授权生命周期和真实会话 |
| Android ST 1.19.1 | API 35 模拟器上原版 Termux ST 真实后端与伴侣同机。ARM64 接收侧和 x86_64 完整引擎均通过扩展清单、模型发现、两片中文 SSE、首片后取消、恢复和 429。 | 移动浏览器扩展交互、真机 Termux、权限与锁屏 |
| Android TT 2.5.1 | 官方 ARM64 APK 在 API 35 模拟器经原生同意后发现模型、在临时聊天返回中文，持有流取消和 429 错误均有 UI 证据。连接 x86_64 完整引擎也通过，强制停止伴侣进程后手动重启，原配对继续使用。 | 真 ARM64 设备、系统内存回收机制、长期后台与真实会话 |

Windows 和 Android 使用同一 HTTP 接口。本轮在 NDK r30 下分别将固定 SpiderMonkey 的 C++ 与 Rust 静态库编到 Bionic，再与固定 Mag Client 链成 JNI。x86_64 Android 4 KiB 模拟器以本机 ABI 运行完整引擎，通过了首次启动、100 次离线请求、取消、关闭、重开和配对撤销。ARM64 完整引擎 APK 已签名、通过 16 KiB 对齐检查并在 ARM 翻译模拟器安装。跟踪显示 Android 加载器进入 JNI，输出了 `before Go start`，未出现 `before JS_Init`，随后进程因 SIGILL 退出。相同 Go 与 NDK 的 ARM64 接收侧对照通过测试。故障根因及实体 ARM64 表现仍需真机定位。 [x86_64 原始记录](../evidence/android-mag-x86-instrumentation.txt) · [ARM64 阶段跟踪](../evidence/android-mag-static-init-trace.txt) · [ARM64 工具链对照](../evidence/android-toolchain-control.txt) · [NDK r30](https://developer.android.com/ndk/downloads/)

## 性能证据

| 场景 | 本轮实测 | 口径 |
|---|---:|---|
| Windows 工作进程启动 | 32.78 ms p50 | 4 次新进程到就绪，无真实账户，磁盘缓存未清 |
| Windows 窗口启动、点击到健康 | 151 ms、606 ms | 一次完整安装后 UIA 测量 |
| Windows 窗口启动未服务 | 29.14 MiB 工作集 | 只含 WinForms |
| Windows 初始化离线夹具 | 60.98 MiB 工作集、88.47 MiB 私有字节 | Windows 窗口与 Go+SpiderMonkey 工作者之和，未扣共享页 |
| Windows 离线空闲 CPU | 10 秒采样无变化 | 同一完整进程树，短窗口 |
| Windows 1 MiB 输入后 | 195.06 MiB 工作集、219.89 MiB 私有字节 | 完整进程树，结束后立即采样 |
| Windows 6 KiB / 128 KiB / 1 MiB 首片 | 16.60 / 15.99 / 19.90 ms p50 | 40 / 40 / 20 次，经本地 HTTP 和真实 Mag Client，25 ms 夹具间隔安排在第一片之后 |
| Android ARM64 APK 模拟器 | 健康态 136 ms，生成 p50 30 ms、p95 37 ms | x86_64 模拟器翻译 ARM64，100 次离线解码含夹具间隔 |
| Android 离线取消和下一次完成 | 32 ms | 模拟器，从发出 held 流请求到取消后下一请求完成 |
| Android 伴侣后台快照 | 65.70 MiB PSS | 4 KiB 模拟器，ARM64 翻译，前台服务活跃，包含伴侣 UI 与 JNI，不含宿主 |
| Android x86_64 完整引擎 | 健康态 359 ms，生成 p50 29 ms、p95 39 ms | 模拟器以本机 ABI 运行，100 次真实 Mag Client 离线夹具 |
| Android x86_64 完整引擎后台快照 | 115.14 MiB PSS | 原生 UI、Go、SpiderMonkey 和本地服务同一进程，ST 验证后采样，无真实账户 |

完整包体见 `dist/SHA256SUMS` 对应文件。Android 完整引擎包体和 PSS 高于轻量化目标。真实会话、长时后台、系统回收、后台恢复、电池、设备 16 KiB 加载和并发对照仍是独立验证项。Windows 工作集和 Android PSS 无法直接横比。一次同机 `GOMEMLIMIT=64MiB` 试验中，工作进程的请求后工作集中位数从 176.72 MiB 降至 79.67 MiB，1 MiB 首片中位数从 19.90 ms 变为 17.56 ms。软限制目前只用于试验，完整进程树长期样本和真实会话尚未受测。 [内存限制原始数据](../evidence/windows-service-memlimit64.json)

## 有效研发工时

从新路线立项计，包括本原型。单位为有效工程小时。并发不会改变总工时。

| 工作项 | 区间 |
|---|---:|
| Mag 核心精简及统一封装 | 12–20 |
| Windows 伴侣 | 8–14 |
| Android 原生伴侣与 Bionic 引擎 | 24–40 |
| ST 配套扩展 | 5–8 |
| TT 接入 | 4–8 |
| 合法单账户接入、安全存储和撤销 | 16–24 |
| 签名安装、可验证更新和卸载 | 14–22 |
| 四端联调 | 12–18 |
| 完整链路资源与性能优化 | 12–18 |
| 发布测试 | 11–16 |
| 合计 | **118–188** |

三至四 Agent 并行的估算关键路径为 48–73 小时。前 4–6 小时固定核心契约和离线门槛，之后 Android Bionic 与装机 22–34 小时并行推进 Windows、宿主和存储。四端复验与真实账户边界 13–20 小时，签名更新与发布回归 9–13 小时。等待设备、正式账户授权和分发审查另计。

必须人工完成的事项约 10–18 小时。包括授权范围确认、正式账户录入与撤销、TT 信任确认、证书/签名材料管理、正式发布批准和可用性验收。真实 Android 设备必须覆盖 ARM64 4 KiB 与 16 KiB、ST Termux 和 TT APK、锁屏和电源管理、进程回收、后台通知、系统升级及整机功耗。Windows 实测须用干净用户和升级路径复核 SmartScreen、完整卸载、私密性及签名。真实在线会话必须用获准账户及适用接口。

前 100 小时的交付目标为带签名验证设计的可安装离线候选、共享事件契约、Android 完整运行时成果或精确失败证据、两宿主的可复现矩阵、Windows/Android 资源基线、配对与撤销。设备和授权条件齐全时，可以将通过实际验收的平台推进受控内测。如果 ARM64 引擎或真机仍卡住，交付可安装离线候选及未通过项。绝不使用模拟会话替代在线或真机证据。

相对 100 小时边界，达到正式四端首发估计还需 18–88 小时，取决于候选中已关闭的门槛。正式首发包括生产认证与撤销、Bionic 运行时和四端真实会话、可验证更新/回滚、真机功耗、长上下文资源优化与完整签名发布验证。
