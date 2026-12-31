from __future__ import annotations

import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import urllib.request
import zipfile

from mag_overlay import build_generation_overlays, replace_once

ROOT = Path(__file__).resolve().parents[1]
WORK = ROOT / ".work"
DIST = ROOT / "dist"
VERSION = "1.3.0"
ALLOWED_SUBCOMPONENT_VERSIONS = (VERSION,)
ANDROID_VERSION_CODE = 15
MAG = "3a85bded75697e23025a9ac7875b27005d7732e2"
SPIDERMONKEY = "v158.0.1-aistudio2api.2"
WEBP = "v1.6.0-aistudio2api.1"
WINDOWS_PAYLOAD = (
    "AIS Companion.exe",
    "ais-service.exe",
    "Uninstall.ps1",
    "Update.ps1",
    "LICENSE-upstream.txt",
)
EXTENSION_FILES = ("manifest.json", "index.js", "style.css")
SERVER_PLUGIN_FIXED_FILES = ("package.json", "index.mjs", "engine-manifest.json", "ui/index.html")
FORBIDDEN_KEY_SUFFIXES = (".jks", ".keystore", ".p12", ".pfx", ".dpapi")
FORBIDDEN_SECRET_FILENAMES = ("master.key", "vault.enc.json")
SOURCE_EXCLUDED_SUFFIXES = FORBIDDEN_KEY_SUFFIXES + (".tmp", ".log", ".pyc", ".pyo", ".bak", ".swp")
SOURCE_EXCLUDED_DIRS = {
    "__pycache__", ".git", ".pytest_cache", "node_modules", "dist",
    "bin", "obj", "build", ".gradle", ".kotlin", ".playwright-cli", ".data",
}
EXPECTED_ELF_MACHINE = {
    "arm64-v8a": "AArch64",
    "x86_64": "X86-64",
}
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


def sha(path: Path) -> str:
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def sha_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def mag_source():
    mag = WORK / "mag"
    if not mag.exists():
        run("git", "-c", "advice.detachedHead=false", "clone", "--depth", "1",
            "--branch", "v0.3.16", "https://github.com/Mag1cFall/AIStudio2API.git", mag)
    actual = subprocess.check_output(["git", "-C", str(mag), "rev-parse", "HEAD"], text=True).strip()
    if actual != MAG:
        raise SystemExit("Unexpected Mag source revision")
    dirty = subprocess.check_output(["git", "-C", str(mag), "status", "--porcelain", "--untracked-files=no"], text=True).strip()
    if dirty:
        raise SystemExit("Dirty tracked files detected in .work/mag:\n" + dirty)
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
    base = WORK / f"{name}-{version}-{platform}"
    base.mkdir(exist_ok=True)
    run("tar", "-xf", archive, "-C", base)
    return base


