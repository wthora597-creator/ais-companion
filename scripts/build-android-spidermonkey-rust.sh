#!/usr/bin/env bash
set -euo pipefail
source_dir=$(realpath "${1:?Firefox checkout}")
obj=$(realpath "${2:?Configured object directory}")
ndk=$(realpath "${3:?NDK r30 directory}")
arch=${4:-aarch64}
case "$arch" in aarch64|x86_64) ;; *) exit 2 ;; esac
llvm="$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
export PATH="$llvm:$HOME/.cargo/bin:$PATH"
target="$arch-linux-android"
var="${target//-/_}"
export "CARGO_TARGET_${var^^}_LINKER=$llvm/$target"26-clang
export "CC_$var=$llvm/$target"26-clang
export "CXX_$var=$llvm/$target"26-clang++
export "AR_$var=$llvm/llvm-ar"
cd "$obj"
cargo build --offline --release -j6 --target="$target" \
    --target-dir "$obj" --manifest-path "$source_dir/js/src/rust/Cargo.toml" --features icu4x
test -f "$obj/$target/release/libjsrust.a"
