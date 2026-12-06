package app.ais.local.companion;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;
import org.json.JSONException;
import org.json.JSONObject;

public final class ConfigVault {
    public static final int DEFAULT_PORT = 41891;
    public static final int DEFAULT_QUEUE_MAX = 4;
    public static final int DEFAULT_QUEUE_TIMEOUT_SEC = 60;
    private static final String PROXY_KEY_ALIAS = "ais-companion-network-config-v1";
    private static final int NONCE = 12;
    private static final int TAG = 16;
    private static final Object LOCK = new Object();

    public static final class ServiceConfig {
        public int listenPort = DEFAULT_PORT;
        public int queueMaxSize = DEFAULT_QUEUE_MAX;
        public int queueTimeoutSec = DEFAULT_QUEUE_TIMEOUT_SEC;
        public String updateChannel = "stable";
        public boolean autoCheckUpdates = false;
        public int updateCheckIntervalHours = 24;
        public boolean restoreAfterBoot = false;

        public JSONObject updateConfigForCore() throws JSONException {
            normalize();
            return new JSONObject().put("channel", updateChannel)
                .put("auto_check_enabled", autoCheckUpdates)
                .put("check_interval_hours", updateCheckIntervalHours);
        }

        public void normalize() {
            if (listenPort < 1024 || listenPort > 65535) listenPort = DEFAULT_PORT;
            if (queueMaxSize < 0) queueMaxSize = 0;
            if (queueMaxSize > 32) queueMaxSize = 32;
            if (queueTimeoutSec < 1) queueTimeoutSec = DEFAULT_QUEUE_TIMEOUT_SEC;
            if (queueTimeoutSec > 300) queueTimeoutSec = 300;
            if (!"prerelease".equals(updateChannel)) updateChannel = "stable";
            if (updateCheckIntervalHours < 1) updateCheckIntervalHours = 24;
            if (updateCheckIntervalHours > 168) updateCheckIntervalHours = 168;
        }
    }

    public static final class ProxySettings {
        public String mode = "system";
        public String scheme = "";
        public String host = "";
        public int port = 0;
        public String username = "";
        public String password = "";
        public boolean loadFailed = false;
        public String loadError = "";

        public ProxySettings copy() {
            ProxySettings out = new ProxySettings();
            out.mode = mode;
            out.scheme = scheme;
            out.host = host;
            out.port = port;
            out.username = username;
            out.password = password;
            out.loadFailed = loadFailed;
            out.loadError = loadError;
            return out;
        }

        public JSONObject toCoreJson(String systemHint) throws JSONException {
            JSONObject obj = new JSONObject();
            String normalizedMode = mode == null ? "" : mode.trim().toLowerCase(java.util.Locale.ROOT);
            if (normalizedMode.isEmpty()) normalizedMode = "system";
            obj.put("mode", normalizedMode);
            if ("system".equals(normalizedMode) || "direct".equals(normalizedMode)) {
                if ("system".equals(normalizedMode) && systemHint != null && !systemHint.isEmpty()) {
                    obj.put("system_proxy_hint", systemHint);
                }
                return obj;
            }
            obj.put("scheme", scheme != null ? scheme : "");
            obj.put("host", host != null ? host : "");
            obj.put("port", port);
            obj.put("username", username != null ? username : "");
            obj.put("password", password != null ? password : "");
            return obj;
        }

        public JSONObject toRedactedJson() throws JSONException {
            JSONObject obj = new JSONObject();
            obj.put("mode", mode != null && !mode.isEmpty() ? mode : "system");
            obj.put("scheme", scheme != null ? scheme : "");
            obj.put("host", host != null ? host : "");
            obj.put("port", port);
            obj.put("has_auth", (username != null && !username.isEmpty()) || (password != null && !password.isEmpty()));
            if (loadFailed) {
                obj.put("load_failed", true);
                obj.put("load_error", loadError != null ? loadError : "");
            }
            return obj;
        }
    }

    private static AtomicFile configFile(Context app) {
        return new AtomicFile(new File(app.getNoBackupFilesDir(), "app-config.json"));
    }

    private static AtomicFile proxyFile(Context app) {
        return new AtomicFile(new File(app.getNoBackupFilesDir(), "sealed-network-config"));
    }

    private static void writeAtomic(AtomicFile af, byte[] data) throws IOException {
        FileOutputStream out = af.startWrite();
        try {
            out.write(data);
            out.getFD().sync();
            af.finishWrite(out);
        } catch (IOException e) {
            af.failWrite(out);
            throw e;
        }
    }

    static ServiceConfig loadServiceConfig(Context app) {
        synchronized (LOCK) {
            ServiceConfig cfg = new ServiceConfig();
            AtomicFile af = configFile(app);
            try {
                byte[] raw = ManagedAccountVault.readBounded(af.openRead(), 64 * 1024);
                JSONObject obj = new JSONObject(new String(raw, StandardCharsets.UTF_8));
                cfg.listenPort = obj.optInt("listenPort", DEFAULT_PORT);
                cfg.queueMaxSize = obj.optInt("queueMaxSize", DEFAULT_QUEUE_MAX);
                cfg.queueTimeoutSec = obj.optInt("queueTimeoutSec", DEFAULT_QUEUE_TIMEOUT_SEC);
                cfg.updateChannel = obj.optString("updateChannel", "stable");
                cfg.autoCheckUpdates = obj.optBoolean("autoCheckUpdates", false);
                cfg.updateCheckIntervalHours = obj.optInt("updateCheckIntervalHours", 24);
                cfg.restoreAfterBoot = obj.optBoolean("restoreAfterBoot", false);
                cfg.normalize();
            } catch (Exception ignored) {}
            return cfg;
        }
    }

