#!/usr/bin/env bash
set -euo pipefail
destination=${1:?Directory for the Android development toolchain}
mkdir -p "$destination"
cd "$destination"
archive=android-ndk-r30-linux.zip
if [[ ! -f "$archive" ]]; then
    curl --fail --show-error --location --retry 2 \
        --output "$archive.partial" "https://dl.google.com/android/repository/$archive"
    mv "$archive.partial" "$archive"
fi
printf '%s  %s\n' '5107f898313790e449e87eee2183d9a20602dee9' "$archive" | sha1sum --check
if [[ ! -x android-ndk-r30/toolchains/llvm/prebuilt/linux-x86_64/bin/clang ]]; then
    unzip -q "$archive"
fi
