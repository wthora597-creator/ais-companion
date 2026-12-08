#!/usr/bin/env bash
set -euo pipefail

repo=$(realpath "$(dirname "$0")/..")
go_dir=${1:?Go installation directory (GOROOT or bin directory)}
work=${2:?Working directory for downloaded libraries and build staging}
result=${3:?Output path for ais-service-linux binary}
arch=${4:-amd64}

if [[ -x "$go_dir/bin/go" ]]; then
    go_bin=$(realpath "$go_dir/bin/go")
elif [[ -x "$go_dir/go" ]]; then
    go_bin=$(realpath "$go_dir/go")
else
    echo "Go executable not found under: $go_dir" >&2
    exit 1
fi

SPIDERMONKEY_TAG=v158.0.1-aistudio2api.2
LIBWEBP_TAG=v1.6.0-aistudio2api.1
MAG_COMMIT=3a85bded75697e23025a9ac7875b27005d7732e2

libc="${AIS_LINUX_LIBC:-}"
case "$arch" in
    amd64)
        libc="${libc:-gnu}"
        expected_machine="X86-64"
        zig_arch="x86_64"
        case "$libc" in
            gnu)
                target="linux-amd64-gnu"
                moz_sha="e9cf3cb2ad2a8ce68a62cf960670ecd58791f87e895e6c313741984838c8c437"
                webp_sha="1c89878d1f7c7b7232ea8fad1292a8f6c70f3d2d92fffc24c1fa6ac9e8070c85"
                ;;
            musl)
                target="linux-amd64"
                moz_sha="2a70d308f2b59bca62424af955a4f1d620a9bfbaad9d538f4cbd8e5cee871ae7"
                webp_sha="d5047d17eace8b9639a08786b750e46ee83a1f251b7b961cd0f049371974ab78"
                ;;
            *)
                echo "Unsupported AIS_LINUX_LIBC for amd64: $libc (expected gnu or musl)" >&2
                exit 2
                ;;
        esac
        ;;
    arm64)
        # Upstream Mag1cFall/firefox & libwebp ship musl static archives for linux-arm64.
        libc="${libc:-musl}"
        if [[ "$libc" != "musl" ]]; then
            echo "Unsupported AIS_LINUX_LIBC for arm64: $libc (upstream ships musl linux-arm64)" >&2
            exit 2
        fi
        target="linux-arm64"
        expected_machine="AArch64"
        zig_arch="aarch64"
        moz_sha="a29715fd332d767e6b27f08efeb5a24ff261cc5e0b84927dbaef5044c97ebba2"
        webp_sha="299028ab369a7f8b34feefd41f68cebdc6118c1306d37a57731da9503cd64084"
        ;;
    *)
        echo "Unsupported Linux arch: $arch (expected amd64 or arm64)" >&2
        exit 2
        ;;
esac

mkdir -p "$work"
work=$(realpath "$work")
result=$(realpath -m "$result")

downloads="$work/downloads"
mkdir -p "$downloads" "$(dirname "$result")"

fetch_and_extract() {
    local gh_repo=$1
    local tag=$2
    local name=$3
    local expected_sha=$4
    local dest=$5

    local basename="${name}-${tag}-${target}.tar.gz"
    local archive="$downloads/$basename"
    local url="https://github.com/Mag1cFall/${gh_repo}/releases/download/${tag}/${basename}"

    if [[ ! -f "$archive" ]]; then
        curl --fail --show-error --location --retry 3 \
            --output "$archive.pending" "$url"
        mv "$archive.pending" "$archive"
    fi
    printf '%s  %s\n' "$expected_sha" "$archive" | sha256sum -c -

    local marker="$dest/.verified-$expected_sha"
    if [[ ! -f "$marker" ]]; then
        rm -rf "$dest"
        mkdir -p "$dest"
        tar -xzf "$archive" -C "$dest"
        touch "$marker"
    fi
}

moz_dir="$work/spidermonkey-$target"
webp_dir="$work/libwebp-$target"
fetch_and_extract "firefox" "$SPIDERMONKEY_TAG" "spidermonkey" "$moz_sha" "$moz_dir"
fetch_and_extract "libwebp" "$LIBWEBP_TAG" "libwebp" "$webp_sha" "$webp_dir"

mag="$repo/.work/mag"
if [[ ! -d "$mag/.git" ]]; then
    mkdir -p "$repo/.work"
    git -c advice.detachedHead=false clone --depth 1 --branch v0.3.16 \
        https://github.com/Mag1cFall/AIStudio2API.git "$mag"
fi
if [[ $(git -C "$mag" rev-parse HEAD) != "$MAG_COMMIT" ]]; then
    echo 'Unexpected Mag source revision' >&2
    exit 1
fi
if [[ -n $(git -C "$mag" status --porcelain --untracked-files=no) ]]; then
    echo 'Dirty tracked files detected in .work/mag' >&2
    exit 1
fi

cp "$repo/native/mag/companion_offline.go.txt" "$mag/internal/aistudio/companion_offline.go"
cp "$repo/native/mag/companion_online.go.txt" "$mag/internal/aistudio/companion_online.go"

output="$work/linux-service-mag-$target"
mkdir -p "$output"

PYTHONPATH="$repo/scripts" python3 - "$mag" "$output" <<'PY'
import json
from pathlib import Path
import sys
from mag_overlay import build_generation_overlays, replace_once

