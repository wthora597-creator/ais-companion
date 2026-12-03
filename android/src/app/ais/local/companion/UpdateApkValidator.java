package app.ais.local.companion;

import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.content.pm.SigningInfo;
import android.net.Uri;
import android.os.Build;
import java.io.File;
import java.io.FileInputStream;
import java.security.MessageDigest;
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
            if (expectedSha256 != null && !expectedSha256.trim().isEmpty() &&
                !expectedSha256.trim().toLowerCase(Locale.ROOT).equals(actualSha256)) {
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
            Set<String> installedCerts = extractCertDigests(installed);
            Set<String> candidateCerts = extractCertDigests(archive);
            out.put("installed_cert_digests", new JSONArray(installedCerts));
            out.put("candidate_cert_digests", new JSONArray(candidateCerts));
            if (installedCerts.isEmpty() || candidateCerts.isEmpty() || !installedCerts.equals(candidateCerts)) {
                return fail(out, "update_signature_invalid", "APK 签名证书与当前已安装版本不一致，无法同签名覆盖升级。");
            }

            // Verify APK contains native libraries matching at least one supported device ABI.
            Set<String> apkAbis = extractApkAbis(file);
            out.put("apk_abis", new JSONArray(apkAbis));
            boolean abiMatch = apkAbis.isEmpty(); // pure-java fallback if any
            if (!apkAbis.isEmpty()) {
                for (String deviceAbi : Build.SUPPORTED_ABIS) {
                    if (apkAbis.contains(deviceAbi)) {
                        abiMatch = true;
                        break;
                    }
                }
            }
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

    static JSONObject launchSystemInstaller(Context context, String apkPath, String expectedSha256) {
        JSONObject check = validateApk(context, apkPath, expectedSha256);
        if (!check.optBoolean("ok")) return check;
        try {
            File src = new File(apkPath);
            File updatesDir = new File(context.getNoBackupFilesDir(), "updates");
            if (!updatesDir.exists()) updatesDir.mkdirs();
            String canonicalUpdates = updatesDir.getCanonicalPath() + File.separator;
            if (!src.getCanonicalPath().startsWith(canonicalUpdates)) {
                return fail(new JSONObject(), "update_verify_failed", "仅允许安装位于受控更新目录中的已校验 APK。");
            }
            Uri contentUri = UpdateApkProvider.uriForApk(src.getName());
            Intent installIntent = new Intent(Intent.ACTION_VIEW);
            installIntent.setDataAndType(contentUri, "application/vnd.android.package-archive");
            installIntent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_ACTIVITY_NEW_TASK);
            context.startActivity(installIntent);
            check.put("installer_launched", true);
            return check;
        } catch (Exception e) {
            return fail(new JSONObject(), "update_verify_failed", "无法拉起 Android 系统安装确认界面：" + e.getMessage());
        }
    }

    private static long getLongVersionCode(PackageInfo info) {
        if (Build.VERSION.SDK_INT >= 28) return info.getLongVersionCode();
        return info.versionCode;
    }

    private static Set<String> extractCertDigests(PackageInfo info) throws Exception {
        Set<String> digests = new HashSet<>();
        Signature[] sigs = null;
        if (Build.VERSION.SDK_INT >= 28 && info.signingInfo != null) {
            SigningInfo si = info.signingInfo;
            sigs = si.hasMultipleSigners() ? si.getApkContentsSigners() : si.getSigningCertificateHistory();
        } else {
            sigs = info.signatures;
        }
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

    private static Set<String> extractApkAbis(File apk) {
        Set<String> abis = new HashSet<>();
        try (ZipFile zf = new ZipFile(apk)) {
            Enumeration<? extends ZipEntry> entries = zf.entries();
            while (entries.hasMoreElements()) {
                String name = entries.nextElement().getName();
                if (name.startsWith("lib/") && name.endsWith(".so")) {
                    String[] parts = name.split("/");
                    if (parts.length >= 3) abis.add(parts[1]);
                }
            }
        } catch (Exception ignored) {}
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
