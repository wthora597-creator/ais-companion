#!/usr/bin/env bash
set -euo pipefail
# Configure the pinned standalone SpiderMonkey for a native NDK build.
# Supply Linux toolchain paths. The checkout and build directory are independent
# of the APK worktree and can be on an ext4 filesystem under WSL.
source_dir=${1:?Firefox source checkout}
build_dir=${2:?Separate object directory}
ndk=${3:?Android NDK root}
cbindgen=${4:-}
arch=${5:-aarch64}
case "$arch" in aarch64|x86_64) ;; *) exit 2 ;; esac
expected=3fcda79339ccf7a674f7048c0bf129998cb5ba20
if [[ $(git -C "$source_dir" rev-parse HEAD) != "$expected" ]]; then
    echo "Unexpected SpiderMonkey source revision" >&2
    exit 1
fi
source_dir=$(realpath "$source_dir")
ndk=$(realpath "$ndk")
llvm="$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
mkdir -p "$build_dir"
cd "$build_dir"
export PATH="$llvm:$HOME/.cargo/bin:$PATH"
export CC="$llvm/clang" CXX="$llvm/clang++"
export HOST_CC="$llvm/clang" HOST_CXX="$llvm/clang++"
if [[ -n "$cbindgen" ]]; then
    export CBINDGEN="$cbindgen"
fi
"$source_dir/js/src/configure" --target="$arch-linux-android" \
    --with-android-ndk="$ndk" \
    --disable-jemalloc --disable-tests --disable-js-shell --disable-shared-js \
    --enable-optimize --disable-bootstrap