mag, work = map(Path, sys.argv[1:3])

auth_src = mag / 'internal/aistudio/auth.go'
auth_patched = work / 'auth-companion.go'
auth_text = auth_src.read_text(encoding='utf-8')
load_sig = 'func LoadStorageState(filePath string) (StorageState, error) {'
write_sig = 'func WriteStorageState(filePath string, state StorageState) error {'
auth_text = replace_once(
    auth_text,
    load_sig,
    load_sig + '\n\tif state, ok := companionLoadMemoryStorage(filePath); ok {\n\t\treturn state, nil\n\t}',
)
auth_text = replace_once(
    auth_text,
    write_sig,
    write_sig + '\n\tif err := state.Validate(); err != nil {\n\t\treturn err\n\t}\n\tif companionWriteMemoryStorage(filePath, state) {\n\t\treturn nil\n\t}',
)
auth_patched.write_text(auth_text, encoding='utf-8')

overlay = build_generation_overlays(mag, work)
overlay[str(auth_src)] = str(auth_patched)
(work / 'overlay.json').write_text(json.dumps({'Replace': overlay}), encoding='utf-8')
PY

cat > "$output/companion.mod" <<MOD
module github.com/Mag1cFall/AIStudio2API/companion

go 1.27.4

require github.com/Mag1cFall/AIStudio2API v0.0.0
replace github.com/Mag1cFall/AIStudio2API => $mag
MOD
cp "$mag/go.sum" "$output/companion.sum"

export GOOS=linux GOARCH="$arch" CGO_ENABLED=1 GOTOOLCHAIN=local
export CGO_CPPFLAGS="-I$moz_dir/include -I$webp_dir/include"
export CGO_LDFLAGS="-L$moz_dir/lib -L$webp_dir/lib"

if [[ "$libc" == "musl" ]]; then
    if [[ -n "${AIS_CC:-}" || -n "${AIS_CXX:-}" ]]; then
        if [[ -z "${AIS_CC:-}" || -z "${AIS_CXX:-}" ]]; then
            echo "Both AIS_CC and AIS_CXX must be set when overriding musl compilers." >&2
            exit 1
        fi
        export CC="$AIS_CC"
        export CXX="$AIS_CXX"
    elif command -v zig >/dev/null 2>&1; then
        export CC="zig cc -target ${zig_arch}-linux-musl"
        export CXX="zig c++ -target ${zig_arch}-linux-musl"
    elif command -v "${zig_arch}-linux-musl-gcc" >/dev/null 2>&1 && command -v "${zig_arch}-linux-musl-g++" >/dev/null 2>&1; then
        export CC="${zig_arch}-linux-musl-gcc"
        export CXX="${zig_arch}-linux-musl-g++"
    else
        echo "musl target ($target) requires zig (zig cc/c++ -target ${zig_arch}-linux-musl) or ${zig_arch}-linux-musl-gcc/g++ (or explicit AIS_CC/AIS_CXX)." >&2
        exit 1
    fi
    build_tags="mag,netgo,osusergo"
    ldflags="-s -w -linkmode external -extldflags '-static -Wl,--strip-all -Wl,--gc-sections'"
else
    export CC="${AIS_CC:-${CC:-gcc}}"
    export CXX="${AIS_CXX:-${CXX:-g++}}"
    build_tags="mag"
    ldflags="-s -w -extldflags '-Wl,--gc-sections'"
fi

cd "$repo"
"$go_bin" build -modfile="$output/companion.mod" -mod=mod -overlay="$output/overlay.json" \
    -tags="$build_tags" -trimpath -ldflags="$ldflags" \
    -o "$result" ./cmd/service

chmod +x "$result"

readelf_bin=""
if command -v readelf >/dev/null 2>&1; then
    readelf_bin=readelf
elif command -v llvm-readelf >/dev/null 2>&1; then
    readelf_bin=llvm-readelf
fi

if [[ -n "$readelf_bin" ]]; then
    python3 - "$expected_machine" "$libc" "$readelf_bin" "$result" <<'PY'
import re
import subprocess
import sys

expected_machine, libc, readelf, binary = sys.argv[1:]
output = subprocess.check_output([readelf, "-hlWd", binary], text=True)

class_match = re.search(r"^\s*Class:\s*(.+?)\s*$", output, re.MULTILINE)
if not class_match or class_match.group(1) != "ELF64":
    actual = class_match.group(1) if class_match else "<missing>"
    raise SystemExit(f"ELF Class mismatch: expected ELF64, got {actual}")

machine_match = re.search(r"^\s*Machine:\s*(.+?)\s*$", output, re.MULTILINE)
if not machine_match or expected_machine not in machine_match.group(1):
    actual = machine_match.group(1) if machine_match else "<missing>"
    raise SystemExit(f"ELF Machine mismatch: expected {expected_machine}, got {actual}")

needed = re.findall(r"\(NEEDED\)\s+Shared library:\s*\[([^\]]+)\]", output)
if any(lib.startswith("libstdc++.so") for lib in needed):
    raise SystemExit(f"Unexpected dynamic libstdc++ dependency: {needed}")
if libc == "musl" and needed:
    raise SystemExit(f"Expected static musl binary with no NEEDED libs, got {needed}")

print(f"Linux ELF verification PASSED: Class=ELF64 Machine={expected_machine} libc={libc} NEEDED={needed}")
PY
fi
