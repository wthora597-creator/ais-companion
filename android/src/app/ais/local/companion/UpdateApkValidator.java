package app.ais.local.companion;

import android.app.Activity;
import android.os.Handler;
import android.os.Looper;
import java.lang.ref.WeakReference;
import java.util.function.Consumer;

import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.net.Uri;
import android.os.Build;
import java.io.File;
import java.io.FileInputStream;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Validates downloaded Android update APKs before delegating installation to
 * Android's standard system installer confirmation flow. Never bypasses system
 * install confirmation or APK signing verification.
 */
final class UpdateApkValidator {
    private UpdateApkValidator() {}

    static JSONObject validateApk(Context context, String apkPath, String expectedSha256) {
        JSONObject out = new JSONObject();
        try {
            if (apkPath == null || apkPath.trim().isEmpty()) {
                return fail(out, "update_verify_failed", "未指定 APK 文件路径。");
            }
            File file = new File(apkPath);
            if (!file.isFile() || file.length() <= 0) {
                return fail(out, "update_verify_failed", "APK 文件不存在或为空。");
            }

            String actualSha256 = sha256File(file);
            out.put("sha256", actualSha256);
            out.put("file_size", file.length());
            String expectedNorm = expectedSha256 == null ? "" : expectedSha256.trim().toLowerCase(Locale.ROOT);
            if (!expectedNorm.matches("[0-9a-f]{64}")) {
                return fail(out, "update_verify_failed", "缺少有效的 APK SHA-256 预期摘要，已拒绝无校验安装。");
            }
            if (!expectedNorm.equals(actualSha256)) {
                return fail(out, "update_verify_failed", "APK 文件 SHA-256 哈希校验不匹配。");
            }

            PackageManager pm = context.getPackageManager();
            int flags = Build.VERSION.SDK_INT >= 28
                ? PackageManager.GET_SIGNING_CERTIFICATES
                : PackageManager.GET_SIGNATURES;

            PackageInfo installed = pm.getPackageInfo(context.getPackageName(), flags);
            PackageInfo archive = pm.getPackageArchiveInfo(file.getAbsolutePath(), flags);
            if (archive == null) {
                return fail(out, "update_verify_failed", "无法解析 APK 包体，文件可能已损坏。");
            }

            long installedCode = getLongVersionCode(installed);
            long candidateCode = getLongVersionCode(archive);
            out.put("package_name", archive.packageName != null ? archive.packageName : "");
            out.put("version_name", archive.versionName != null ? archive.versionName : "");
            out.put("version_code", candidateCode);
            out.put("installed_version_code", installedCode);

            if (!context.getPackageName().equals(archive.packageName)) {
                return fail(out, "update_verify_failed", "APK 包名与当前应用不一致，已拒绝安装。");
            }
            if (candidateCode <= installedCode) {
                return fail(out, "update_verify_failed", "候选 APK 版本号未高于当前已安装版本，禁止降级或重复覆盖。");
            }

            // Verify APK signing certificate matches the installed app certificate
            // so existing Keystore accounts & pairing key survive in-place upgrade.
            Set<String> installedCerts = currentCertDigests(installed);
            Set<String> candidateCerts = currentCertDigests(archive);
            out.put("installed_cert_digests", new JSONArray(installedCerts));
            out.put("candidate_cert_digests", new JSONArray(candidateCerts));
            if (!matchesSigningLineage(installedCerts, candidateCerts, archive)) {
                return fail(out, "update_signature_invalid", "APK 签名证书与当前已安装版本不一致，无法同签名覆盖升级。");
            }

            // Verify APK contains native libraries matching at least one supported device ABI.
            Set<String> apkAbis = extractApkAbis(file);
            out.put("apk_abis", new JSONArray(apkAbis));
            String deviceAbi = Build.SUPPORTED_ABIS.length > 0 ? Build.SUPPORTED_ABIS[0] : "";
            boolean usesX86 = deviceAbi.startsWith("x86");
            boolean require64Bit = Build.SUPPORTED_64_BIT_ABIS.length > 0;
            Set<String> allowedAbis = new HashSet<>(Arrays.asList(require64Bit ? Build.SUPPORTED_64_BIT_ABIS : Build.SUPPORTED_ABIS));
            boolean abiMatch = apkAbis.stream().anyMatch(abi ->
                (!usesX86 || abi.startsWith("x86")) && allowedAbis.contains(abi));
            if (!abiMatch) {
                return fail(out, "update_verify_failed", "APK 原生架构与当前设备 CPU ABI 不匹配。");
            }

            out.put("ok", true);
            out.put("same_signature_upgrade", true);
            out.put("abi_compatible", true);
            return out;
        } catch (Exception e) {
            return fail(out, "update_verify_failed", "APK 校验失败：" + e.getMessage());
        }
    }