def zip_files(dest, entries, *, executable_arcnames: set[str] | None = None):
    exec_names = executable_arcnames or set()
    with zipfile.ZipFile(dest, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as package:
        for path, name in entries:
            if name in exec_names:
                info = zipfile.ZipInfo(name)
                info.create_system = 3
                info.external_attr = 0o100755 << 16
                package.writestr(info, Path(path).read_bytes(), compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
            else:
                package.write(path, name)


def find_llvm_readelf(sdk: Path | None) -> Path | None:
    if sdk is not None:
        ndk_root = sdk / "ndk"
        if ndk_root.is_dir():
            candidates = sorted(
                (p for p in ndk_root.glob("*/toolchains/llvm/prebuilt/*/bin/llvm-readelf*")
                 if p.is_file() and p.suffix.lower() in ("", ".exe")),
                reverse=True,
            )
            if candidates:
                return candidates[0]
    found = shutil.which("llvm-readelf")
    return Path(found) if found else None


def verify_elf_so(readelf: Path, so_path: Path, expected_abi: str, *, forbid_libcpp_shared: bool = False) -> list[str]:
    problems: list[str] = []
    output = subprocess.check_output(
        [str(readelf), "-hlWd", str(so_path)],
        encoding="utf-8",
        errors="replace",
    )
    machine_match = re.search(r"^\s*Machine:\s*(.+?)\s*$", output, re.MULTILINE)
    expected_machine = EXPECTED_ELF_MACHINE[expected_abi]
    if not machine_match or expected_machine not in machine_match.group(1):
        actual = machine_match.group(1) if machine_match else "<missing>"
        problems.append(
            f"ELF Machine mismatch for {so_path.name} ({expected_abi}): expected {expected_machine}, got {actual}"
        )
    load_aligns: list[str] = []
    for line in output.splitlines():
        m = re.match(r"^\s*LOAD\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+[RWE ]+\s+(0x[0-9a-fA-F]+)\s*$", line)
        if m:
            load_aligns.append(m.group(1))
    if not load_aligns:
        problems.append(f"No PT_LOAD segments found in {so_path.name}")
    else:
        bad = [align for align in load_aligns if int(align, 16) != 0x4000]
        if bad:
            problems.append(
                f"PT_LOAD alignment mismatch in {so_path.name}: expected all 0x4000, found {load_aligns}"
            )
    if forbid_libcpp_shared and re.search(r"\(NEEDED\).*libc\+\+_shared\.so", output):
        problems.append(f"Unexpected dynamic dependency on libc++_shared.so in {so_path.name}")
    return problems


def build_windows(args, *, service_only=False):
    mag = mag_source()
    moz = asset("firefox", SPIDERMONKEY, "spidermonkey", "windows-amd64")
    webp = asset("libwebp", WEBP, "libwebp", "windows-amd64")
    mingw = args.mingw.resolve() / "bin"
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
    auth_text = replace_once(
        auth_text,
        load_sig,
        load_sig + "\n\tif state, ok := companionLoadMemoryStorage(filePath); ok {\n\t\treturn state, nil\n\t}",
    )
    auth_text = replace_once(
        auth_text,
        write_sig,
        write_sig + "\n\tif err := state.Validate(); err != nil {\n\t\treturn err\n\t}\n\tif companionWriteMemoryStorage(filePath, state) {\n\t\treturn nil\n\t}",
    )
    auth_patched.write_text(auth_text, encoding="utf-8")
    overlay_json = WORK / "mag-windows-overlay.json"
    replacements = build_generation_overlays(mag, WORK)
    replacements[str(auth_src)] = str(auth_patched)
    overlay_json.write_text(json.dumps({"Replace": replacements}), encoding="utf-8")
    modfile = WORK / "mag-companion.mod"
    modfile.write_text(
        (ROOT / "go.mod").read_text(encoding="utf-8").replace("go 1.26.6", "go 1.27.4") +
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
    # Gate packaging on Go tests (with -race when CGO is active on host Windows amd64)
    # and the upstream SpiderMonkey lifecycle test BEFORE emitting the release ZIP.
    race_flags = ["-race"] if env.get("CGO_ENABLED") == "1" and os.name == "nt" else []
    run(args.go, "test", "-mod=readonly", f"-overlay={overlay_json}", "-trimpath", "./internal/aistudio",
        "-run", "^TestAISPluginOfflineLifecycle$", "-count=1", "-v", env=env, cwd=mag)
    run(args.go, "test", *race_flags, f"-modfile={modfile}", "-mod=mod", f"-overlay={overlay_json}",
        "-tags=mag", "-trimpath", "-count=1", "-v", "./internal/...", "./cmd/service", env=env)
    if getattr(args, "legacy_ui", False):
        csc = Path(os.environ["WINDIR"]) / "Microsoft.NET/Framework64/v4.0.30319/csc.exe"
        manifest = ROOT / "windows" / "AISCompanion.manifest"
        run(csc, "/nologo", "/codepage:65001", "/target:winexe", "/optimize+", "/platform:x64",
            f"/win32manifest:{manifest}",
            "/reference:System.Security.dll", "/reference:System.Windows.Forms.dll",
            "/reference:System.Drawing.dll", "/reference:System.Web.Extensions.dll",
            f"/out:{output / 'AIS Companion.exe'}", *sorted((ROOT / "windows").glob("*.cs")))
    else:
        run("python", "-X", "utf8", ROOT / "design-system/generate_tokens.py")
        pnpm = shutil.which("pnpm") or "pnpm.cmd"
        run(pnpm, "build", cwd=ROOT / "desktop-ui")
        shutil.copyfile(ROOT / "desktop-ui/dist/index.html", ROOT / "server-plugin/ui/index.html")
        pub_dir = WORK / "desktop-publish"
        run("dotnet", "publish", ROOT / "windows/desktop/AisCompanionDesktop.csproj",
            "-c", "Release", "-r", "win-x64", "-o", pub_dir)
        shutil.copyfile(pub_dir / "AIS Companion.exe", output / "AIS Companion.exe")
    for name in ("Install.ps1", "Uninstall.ps1", "Update.ps1"):
        content = (ROOT / "windows" / name).read_text(encoding="utf-8-sig")
        (output / name).write_text(content, encoding="utf-8-sig")
    shutil.copyfile(mag / "LICENSE", output / "LICENSE-upstream.txt")
    from pack_keepalive_extensions import pack_all as pack_keepalive_extensions
    pack_keepalive_extensions(output / "extensions")
    ext_entries = sorted(
        (p, p.relative_to(output).as_posix())
        for p in (output / "extensions").rglob("*")
        if p.is_file()
    )
    if sorted(name for _, name in ext_entries) != sorted(extension_payload_names()):
        raise SystemExit("Unexpected extension payload")
    (output / "payload.json").write_text(
        json.dumps({name: sha(output / name) for name in WINDOWS_PAYLOAD} |
                   {name: sha(path) for path, name in ext_entries}, indent=2),
        encoding="utf-8",
    )
    zip_files(DIST / f"ais-companion-windows-x64-{VERSION}.zip",
              [*((output / name, name) for name in (*WINDOWS_PAYLOAD, "Install.ps1", "payload.json")), *ext_entries])


def find_gradle() -> Path | None:
    found = shutil.which("gradle") or shutil.which("gradle.bat")
    if found:
        return Path(found)
    dists = Path.home() / ".gradle" / "wrapper" / "dists"
    if dists.is_dir():
        exe_name = "gradle.bat" if os.name == "nt" else "gradle"
        candidates = sorted(dists.glob(f"gradle-8.*/**/bin/{exe_name}"), reverse=True)
        if candidates:
            return candidates[0]
    return None


def build_android(args):
    env = os.environ | {"JAVA_HOME": str(args.java), "ANDROID_HOME": str(args.sdk), "GOOS": "android", "CGO_ENABLED": "1",
                        "GOTOOLCHAIN": "go1.26.6"}
    sdk = args.sdk
    tools = sdk / "build-tools/36.0.0"
    llvm = sdk / "ndk/28.2.13676358/toolchains/llvm/prebuilt/windows-x86_64/bin"
    readelf = find_llvm_readelf(sdk) or (llvm / "llvm-readelf.exe")
    android_jar = sdk / "platforms/android-36/android.jar"
    java_bin = args.java / "bin"
    android_work = WORK / "android"
    android_work.mkdir(parents=True, exist_ok=True)
    if (args.mag_cxx_runtime and not args.mag_library) or (args.mag_library and args.emulator):
        raise SystemExit("A Mag variant requires its matching C++ runtime and uses only one ABI")

    targets = [("arm64-v8a", "arm64", "aarch64")]
    if args.emulator:
        targets.append(("x86_64", "amd64", "x86_64"))
    elif args.mag_library and args.mag_abi == "x86_64":
        targets = [("x86_64", "amd64", "x86_64")]

    key = android_work / "debug.jks"
    if not key.exists():
        run(java_bin / "keytool.exe", "-genkeypair", "-keystore", key, "-storepass", "android",
            "-alias", "androiddebugkey", "-keypass", "android", "-keyalg", "RSA", "-keysize", "2048",
            "-validity", "3650", "-dname", "CN=AIS Local Development", env=env)

    gradle_bin = None if getattr(args, "legacy_ui", False) else find_gradle()
    if gradle_bin is not None and not args.emulator and not args.mag_cxx_runtime:
        run("python", "-X", "utf8", ROOT / "design-system/generate_tokens.py")
        abi, go_arch, clang_arch = targets[0]
        so = android_work / abi / "libais.so"
        so.parent.mkdir(exist_ok=True)
        if args.mag_library:
            needed = subprocess.check_output([str(readelf), "-d", str(args.mag_library)])
            if b"libc++_shared.so" in needed:
                raise SystemExit("Unexpected libc++_shared.so dependency in Mag library")
            shutil.copyfile(args.mag_library, so)
        else:
            build_env = env | {"GOARCH": go_arch, "CC": str(llvm / "clang.exe") + f" --target={clang_arch}-linux-android26"}
            run(args.go, "build", "-mod=readonly", "-trimpath", "-buildmode=c-shared",
                "-ldflags=-s -w -extldflags '-Wl,-z,max-page-size=16384'",
                "-o", so, "./cmd/android", env=build_env)
        elf_problems = verify_elf_so(readelf, so, abi)
        if elf_problems:
            raise SystemExit("; ".join(elf_problems))
        run(
            gradle_bin, "-p", ROOT / "android", "assembleDebug", "--no-daemon",
            f"-PaisMagLibrary={so.resolve()}",
            f"-PaisMagAbi={abi}",
            f"-PaisVersionCode={args.version_code}",
            f"-PaisVersionName={args.version_name}",
            env=env,
        )
        gradle_apk = ROOT / "android/app/build/outputs/apk/debug/app-debug.apk"
        aligned = android_work / "aligned.apk"
        run(tools / "zipalign.exe", "-f", "-P", "16", "4", gradle_apk, aligned, env=env)
        flavor = ("arm64" if abi == "arm64-v8a" else "x86_64") + ("-mag" if args.mag_library else "")
        if args.version_code != 1:
            flavor += f"-v{args.version_code}"
        apk = DIST / f"ais-companion-android-{flavor}-debug.apk"
        run(tools / "apksigner.bat", "sign", "--v4-signing-enabled", "false", "--ks", key, "--ks-pass", "pass:android",
            "--out", apk, aligned, env=env)
        run(tools / "apksigner.bat", "verify", "--verbose", "--print-certs", apk, env=env)
        run(tools / "zipalign.exe", "-c", "-P", "16", "4", apk, env=env)
        run(readelf, "-hlWd", so, env=env)
        return

    classes = android_work / "classes"
    classes.mkdir(parents=True, exist_ok=True)
    for compiled in classes.rglob("*.class"):
        compiled.unlink()
    java_sources = list((ROOT / "android/src").rglob("*.java"))
    if args.mag_library:
        needed = subprocess.check_output([str(readelf), "-d", str(args.mag_library)])
        if b"libc++_shared.so" in needed and not args.mag_cxx_runtime:
            raise SystemExit("Provide the matching NDK libc++_shared.so for this Mag library")
        elf_problems = verify_elf_so(readelf, args.mag_library, args.mag_abi)
        if elf_problems:
            raise SystemExit("; ".join(elf_problems))
        activity = next(path for path in java_sources if path.name == "MainActivity.java")
        branded = android_work / "MainActivity.java"
        activity_text = activity.read_text(encoding="utf-8")
        probe_label = "Mag 接收侧夹具"
        if activity_text.count(probe_label) != 1:
            raise SystemExit(
                f"Expected exactly 1 occurrence of {probe_label!r} in MainActivity.java, "
                f"found {activity_text.count(probe_label)}"
            )
        branded.write_text(
            activity_text.replace(probe_label, "Mag Client + SpiderMonkey", 1),
            encoding="utf-8",
        )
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
    with zipfile.ZipFile(unsigned, "a") as apk:
        apk.write(dex, "classes.dex", compress_type=zipfile.ZIP_DEFLATED)
        for abi, go_arch, clang_arch in targets:
            build_env = env | {"GOARCH": go_arch, "CC": str(llvm / "clang.exe") + f" --target={clang_arch}-linux-android26"}
            so = android_work / abi / "libais.so"
            so.parent.mkdir(exist_ok=True)
            if args.mag_library:
                shutil.copyfile(args.mag_library, so)
            else:
                run(args.go, "build", "-mod=readonly", "-trimpath", "-buildmode=c-shared",
                    "-ldflags=-s -w -extldflags '-Wl,-z,max-page-size=16384'",
                    "-o", so, "./cmd/android", env=build_env)
            elf_problems = verify_elf_so(readelf, so, abi)
            if elf_problems:
                raise SystemExit("; ".join(elf_problems))
            apk.write(so, f"lib/{abi}/libais.so", compress_type=zipfile.ZIP_STORED)
        if args.mag_cxx_runtime:
            elf_problems = verify_elf_so(readelf, args.mag_cxx_runtime, args.mag_abi)
            if elf_problems:
                raise SystemExit("; ".join(elf_problems))
            apk.write(args.mag_cxx_runtime, f"lib/{args.mag_abi}/libc++_shared.so", compress_type=zipfile.ZIP_STORED)
        apk.write(ROOT / "internal/receive/LICENSE-upstream.txt", "assets/LICENSE-upstream.txt")
    aligned = android_work / "aligned.apk"
    run(tools / "zipalign.exe", "-f", "-P", "16", "4", unsigned, aligned, env=env)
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
    for abi, _, _ in targets:
        run(readelf, "-hlWd", android_work / abi / "libais.so", env=env)
    if args.mag_cxx_runtime:
        run(readelf, "-hlWd", args.mag_cxx_runtime, env=env)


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


def server_plugin_archive_entries() -> list[tuple[Path, str]]:
    plugin_dir = ROOT / "server-plugin"
    entries: list[tuple[Path, str]] = []
    for rel in SERVER_PLUGIN_FIXED_FILES:
        src = plugin_dir / rel
        if not src.is_file():
            raise SystemExit(f"Missing required server-plugin file: {src}")
        entries.append((src, f"ais-companion/{rel}"))
    src_dir = plugin_dir / "src"
    if not src_dir.is_dir():
        raise SystemExit(f"Missing required server-plugin directory: {src_dir}")
    for path in sorted(src_dir.rglob("*.mjs")):
        if not path.is_file():
            continue
        rel_parts = path.relative_to(plugin_dir).parts
        if {".data", "bin", "test", "node_modules"}.intersection(rel_parts):
            continue
        entries.append((path, f"ais-companion/{path.relative_to(plugin_dir).as_posix()}"))
    entries.sort(key=lambda item: item[1])
    return entries


def build_server_plugin(args):
    desktop_ui_html = ROOT / "desktop-ui" / "dist" / "index.html"
    plugin_ui_html = ROOT / "server-plugin" / "ui" / "index.html"
    if not args.skip_ui_build:
        pnpm = shutil.which("pnpm") or "pnpm.cmd"
        run(pnpm, "build", cwd=ROOT / "desktop-ui")
        if not desktop_ui_html.is_file():
            raise SystemExit(f"Expected built UI bundle not found: {desktop_ui_html}")
    if desktop_ui_html.is_file():
        plugin_ui_html.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(desktop_ui_html, plugin_ui_html)
    elif not plugin_ui_html.is_file():
        raise SystemExit(f"Missing server-plugin UI bundle: {plugin_ui_html} (run without --skip-ui-build)")

    entries = server_plugin_archive_entries()
    lightweight_zip = DIST / f"ais-companion-st-server-plugin-{VERSION}.zip"
    zip_files(lightweight_zip, entries)

    result = {
        "zip": lightweight_zip.relative_to(ROOT).as_posix(),
        "size_bytes": lightweight_zip.stat().st_size,
        "sha256": sha(lightweight_zip),
        "entries": [arcname for _, arcname in entries],
    }

    if bool(args.bundle_platform) != bool(args.bundle_binary):
        raise SystemExit("--bundle-platform and --bundle-binary must be provided together")
    if args.bundle_platform and args.bundle_binary:
        manifest_path = ROOT / "server-plugin" / "engine-manifest.json"
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        platforms = manifest.get("platforms", {})
        if args.bundle_platform not in platforms:
            raise SystemExit(
                f"Unknown platform {args.bundle_platform!r}; expected one of: {', '.join(sorted(platforms))}"
            )
        binary_path = args.bundle_binary.resolve()
        if not binary_path.is_file():
            raise SystemExit(f"Bundled engine binary not found: {binary_path}")
        binary_name = str(platforms[args.bundle_platform]["binaryName"])
        arcname = f"ais-companion/bin/{binary_name}"
        bundled_entries = list(entries) + [(binary_path, arcname)]
        exec_names = set() if binary_name.lower().endswith(".exe") else {arcname}
        bundled_zip = DIST / f"ais-companion-st-server-plugin-{args.bundle_platform}-{VERSION}.zip"
        zip_files(bundled_zip, bundled_entries, executable_arcnames=exec_names)
        result["bundled_zip"] = bundled_zip.relative_to(ROOT).as_posix()
        result["bundled_size_bytes"] = bundled_zip.stat().st_size
        result["bundled_sha256"] = sha(bundled_zip)
        result["bundled_binary"] = arcname

    print(json.dumps(result, ensure_ascii=False, indent=2))


def build_engine_gz(args):
    if not args.platform or not args.binary:
        raise SystemExit("engine-gz requires --platform <platformId> and --binary <path>")
    manifest_path = ROOT / "server-plugin" / "engine-manifest.json"
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    platforms = manifest.get("platforms", {})
    if args.platform not in platforms:
        raise SystemExit(
            f"Unknown platform {args.platform!r}; expected one of: {', '.join(sorted(platforms))}"
        )
    binary_path = args.binary.resolve()
    if not binary_path.is_file():
        raise SystemExit(f"Engine binary not found: {binary_path}")

    asset_name = f"ais-service-{args.platform}-{VERSION}.gz"
    dst = DIST / asset_name
    tmp = DIST / f".{asset_name}.tmp"
    try:
        with binary_path.open("rb") as fin, tmp.open("wb") as raw:
            with gzip.GzipFile(filename="", mode="wb", fileobj=raw, compresslevel=9, mtime=0) as gz:
                shutil.copyfileobj(fin, gz)
        tmp.replace(dst)
    finally:
        if tmp.exists():
            tmp.unlink()

    digest = sha(dst)
    size_bytes = dst.stat().st_size
    if args.update_manifest:
        platforms[args.platform]["assetName"] = asset_name
        platforms[args.platform]["sha256"] = digest
        manifest_tmp = manifest_path.with_suffix(".json.tmp")
        try:
            with manifest_tmp.open("w", encoding="utf-8", newline="\n") as fh:
                fh.write(json.dumps(manifest, indent=2) + "\n")
            manifest_tmp.replace(manifest_path)
        finally:
            if manifest_tmp.exists():
                manifest_tmp.unlink()

    print(json.dumps({
        "platform": args.platform,
        "asset": asset_name,
        "size_bytes": size_bytes,
        "sha256": digest,
    }, ensure_ascii=False, indent=2))


def release_artifact_names():
    return (
        f"ais-companion-windows-x64-{VERSION}.zip",
        f"ais-companion-android-arm64-mag-v{ANDROID_VERSION_CODE}-debug.apk",
        f"ais-companion-st-extension-{VERSION}.zip",
        f"ais-companion-st-server-plugin-{VERSION}.zip",
        f"ais-companion-source-{VERSION}.zip",
    )


def versioned_engine_gz_names() -> list[str]:
    if not DIST.is_dir():
        return []
    suffix = f"-{VERSION}.gz"
    return sorted(
        p.name
        for p in DIST.iterdir()
        if p.is_file() and p.name.startswith("ais-service-") and p.name.endswith(suffix)
    )


def versioned_bundled_plugin_names() -> list[str]:
    if not DIST.is_dir():
        return []
    prefix = "ais-companion-st-server-plugin-"
    suffix = f"-{VERSION}.zip"
    canonical = f"{prefix}{VERSION}.zip"
    return sorted(
        p.name
        for p in DIST.iterdir()
        if p.is_file() and p.name.startswith(prefix) and p.name.endswith(suffix) and p.name != canonical
    )


def versioned_checksum_artifact_names() -> list[str]:
    return [*release_artifact_names(), *versioned_engine_gz_names(), *versioned_bundled_plugin_names()]


def write_checksums():
    artifacts = {
        p.name: sha(p)
        for p in sorted(DIST.iterdir())
        if p.is_file() and p.suffix in (".apk", ".zip", ".gz")
    }
    (DIST / "SHA256SUMS").write_text(
        "".join(f"{digest}  {name}\n" for name, digest in artifacts.items()),
        encoding="ascii",
    )
    missing = [name for name in release_artifact_names() if name not in artifacts]
    if missing:
        print("Versioned checksums require these release artifacts: " + ", ".join(missing))
        return
    version_names = versioned_checksum_artifact_names()
    version_sums = "".join(f"{artifacts[name]}  {name}\n" for name in version_names)
    (DIST / f"SHA256SUMS-{VERSION}").write_text(version_sums, encoding="ascii")
    (ROOT / "evidence" / f"SHA256SUMS-{VERSION}.txt").write_text(version_sums, encoding="ascii")


def audit_checksums():
    required_names = release_artifact_names()
    version_names = versioned_checksum_artifact_names()
    expected = {name: sha(DIST / name) for name in version_names if (DIST / name).is_file()}
    issues = [f"Missing release artifact: {name}" for name in required_names if name not in expected]
    versioned_manifests = {
        DIST / f"SHA256SUMS-{VERSION}",
        ROOT / "evidence" / f"SHA256SUMS-{VERSION}.txt",
    }
    manifests = (DIST / "SHA256SUMS", DIST / f"SHA256SUMS-{VERSION}", ROOT / "evidence" / f"SHA256SUMS-{VERSION}.txt")
    for manifest in manifests:
        label = manifest.relative_to(ROOT).as_posix()
        try:
            lines = manifest.read_text(encoding="utf-8-sig").splitlines()
        except (OSError, UnicodeError):
            issues.append(f"Could not read {label}")
            continue
        recorded = {}
        for line in lines:
            fields = line.split(maxsplit=1)
            if len(fields) != 2:
                continue
            digest, filename = fields
            filename = filename.lstrip("*")
            if filename in recorded:
                issues.append(f"Duplicate checksum in {label}: {filename}")
            recorded[filename] = digest.lower()
        for name, digest in expected.items():
            if recorded.get(name) != digest:
                issues.append(f"Missing or mismatched checksum in {label}: {name}")
        if manifest in versioned_manifests:
            for extra in sorted(set(recorded.keys()) - set(expected.keys())):
                issues.append(f"Unexpected entry in {label}: {extra}")
    return issues


def audit_doc_references() -> list[str]:
    issues: list[str] = []
    stale_literals = (
        "0.2.0.zip",
        "0.5.3.zip",
        "0.5.4.zip",
        "0.5.5.zip",
        "1.0.0.zip",
        "1.1.0.zip",
        "mag-v3-debug.apk",
        "mag-v9-debug.apk",
        "mag-v10-debug.apk",
        "mag-v11-debug.apk",
        "mag-v12-debug.apk",
        "mag-v13-debug.apk",
        "st-extension-0.5.1.zip",
    )
    zip_re = re.compile(
        r"ais-companion-(?:windows-x64|st-extension|st-server-plugin|source)-(\d+\.\d+\.\d+)\.zip"
    )
    apk_re = re.compile(r"ais-companion-android-(?:arm64|x86_64)-mag-v(\d+)-debug\.apk")
    engine_gz_re = re.compile(
        r"ais-service-(?:android-arm64|android-x86_64|windows-amd64|linux-amd64|linux-arm64|darwin-arm64|darwin-amd64)-(\d+\.\d+\.\d+)\.gz"
    )
    doc_targets = ["README.md", "docs/GUIDE.md"]
    if (ROOT / f"docs/{VERSION}.md").is_file():
        doc_targets.append(f"docs/{VERSION}.md")
    for rel in doc_targets:
        path = ROOT / rel
        if not path.is_file():
            issues.append(f"Missing required documentation file: {rel}")
            continue
        text = path.read_text(encoding="utf-8")
        allowed_vers = (VERSION,) if rel != "docs/GUIDE.md" else ALLOWED_SUBCOMPONENT_VERSIONS
        for literal in stale_literals:
            if literal in text:
                issues.append(f"Stale release package reference {literal!r} in {rel}")
        for m in zip_re.finditer(text):
            if m.group(1) not in allowed_vers:
                issues.append(f"Outdated archive reference {m.group(0)!r} in {rel} (expected {VERSION})")
        for m in apk_re.finditer(text):
            if int(m.group(1)) != ANDROID_VERSION_CODE:
                issues.append(
                    f"Outdated APK reference {m.group(0)!r} in {rel} (expected v{ANDROID_VERSION_CODE})"
                )
        for m in engine_gz_re.finditer(text):
            if m.group(1) not in allowed_vers:
                issues.append(f"Outdated engine archive reference {m.group(0)!r} in {rel} (expected {VERSION})")
    return issues


def extension_payload_names():
    from pack_keepalive_extensions import CHROME_COPY_ENTRIES, FIREFOX_XPI_ENTRIES, FIREFOX_XPI_NAME, ICON_SIZES
    return [
        *("extensions/firefox/" + n for n in (*FIREFOX_XPI_ENTRIES, FIREFOX_XPI_NAME, "安装说明.txt")),
        *("extensions/chrome-edge/" + n for n in (*CHROME_COPY_ENTRIES, "manifest.json")),
        *(f"extensions/chrome-edge/icons/icon{n}.png" for n in ICON_SIZES),
    ]


def audit_archives() -> list[str]:
    issues: list[str] = []
    win_dir = DIST / f"windows-{VERSION}"
    win_zip = DIST / f"ais-companion-windows-x64-{VERSION}.zip"
    if win_dir.is_dir():
        for name in ("Install.ps1", "Uninstall.ps1", "Update.ps1"):
            disk_file = win_dir / name
            source_file = ROOT / "windows" / name
            if (not disk_file.is_file() or
                    disk_file.read_text(encoding="utf-8-sig") != source_file.read_text(encoding="utf-8-sig")):
                issues.append(f"dist/windows-{VERSION}/{name} differs from windows/{name}")
        payload_file = win_dir / "payload.json"
        if not payload_file.is_file():
            issues.append(f"Missing {payload_file.relative_to(ROOT).as_posix()}")
        else:
            try:
                recorded = json.loads(payload_file.read_text(encoding="utf-8-sig"))
            except (OSError, json.JSONDecodeError) as exc:
                issues.append(f"Invalid payload.json in dist/windows-{VERSION}: {exc}")
                recorded = None
            if not isinstance(recorded, dict):
                issues.append("Invalid Windows payload structure")
            else:
                expected_payload = set(WINDOWS_PAYLOAD) | set(extension_payload_names())
                if set(recorded.keys()) != expected_payload:
                    issues.append(
                        f"dist/windows-{VERSION}/payload.json keys mismatch: "
                        f"expected {sorted(expected_payload)}, got {sorted(recorded.keys())}"
                    )
                for name in expected_payload:
                    disk_file = win_dir / name
                    if not disk_file.is_file():
                        issues.append(f"Missing file in dist/windows-{VERSION}: {name}")
                    elif str(recorded.get(name, "")).lower() != sha(disk_file):
                        issues.append(f"dist/windows-{VERSION}/payload.json hash mismatch for {name}")
        if win_zip.is_file():
            ext_arc = sorted(
                p.relative_to(win_dir).as_posix()
                for p in (win_dir / "extensions").rglob("*")
                if p.is_file()
            ) if (win_dir / "extensions").is_dir() else []
            if sorted(extension_payload_names()) != ext_arc:
                issues.append("Unexpected Windows extension inventory")
            expected_entries = (*WINDOWS_PAYLOAD, "Install.ps1", "payload.json", *extension_payload_names())
            try:
                with zipfile.ZipFile(win_zip) as zf:
                    names = sorted(zf.namelist())
                    if names != sorted(expected_entries):
                        issues.append(
                            f"{win_zip.name} entries mismatch: expected {sorted(expected_entries)}, got {names}"
                        )
                    for name in expected_entries:
                        disk_file = win_dir / name
                        if name in names and disk_file.is_file():
                            if sha_bytes(zf.read(name)) != sha(disk_file):
                                issues.append(
                                    f"{win_zip.name} entry {name} differs from dist/windows-{VERSION}/{name}"
                                )
            except (OSError, zipfile.BadZipFile) as exc:
                issues.append(f"Could not inspect {win_zip.name}: {exc}")
    elif win_zip.is_file():
        issues.append(f"Missing staging directory for Windows archive: {win_dir.name}")

    ext_zip = DIST / f"ais-companion-st-extension-{VERSION}.zip"
    if ext_zip.is_file():
        expected_ext = [f"ais-companion/{name}" for name in EXTENSION_FILES]
        try:
            with zipfile.ZipFile(ext_zip) as zf:
                names = sorted(zf.namelist())
                if names != sorted(expected_ext):
                    issues.append(
                        f"{ext_zip.name} entries mismatch: expected {sorted(expected_ext)}, got {names}"
                    )
                for name in EXTENSION_FILES:
                    arcname = f"ais-companion/{name}"
                    src_file = ROOT / "extension" / name
                    if arcname in names and src_file.is_file():
                        if zf.read(arcname) != src_file.read_bytes():
                            issues.append(f"{ext_zip.name} entry {arcname} differs from extension/{name}")
        except (OSError, zipfile.BadZipFile) as exc:
            issues.append(f"Could not inspect {ext_zip.name}: {exc}")

    plugin_zip = DIST / f"ais-companion-st-server-plugin-{VERSION}.zip"
    expected_plugin: dict[str, Path] | None = None
    if plugin_zip.is_file() or versioned_bundled_plugin_names():
        try:
            expected_plugin = {name: path for path, name in server_plugin_archive_entries()}
        except (OSError, SystemExit) as exc:
            issues.append(f"Could not enumerate server-plugin archive entries: {exc}")

    if plugin_zip.is_file() and expected_plugin is not None:
        try:
            with zipfile.ZipFile(plugin_zip) as zf:
                names = zf.namelist()
                present = set(names)
                if len(names) != len(present):
                    issues.append(f"Duplicate entries in {plugin_zip.name}")
                for name in names:
                    parts = set(Path(name).parts)
                    if {".data", "bin", "test", "node_modules"}.intersection(parts):
                        issues.append(f"Forbidden directory entry in {plugin_zip.name}: {name}")
                    if Path(name).name.lower() in FORBIDDEN_SECRET_FILENAMES:
                        issues.append(f"Forbidden secret file in {plugin_zip.name}: {name}")
                for name in sorted(expected_plugin.keys() - present):
                    issues.append(f"{plugin_zip.name} is missing {name}")
                for name in sorted(present - expected_plugin.keys()):
                    issues.append(f"Unexpected entry in {plugin_zip.name}: {name}")
                for name in sorted(expected_plugin.keys() & present):
                    if sha_bytes(zf.read(name)) != sha(expected_plugin[name]):
                        issues.append(f"{plugin_zip.name} entry {name} differs from server-plugin/")
        except (OSError, SystemExit, zipfile.BadZipFile) as exc:
            issues.append(f"Could not inspect {plugin_zip.name}: {exc}")

    bundled_plugin_names = versioned_bundled_plugin_names()
    if bundled_plugin_names and expected_plugin is not None:
        manifest_platforms: dict = {}
        manifest_path = ROOT / "server-plugin" / "engine-manifest.json"
        try:
            loaded_manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            if isinstance(loaded_manifest, dict) and isinstance(loaded_manifest.get("platforms"), dict):
                manifest_platforms = loaded_manifest["platforms"]
            else:
                issues.append("server-plugin/engine-manifest.json is invalid for bundled plugin audit")
        except (OSError, json.JSONDecodeError) as exc:
            issues.append(f"Could not load server-plugin/engine-manifest.json for bundled plugin audit: {exc}")

        bundle_prefix = "ais-companion-st-server-plugin-"
        bundle_suffix = f"-{VERSION}.zip"
        for bundled_name in bundled_plugin_names:
            platform_id = bundled_name[len(bundle_prefix):-len(bundle_suffix)]
            bundled_zip = DIST / bundled_name
            platform_entry = manifest_platforms.get(platform_id)
            if not isinstance(platform_entry, dict) or not platform_entry.get("binaryName"):
                issues.append(
                    f"Bundled server-plugin archive {bundled_name} has unknown platform {platform_id!r}"
                )
                continue
            binary_name = str(platform_entry["binaryName"])
            expected_bin_arc = f"ais-companion/bin/{binary_name}"
            try:
                with zipfile.ZipFile(bundled_zip) as zf:
                    names = zf.namelist()
                    present = set(names)
                    if len(names) != len(present):
                        issues.append(f"Duplicate entries in {bundled_name}")
                    bin_entries: list[str] = []
                    non_bin_present: set[str] = set()
                    for name in names:
                        parts = set(Path(name).parts)
                        if {".data", "test", "node_modules"}.intersection(parts):
                            issues.append(f"Forbidden directory entry in {bundled_name}: {name}")
                        if Path(name).name.lower() in FORBIDDEN_SECRET_FILENAMES:
                            issues.append(f"Forbidden secret file in {bundled_name}: {name}")
                        if "bin" in parts:
                            bin_entries.append(name)
                        else:
                            non_bin_present.add(name)
                    for name in sorted(expected_plugin.keys() - non_bin_present):
                        issues.append(f"{bundled_name} is missing {name}")
                    for name in sorted(non_bin_present - expected_plugin.keys()):
                        issues.append(f"Unexpected entry in {bundled_name}: {name}")
                    for name in sorted(expected_plugin.keys() & non_bin_present):
                        if sha_bytes(zf.read(name)) != sha(expected_plugin[name]):
                            issues.append(f"{bundled_name} entry {name} differs from server-plugin/")
                    if bin_entries != [expected_bin_arc]:
                        issues.append(
                            f"{bundled_name} bin entries mismatch: expected [{expected_bin_arc}], got {bin_entries}"
                        )
                    else:
                        info = zf.getinfo(expected_bin_arc)
                        if info.file_size <= 0:
                            issues.append(f"{bundled_name} bundled binary {expected_bin_arc} is empty")
                        if not binary_name.lower().endswith(".exe"):
                            unix_mode = info.external_attr >> 16
                            if unix_mode != 0o100755:
                                issues.append(
                                    f"{bundled_name} bundled binary {expected_bin_arc} has mode "
                                    f"{oct(unix_mode)} (expected 0o100755)"
                                )
            except (OSError, KeyError, zipfile.BadZipFile) as exc:
                issues.append(f"Could not inspect {bundled_name}: {exc}")

    source_zip = DIST / f"ais-companion-source-{VERSION}.zip"
    if source_zip.is_file():
        expected_source = {name: path for path, name in source_archive_entries()}
        try:
            with zipfile.ZipFile(source_zip) as zf:
                names = zf.namelist()
                present = set(names)
                if len(names) != len(present):
                    issues.append(f"Duplicate entries in {source_zip.name}")
                for name in names:
                    p = Path(name)
                    if ".data" in p.parts:
                        issues.append(f"Forbidden .data entry in {source_zip.name}: {name}")
                    if p.name.lower() in FORBIDDEN_SECRET_FILENAMES or p.suffix.lower() in FORBIDDEN_KEY_SUFFIXES:
                        issues.append(f"Forbidden secret/key entry in {source_zip.name}: {name}")
                for name in sorted(expected_source.keys() - present):
                    issues.append(f"{source_zip.name} is missing {name}")
                for name in sorted(present - expected_source.keys()):
                    issues.append(f"Unexpected entry in {source_zip.name}: {name}")
                for name in sorted(expected_source.keys() & present):
                    if sha_bytes(zf.read(name)) != sha(expected_source[name]):
                        issues.append(f"{source_zip.name} entry {name} differs from the source tree")
        except (OSError, zipfile.BadZipFile) as exc:
            issues.append(f"Could not inspect {source_zip.name}: {exc}")
    return issues


def source_archive_entries() -> list[tuple[Path, str]]:
    files = [ROOT / name for name in ("README.md", "go.mod", ".gitignore", ".gitattributes", "THIRD_PARTY_NOTICES.md")]
    for directory in (
        ".github",
        "android",
        "cmd",
        "design-system",
        "desktop-ui",
        "docs",
        "extension",
        "extensions",
        "licenses",
        "internal",
        "native",
        "scripts",
        "server-plugin",
        "windows",
    ):
        base = ROOT / directory
        if not base.is_dir():
            continue
        for path in base.rglob("*"):
            if not path.is_file():
                continue
            rel_parts = path.relative_to(ROOT).parts
            if SOURCE_EXCLUDED_DIRS.intersection(rel_parts):
                continue
            if (
                path.suffix.lower() in SOURCE_EXCLUDED_SUFFIXES
                or path.name.lower() in FORBIDDEN_SECRET_FILENAMES
                or path.name.endswith("~")
                or path.suffix.lower() == ".xpi"
                or path.name == "local.properties"
            ):
                continue
            files.append(path)
    return [(path, f"ais-companion/{path.relative_to(ROOT).as_posix()}") for path in sorted(files)]


def audit_android_apk(args, apk_path: Path) -> list[str]:
    issues: list[str] = []
    sdk_tools = args.sdk / "build-tools/36.0.0"
    java_env = os.environ | ({"JAVA_HOME": str(args.java)} if args.java and args.java.exists() else {})
    aapt2 = sdk_tools / ("aapt2.exe" if os.name == "nt" else "aapt2")
    dexdump = sdk_tools / ("dexdump.exe" if os.name == "nt" else "dexdump")
    zipalign = sdk_tools / ("zipalign.exe" if os.name == "nt" else "zipalign")
    apksigner = sdk_tools / ("apksigner.bat" if os.name == "nt" else "apksigner")
    readelf = find_llvm_readelf(args.sdk)
    try:
        if aapt2.is_file():
            manifest = subprocess.check_output(
                [str(aapt2), "dump", "badging", str(apk_path)],
                encoding="utf-8", errors="replace", stderr=subprocess.STDOUT,
            )
            package_line = next(line for line in manifest.splitlines() if line.startswith("package:"))
            if "name='app.ais.local.companion'" not in package_line:
                issues.append(f"Android APK package name mismatch: {package_line}")
            if f"versionCode='{ANDROID_VERSION_CODE}'" not in package_line:
                issues.append(f"Android APK versionCode mismatch (expected {ANDROID_VERSION_CODE}): {package_line}")
            if f"versionName='{VERSION}'" not in package_line:
                issues.append(f"Android APK versionName mismatch (expected {VERSION}): {package_line}")
        else:
            issues.append(f"Android SDK aapt2 not found at {aapt2}")

        if zipalign.is_file():
            res = subprocess.run(
                [str(zipalign), "-c", "-P", "16", "4", str(apk_path)],
                capture_output=True, text=True,
            )
            if res.returncode != 0:
                issues.append(f"Android APK failed zipalign -c -P 16 4: {(res.stderr or res.stdout).strip()}")

        if apksigner.is_file():
            res = subprocess.run(
                [str(apksigner), "verify", str(apk_path)],
                env=java_env, capture_output=True, text=True,
            )
            if res.returncode != 0:
                issues.append(f"Android APK failed apksigner verify: {(res.stderr or res.stdout).strip()}")

        with tempfile.TemporaryDirectory() as tmp, zipfile.ZipFile(apk_path) as apk:
            if dexdump.is_file():
                activity_dex = None
                dex_names = sorted(n for n in apk.namelist() if re.fullmatch(r"classes\d*\.dex", n))
                for dex_name in dex_names:
                    dex = Path(tmp) / dex_name
                    dex.write_bytes(apk.read(dex_name))
                    disassembly = subprocess.check_output(
                        [str(dexdump), "-d", str(dex)],
                        encoding="utf-8", errors="replace", stderr=subprocess.STDOUT,
                    )
                    found = next(
                        (
                            section for section in disassembly.split("Class #")
                            if "Class descriptor  : 'Lapp/ais/local/companion/MainActivity;'" in section
                        ),
                        None,
                    )
                    if found is not None:
                        activity_dex = found
                        break
                if (activity_dex is None or
                    "PackageManager;.getPackageInfo:" not in activity_dex or
                    "PackageInfo;.versionName:" not in activity_dex or
                    re.search(r'const-string[^\n]*"v?\d+\.\d+\.\d+ 完整在线版', activity_dex)):
                    issues.append("Android APK header does not read the installed package version")

            arm64_entry = "lib/arm64-v8a/libais.so"
            if arm64_entry not in apk.namelist():
                issues.append(f"Android APK missing {arm64_entry}")
            elif readelf and readelf.is_file():
                so_file = Path(tmp) / "libais.so"
                so_file.write_bytes(apk.read(arm64_entry))
                issues.extend(verify_elf_so(readelf, so_file, "arm64-v8a"))
    except (OSError, KeyError, StopIteration, zipfile.BadZipFile, subprocess.CalledProcessError) as exc:
        issues.append(f"Could not audit Android APK ({apk_path.name}): {exc}")
    return issues


def audit_release(args):
    issues = audit_checksums()
    # 1. Verify upstream license files exist.
    for rel in ("internal/receive/LICENSE-upstream.txt",):
        if not (ROOT / rel).is_file():
            issues.append(f"Missing required license file: {rel}")

    # 2. Scan source, root README.md, and docs/evidence for secrets or forbidden key/DPAPI/vault files.
    cookie_names = r"(?:__Secure-1PSID|__Secure-3PSID|SAPISID|__Secure-1PAPISID|__Secure-3PAPISID|__Secure-1PSIDTS)"
    canary_guard = r"(?!(?:ais-canary-|canary-secret-))"
    secret_patterns = [
        ("google_sid_value", re.compile(r"__Secure-1PSID[\"']?\s*[:=]\s*[\"']?[A-Za-z0-9._-]{25,}")),
        ("google_sapisid_value", re.compile(r"SAPISID[\"']?\s*[:=]\s*[\"']?[A-Za-z0-9/_-]{20,}")),
        (
            "google_cookie_json_value",
            re.compile(
                rf'"name"\s*:\s*"{cookie_names}"[^{{}}]{{0,256}}"value"\s*:\s*"{canary_guard}(?=\S)[^"]+"'
            ),
        ),
        (
            "google_cookie_json_value_reversed",
            re.compile(
                rf'"value"\s*:\s*"{canary_guard}(?=\S)[^"]+"[^{{}}]{{0,256}}"name"\s*:\s*"{cookie_names}"'
            ),
        ),
        ("private_key_block", re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----")),
        ("github_pat", re.compile(r"gh[pousr]_[A-Za-z0-9]{30,}")),
    ]
    scan_roots = (
        ".github",
        "android",
        "cmd",
        "design-system",
        "desktop-ui",
        "docs",
        "evidence",
        "extension",
        "extensions",
        "internal",
        "native",
        "scripts",
        "server-plugin",
        "windows",
    )
    walk_prune_dirs = {
        "__pycache__", ".git", ".pytest_cache", "node_modules", "dist",
        "obj", "build", ".gradle", ".kotlin", ".playwright-cli",
    }
    scan_files: list[Path] = []
    if (ROOT / ".data").exists():
        issues.append("Forbidden runtime .data directory in repository root")
    for top_file in sorted(ROOT.iterdir()):
        if top_file.is_file():
            if top_file.suffix.lower() in FORBIDDEN_KEY_SUFFIXES:
                issues.append(f"Forbidden key/DPAPI file in repository root: {top_file.name}")
            if top_file.name.lower() in FORBIDDEN_SECRET_FILENAMES:
                issues.append(f"Forbidden secret/vault file in repository root: {top_file.name}")
            if top_file.name == "README.md":
                scan_files.append(top_file)
    for d in scan_roots:
        root_dir = ROOT / d
        if not root_dir.is_dir():
            continue
        for dirpath, dirnames, filenames in os.walk(root_dir):
            cur = Path(dirpath)
            if ".data" in dirnames:
                rel_data = (cur / ".data").relative_to(ROOT).as_posix()
                issues.append(f"Forbidden runtime .data directory in source tree: {rel_data}")
            if d == "server-plugin" and "bin" in dirnames:
                rel_bin = (cur / "bin").relative_to(ROOT).as_posix()
                issues.append(f"Forbidden binary directory in server-plugin source tree: {rel_bin}")
            dirnames[:] = [
                dn for dn in sorted(dirnames)
                if dn not in walk_prune_dirs and dn not in (".data", "bin")
            ]
            for fname in sorted(filenames):
                p = cur / fname
                rel_posix = p.relative_to(ROOT).as_posix()
                if fname.lower() in FORBIDDEN_SECRET_FILENAMES:
                    issues.append(f"Forbidden secret/vault file in source tree: {rel_posix}")
                    continue
                if p.suffix.lower() in FORBIDDEN_KEY_SUFFIXES:
                    issues.append(f"Forbidden key/DPAPI file in source tree: {rel_posix}")
                    continue
                if p.suffix.lower() in (".png", ".jpg", ".ico", ".zip", ".apk", ".exe", ".so", ".gz", ".pyc"):
                    continue
                scan_files.append(p)
    scanned = 0
    for p in scan_files:
        scanned += 1
        try:
            text = p.read_text(encoding="utf-8", errors="ignore")
        except Exception:
            continue
        for label, pat in secret_patterns:
            if pat.search(text):
                issues.append(f"Potential secret ({label}) in {p.relative_to(ROOT).as_posix()}")

    # 3. Verify version consistency across core, Windows, extension, server-plugin, and docs.
    core_text = (ROOT / "internal/core/core.go").read_text(encoding="utf-8")
    win_text = (ROOT / "windows/Companion.cs").read_text(encoding="utf-8")
    win_manifest_text = (ROOT / "windows/AISCompanion.manifest").read_text(encoding="utf-8")
    install_text = (ROOT / "windows/Install.ps1").read_text(encoding="utf-8-sig")
    ext_manifest = None
    try:
        ext_manifest = json.loads((ROOT / "extension/manifest.json").read_text(encoding="utf-8"))
        if not isinstance(ext_manifest, dict):
            issues.append("extension/manifest.json must be a JSON object")
            ext_manifest = None
    except (OSError, json.JSONDecodeError) as exc:
        issues.append(f"Could not parse extension/manifest.json: {exc}")
    if f'const Version = "{VERSION}"' not in core_text:
        issues.append("internal/core/core.go version mismatch")
    if f'private const string Version = "{VERSION}";' not in win_text:
        issues.append("windows/Companion.cs version mismatch")
    if f'[assembly: AssemblyVersion("{VERSION}.0")]' not in win_text:
        issues.append("windows/Companion.cs AssemblyVersion mismatch")
    if f'version="{VERSION}.0"' not in win_manifest_text:
        issues.append("windows/AISCompanion.manifest version mismatch")
    install_ver_match = re.search(r"version\.txt'\)\s+-Value\s+'([^']+)'", install_text)
    if not install_ver_match or install_ver_match.group(1) != VERSION:
        actual = install_ver_match.group(1) if install_ver_match else "<missing>"
        issues.append(f"windows/Install.ps1 version mismatch (expected {VERSION}, got {actual})")
    if ext_manifest is not None and ext_manifest.get("version") not in ALLOWED_SUBCOMPONENT_VERSIONS:
        issues.append("extension/manifest.json version mismatch")
    for ka_rel in ("extensions/firefox/manifest.json", "extensions/chrome-edge/manifest.json"):
        ka_path = ROOT / ka_rel
        if not ka_path.is_file():
            issues.append(f"Missing {ka_rel}")
        else:
            try:
                ka_manifest = json.loads(ka_path.read_text(encoding="utf-8"))
                if not isinstance(ka_manifest, dict) or ka_manifest.get("version") != VERSION:
                    issues.append(f"{ka_rel} version mismatch (expected {VERSION})")
            except (OSError, json.JSONDecodeError) as exc:
                issues.append(f"Could not parse {ka_rel}: {exc}")

    # Server plugin package.json, engine-manifest.json, and embedded UI consistency.
    plugin_pkg_path = ROOT / "server-plugin/package.json"
    if not plugin_pkg_path.is_file():
        issues.append("Missing server-plugin/package.json")
    else:
        try:
            plugin_pkg = json.loads(plugin_pkg_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            issues.append(f"Could not parse server-plugin/package.json: {exc}")
            plugin_pkg = None
        if plugin_pkg is not None and not isinstance(plugin_pkg, dict):
            issues.append("server-plugin/package.json must be a JSON object")
            plugin_pkg = None
        if plugin_pkg is not None:
            if plugin_pkg.get("version") not in ALLOWED_SUBCOMPONENT_VERSIONS:
                issues.append(f"server-plugin/package.json version mismatch (expected {VERSION}, got {plugin_pkg.get('version')})")
            if plugin_pkg.get("type") != "module":
                issues.append("server-plugin/package.json must set type='module'")
            if plugin_pkg.get("main") != "index.mjs":
                issues.append("server-plugin/package.json must set main='index.mjs'")
            if "dependencies" in plugin_pkg:
                issues.append("server-plugin/package.json must not declare runtime 'dependencies'")

    plugin_manifest_path = ROOT / "server-plugin/engine-manifest.json"
    if not plugin_manifest_path.is_file():
        issues.append("Missing server-plugin/engine-manifest.json")
    else:
        try:
            plugin_manifest = json.loads(plugin_manifest_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            issues.append(f"Could not parse server-plugin/engine-manifest.json: {exc}")
            plugin_manifest = None
        if plugin_manifest is not None and not isinstance(plugin_manifest, dict):
            issues.append("server-plugin/engine-manifest.json must be a JSON object")
            plugin_manifest = None
        if plugin_manifest is not None:
            pm_ver = str(plugin_manifest.get("version", ""))
            if pm_ver not in ALLOWED_SUBCOMPONENT_VERSIONS:
                issues.append(
                    f"server-plugin/engine-manifest.json version mismatch (expected {VERSION}, got {plugin_manifest.get('version')})"
                )
            expected_pm_ver = pm_ver if pm_ver in ALLOWED_SUBCOMPONENT_VERSIONS else VERSION
            if plugin_manifest.get("releaseTag") != f"v{expected_pm_ver}":
                issues.append(
                    f"server-plugin/engine-manifest.json releaseTag mismatch (expected v{expected_pm_ver}, got {plugin_manifest.get('releaseTag')})"
                )
            if plugin_manifest.get("checksumsAsset") != f"SHA256SUMS-{expected_pm_ver}":
                issues.append(
                    f"server-plugin/engine-manifest.json checksumsAsset mismatch (expected SHA256SUMS-{expected_pm_ver})"
                )
            platforms = plugin_manifest.get("platforms", {})
            if not isinstance(platforms, dict) or not platforms:
                issues.append("server-plugin/engine-manifest.json platforms map is empty")
            else:
                for platform_id, entry in platforms.items():
                    if not isinstance(entry, dict):
                        issues.append(f"server-plugin/engine-manifest.json invalid platform entry for {platform_id}")
                        continue
                    expected_asset = f"ais-service-{platform_id}-{expected_pm_ver}.gz"
                    asset_name = entry.get("assetName")
                    manifest_sha = str(entry.get("sha256", ""))
                    if asset_name != expected_asset:
                        issues.append(
                            f"server-plugin/engine-manifest.json assetName mismatch for {platform_id}: "
                            f"expected {expected_asset}, got {asset_name}"
                        )
                    if manifest_sha and not re.fullmatch(r"[0-9a-f]{64}", manifest_sha):
                        issues.append(f"server-plugin/engine-manifest.json invalid sha256 for {platform_id}")
                    gz_path = DIST / expected_asset
                    if gz_path.is_file():
                        actual_sha = sha(gz_path)
                        if manifest_sha != actual_sha:
                            issues.append(
                                f"server-plugin/engine-manifest.json sha256 mismatch for {platform_id} vs dist/{expected_asset}"
                            )
                    elif manifest_sha and args.require_artifacts:
                        issues.append(
                            f"server-plugin/engine-manifest.json records sha256 for {platform_id} but dist/{expected_asset} is missing"
                        )

    plugin_ui_html = ROOT / "server-plugin/ui/index.html"
    desktop_ui_html = ROOT / "desktop-ui/dist/index.html"
    if not plugin_ui_html.is_file():
        issues.append("Missing server-plugin/ui/index.html")
    elif desktop_ui_html.is_file():
        if sha(plugin_ui_html) != sha(desktop_ui_html):
            issues.append("server-plugin/ui/index.html SHA-256 differs from desktop-ui/dist/index.html")
    elif args.require_artifacts:
        issues.append("Missing desktop-ui/dist/index.html for server-plugin UI parity check")

    activity = (ROOT / "android/src/app/ais/local/companion/MainActivity.java").read_text(encoding="utf-8")
    if "installedVersion() +" not in activity or ".versionName" not in activity:
        issues.append("Android header must read the installed package version")
    issues.extend(audit_doc_references())

    # 4. Verify Android APK (explicit --android-apk or auto-detected default dist APK).
    default_apk = DIST / f"ais-companion-android-arm64-mag-v{ANDROID_VERSION_CODE}-debug.apk"
    apk_to_audit = args.android_apk if args.android_apk else (default_apk if default_apk.is_file() else None)
    if apk_to_audit is not None:
        if not apk_to_audit.is_file():
            issues.append(f"Specified Android APK not found: {apk_to_audit}")
        else:
            issues.extend(audit_android_apk(args, apk_to_audit))
    elif args.require_artifacts:
        issues.append(f"Default Android APK not found for audit: {default_apk.relative_to(ROOT).as_posix()}")

    # 5. Verify archive and payload consistency against source/staging trees.
    issues.extend(audit_archives())

    report = {
        "version": VERSION,
        "android_version_code": ANDROID_VERSION_CODE,
        "audited_apk": apk_to_audit.relative_to(ROOT).as_posix() if apk_to_audit and apk_to_audit.is_relative_to(ROOT) else (str(apk_to_audit) if apk_to_audit else None),
        "scanned_files": scanned,
        "issues": issues,
        "passed": len(issues) == 0,
    }
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 0 if not issues else 1


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "target",
        choices=(
            "windows",
            "windows-service",
            "android",
            "android-test",
            "extension",
            "server-plugin",
            "engine-gz",
            "source",
            "probe-android-runtime",
            "checksums",
            "audit-release",
        ),
    )
    parser.add_argument("--go", type=Path, default=Path.home() / "go-sdk/go/bin/go.exe")
    parser.add_argument("--sdk", type=Path, default=Path("D:/android-sdk"))
    parser.add_argument("--java", type=Path, default=Path("D:/airi-toolchain/jdk21/jdk-21.0.12.1+1"))
    parser.add_argument("--mingw", type=Path, default=WORK / "llvm-mingw-20261020-ucrt-x86_64")
    parser.add_argument("--android-apk", type=Path, help="Android APK to inspect in audit-release")
    parser.add_argument("--require-artifacts", action="store_true", help="Fail audit-release if default dist artifacts are missing")
    parser.add_argument("--windows-output", type=Path, help="Optional Windows build output directory")
    parser.add_argument("--emulator", action="store_true", help="Include x86_64 JNI for an emulator")
    parser.add_argument("--mag-library", type=Path, help="Shared library output from build-android-mag.sh")
    parser.add_argument("--mag-abi", choices=("arm64-v8a", "x86_64"), default="arm64-v8a")
    parser.add_argument("--mag-cxx-runtime", type=Path, help="Matching r30 NDK libc++_shared.so")
    parser.add_argument("--version-code", type=int, default=ANDROID_VERSION_CODE)
    parser.add_argument("--version-name", default=VERSION)
    parser.add_argument("--legacy-ui", action="store_true", help="Build legacy WinForms / javac UI instead of Mineral Bloom modern UI")
    parser.add_argument("--skip-ui-build", action="store_true", help="Skip pnpm desktop-ui build during server-plugin packaging")
    parser.add_argument("--bundle-platform", help="Optional platformId to emit an additional self-contained server-plugin ZIP")
    parser.add_argument("--bundle-binary", type=Path, help="Path to native engine binary matching --bundle-platform")
    parser.add_argument("--platform", help="Target platformId for engine-gz (must exist in server-plugin/engine-manifest.json)")
    parser.add_argument("--binary", type=Path, help="Path to native engine binary for engine-gz")
    parser.add_argument("--update-manifest", action="store_true", help="Write deterministic .gz SHA-256 back to server-plugin/engine-manifest.json")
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
        entries = []
        for name in EXTENSION_FILES:
            src = ROOT / "extension" / name
            if not src.is_file():
                raise SystemExit(f"Missing required extension file: {src}")
            entries.append((src, f"ais-companion/{name}"))
        zip_files(DIST / f"ais-companion-st-extension-{VERSION}.zip", entries)
    elif args.target == "server-plugin":
        build_server_plugin(args)
    elif args.target == "engine-gz":
        build_engine_gz(args)
    elif args.target == "source":
        zip_files(DIST / f"ais-companion-source-{VERSION}.zip", source_archive_entries())
    elif args.target == "checksums":
        write_checksums()
    elif args.target == "audit-release":
        return audit_release(args)
    else:
        return probe_android_runtime(args)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
