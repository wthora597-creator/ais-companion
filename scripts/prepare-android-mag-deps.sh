#!/usr/bin/env bash
set -euo pipefail
dest=${1:?Toolchain working directory}
ndk=${2:?Linux Android NDK r30 directory}
abi=${3:-arm64-v8a}
case "$abi" in arm64-v8a|x86_64) ;; *) exit 2 ;; esac
mkdir -p "$dest"
dest=$(realpath "$dest")
ndk=$(realpath "$ndk")
cd "$dest"

go_archive=go1.27.4.linux-amd64.tar.gz
if [[ ! -f "$go_archive" ]]; then
    curl -fLsS "https://go.dev/dl/$go_archive" -o "$go_archive.pending"
    mv "$go_archive.pending" "$go_archive"
fi
printf '%s  %s\n' '7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840' "$go_archive" | sha256sum -c
if [[ ! -x go/bin/go ]]; then
    tar -xzf "$go_archive"
fi
if [[ ! -d webp-src ]]; then
    git clone --depth=1 --branch=v1.6.0-aistudio2api.1 https://github.com/Mag1cFall/libwebp.git webp-src
fi
if [[ $(git -C webp-src rev-parse HEAD) != 4fa21912338357f89e4fd51cf2368325b59e9bd9 ]]; then
    echo 'Unexpected libwebp source revision' >&2
    exit 1
fi
cmake_version=4.2.3
cmake_archive="cmake-$cmake_version-linux-x86_64.tar.gz"
if [[ ! -f "$cmake_archive" ]]; then
    curl -fLsS "https://github.com/Kitware/CMake/releases/download/v$cmake_version/$cmake_archive" -o "$cmake_archive.pending"
    mv "$cmake_archive.pending" "$cmake_archive"
fi
printf '%s  %s\n' '5bb505d5e0cca0480a330f7f27ccf52c2b8b5214c5bba97df08899f5ef650c23' "$cmake_archive" | sha256sum -c
cmake="$dest/cmake-$cmake_version-linux-x86_64/bin/cmake"
if [[ ! -x "$cmake" ]]; then
    tar -xzf "$cmake_archive"
fi
suffix=""
if [[ "$abi" != arm64-v8a ]]; then suffix="-$abi"; fi
webp_obj="$dest/webp-obj$suffix"
webp_install="$dest/webp-android$suffix"
"$cmake" -S webp-src -B "$webp_obj" -G 'Unix Makefiles' \
    -DCMAKE_TOOLCHAIN_FILE="$ndk/build/cmake/android.toolchain.cmake" \
    -DANDROID_ABI="$abi" -DANDROID_PLATFORM=26 -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_POSITION_INDEPENDENT_CODE=ON -DBUILD_SHARED_LIBS=OFF \
    -DWEBP_BUILD_ANIM_UTILS=OFF -DWEBP_BUILD_CWEBP=OFF -DWEBP_BUILD_DWEBP=OFF \
    -DWEBP_BUILD_GIF2WEBP=OFF -DWEBP_BUILD_IMG2WEBP=OFF -DWEBP_BUILD_VWEBP=OFF \
    -DWEBP_BUILD_WEBPINFO=OFF -DWEBP_BUILD_WEBPMUX=OFF -DWEBP_BUILD_EXTRAS=OFF \
    -DCMAKE_INSTALL_PREFIX="$webp_install"
"$cmake" --build "$webp_obj" --parallel 4
"$cmake" --install "$webp_obj"
