package app.ais.local.companion;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.ProxyInfo;
import android.net.Uri;
import android.os.Binder;
import android.os.Build;
import android.os.Debug;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.util.Base64;
import java.io.File;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

public final class CompanionService extends Service {
    static final String START = "start";
    static final String STOP = "stop";
    static final String FORGET = "forget";
    private static final String CHANNEL = "ais-companion";
    private static final ExecutorService WORKER = Executors.newSingleThreadExecutor();
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final CopyOnWriteArrayList<Runnable> LISTENERS = new CopyOnWriteArrayList<>();
    static volatile String status = "服务已停止";
    static volatile String state = "stopped";
    private static String lastStartError = "";
    private static boolean loaded;
    private static volatile CompanionService owner;
    private static String managedStatus = "empty";
    private static volatile int managedModels = 0;
    private static volatile boolean managedDeviceBound = false;
    private static volatile String lastObservedSystemProxy = "";
    private static volatile String lastTransportSignature = "";
    private static final AtomicLong SERVICE_GEN = new AtomicLong(0);
    private static final AtomicInteger NETWORK_CHANGES = new AtomicInteger(0);
    private static final AtomicInteger DOZE_EXITS = new AtomicInteger(0);
    private static final AtomicInteger TASK_REMOVALS = new AtomicInteger(0);
    private static final AtomicInteger SERVICE_RECOVERIES = new AtomicInteger(0);
    private static final AtomicInteger WAKELOCK_ACQUIRES = new AtomicInteger(0);
    private static volatile boolean wakeLockActive = false;
    private volatile boolean destroyed;
    private ConnectivityManager.NetworkCallback networkCallback;
    private BroadcastReceiver powerReceiver;
    private final IBinder localBinder = new LocalBinder();

    public final class LocalBinder extends Binder {
        public CompanionService getService() { return CompanionService.this; }
    }

    private static native int startNative(String key, long expiresAtMillis, String cacheDir, String proxy);
    private static native int startConfigNative(String configJson);
    private static native void setFixtureSessionNative(long expiresAtMillis);
    private static native void stopNative();
    private static native byte[] diagnosticsNative();
    private static native byte[] controlNative(byte[] input);
    private static native byte[] pollEventsNative();
    private static native String managedAccountNative(int action, byte[] data);
    private static final int ACCOUNT_CHECK = 0, ACCOUNT_LOAD = 1, ACCOUNT_CLEAR = 2, ACCOUNT_STATUS = 3, ACCOUNT_REFRESH = 4;

    static void listen(Runnable listener) { LISTENERS.add(listener); }
    static void unlisten(Runnable listener) { LISTENERS.remove(listener); }

    static int managedModelCount() { return managedModels; }
    static boolean isManagedDeviceBound() { return managedDeviceBound; }

    static int currentPort(Context context) {
        return ConfigVault.loadServiceConfig(context.getApplicationContext()).listenPort;
    }

    static String currentEndpoint(Context context) {
        return "http://127.0.0.1:" + currentPort(context) + "/v1";
    }

    static void update(String nextState, String message) {
        state = nextState;
        status = message;
        CompanionService activeOwner = owner;
        if (activeOwner != null && !activeOwner.destroyed) {
            activeOwner.refreshForegroundNotification(nextState, message);
        }
        MAIN.post(() -> { for (Runnable listener : LISTENERS) listener.run(); });
    }

    static boolean isRunningLikeState(String st) {
        return "running".equals(st) ||
            "network_recovering".equals(st) ||
            "runtime_recovering".equals(st) ||
            "reauth_required".equals(st);
    }

    static String detectSystemProxy(Context context) {
        if (context != null) {
            try {
                ConnectivityManager cm = context.getSystemService(ConnectivityManager.class);
                if (cm != null) {
                    Network active = cm.getActiveNetwork();
                    if (active != null) {
                        LinkProperties lp = cm.getLinkProperties(active);
                        if (lp != null) {
                            ProxyInfo pi = lp.getHttpProxy();
                            if (pi != null && pi.getHost() != null && !pi.getHost().trim().isEmpty() && pi.getPort() > 0) {
                                return "http://" + pi.getHost().trim() + ":" + pi.getPort();
                            }
                        }
                    }
                }
            } catch (Exception ignored) {}
        }
        return detectSystemProxy();
    }

    static String detectSystemProxy() {
        String host = System.getProperty("https.proxyHost");
        String port = System.getProperty("https.proxyPort");
        if (host == null || host.trim().isEmpty()) {
            host = System.getProperty("http.proxyHost");
            port = System.getProperty("http.proxyPort");
        }
        if (host == null || host.trim().isEmpty()) return "";
        host = host.trim();
        if (port != null && !port.trim().isEmpty()) {
            return "http://" + host + ":" + port.trim();
        }
        return "http://" + host;
    }

