from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parents[1]
WORK = ROOT / ".work"
DIST = ROOT / "dist"
VERSION = "0.5.4"
MAG = "3a85bded75697e23025a9ac7875b27005d7732e2"
SPIDERMONKEY = "v158.0.1-aistudio2api.2"
WEBP = "v1.6.0-aistudio2api.1"
ASSETS = {
    ("firefox", SPIDERMONKEY, "spidermonkey", "windows-amd64"):
        "017bc187ca2f77bfa44783ebb8dbbfcbea5f69850198e701e47c4c418da6f50d",
    ("firefox", SPIDERMONKEY, "spidermonkey", "linux-arm64"):
        "a29715fd332d767e6b27f08efeb5a24ff261cc5e0b84927dbaef5044c97ebba2",
    ("libwebp", WEBP, "libwebp", "windows-amd64"):
        "ca38ca4cfae9bfe5808dbcfa11707d81efd534d723d2b7622cd32ef1114dea1d",
}

def run(*args, env=None, cwd=ROOT, check=True):
    return subprocess.run([str(a) for a in args], cwd=cwd, env=env, check=check)

def sha(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()

def mag_source():
    mag = WORK / "mag"
    if not mag.exists():
        run("git", "-c", "advice.detachedHead=false", "clone", "--depth", "1",
            "--branch", "v0.3.16", "https://github.com/Mag1cFall/AIStudio2API.git", mag)
    actual = subprocess.check_output(["git", "-C", str(mag), "rev-parse", "HEAD"], text=True).strip()
    if actual != MAG:
        raise SystemExit("Unexpected Mag source revision")
    return mag

def asset(repo, version, name, platform):
    basename = f"{name}-{version}-{platform}.tar.gz"
    archive = WORK / basename
    if not archive.exists():
        temporary = archive.with_suffix(".download")
        url = f"https://github.com/Mag1cFall/{repo}/releases/download/{version}/{basename}"
        urllib.request.urlretrieve(url, temporary)
        if sha(temporary) != ASSETS[repo, version, name, platform]:
            raise SystemExit(f"Bad hash for {basename}")
        temporary.replace(archive)
    if sha(archive) != ASSETS[repo, version, name, platform]:
        raise SystemExit(f"Bad hash for {basename}")
    base = WORK / f"{name}-{platform}"
    base.mkdir(exist_ok=True)
    run("tar", "-xf", archive, "-C", base)
    return base

def zip_files(dest, entries):
    with zipfile.ZipFile(dest, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as package:
        for path, name in entries:
            package.write(path, name)

def build_windows(args, *, service_only=False):
    mag = mag_source()
    moz = asset("firefox", SPIDERMONKEY, "spidermonkey", "windows-amd64")
    webp = asset("libwebp", WEBP, "libwebp", "windows-amd64")
    mingw = args.mingw / "bin"
    env = os.environ | {
        "GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "1",
        "CC": str(mingw / "x86_64-w64-mingw32-clang.exe"),
        "CXX": str(mingw / "x86_64-w64-mingw32-clang++.exe"),
        "CGO_CPPFLAGS": f"-I{moz.as_posix()}/include -I{webp.as_posix()}/include",
        "CGO_LDFLAGS": f"-L{moz.as_posix()}/lib -L{webp.as_posix()}/lib",
        "GOTOOLCHAIN": "go1.27.4",
    }
    overlay = ROOT / "native" / "mag"
    target = mag / "internal/aistudio"
    for name in ("companion_offline.go", "companion_online.go", "ais_r3_offline_lifecycle_test.go"):
        shutil.copyfile(overlay / (name + ".txt"), target / name)
    auth_src = target / "auth.go"
    auth_patched = WORK / "auth-companion.go"
    auth_text = auth_src.read_text(encoding="utf-8")
    load_sig = "func LoadStorageState(filePath string) (StorageState, error) {"
    write_sig = "func WriteStorageState(filePath string, state StorageState) error {"
    if load_sig not in auth_text or write_sig not in auth_text:
        raise SystemExit("Unexpected Mag auth.go structure")
    auth_text = auth_text.replace(
        load_sig,
        load_sig + "\n\tif state, ok := companionLoadMemoryStorage(filePath); ok {\n\t\treturn state, nil\n\t}",
        1,
    ).replace(
        write_sig,
        write_sig + "\n\tif err := state.Validate(); err != nil {\n\t\treturn err\n\t}\n\tif companionWriteMemoryStorage(filePath, state) {\n\t\treturn nil\n\t}",
        1,
    )
    auth_patched.write_text(auth_text, encoding="utf-8")
    overlay_json = WORK / "mag-windows-overlay.json"
    overlay_json.write_text(json.dumps({"Replace": {str(auth_src): str(auth_patched)}}), encoding="utf-8")
    modfile = WORK / "mag-companion.mod"
    modfile.write_text(
        (ROOT / "go.mod").read_text().replace("go 1.26.6", "go 1.27.4") +
        '\nrequire github.com/Mag1cFall/AIStudio2API v0.0.0\n'
        'replace github.com/Mag1cFall/AIStudio2API => ./.work/mag\n', encoding="utf-8")
    shutil.copyfile(mag / "go.sum", modfile.with_suffix(".sum"))
    output = args.windows_output.resolve() if args.windows_output else DIST / f"windows-{VERSION}"
    output.mkdir(parents=True, exist_ok=True)
    run(args.go, "build", f"-modfile={modfile}", "-mod=mod", f"-overlay={overlay_json}", "-tags=mag", "-trimpath",
        "-ldflags=-s -w -extldflags '-Wl,--gc-sections -Wl,--icf=safe'",
        "-o", output / "ais-service.exe", "./cmd/service", env=env)
    if service_only:
        return
    csc = Path(os.environ["WINDIR"]) / "Microsoft.NET/Framework64/v4.0.30319/csc.exe"
    run(csc, "/nologo", "/codepage:65001", "/target:winexe", "/optimize+", "/platform:x64",
        "/reference:System.Security.dll", "/reference:System.Windows.Forms.dll",
        "/reference:System.Drawing.dll", "/reference:System.Web.Extensions.dll",
        f"/out:{output / 'AIS Companion.exe'}", *sorted((ROOT / "windows").glob("*.cs")))
    for name in ("Install.ps1", "Uninstall.ps1", "Update.ps1"):
        content = (ROOT / "windows" / name).read_text(encoding="utf-8-sig")
        (output / name).write_text(content, encoding="utf-8-sig")
    shutil.copyfile(mag / "LICENSE", output / "LICENSE-upstream.txt")
    payload = ["AIS Companion.exe", "ais-service.exe", "Uninstall.ps1", "Update.ps1", "LICENSE-upstream.txt"]
    (output / "payload.json").write_text(json.dumps({name:sha(output / name) for name in payload}, indent=2))
    zip_files(DIST / f"ais-companion-windows-x64-{VERSION}.zip",
              [(output / name, name) for name in [*payload, "Install.ps1", "payload.json"]])
    run(args.go, "test", "-mod=readonly", f"-overlay={overlay_json}", "-trimpath", "./internal/aistudio",
        "-run", "^TestAISPluginOfflineLifecycle$", "-count=1", "-v", env=env, cwd=mag)
    run(args.go, "test", f"-modfile={modfile}", "-mod=mod", f"-overlay={overlay_json}", "-tags=mag", "-trimpath",
        "-count=1", "-v", "./internal/core", "./internal/localapi", env=env)

def build_android(args):
    env = os.environ | {"JAVA_HOME": str(args.java), "GOOS": "android", "CGO_ENABLED": "1",
                        "GOTOOLCHAIN": "go1.26.6"}
    sdk = args.sdk
    tools = sdk / "build-tools/36.0.0"
    llvm = sdk / "ndk/28.2.13676358/toolchains/llvm/prebuilt/windows-x86_64/bin"
    android_jar = sdk / "platforms/android-36/android.jar"
    java_bin = args.java / "bin"
    android_work = WORK / "android"
    classes = android_work / "classes"
    classes.mkdir(parents=True, exist_ok=True)
    for compiled in classes.rglob("*.class"):
        compiled.unlink()
    java_sources = list((ROOT / "android/src").rglob("*.java"))
    if (args.mag_cxx_runtime and not args.mag_library) or (args.mag_library and args.emulator):
        raise SystemExit("A Mag variant requires its matching C++ runtime and uses only one ABI")
    if args.mag_library:
        readelf = llvm / "llvm-readelf.exe"
        needed = subprocess.check_output([str(readelf), "-d", str(args.mag_library)])
        if b"libc++_shared.so" in needed and not args.mag_cxx_runtime:
            raise SystemExit("Provide the matching NDK libc++_shared.so for this Mag library")
        activity = next(path for path in java_sources if path.name == "MainActivity.java")
        branded = android_work / "MainActivity.java"
        branded.write_text(activity.read_text(encoding="utf-8").replace(
            "Mag 接收侧夹具", "Mag Client + SpiderMonkey"), encoding="utf-8")
        java_sources[java_sources.index(activity)] = branded
    run(java_bin / "javac.exe", "-encoding", "UTF-8", "--release", "8", "-classpath", android_jar,
        "-d", classes, *java_sources, env=env)
    dex = android_work / "classes.dex"
    if dex.exists():
        dex.unlink()
    run(tools / "d8.bat", "--min-api", "26", "--lib", android_jar, "--output", android_work,
        *classes.rglob("*.class"), env=env)
    stub = android_work / "base.apk"
    run(tools / "aapt2.exe", "link", "-o", stub, "--manifest", ROOT / "android/AndroidManifest.xml",
        "-I", android_jar, "--version-code", str(args.version_code), "--version-name", args.version_name, env=env)
    unsigned = android_work / "unsigned.apk"
    shutil.copyfile(stub, unsigned)
    targets = [("arm64-v8a", "arm64", "aarch64")]
    if args.emulator:
        targets.append(("x86_64", "amd64", "x86_64"))
    elif args.mag_library and args.mag_abi == "x86_64":
        targets = [("x86_64", "amd64", "x86_64")]
    with zipfile.ZipFile(unsigned, "a") as apk:
        apk.write(dex, "classes.dex", compress_type=zipfile.ZIP_DEFLATED)
        for abi, go_arch, clang_arch in targets:
            build_env = env | {"GOARCH":go_arch, "CC":str(llvm / "clang.exe") + f" --target={clang_arch}-linux-android26"}
            so = android_work / abi / "libais.so"
            so.parent.mkdir(exist_ok=True)
            if args.mag_library:
                shutil.copyfile(args.mag_library, so)
            else:
                run(args.go, "build", "-mod=readonly", "-trimpath", "-buildmode=c-shared",
                    "-ldflags=-s -w -extldflags '-Wl,-z,max-page-size=16384'",
                    "-o", so, "./cmd/android", env=build_env)
            apk.write(so, f"lib/{abi}/libais.so", compress_type=zipfile.ZIP_STORED)
        if args.mag_cxx_runtime:
            apk.write(args.mag_cxx_runtime, f"lib/{args.mag_abi}/libc++_shared.so", compress_type=zipfile.ZIP_STORED)
        apk.write(ROOT / "internal/receive/LICENSE-upstream.txt", "assets/LICENSE-upstream.txt")
    aligned = android_work / "aligned.apk"
    run(tools / "zipalign.exe", "-f", "-P", "16", "4", unsigned, aligned, env=env)
    key = android_work / "debug.jks"
    if not key.exists():
        run(java_bin / "keytool.exe", "-genkeypair", "-keystore", key, "-storepass", "android",
            "-alias", "androiddebugkey", "-keypass", "android", "-keyalg", "RSA", "-keysize", "2048",
            "-validity", "3650", "-dname", "CN=AIS Local Development", env=env)
    flavor = "arm64-emulator" if args.emulator else "arm64"
    if args.mag_library:
        flavor = ("arm64" if args.mag_abi == "arm64-v8a" else "x86_64") + "-mag"
    if args.version_code != 1:
        flavor += f"-v{args.version_code}"
    apk = DIST / f"ais-companion-android-{flavor}-debug.apk"
    run(tools / "apksigner.bat", "sign", "--v4-signing-enabled", "false", "--ks", key, "--ks-pass", "pass:android",
        "--out", apk, aligned, env=env)
    run(tools / "apksigner.bat", "verify", "--verbose", "--print-certs", apk, env=env)
    run(tools / "zipalign.exe", "-c", "-P", "16", "4", apk, env=env)
    readelf = llvm / "llvm-readelf.exe"
    for abi, _, _ in targets:
        run(readelf, "-lWd", android_work / abi / "libais.so", env=env)
    if args.mag_cxx_runtime:
        run(readelf, "-lWd", args.mag_cxx_runtime, env=env)

def build_android_test(args):
    base = WORK / "android"
    probe = ROOT / "native/android-test"
    classes = base / "test-classes"
    classes.mkdir(exist_ok=True)
    for compiled in classes.rglob("*.class"):
        compiled.unlink()
    env = os.environ | {"JAVA_HOME": str(args.java)}
    tools = args.sdk / "build-tools/36.0.0"
    android_jar = args.sdk / "platforms/android-36/android.jar"
    run(args.java / "bin/javac.exe", "-encoding", "UTF-8", "--release", "8", "-classpath",
        str(android_jar) + ";" + str(base / "classes"), "-d", classes, probe / "OfflineProbe.java", env=env)
    run(tools / "d8.bat", "--min-api", "26", "--lib", android_jar, "--output", classes,
        *classes.rglob("*.class"), env=env)
    unsigned = base / "test-unsigned.apk"
    run(tools / "aapt2.exe", "link", "-o", unsigned, "--manifest", probe / "AndroidManifest.xml",
        "-I", android_jar, env=env)
    with zipfile.ZipFile(unsigned, "a") as apk:
        apk.write(classes / "classes.dex", "classes.dex", compress_type=zipfile.ZIP_DEFLATED)
    aligned = base / "test-aligned.apk"
    run(tools / "zipalign.exe", "-f", "4", unsigned, aligned, env=env)
    run(tools / "apksigner.bat", "sign", "--v4-signing-enabled", "false",
        "--ks", base / "debug.jks", "--ks-pass", "pass:android",
        "--out", base / "test.apk", aligned, env=env)

def probe_android_runtime(args):
    mag = mag_source()
    moz = asset("firefox", SPIDERMONKEY, "spidermonkey", "linux-arm64")
    llvm = args.sdk / "ndk/28.2.13676358/toolchains/llvm/prebuilt/windows-x86_64/bin"
    src = mag / "internal/waa/mozjs"
    result = run(llvm / "clang++.exe", "--target=aarch64-linux-android26",
        "-fPIC", "-shared", "-Wl,--no-undefined", "-std=c++20", "-fno-rtti", "-fno-exceptions",
        "-DSTATIC_JS_API", "-DJS_STANDALONE", "-DXP_UNIX", "-DXP_LINUX",
        f"-I{moz / 'include'}", src / "mozjs.cpp", src / "clock.cpp", f"-L{moz / 'lib'}",
        "-ljs_static", "-ljsrust", "-o", WORK / "libais_musl_bionic_probe.so", check=False)
    return result.returncode

def audit_release():
    import re
    issues = []
    # 1. Verify upstream license files exist.
    for rel in ("internal/receive/LICENSE-upstream.txt",):
        if not (ROOT / rel).is_file():
            issues.append(f"Missing required license file: {rel}")
    # 2. Scan source and docs/evidence for accidental Google cookie or private key leaks.
    secret_patterns = [
        ("google_sid_value", re.compile(r"__Secure-1PSID[\"']?\s*[:=]\s*[\"']?[A-Za-z0-9._-]{25,}")),
        ("google_sapisid_value", re.compile(r"SAPISID[\"']?\s*[:=]\s*[\"']?[A-Za-z0-9/_-]{20,}")),
        ("private_key_block", re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----")),
        ("github_pat", re.compile(r"gh[pousr]_[A-Za-z0-9]{30,}")),
    ]
    scan_roots = ("android", "cmd", "docs", "evidence", "extension", "internal", "native", "scripts", "windows")
    scanned = 0
    for d in scan_roots:
        for p in (ROOT / d).rglob("*"):
            if not p.is_file() or "__pycache__" in p.parts or p.suffix.lower() in (".png", ".jpg", ".zip", ".apk", ".exe", ".so", ".pyc"):
                continue
            scanned += 1
            try:
                text = p.read_text(encoding="utf-8", errors="ignore")
            except Exception:
                continue
            for label, pat in secret_patterns:
                if pat.search(text):
                    issues.append(f"Potential secret ({label}) in {p.relative_to(ROOT).as_posix()}")
    # 3. Verify version consistency across core, Windows, extension, and build script.
    core_text = (ROOT / "internal/core/core.go").read_text(encoding="utf-8")
    win_text = (ROOT / "windows/Companion.cs").read_text(encoding="utf-8")
    ext_manifest = json.loads((ROOT / "extension/manifest.json").read_text(encoding="utf-8"))
    if f'const Version = "{VERSION}"' not in core_text:
        issues.append("internal/core/core.go version mismatch")
    if f'private const string Version = "{VERSION}";' not in win_text:
        issues.append("windows/Companion.cs version mismatch")
    if ext_manifest.get("version") != VERSION:
        issues.append("extension/manifest.json version mismatch")
    report = {
        "version": VERSION,
        "scanned_files": scanned,
        "issues": issues,
        "passed": len(issues) == 0,
    }
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 0 if not issues else 1

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("target", choices=("windows", "windows-service", "android", "android-test", "extension", "source", "probe-android-runtime", "checksums", "audit-release"))
    parser.add_argument("--go", type=Path, default=Path.home() / "go-sdk/go/bin/go.exe")
    parser.add_argument("--sdk", type=Path, default=Path("D:/android-sdk"))
    parser.add_argument("--java", type=Path, default=Path("D:/airi-toolchain/jdk21/jdk-21.0.12.1+1"))
    parser.add_argument("--mingw", type=Path, default=WORK / "llvm-mingw-20261020-ucrt-x86_64")
    parser.add_argument("--windows-output", type=Path, help="Optional Windows build output directory")
    parser.add_argument("--emulator", action="store_true", help="Include x86_64 JNI for an emulator")
    parser.add_argument("--mag-library", type=Path, help="Shared library output from build-android-mag.sh")
    parser.add_argument("--mag-abi", choices=("arm64-v8a","x86_64"), default="arm64-v8a")
    parser.add_argument("--mag-cxx-runtime", type=Path, help="Matching r30 NDK libc++_shared.so")
    parser.add_argument("--version-code", type=int, default=10)
    parser.add_argument("--version-name", default=VERSION)
    args = parser.parse_args()
    WORK.mkdir(exist_ok=True)
    DIST.mkdir(exist_ok=True)
    if args.target in ("windows", "windows-service"):
        build_windows(args, service_only=args.target == "windows-service")
    elif args.target == "android":
        build_android(args)
    elif args.target == "android-test":
        build_android_test(args)
    elif args.target == "extension":
        zip_files(DIST / f"ais-companion-st-extension-{VERSION}.zip",
            [(path,f"ais-companion/{path.name}") for path in sorted((ROOT / "extension").iterdir())])
    elif args.target == "source":
        files = []
        for name in ("android", "cmd", "docs", "evidence", "extension", "internal", "native", "scripts", "windows"):
            files.extend(p for p in (ROOT / name).rglob("*") if p.is_file() and "__pycache__" not in p.parts)
        files.extend(ROOT / name for name in ("README.md", "go.mod", ".gitignore"))
        zip_files(DIST / f"ais-companion-source-{VERSION}.zip",
            [(path, "ais-companion/" + path.relative_to(ROOT).as_posix()) for path in sorted(files)])
    elif args.target == "checksums":
        files = [p for p in sorted(DIST.iterdir()) if p.suffix in (".apk", ".zip")]
        (DIST / "SHA256SUMS").write_text("".join(f"{sha(path)}  {path.name}\n" for path in files), encoding="ascii")
    elif args.target == "audit-release":
        return audit_release()
    else:
        return probe_android_runtime(args)
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
