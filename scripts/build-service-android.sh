#!/usr/bin/env bash
set -euo pipefail

repo=$(realpath "$(dirname "$0")/..")
ndk=${1:?Linux Android NDK r30 directory}
deps=${2:?Go/libwebp output from prepare-android-mag-deps.sh}
moz=${3:?Configured and built SpiderMonkey object directory}
result=${4:?Output path for ais-service-android binary}
arch=${5:-aarch64}

case "$arch" in
    aarch64) go_arch=arm64; webp_dir=webp-android; expected_machine=AArch64 ;;
    x86_64) go_arch=amd64; webp_dir=webp-android-x86_64; expected_machine=X86-64 ;;
    *) echo "Unsupported Android arch: $arch (expected aarch64 or x86_64)" >&2; exit 2 ;;
esac

ndk=$(realpath "$ndk")
deps=$(realpath "$deps")
moz=$(realpath "$moz")
result=$(realpath -m "$result")

mag="$repo/.work/mag"
expected=3a85bded75697e23025a9ac7875b27005d7732e2
if [[ ! -d "$mag/.git" ]]; then
    mkdir -p "$repo/.work"
    git -c advice.detachedHead=false clone --depth 1 --branch v0.3.16 \
        https://github.com/Mag1cFall/AIStudio2API.git "$mag"
fi
if [[ $(git -C "$mag" rev-parse HEAD) != "$expected" ]]; then
    echo 'Unexpected Mag source revision' >&2
    exit 1
fi
if [[ -n $(git -C "$mag" status --porcelain --untracked-files=no) ]]; then
    echo 'Dirty tracked files detected in .work/mag' >&2
    exit 1
fi

cp "$repo/native/mag/companion_offline.go.txt" "$mag/internal/aistudio/companion_offline.go"
cp "$repo/native/mag/companion_online.go.txt" "$mag/internal/aistudio/companion_online.go"

output="$repo/.work/android-service-mag"
mkdir -p "$output" "$(dirname "$result")"

PYTHONPATH="$repo/scripts" python3 - "$mag" "$output" "$go_arch" <<'PY'
import json
from pathlib import Path
import sys
from mag_overlay import build_generation_overlays, replace_once

mag, work = map(Path, sys.argv[1:3])
arch = sys.argv[3]

source = mag / 'internal/waa/mozjs/mozjs.go'
patched = work / 'mozjs-android.go'
data = source.read_text(encoding='utf-8')
data = replace_once(data, f'#cgo linux,{arch} CXXFLAGS:', f'#cgo linux,!android,{arch} CXXFLAGS:')
data = replace_once(data, f'#cgo linux,{arch} LDFLAGS:', f'#cgo linux,!android,{arch} LDFLAGS:')
data = replace_once(
    data,
    '#include <stdlib.h>',
    f'''#cgo android,{arch} CXXFLAGS: -DXP_UNIX -DXP_LINUX
#cgo android,{arch} LDFLAGS: -ljs_static -ljsrust -lc++_static -lc++abi -lm -ldl -llog -landroid
#include <stdlib.h>''',
)
patched.write_text(data, encoding='utf-8')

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
overlay.update({str(source): str(patched), str(auth_src): str(auth_patched)})
(work / 'overlay.json').write_text(json.dumps({'Replace': overlay}), encoding='utf-8')
PY

cat > "$output/companion.mod" <<MOD
module github.com/Mag1cFall/AIStudio2API/companion

go 1.27.4

require github.com/Mag1cFall/AIStudio2API v0.0.0
replace github.com/Mag1cFall/AIStudio2API => $mag
MOD
cp "$mag/go.sum" "$output/companion.sum"

llvm="$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
export GOOS=android GOARCH="$go_arch" CGO_ENABLED=1 GOTOOLCHAIN=local
export CC="$llvm/$arch-linux-android26-clang"
export CXX="$llvm/$arch-linux-android26-clang++"
export CGO_CPPFLAGS="-I$moz/dist/include -I$deps/$webp_dir/include -I$deps/webp-src/src"
export CGO_LDFLAGS="-L$moz/dist/lib -L$moz/js/src/build -L$moz/$arch-linux-android/release -L$deps/$webp_dir/lib"

cd "$repo"
"$deps/go/bin/go" build -modfile="$output/companion.mod" -mod=mod -overlay="$output/overlay.json" \
    -tags=mag -buildmode=pie -trimpath \
    -ldflags="-s -w -extldflags '-static-libstdc++ -Wl,-z,max-page-size=16384'" \
    -o "$result" ./cmd/service

chmod +x "$result"

python3 - "$expected_machine" "$llvm/llvm-readelf" "$result" <<'PY'
import re
import subprocess
import sys

expected_machine, readelf, binary = sys.argv[1:]
output = subprocess.check_output([readelf, "-hlWd", binary], text=True)
print(output, end="")

class_match = re.search(r"^\s*Class:\s*(.+?)\s*$", output, re.MULTILINE)
if not class_match or class_match.group(1) != "ELF64":
    actual = class_match.group(1) if class_match else "<missing>"
    raise SystemExit(f"ELF Class mismatch: expected ELF64, got {actual}")

type_match = re.search(r"^\s*Type:\s*(.+?)\s*$", output, re.MULTILINE)
if not type_match or not type_match.group(1).startswith("DYN"):
    actual = type_match.group(1) if type_match else "<missing>"
    raise SystemExit(f"ELF Type mismatch: expected PIE DYN, got {actual}")

if "/system/bin/linker64" not in output:
    raise SystemExit("Missing Android 64-bit dynamic linker PT_INTERP (/system/bin/linker64); binary is not a PIE executable")

if not re.search(r"\(FLAGS_1\).*\bPIE\b", output):
    raise SystemExit("Missing DF_1_PIE flag in DYNAMIC FLAGS_1; binary is not a PIE executable")

machine_match = re.search(r"^\s*Machine:\s*(.+?)\s*$", output, re.MULTILINE)
if not machine_match or expected_machine not in machine_match.group(1):
    actual = machine_match.group(1) if machine_match else "<missing>"
    raise SystemExit(f"ELF Machine mismatch: expected {expected_machine}, got {actual}")

load_aligns = []
for line in output.splitlines():
    m = re.match(r"^\s*LOAD\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+[RWE ]+\s+(0x[0-9a-fA-F]+)\s*$", line)
    if m:
        load_aligns.append(m.group(1))
if not load_aligns:
    raise SystemExit("No PT_LOAD segments found in Android PIE binary")
bad_aligns = [align for align in load_aligns if int(align, 16) != 0x4000]
if bad_aligns:
    raise SystemExit(f"PT_LOAD alignment mismatch: expected all 0x4000 (16 KiB), found {load_aligns}")

needed = re.findall(r"\(NEEDED\)\s+Shared library:\s*\[([^\]]+)\]", output)
if not needed:
    raise SystemExit("No NEEDED shared libraries found in Android PIE binary")
if "libc++_shared.so" in needed:
    raise SystemExit(f"Forbidden dynamic dependency on libc++_shared.so found: {needed}")
allowed = {"libc.so", "libm.so", "libdl.so", "liblog.so", "libandroid.so"}
unexpected = sorted(set(needed) - allowed)
if unexpected:
    raise SystemExit(f"Unexpected non-system NEEDED libraries in Android PIE binary: {unexpected} (all: {needed})")

print(f"ELF verification PASSED: Class=ELF64 Type=DYN Machine={expected_machine} PT_LOAD={load_aligns} NEEDED={needed}")
PY