    static void saveServiceConfig(Context app, ServiceConfig cfg) throws Exception {
        synchronized (LOCK) {
            cfg.normalize();
            JSONObject obj = new JSONObject();
            obj.put("schemaVersion", 1);
            obj.put("listenPort", cfg.listenPort);
            obj.put("queueMaxSize", cfg.queueMaxSize);
            obj.put("queueTimeoutSec", cfg.queueTimeoutSec);
            obj.put("updateChannel", cfg.updateChannel);
            obj.put("autoCheckUpdates", cfg.autoCheckUpdates);
            obj.put("updateCheckIntervalHours", cfg.updateCheckIntervalHours);
            obj.put("restoreAfterBoot", cfg.restoreAfterBoot);
            writeAtomic(configFile(app), obj.toString().getBytes(StandardCharsets.UTF_8));
        }
    }

    static ProxySettings loadProxy(Context app) {
        synchronized (LOCK) {
            ProxySettings settings = new ProxySettings();
            AtomicFile af = proxyFile(app);
            File base = af.getBaseFile();
            boolean hasSavedFile = base.exists() || new File(base.getPath() + ".bak").exists();
            if (!hasSavedFile) return settings;
            byte[] plain = null;
            try {
                byte[] sealed = ManagedAccountVault.readBounded(af.openRead(), 64 * 1024);
                KeyStore store = KeyStore.getInstance("AndroidKeyStore");
                store.load(null);
                SecretKey key = (SecretKey) store.getKey(PROXY_KEY_ALIAS, null);
                if (key == null || sealed.length <= NONCE + TAG) {
                    settings.loadFailed = true;
                    settings.loadError = "keystore_unavailable";
                    return settings;
                }
                Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
                cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, sealed, 0, NONCE));
                plain = cipher.doFinal(sealed, NONCE, sealed.length - NONCE);
                JSONObject obj = new JSONObject(new String(plain, StandardCharsets.UTF_8));
                settings.mode = obj.optString("mode", "system");
                settings.scheme = obj.optString("scheme", "");
                settings.host = obj.optString("host", "");
                settings.port = obj.optInt("port", 0);
                settings.username = obj.optString("username", "");
                settings.password = obj.optString("password", "");
            } catch (Exception e) {
                settings.loadFailed = true;
                settings.loadError = e.getClass().getSimpleName();
            } finally {
                if (plain != null) Arrays.fill(plain, (byte) 0);
            }
            return settings;
        }
    }

    private static SecretKey createFreshProxyKey(KeyStore store) throws Exception {
        try { store.deleteEntry(PROXY_KEY_ALIAS); } catch (Exception ignored) {}
        KeyGenerator gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        gen.init(new KeyGenParameterSpec.Builder(PROXY_KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
            .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return gen.generateKey();
    }

    static void saveProxy(Context app, ProxySettings settings) throws Exception {
        synchronized (LOCK) {
            if (settings == null || settings.mode == null || settings.mode.trim().isEmpty() ||
                    "system".equalsIgnoreCase(settings.mode.trim())) {
                resetProxy(app);
                return;
            }
            KeyStore store = KeyStore.getInstance("AndroidKeyStore");
            store.load(null);
            SecretKey key = null;
            try { key = (SecretKey) store.getKey(PROXY_KEY_ALIAS, null); }
            catch (Exception ignored) {}
            if (key == null) key = createFreshProxyKey(store);
            byte[] plain = settings.toCoreJson("").toString().getBytes(StandardCharsets.UTF_8);
            try {
                Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
                try {
                    cipher.init(Cipher.ENCRYPT_MODE, key);
                } catch (Exception invalidated) {
                    // Self-heal permanently invalidated Android Keystore keys rather than deadlocking saves.
                    key = createFreshProxyKey(store);
                    cipher = Cipher.getInstance("AES/GCM/NoPadding");
                    cipher.init(Cipher.ENCRYPT_MODE, key);
                }
                byte[] nonce = cipher.getIV();
                byte[] sealed = cipher.doFinal(plain);
                byte[] combined = new byte[nonce.length + sealed.length];
                System.arraycopy(nonce, 0, combined, 0, nonce.length);
                System.arraycopy(sealed, 0, combined, nonce.length, sealed.length);
                writeAtomic(proxyFile(app), combined);
            } finally {
                Arrays.fill(plain, (byte) 0);
            }
        }
    }

    static void resetProxy(Context app) throws Exception {
        synchronized (LOCK) {
            AtomicFile file = proxyFile(app);
            file.delete();
            File base = file.getBaseFile();
            if (base.exists() || new File(base.getPath() + ".bak").exists() || new File(base.getPath() + ".new").exists()) {
                throw new IOException("Proxy settings delete failed");
            }
            try {
                KeyStore store = KeyStore.getInstance("AndroidKeyStore");
                store.load(null);
                store.deleteEntry(PROXY_KEY_ALIAS);
            } catch (Exception ignored) {}
        }
    }

    private ConfigVault() {}
}