    static void launchSystemInstaller(Context context, WeakReference<Activity> activity, String apkPath,
                                      String expectedSha256, Consumer<JSONObject> callback) {
        Handler main = new Handler(Looper.getMainLooper());
        Consumer<JSONObject> finish = result -> {
            if (callback != null) main.post(() -> callback.accept(result));
        };
        try {
            if (apkPath == null || apkPath.trim().isEmpty()) {
                finish.accept(fail(new JSONObject(), "update_verify_failed", "未指定 APK 文件路径。"));
                return;
            }
            File src = new File(apkPath);
            File updatesDir = new File(context.getNoBackupFilesDir(), "updates").getCanonicalFile();
            File verified = src.getCanonicalFile();
            File parent = src.getAbsoluteFile().getParentFile();
            if (parent == null || !updatesDir.equals(parent.getCanonicalFile()) ||
                    !new File(updatesDir, src.getName()).equals(verified) ||
                    !verified.getName().endsWith(".apk")) {
                finish.accept(fail(new JSONObject(), "update_verify_failed", "仅允许安装位于受控更新目录中的已校验 APK。"));
                return;
            }
            JSONObject check = validateApk(context, verified.getPath(), expectedSha256);
            if (!check.optBoolean("ok")) {
                finish.accept(check);
                return;
            }
            Uri contentUri = UpdateApkProvider.uriForApk(verified.getName());
            Intent installIntent = new Intent(Intent.ACTION_VIEW);
            installIntent.setDataAndType(contentUri, "application/vnd.android.package-archive");
            installIntent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            main.post(() -> {
                Activity foreground = activity != null ? activity.get() : null;
                if (foreground == null || foreground.isFinishing() || foreground.isDestroyed()) {
                    finish.accept(fail(check, "update_verify_failed", "请返回伴侣界面，再确认安装更新。"));
                    return;
                }
                if (!isProcessForeground(context)) {
                    finish.accept(fail(check, "update_verify_failed", "请先将伴侣切换至前台，再确认安装更新。"));
                    return;
                }
                try {
                    foreground.startActivity(installIntent);
                    check.put("installer_launched", true);
                    finish.accept(check);
                } catch (Exception e) {
                    finish.accept(fail(check, "update_verify_failed", "无法拉起 Android 系统安装确认界面：" + e.getMessage()));
                }
            });
        } catch (Exception e) {
            finish.accept(fail(new JSONObject(), "update_verify_failed", "无法准备 Android 更新：" + e.getMessage()));
        }
    }

    private static boolean isProcessForeground(Context context) {
        try {
            android.app.ActivityManager am = context.getSystemService(android.app.ActivityManager.class);
            if (am == null) return true;
            java.util.List<android.app.ActivityManager.RunningAppProcessInfo> procs = am.getRunningAppProcesses();
            if (procs == null) return true;
            int pid = android.os.Process.myPid();
            for (android.app.ActivityManager.RunningAppProcessInfo info : procs) {
                if (info.pid == pid) {
                    return info.importance <= android.app.ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND;
                }
            }
        } catch (Exception ignored) {}
        return true;
    }

    private static long getLongVersionCode(PackageInfo info) {
        if (Build.VERSION.SDK_INT >= 28) return info.getLongVersionCode();
        return info.versionCode;
    }

    private static boolean matchesSigningLineage(Set<String> installed, Set<String> candidate, PackageInfo archive) throws Exception {
        if (installed.isEmpty() || candidate.isEmpty()) return false;
        if (installed.equals(candidate)) return true;
        if (Build.VERSION.SDK_INT < 28 || installed.size() != 1 || candidate.size() != 1 ||
                archive.signingInfo == null || archive.signingInfo.hasMultipleSigners()) return false;
        return certDigests(archive.signingInfo.getSigningCertificateHistory()).containsAll(installed);
    }

    private static Set<String> currentCertDigests(PackageInfo info) throws Exception {
        return certDigests(Build.VERSION.SDK_INT >= 28 && info.signingInfo != null
            ? info.signingInfo.getApkContentsSigners() : info.signatures);
    }

    private static Set<String> certDigests(Signature[] sigs) throws Exception {
        Set<String> digests = new HashSet<>();
        if (sigs != null) {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            for (Signature sig : sigs) {
                if (sig != null) {
                    digests.add(toHex(md.digest(sig.toByteArray())));
                }
            }
        }
        return digests;
    }

    private static Set<String> extractApkAbis(File apk) throws Exception {
        Set<String> abis = new HashSet<>();
        try (ZipFile zf = new ZipFile(apk)) {
            Enumeration<? extends ZipEntry> entries = zf.entries();
            while (entries.hasMoreElements()) {
                ZipEntry entry = entries.nextElement();
                if (entry.isDirectory()) continue;
                String[] parts = entry.getName().split("/");
                if (entry.getSize() > 0 && parts.length == 3 && "lib".equals(parts[0]) && "libais.so".equals(parts[2])) {
                    abis.add(parts[1]);
                }
            }
        }
        return abis;
    }

    private static String sha256File(File file) throws Exception {
        MessageDigest md = MessageDigest.getInstance("SHA-256");
        byte[] buf = new byte[32 * 1024];
        try (FileInputStream in = new FileInputStream(file)) {
            int n;
            while ((n = in.read(buf)) > 0) md.update(buf, 0, n);
        }
        return toHex(md.digest());
    }

    private static String toHex(byte[] bytes) {
        StringBuilder sb = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) sb.append(String.format(Locale.ROOT, "%02x", b & 0xff));
        return sb.toString();
    }

    private static JSONObject fail(JSONObject obj, String code, String msg) {
        try {
            obj.put("ok", false);
            obj.put("error_code", code);
            obj.put("error", msg);
        } catch (JSONException ignored) {}
        return obj;
    }
}
