# Android Mag + SpiderMonkey 原生构建

接收侧对照 APK 可用 Windows SDK r28c 构建。含完整 Mag Client 和 SpiderMonkey 的候选 APK 使用固定源码另编 Bionic 运行时。这两类工件共用 JNI 和应用管理界面。

## Linux 构建机

本轮使用 Ubuntu 24.04 WSL、Rust 1.99.1、NDK r30 和 cbindgen 0.29.4。应预留独立开发缓存和数 GiB 构建空间。以下操作只面向本地构建目录。

```bash
git clone --depth 1 --branch v158.0.1-aistudio2api.2 \
  https://github.com/Mag1cFall/firefox.git "$fx"
bash scripts/fetch-ndk-r30.sh "$tools"
rustup target add aarch64-linux-android
cargo install cbindgen --version 0.29.4 --locked --root "$tools/helpers"

bash scripts/android-spidermonkey.sh "$fx" "$obj" "$tools/android-ndk-r30" "$tools/helpers/bin/cbindgen"
make -C "$obj" -j6
bash scripts/build-android-spidermonkey-rust.sh "$fx" "$obj" "$tools/android-ndk-r30"
bash scripts/prepare-android-mag-deps.sh "$deps" "$tools/android-ndk-r30"
bash scripts/build-android-mag.sh "$tools/android-ndk-r30" "$deps" "$obj" "$out/libais.so"
```

`fx` 是 Mag Firefox 工作树，须为提交 `3fcda79339ccf7a674f7048c0bf129998cb5ba20`。若使用 sparse checkout，在 configure 及首次 make 生成对象目录的 Cargo 配置后，可用 `scripts/prepare-android-runtime-source.sh "$fx" "$obj"` 补齐 Cargo 的局部依赖。项目需要 `.work/mag` 指向从报告固定标签检出的 Mag v0.3.16 工作树。可通过 Windows 构建脚本准备。Rust 静态库有独立编译步骤，完整 `make` 的 C++ 静态库完成不代表 Rust 库已存在。

x86_64 模拟器对照可在 configure、Rust 和 Mag 脚本的最后一项传 `x86_64`，WebP 脚本的第三项传 `x86_64`，另用独立对象目录。此对照检验 x86 Android 的 Bionic 路径，ARM64 的原生验证单独执行。

## APK 和设备探针

将链接产物路径传给 Windows 打包工具。若 ELF 的动态依赖包括 `libc++_shared.so`，同时传入相同 NDK 及 ABI 的该库。打包脚本验证 APK 签名和 16 KiB ZIP 对齐，输出两个库的 ELF headers。

```powershell
python -X utf8 scripts/build.py android --mag-library <libais.so> --version-code 3 --version-name 0.2.0-offline
python -X utf8 scripts/build.py android-test
adb install -r --abi arm64-v8a dist/ais-companion-android-arm64-mag-v3-debug.apk
adb install -r .work/android/test.apk
adb shell am instrument -w -r -e engine mag-client-spidermonkey-fixture app.ais.local.companion.test/app.ais.local.companion.OfflineProbe
```

同一探针可追加 `-e mode performance`，在隔离模拟器记录前台、后台 1／5／10／15 分钟、五次启停及 PSS、Go 堆和测试用 Java 堆。以 `-e idle_seconds 60,300,600,900` 指定采样点。调用示例见 [0.2.0 性能原始输出](../evidence/android-020-performance.txt)。

要复验分阶段日志，编译 `libais.so` 前在构建 shell 设置 `AIS_ANDROID_VM_PROBE=trace`，然后在隔离设备读取 `adb logcat -d -s AISNativeProbe:I`。跟踪只含函数阶段名，不含请求或配对令牌。探针结果 `-1` 才表示 JNI、离线生成和重开验收通过。APK 安装成功、加载器状态、VM 初始化、真实账号会话和设备验收分别记录。原始证据见 [evidence](../evidence/)。