    private static int countOpenFileDescriptors() {
        try {
            File fdDir = new File("/proc/self/fd");
            String[] entries = fdDir.list();
            return entries != null ? entries.length : -1;
        } catch (Exception ignored) {
            return -1;
        }
    }

    private static void runWithBoundedRecoveryWakeLock(Context app, String tag, Runnable task) {
        PowerManager.WakeLock wl = null;
        try {
            PowerManager pm = app.getSystemService(PowerManager.class);
            if (pm != null) {
                wl = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "ais-companion:" + tag);
                wl.setReferenceCounted(false);
                wl.acquire(20_000L); // Strictly bounded 20s max; never held while idle.
                wakeLockActive = true;
                WAKELOCK_ACQUIRES.incrementAndGet();
            }
        } catch (Exception ignored) {
            wl = null;
        }
        try {
            task.run();
        } finally {
            wakeLockActive = false;
            if (wl != null) {
                try { if (wl.isHeld()) wl.release(); } catch (Exception ignored) {}
            }
        }
    }

    static boolean wasRunning(Context context) {
        return context.getSharedPreferences("companion-service", MODE_PRIVATE).getBoolean("restore", false);
    }

    private void saveRestore(boolean restore) {
        getSharedPreferences("companion-service", MODE_PRIVATE).edit().putBoolean("restore", restore).commit();
    }

    enum AccountAction { READ, SIGN_IN, CLEAR }

    interface AccountInput { byte[] read(Context context) throws Exception; }

    private static File runtimeCacheDir(Context app) {
        return new File(app.getNoBackupFilesDir(), "runtime-cache");
    }

    private static void deleteRecursive(File target) {
        if (target == null || !target.exists()) return;
        File[] children = target.listFiles();
        if (children != null) {
            for (File child : children) deleteRecursive(child);
        }
        target.delete();
    }

    private static String parseStatusReply(String raw) {
        if (raw == null || raw.isEmpty()) {
            managedModels = 0;
            managedDeviceBound = false;
            return "empty";
        }
        String[] parts = raw.trim().split("\\s+");
        String st = parts[0];
        if (parts.length >= 2) {
            try { managedModels = Integer.parseInt(parts[1]); }
            catch (NumberFormatException ignored) { managedModels = 0; }
        } else if (!"online_ready".equals(st)) {
            managedModels = 0;
        }
        if (parts.length >= 3) {
            managedDeviceBound = "1".equals(parts[2]) || "bound".equals(parts[2]);
        } else if ("empty".equals(st) || "mock_ready".equals(st)) {
            managedDeviceBound = false;
        }
        return st;
    }

    static JSONObject sendControlSync(String method, JSONObject params) {
        try {
            loadCore();
            JSONObject req = new JSONObject();
            req.put("method", method);
            if (params != null) req.put("params", params);
            byte[] payload = req.toString().getBytes(StandardCharsets.UTF_8);
            byte[] reply;
            try {
                reply = controlNative(payload);
            } finally {
                Arrays.fill(payload, (byte) 0);
            }
            if (reply == null) return new JSONObject().put("ok", false).put("error_code", "runtime_error");
            return new JSONObject(new String(reply, StandardCharsets.UTF_8));
        } catch (Exception | LinkageError e) {
            try {
                return new JSONObject().put("ok", false).put("error_code", "runtime_error").put("error", e.getMessage());
            } catch (JSONException ignored) {
                return new JSONObject();
            }
        }
    }

    static void sendControl(String method, JSONObject params, Consumer<JSONObject> callback) {
        WORKER.execute(() -> {
            JSONObject res = sendControlSync(method, params);
            MAIN.post(() -> callback.accept(res));
        });
    }

    static void pollControlEvents(Consumer<JSONArray> callback) {
        WORKER.execute(() -> {
            JSONArray events;
            try {
                if (loaded) {
                    byte[] raw = pollEventsNative();
                    events = raw != null ? new JSONArray(new String(raw, StandardCharsets.UTF_8)) : new JSONArray();
                } else {
                    events = new JSONArray();
                }
            } catch (Exception | LinkageError e) {
                events = new JSONArray();
            }
            JSONArray out = events;
            MAIN.post(() -> callback.accept(out));
        });
    }

    private static JSONObject activateAccountSync(Context app, ManagedAccountVault.AccountRecord rec, byte[] creds, boolean forceCancel) throws JSONException {
        JSONObject p = new JSONObject();
        p.put("account_id", rec.id);
        p.put("display_name", rec.displayName);
        p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
        p.put("force_cancel", forceCancel);
        return sendControlSync("account.set_active", p);
    }

    static void importManagedAccount(Context context, AccountInput input, Consumer<String> callback) {
        importManagedAccount(context, null, false, input, callback);
    }

    static void importManagedAccount(Context context, String displayName, boolean addAsNew, AccountInput input, Consumer<String> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            byte[] bytes = null;
            String result;
            boolean deviceBound = false;
            try {
                bytes = input.read(app);
                loadCore();
                String checkRaw = managedAccountNative(ACCOUNT_CHECK, bytes);
                if (checkRaw != null && checkRaw.endsWith(" bound")) {
                    deviceBound = true;
                    result = checkRaw.substring(0, checkRaw.length() - " bound".length());
                } else {
                    result = checkRaw == null ? "invalid" : checkRaw;
                }
                if ("stored_offline".equals(result) || "mock_ready".equals(result)) {
                    ManagedAccountVault.AccountRecord saved;
                    ManagedAccountVault.AccountRecord cur = ManagedAccountVault.getActiveAccount(app);
                    if (addAsNew || cur == null) {
                        saved = ManagedAccountVault.addAccount(app, displayName, bytes, deviceBound, true);
                    } else {
                        saved = ManagedAccountVault.updateCredentials(app, cur.id, bytes, deviceBound);
                    }
                    managedModels = 0;
                    managedDeviceBound = deviceBound;
                    if (owner == null) {
                        managedStatus = result;
                    } else {
                        JSONObject reply = activateAccountSync(app, saved, bytes, true);
                        String applied = reply.optBoolean("ok") && reply.optJSONObject("result") != null
                            ? reply.optJSONObject("result").optString("state", "unavailable") : "unavailable";
                        boolean ok = result.equals(applied) || ("stored_offline".equals(result) && "verifying".equals(applied));
                        if (!ok) {
                            managedAccountNative(ACCOUNT_CLEAR, null);
                            managedStatus = "unavailable";
                            managedDeviceBound = false;
                            result = "unavailable";
                        } else {
                            managedStatus = applied;
                            result = applied;
                        }
                    }
                    if (deviceBound && ("stored_offline".equals(result) || "verifying".equals(result))) {
                        result = result + ":bound";
                    }
                }
            } catch (Exception | LinkageError e) {
                result = "unavailable";
            } finally {
                if (bytes != null) Arrays.fill(bytes, (byte) 0);
            }
            String report = result;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void switchManagedAccount(Context context, String accountId, boolean forceCancel, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            byte[] creds = null;
            JSONObject out;
            try {
                ManagedAccountVault.AccountRecord target = ManagedAccountVault.getAccount(app, accountId);
                if (target == null) {
                    out = new JSONObject().put("ok", false).put("error_code", "not_found");
                } else if (owner != null) {
                    creds = ManagedAccountVault.loadCredentials(app, accountId);
                    out = activateAccountSync(app, target, creds, forceCancel);
                    if (out.optBoolean("ok")) {
                        ManagedAccountVault.setActiveAccount(app, accountId);
                        JSONObject res = out.optJSONObject("result");
                        managedStatus = res != null ? res.optString("state", "verifying") : "verifying";
                        managedDeviceBound = target.deviceBound;
                    }
                } else {
                    ManagedAccountVault.setActiveAccount(app, accountId);
                    managedStatus = "saved";
                    managedDeviceBound = target.deviceBound;
                    out = new JSONObject().put("ok", true);
                }
            } catch (Exception e) {
                out = new JSONObject();
                try { out.put("ok", false).put("error_code", "unavailable"); } catch (JSONException ignored) {}
            } finally {
                if (creds != null) Arrays.fill(creds, (byte) 0);
            }
            JSONObject report = out;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void deleteManagedAccount(Context context, String accountId, boolean forceCancel, Consumer<Boolean> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            boolean ok = false;
            try {
                ManagedAccountVault.AccountRecord target = ManagedAccountVault.getAccount(app, accountId);
                if (target != null) {
                    if (target.active && owner != null) {
                        JSONObject reply = sendControlSync("account.clear_active", new JSONObject().put("force_cancel", forceCancel));
                        if (!reply.optBoolean("ok") && "busy".equals(reply.optString("error_code"))) {
                            MAIN.post(() -> callback.accept(false));
                            return;
                        }
                    }
                    boolean[] wasActive = new boolean[1];
                    String nextActive = ManagedAccountVault.deleteAccount(app, accountId, wasActive);
                    if (wasActive[0]) {
                        if (nextActive != null && !nextActive.isEmpty() && owner != null) {
                            restoreManagedAccount(app);
                        } else {
                            managedStatus = ManagedAccountVault.exists(app) ? "saved" : "empty";
                            managedModels = 0;
                            managedDeviceBound = false;
                        }
                    }
                    ok = true;
                }
            } catch (Exception ignored) {}
            boolean report = ok;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void verifyManagedAccount(Context context, String accountId, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            byte[] creds = null;
            JSONObject out;
            try {
                creds = ManagedAccountVault.loadCredentials(app, accountId);
                JSONObject p = new JSONObject();
                p.put("account_id", accountId);
                p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
                out = sendControlSync("account.verify", p);
                if (out.optBoolean("ok") && out.optJSONObject("result") != null) {
                    JSONObject res = out.optJSONObject("result");
                    ManagedAccountVault.updateMetadata(app, accountId,
                        res.optString("state", "unverified"),
                        res.optInt("model_count", 0),
                        res.optBoolean("device_bound", false),
                        res.optString("last_error", ""),
                        res.optLong("verified_at_ms", System.currentTimeMillis()),
                        0);
                }
            } catch (Exception e) {
                out = new JSONObject();
                try { out.put("ok", false).put("error_code", "unavailable"); } catch (JSONException ignored) {}
            } finally {
                if (creds != null) Arrays.fill(creds, (byte) 0);
            }
            JSONObject report = out;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void updateListenPort(Context context, int port, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            JSONObject out;
            try {
                if (port < 1024 || port > 65535) {
                    out = new JSONObject().put("ok", false).put("error_code", "invalid_input");
                } else {
                    if (owner != null) {
                        out = sendControlSync("config.update_port", new JSONObject().put("port", port));
                        if (!out.optBoolean("ok")) {
                            JSONObject failed = out;
                            MAIN.post(() -> callback.accept(failed));
                            return;
                        }
                    } else {
                        out = new JSONObject().put("ok", true);
                    }
                    ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
                    cfg.listenPort = port;
                    ConfigVault.saveServiceConfig(app, cfg);
                }
            } catch (Exception e) {
                out = new JSONObject();
                try { out.put("ok", false).put("error_code", "runtime_error"); } catch (JSONException ignored) {}
            }
            JSONObject report = out;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void updateProxyConfig(Context context, ConfigVault.ProxySettings proxy, boolean forceCancel, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            byte[] creds = null;
            JSONObject out;
            try {
                if (owner != null) {
                    JSONObject p = new JSONObject();
                    p.put("proxy", proxy.toCoreJson(detectSystemProxy(app)));
                    p.put("force_cancel", forceCancel);
                    ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                    if (active != null) {
                        creds = ManagedAccountVault.loadCredentials(app, active.id);
                        p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
                    }
                    out = sendControlSync("config.update_proxy", p);
                    if (out.optBoolean("ok")) {
                        ConfigVault.saveProxy(app, proxy);
                    }
                } else {
                    ConfigVault.saveProxy(app, proxy);
                    out = new JSONObject().put("ok", true).put("result", proxy.toRedactedJson());
                }
            } catch (Exception e) {
                out = new JSONObject();
                try { out.put("ok", false).put("error_code", "proxy_config_error"); } catch (JSONException ignored) {}
            } finally {
                if (creds != null) Arrays.fill(creds, (byte) 0);
            }
            JSONObject report = out;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void refreshManagedAccount(Context context, Consumer<String> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            String result = managedStatus;
            if (owner != null) {
                if ("online_ready".equals(managedStatus) || "network_error".equals(managedStatus) || "rate_limited".equals(managedStatus)) {
                    managedStatus = managedAccountNative(ACCOUNT_REFRESH, null);
                    result = managedStatus;
                } else if (ManagedAccountVault.exists(app)) {
                    restoreManagedAccount(app);
                    result = managedStatus;
                }
            } else if (ManagedAccountVault.exists(app)) {
                result = "saved";
            }
            String report = result;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void clearManagedAccount(Context context, Consumer<String> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            if (owner != null) managedAccountNative(ACCOUNT_CLEAR, null);
            managedModels = 0;
            managedDeviceBound = false;
            try {
                ManagedAccountVault.clear(app);
                deleteRecursive(runtimeCacheDir(app));
                managedStatus = "empty";
            } catch (Exception e) {
                managedStatus = "clear_failed";
            }
            String result = managedStatus;
            MAIN.post(() -> callback.accept(result));
        });
    }

    static void managedAccountStatus(Context context, Consumer<String> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            if (owner != null) {
                managedStatus = parseStatusReply(managedAccountNative(ACCOUNT_STATUS, null));
                ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                if (active != null && !"empty".equals(managedStatus)) {
                    long verifiedMs = "online_ready".equals(managedStatus) ? System.currentTimeMillis() : 0;
                    ManagedAccountVault.updateMetadata(app, active.id, managedStatus, managedModels, managedDeviceBound, null, verifiedMs, 0);
                }
            }
            String result = managedStatus;
            if (owner == null && ManagedAccountVault.exists(app) &&
                ("empty".equals(result) || "mock_ready".equals(result) || "verifying".equals(result) ||
                 "online_ready".equals(result) || "network_error".equals(result) || "rate_limited".equals(result))) {
                result = "saved";
                managedModels = 0;
            }
            String report = result;
            MAIN.post(() -> callback.accept(report));
        });
    }

    private static void restoreManagedAccount(Context app) {
        ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
        if (active == null) {
            managedStatus = "empty";
            managedModels = 0;
            managedDeviceBound = false;
            return;
        }
        byte[] bytes = null;
        try {
            bytes = ManagedAccountVault.loadCredentials(app, active.id);
            managedModels = 0;
            String checkRaw = managedAccountNative(ACCOUNT_CHECK, bytes);
            managedDeviceBound = checkRaw != null && checkRaw.endsWith(" bound");
            JSONObject reply = activateAccountSync(app, active, bytes, true);
            if (reply.optBoolean("ok") && reply.optJSONObject("result") != null) {
                managedStatus = reply.optJSONObject("result").optString("state", "unavailable");
            } else {
                managedStatus = "unavailable";
            }
        } catch (Exception | LinkageError e) {
            managedStatus = "unavailable";
            managedModels = 0;
            managedDeviceBound = false;
        } finally {
            if (bytes != null) Arrays.fill(bytes, (byte) 0);
        }
    }

    private static void loadCore() {
        if (!loaded) {
            System.loadLibrary("ais");
            loaded = true;
        }
    }

    static void account(Context context, AccountAction action, Consumer<AccountVault.Session> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            AccountVault.Session session;
            try {
                long now = System.currentTimeMillis();
                if (action == AccountAction.SIGN_IN) AccountVault.signIn(app, now);
                if (action == AccountAction.CLEAR) AccountVault.remove(app);
                session = AccountVault.inspect(app, now);
            } catch (Exception e) {
                session = new AccountVault.Session(AccountVault.State.UNAVAILABLE, 0);
            }
            if (loaded) setFixtureSessionNative(session.expiresAt);
            AccountVault.Session result = session;
            MAIN.post(() -> callback.accept(result));
        });
    }

    static void diagnostics(Context context, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            JSONObject result;
            try {
                result = loaded ? readNativeReport() : new JSONObject();
                result.put("service", "ais-companion");
                result.put("state", state);
                if (!lastStartError.isEmpty()) result.put("last_error", lastStartError);
                if (!loaded) {
                    ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
                    result.put("version", app.getPackageManager().getPackageInfo(app.getPackageName(), 0).versionName);
                    result.put("mode", "offline-fixture");
                    result.put("abi", "not_loaded");
                    result.put("core_version", "not_loaded");
                    result.put("listen_port", cfg.listenPort);
                    result.put("base_url", "http://127.0.0.1:" + cfg.listenPort + "/v1");
                    result.put("spidermonkey", "not_started");
                    result.put("request_path", "none");
                    result.put("successful", 0);
                    result.put("failed", 0);
                    result.put("cancelled", 0);
                    result.put("active", false);
                    result.put("cleanup", "not_started");
                    result.put("account_state", ManagedAccountVault.exists(app) ? "saved" : "empty");
                    result.put("account_device_bound", managedDeviceBound);
                    result.put("online_models", 0);
                    result.put("proxy", ConfigVault.loadProxy(app).toRedactedJson());
                }
                result.put("android_sdk", Build.VERSION.SDK_INT);
                result.put("android_supported_abis", new JSONArray(Build.SUPPORTED_ABIS));
                result.put("android_process_pss_kib", Debug.getPss());
                Runtime rt = Runtime.getRuntime();
                result.put("android_java_heap_used_kib", (rt.totalMemory() - rt.freeMemory()) / 1024L);
                result.put("android_native_heap_kib", Debug.getNativeHeapAllocatedSize() / 1024L);
                result.put("android_thread_count", Thread.activeCount());
                result.put("android_fd_count", countOpenFileDescriptors());
                PowerManager pm = app.getSystemService(PowerManager.class);
                if (pm != null) {
                    result.put("android_doze_mode", pm.isDeviceIdleMode());
                    result.put("android_power_save", pm.isPowerSaveMode());
                }
                result.put("android_wakelock_active", wakeLockActive);
                result.put("android_wakelock_acquires", WAKELOCK_ACQUIRES.get());
                result.put("android_network_changes", NETWORK_CHANGES.get());
                result.put("android_doze_exits", DOZE_EXITS.get());
                result.put("android_task_removals", TASK_REMOVALS.get());
                result.put("android_service_recoveries", SERVICE_RECOVERIES.get());
                result.put("test_account", AccountVault.inspect(app, System.currentTimeMillis()).state.name().toLowerCase(Locale.ROOT));
            } catch (Exception | LinkageError e) {
                result = null;
            }
            JSONObject report = result;
            MAIN.post(() -> callback.accept(report));
        });
    }

    static void saveDiagnostics(Context context, Uri destination, String report, Consumer<Boolean> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            boolean saved = false;
            try (OutputStream output = app.getContentResolver().openOutputStream(destination, "wt")) {
                if (output == null) throw new IllegalStateException("Missing diagnostics output");
                output.write(report.getBytes(StandardCharsets.UTF_8));
                saved = true;
            } catch (Exception e) {
                saved = false;
            }
            boolean result = saved;
            MAIN.post(() -> callback.accept(result));
        });
    }

    private static JSONObject readNativeReport() throws JSONException {
        return new JSONObject(new String(diagnosticsNative(), StandardCharsets.UTF_8));
    }

    @Override public void onCreate() {
        super.onCreate();
        getSystemService(NotificationManager.class).createNotificationChannel(
            new NotificationChannel(CHANNEL, "AIS 本地服务", NotificationManager.IMPORTANCE_LOW));
        registerNetworkAndPowerMonitors();
    }

    private void registerNetworkAndPowerMonitors() {
        try {
            ConnectivityManager cm = getSystemService(ConnectivityManager.class);
            if (cm != null && networkCallback == null) {
                networkCallback = new ConnectivityManager.NetworkCallback() {
                    @Override public void onAvailable(Network network) {
                        handleSystemNetworkEvent(true, "android_network_available");
                    }
                    @Override public void onLost(Network network) {
                        boolean stillConnected = hasActiveNetwork(CompanionService.this);
                        handleSystemNetworkEvent(stillConnected, stillConnected ? "android_network_switched" : "android_network_lost");
                    }
                    @Override public void onCapabilitiesChanged(Network network, NetworkCapabilities caps) {
                        if (caps == null) return;
                        String sig = (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) ? "vpn:" : "")
                            + (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ? "wifi:" : "")
                            + (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) ? "cell:" : "")
                            + (caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) ? "val" : "unval");
                        if (!sig.equals(lastTransportSignature)) {
                            boolean hadPrev = !lastTransportSignature.isEmpty();
                            lastTransportSignature = sig;
                            if (hadPrev) {
                                handleSystemNetworkEvent(true, "android_transport_changed");
                            }
                        }
                    }
                    @Override public void onLinkPropertiesChanged(Network network, LinkProperties lp) {
                        String nextProxy = detectSystemProxy(CompanionService.this);
                        if (!nextProxy.equals(lastObservedSystemProxy)) {
                            lastObservedSystemProxy = nextProxy;
                            handleSystemNetworkEvent(hasActiveNetwork(CompanionService.this), "android_system_proxy_changed");
                        }
                    }
                };
                cm.registerDefaultNetworkCallback(networkCallback);
            }
        } catch (Exception ignored) {}

        try {
            if (powerReceiver == null) {
                powerReceiver = new BroadcastReceiver() {
                    @Override public void onReceive(Context ctx, Intent intent) {
                        if (intent == null) return;
                        String act = intent.getAction();
                        PowerManager pm = ctx.getSystemService(PowerManager.class);
                        if (PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED.equals(act)) {
                            if (pm != null && !pm.isDeviceIdleMode()) {
                                DOZE_EXITS.incrementAndGet();
                                handleSystemNetworkEvent(hasActiveNetwork(ctx), "android_doze_exit");
                            }
                        } else if (PowerManager.ACTION_POWER_SAVE_MODE_CHANGED.equals(act)) {
                            if (pm != null && !pm.isPowerSaveMode()) {
                                handleSystemNetworkEvent(hasActiveNetwork(ctx), "android_power_save_exit");
                            }
                        }
                    }
                };
                IntentFilter filter = new IntentFilter();
                filter.addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED);
                filter.addAction(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED);
                if (Build.VERSION.SDK_INT >= 33) {
                    registerReceiver(powerReceiver, filter, Context.RECEIVER_NOT_EXPORTED);
                } else {
                    registerReceiver(powerReceiver, filter);
                }
            }
        } catch (Exception ignored) {}
    }

    private void unregisterNetworkAndPowerMonitors() {
        if (networkCallback != null) {
            try {
                ConnectivityManager cm = getSystemService(ConnectivityManager.class);
                if (cm != null) cm.unregisterNetworkCallback(networkCallback);
            } catch (Exception ignored) {}
            networkCallback = null;
        }
        if (powerReceiver != null) {
            try { unregisterReceiver(powerReceiver); } catch (Exception ignored) {}
            powerReceiver = null;
        }
    }

    private static boolean hasActiveNetwork(Context context) {
        try {
            ConnectivityManager cm = context.getSystemService(ConnectivityManager.class);
            if (cm == null) return true;
            Network active = cm.getActiveNetwork();
            if (active == null) return false;
            NetworkCapabilities caps = cm.getNetworkCapabilities(active);
            return caps != null && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET);
        } catch (Exception ignored) {
            return true;
        }
    }

    private void handleSystemNetworkEvent(boolean available, String reason) {
        if (destroyed || owner != this || !loaded) return;
        NETWORK_CHANGES.incrementAndGet();
        final Context app = getApplicationContext();
        final String proxyHint = detectSystemProxy(app);
        WORKER.execute(() -> {
            if (destroyed || owner != this) return;
            runWithBoundedRecoveryWakeLock(app, "net-recover", () -> {
                try {
                    JSONObject p = new JSONObject();
                    p.put("available", available);
                    p.put("reason", reason);
                    p.put("system_proxy_hint", proxyHint);
                    JSONObject reply = sendControlSync("network.changed", p);
                    JSONObject res = reply.optJSONObject("result");
                    if (available && res != null && res.optBoolean("rebuild_recommended", false)) {
                        ConfigVault.ProxySettings proxyCfg = ConfigVault.loadProxy(app);
                        if ("system".equals(proxyCfg.mode)) {
                            ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                            if (active != null) {
                                byte[] creds = null;
                                try {
                                    creds = ManagedAccountVault.loadCredentials(app, active.id);
                                    JSONObject up = new JSONObject();
                                    up.put("proxy", proxyCfg.toCoreJson(proxyHint));
                                    up.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
                                    up.put("force_cancel", false);
                                    sendControlSync("config.update_proxy", up);
                                } catch (Exception ignored) {
                                } finally {
                                    if (creds != null) Arrays.fill(creds, (byte) 0);
                                }
                            }
                        }
                    }
                    syncLifecycleStateFromCore();
                } catch (Exception ignored) {}
            });
        });
    }

    private void syncLifecycleStateFromCore() {
        try {
            JSONObject stReply = sendControlSync("service.status", null);
            JSONObject res = stReply.optJSONObject("result");
            if (res == null) return;
            String coreState = res.optString("service_state", res.optString("state", "running"));
            if ("reauth_required".equals(coreState)) {
                update("reauth_required", "账户需要重新认证，请重新导入凭据");
            } else if ("network_recovering".equals(coreState)) {
                update("network_recovering", "网络变化，正在恢复连接…");
            } else if ("runtime_recovering".equals(coreState)) {
                update("runtime_recovering", "正在恢复核心运行时…");
            } else if ("running".equals(coreState)) {
                update("running", "本地服务运行中");
            }
        } catch (Exception ignored) {}
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        final boolean recovery = intent == null;
        final String action = recovery ? START : intent.getAction();
        final long gen = SERVICE_GEN.incrementAndGet();
        startForeground(41891, notification(state, status));
        WORKER.execute(() -> {
            if (destroyed || SERVICE_GEN.get() != gen) return;
            if (START.equals(action)) {
                if (recovery) SERVICE_RECOVERIES.incrementAndGet();
                if (startOffline(recovery, gen)) return;
            } else {
                saveRestore(false);
                update("stopping", "正在停止服务并等待资源回收…");
                stopOffline();
                lastStartError = "";
                update("stopped", "服务已停止");
                if (FORGET.equals(action)) {
                    try {
                        PairingVault.remove(this);
                        update("stopped", "配对密钥已删除");
                    } catch (Exception e) {
                        lastStartError = "pairing_clear_failed";
                        update("stopped", "配对密钥删除失败，请重试。");
                    }
                }
            }
            stopSelf(startId);
        });
        return START.equals(action) ? START_STICKY : START_NOT_STICKY;
    }

    private boolean startOffline(boolean recovery, long gen) {
        if (recovery && !wasRunning(this)) return false;
        // Strict idempotency: if already running on this service instance, do not
        // disrupt active requests or recreate the account runtime.
        if (owner == this && isRunningLikeState(state)) {
            saveRestore(true);
            refreshForegroundNotification(state, status);
            return true;
        }
        saveRestore(false);
        getSharedPreferences("companion-service", MODE_PRIVATE).edit().putBoolean("boot_recovery_deferred", false).apply();
        lastStartError = "";
        update("starting", recovery ? "正在恢复本地服务…" : "正在启动伴侣核心…");
        try {
            loadCore();
        } catch (LinkageError | SecurityException e) {
            lastStartError = "native_load_failed";
            update("fatal_error", "无法加载此设备的原生核心。请检查安装包 ABI。");
            return false;
        }
        String key;
        try {
            key = PairingVault.getOrCreate(this);
        } catch (Exception e) {
            lastStartError = "pairing_unavailable";
            update("fatal_error", "无法读取配对密钥，请删除配对密钥后重试。");
            return false;
        }
        if (destroyed || SERVICE_GEN.get() != gen) return false;
        AccountVault.Session session = AccountVault.inspect(this, System.currentTimeMillis());
        String cacheDir = runtimeCacheDir(this).getAbsolutePath();
        ConfigVault.ServiceConfig svcCfg = ConfigVault.loadServiceConfig(this);
        ConfigVault.ProxySettings proxyCfg = ConfigVault.loadProxy(this);
        String systemProxy = detectSystemProxy(this);
        lastObservedSystemProxy = systemProxy;
        int startRes;
        try {
            JSONObject cfg = new JSONObject();
            cfg.put("pairingKey", key);
            cfg.put("listenPort", svcCfg.listenPort);
            cfg.put("fixtureSessionExpiry", session.expiresAt);
            cfg.put("cacheDir", cacheDir);
            cfg.put("proxyConfig", proxyCfg.toCoreJson(systemProxy));
            cfg.put("maxQueueSize", svcCfg.queueMaxSize);
            cfg.put("queueTimeoutMs", (long) svcCfg.queueTimeoutSec * 1000L);
            startRes = startConfigNative(cfg.toString());
        } catch (Exception | LinkageError e) {
            startRes = startNative(key, session.expiresAt, cacheDir, systemProxy);
        }
        if (startRes != 0) {
            try { lastStartError = readNativeReport().optString("last_error", "core_initialization_failed"); }
            catch (JSONException e) { lastStartError = "core_initialization_failed"; }
            update("fatal_error", "port_unavailable".equals(lastStartError)
                ? "本地端口 " + svcCfg.listenPort + " 已被占用，请关闭占用程序或更换端口后重试。"
                : "proxy_config_error".equals(lastStartError)
                    ? "代理配置无效，请检查网络配置后重试。"
                    : "核心初始化失败，请导出诊断报告。");
            return false;
        }
        if (destroyed || SERVICE_GEN.get() != gen) {
            stopNative();
            return false;
        }
        owner = this;
        runWithBoundedRecoveryWakeLock(getApplicationContext(), "startup-restore", () -> restoreManagedAccount(this));
        saveRestore(true);
        if ("expired".equals(managedStatus) || "restricted".equals(managedStatus)) {
            update("reauth_required", "账户需要重新认证，请重新导入凭据");
        } else {
            update("running", "本地服务运行中");
        }
        return true;
    }

    private static void stopOffline() {
        if (owner != null) stopNative();
        owner = null;
        managedModels = 0;
    }

    private void refreshForegroundNotification(String nextState, String message) {
        MAIN.post(() -> {
            if (destroyed) return;
            try {
                NotificationManager nm = getSystemService(NotificationManager.class);
                if (nm != null) nm.notify(41891, notification(nextState, message));
            } catch (Exception ignored) {}
        });
    }

    private Notification notification(String curState, String curMessage) {
        int immutable = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), immutable);
        PendingIntent stop = PendingIntent.getService(this, 1,
            new Intent(this, CompanionService.class).setAction(STOP), immutable);
        String body = "本地服务已启用，酒馆可连接本机端口 " + currentPort(this);
        if ("network_recovering".equals(curState)) body = "检测到网络变化，正在恢复连接…";
        else if ("runtime_recovering".equals(curState)) body = "正在恢复核心运行时…";
        else if ("reauth_required".equals(curState)) body = "账户会话已失效，请打开伴侣重新导入凭据";
        else if ("starting".equals(curState)) body = "正在启动本地服务…";
        else if (curMessage != null && !curMessage.isEmpty() && !"本地服务运行中".equals(curMessage)) body = curMessage;
        return new Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_dialog_info)
            .setContentTitle("AIS 本地伴侣").setContentText(body)
            .setContentIntent(open).setOngoing(true)
            .addAction(new Notification.Action.Builder(null, "停止", stop).build())
            .build();
    }

    @Override public void onTaskRemoved(Intent rootIntent) {
        TASK_REMOVALS.incrementAndGet();
        // Keep foreground service running per android:stopWithTask="false" when user swipes away task.
        super.onTaskRemoved(rootIntent);
    }

    @Override public void onDestroy() {
        destroyed = true;
        unregisterNetworkAndPowerMonitors();
        WORKER.execute(() -> {
            if (owner == this) {
                stopOffline();
                update("stopped", "服务已停止，重新启动可恢复连接。");
            }
        });
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return localBinder; }
}
