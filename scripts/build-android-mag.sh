#!/usr/bin/env bash
set -euo pipefail
repo=$(realpath "$(dirname "$0")/..")
ndk=${1:?Linux Android NDK r30 directory}
deps=${2:?Go/libwebp output from prepare-android-mag-deps.sh}
moz=${3:?Configured and built SpiderMonkey object directory}
result=${4:?Output path for libais.so}
arch=${5:-aarch64}
case "$arch" in
    aarch64) go_arch=arm64; webp_dir=webp-android; expected_machine=AArch64 ;;
    x86_64) go_arch=amd64; webp_dir=webp-android-x86_64; expected_machine=X86-64 ;;
    *) exit 2 ;;
esac
ndk=$(realpath "$ndk")
deps=$(realpath "$deps")
moz=$(realpath "$moz")
result=$(realpath -m "$result")
mag="$repo/.work/mag"
expected=3a85bded75697e23025a9ac7875b27005d7732e2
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
output="$repo/.work/android-mag"
mkdir -p "$output" "$(dirname "$result")"
PYTHONPATH="$repo/scripts" python3 - "$mag" "$output" "$go_arch" <<'PY'
import json
import os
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
if os.environ.get('AIS_ANDROID_VM_PROBE') == 'trace':
    original = source.with_name('mozjs.cpp')
    traced = work / 'mozjs-android-probe.cpp'
    data = original.read_text(encoding='utf-8')
    def log(label):
        return f'  __android_log_write(ANDROID_LOG_INFO, "AISNativeProbe", "{label}");\n'
    init = '  return JS_InitWithFailureDiagnostic();'
    data = '#include <android/log.h>\n' + replace_once(
        data,
        init,
        log('before JS_Init') + '  const char* failure = JS_InitWithFailureDiagnostic();\n' +
        log('after JS_Init') + '  return failure;',
    )
    for target, label in [('  JSContext* cx = JS_NewContext', 'before JS_NewContext'),
                          ('  if (!JS::InitSelfHostedCode(cx))', 'before self-hosted code'),
                          ('  mz->jobQueue = new HostJobQueue(mz);', 'after self-hosted code'),
                          ('  JS::RealmOptions options;', 'creating realm')]:
        data = replace_once(data, target, log(label) + target)
    traced.write_text(data, encoding='utf-8')
    overlay[str(original)] = str(traced)
(work / 'overlay.json').write_text(json.dumps({'Replace': overlay}), encoding='utf-8')
PY
cat > "$output/companion.mod" <<'MOD'
module github.com/Mag1cFall/AIStudio2API/companion

go 1.27.4

require github.com/Mag1cFall/AIStudio2API v0.0.0
replace github.com/Mag1cFall/AIStudio2API => ./.work/mag
MOD
cp "$mag/go.sum" "$output/companion.sum"
llvm="$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
export GOOS=android GOARCH="$go_arch" CGO_ENABLED=1 GOTOOLCHAIN=local
export CC="$llvm/$arch-linux-android26-clang" CXX="$llvm/$arch-linux-android26-clang++"
export CGO_CPPFLAGS="-I$moz/dist/include -I$deps/$webp_dir/include -I$deps/webp-src/src"
if [[ -n "${AIS_ANDROID_VM_PROBE:-}" ]]; then
    export CGO_CPPFLAGS="$CGO_CPPFLAGS -DAIS_ANDROID_TRACE"
fi
export CGO_LDFLAGS="-L$moz/dist/lib -L$moz/js/src/build -L$moz/$arch-linux-android/release -L$deps/$webp_dir/lib"
cd "$repo"
"$deps/go/bin/go" build -modfile="$output/companion.mod" -mod=mod -overlay="$output/overlay.json" \
    -tags=mag -buildmode=c-shared -trimpath -ldflags="-s -w -extldflags '-static-libstdc++ -Wl,-z,max-page-size=16384'" \
    -o "$result" ./cmd/android
python3 - "$expected_machine" "$llvm/llvm-readelf" "$result" <<'PY'
import re
import subprocess
import sys

expected_machine, readelf, library = sys.argv[1:]
output = subprocess.check_output([readelf, "-hlWd", library], text=True)
print(output, end="")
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
    raise SystemExit("No PT_LOAD segments found in libais.so")
bad = [align for align in load_aligns if int(align, 16) != 0x4000]
if bad:
    raise SystemExit(f"PT_LOAD alignment mismatch: expected all 0x4000, found {load_aligns}")
if re.search(r"\(NEEDED\).*libc\+\+_shared\.so", output):
    raise SystemExit("Forbidden dynamic dependency on libc++_shared.so found in libais.so")
PY
