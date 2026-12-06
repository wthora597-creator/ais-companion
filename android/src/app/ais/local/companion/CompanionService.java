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
import android.os.SystemClock;
import android.util.Base64;
import dalvik.system.BaseDexClassLoader;
import java.io.File;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.TimeZone;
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
    private static final ExecutorService CONTROL_FAST = Executors.newFixedThreadPool(2);
    private static final ExecutorService NETWORK = Executors.newFixedThreadPool(2);
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final CopyOnWriteArrayList<Runnable> LISTENERS = new CopyOnWriteArrayList<>();
    private static final CopyOnWriteArrayList<Consumer<JSONObject>> EVENT_LISTENERS = new CopyOnWriteArrayList<>();
    static volatile String status = "服务已停止";
    static volatile String state = "stopped";
    private static String lastStartError = "";
    private static volatile boolean loaded;
    private static volatile CompanionService owner;
    private static volatile CompanionService startingOwner;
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
    private PowerManager.WakeLock networkRecoveryWakeLock;
    private long networkRecoveryDeadline;
    private long pendingRecoverySequence;
    private final Runnable pollLifecycle = () -> CONTROL_FAST.execute(this::syncLifecycleStateFromCore);
    private final IBinder localBinder = new LocalBinder();

    public final class LocalBinder extends Binder {
        public CompanionService getService() { return CompanionService.this; }
    }

    private static native int startConfigNative(byte[] configJson);
    private static native void setFixtureSessionNative(long expiresAtMillis);
    private static native void stopNative();
    private static native byte[] diagnosticsNative();
    private static native byte[] controlNative(byte[] input);
    private static native byte[] pollEventsNative();
    private static native String managedAccountNative(int action, byte[] data);
    private static final int ACCOUNT_CHECK = 0, ACCOUNT_LOAD = 1, ACCOUNT_CLEAR = 2, ACCOUNT_STATUS = 3, ACCOUNT_REFRESH = 4;

    private static <T> void postCallback(Consumer<T> callback, T value) {
        if (callback != null) MAIN.post(() -> callback.accept(value));
    }

    static void listen(Runnable listener) { if (listener != null) LISTENERS.add(listener); }
    static void unlisten(Runnable listener) { if (listener != null) LISTENERS.remove(listener); }
    static void addControlEventListener(Consumer<JSONObject> listener) { if (listener != null) EVENT_LISTENERS.add(listener); }
    static void removeControlEventListener(Consumer<JSONObject> listener) { if (listener != null) EVENT_LISTENERS.remove(listener); }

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
                            if (pi != null) {
                                String endpoint = systemProxyEndpoint(pi.getHost(), Integer.toString(pi.getPort()));
                                if (!endpoint.isEmpty()) return endpoint;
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
        return systemProxyEndpoint(host, port);
    }

    private static String systemProxyEndpoint(String host, String port) {
        if (host == null || port == null || !port.trim().matches("[0-9]{1,5}")) return "";
        int number = Integer.parseInt(port.trim());
        if (number < 1 || number > 65535) return "";
        String address = host.trim();
        if (address.startsWith("[") && address.endsWith("]")) {
            address = address.substring(1, address.length() - 1);
            if (address.indexOf(':') < 0) return "";
        }
        if (address.indexOf(':') >= 0) {
            int zone = address.indexOf('%');
            if (zone >= 0) {
                String scope = address.substring(zone + 1);
                if (!scope.matches("[A-Za-z0-9_.~-]+")) return "";
                address = address.substring(0, zone) + "%25" + scope;
            }
            address = "[" + address + "]";
        } else if (!address.matches("[A-Za-z0-9_.-]+")) {
            return "";
        }
        try {
            java.net.URI endpoint = new java.net.URI("http://" + address + ":" + number);
            return endpoint.getHost() != null ? endpoint.toString() : "";
        } catch (java.net.URISyntaxException e) {
            return "";
        }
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

    static void requestStop(Context context) {
        Context app = context.getApplicationContext();
        MAIN.post(() -> {
            if ("stopping".equals(state)) return;
            long gen = SERVICE_GEN.incrementAndGet();
            app.getSharedPreferences("companion-service", MODE_PRIVATE).edit()
                .putBoolean("restore", false).putBoolean("boot_recovery_deferred", false).commit();
            CompanionService service = owner != null ? owner : startingOwner;
            if (service == null || service.destroyed) {
                app.stopService(new Intent(app, CompanionService.class));
                return;
            }
            service.stopStartedService(gen, 0, false);
        });
    }

    private void stopStartedService(long gen, int startId, boolean forgetPairing) {
        if (!"stopping".equals(state)) update("stopping", "正在停止服务并等待资源回收…");
        // Queue the accepted stop before any later start, even if that start supersedes its UI result.
        WORKER.execute(() -> {
            saveRestore(false);
            if (owner == this) stopOffline();
            if (startingOwner == this) startingOwner = null;
            lastStartError = "";
            String message = "服务已停止";
            if (forgetPairing) {
                try {
                    PairingVault.remove(this);
                    message = "配对密钥已删除";
                } catch (Exception e) {
                    lastStartError = "pairing_clear_failed";
                    message = "配对密钥删除失败，请重试。";
                }
            }
            final String stoppedMessage = message;
            MAIN.post(() -> {
                if (SERVICE_GEN.get() != gen) return;
                if (!destroyed) stopForeground(STOP_FOREGROUND_REMOVE);
                update("stopped", stoppedMessage);
                if (!destroyed) {
                    if (startId == 0) stopSelf();
                    else stopSelf(startId);
                }
            });
        });
    }

    private void saveRestore(boolean restore) {
        android.content.SharedPreferences.Editor editor =
            getSharedPreferences("companion-service", MODE_PRIVATE).edit().putBoolean("restore", restore);
        if (!restore) editor.putBoolean("boot_recovery_deferred", false);
        editor.commit();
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
        ExecutorService executor;
        switch (method) {
        case "account.verify":
        case "config.test_proxy":
        case "service.health_check":
        case "update.check":
            executor = NETWORK;
            break;
        case "service.status":
        case "events.status":
        case "queue.status":
        case "queue.cancel_active":
        case "queue.cancel_queued":
        case "models.list":
        case "history.list":
        case "errors.catalog":
        case "errors.explain":
        case "diagnostics.export":
        case "update.status":
        case "update.cancel":
            executor = CONTROL_FAST;
            break;
        default:
            executor = WORKER;
        }
        executor.execute(() -> {
            JSONObject res = sendControlSync(method, params);
            postCallback(callback, res);
        });
    }

    static void getServiceStatus(Context context, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        CONTROL_FAST.execute(() -> {
            JSONObject reply;
            if (owner != null) {
                reply = sendControlSync("service.status", null);
            } else {
                reply = new JSONObject();
                try {
                    ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
                    ConfigVault.ProxySettings proxy = ConfigVault.loadProxy(app);
                    ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                    JSONObject result = new JSONObject();
                    result.put("state", state);
                    result.put("service_state", state);
                    result.put("listen_port", cfg.listenPort);
                    result.put("base_url", "http://127.0.0.1:" + cfg.listenPort + "/v1");
                    result.put("latest_event_seq", 0);
                    result.put("dropped_events", 0);
                    result.put("proxy", proxy.toRedactedJson());
                    JSONObject acctObj = new JSONObject();
                    acctObj.put("account_id", active != null && active.id != null ? active.id : "");
                    acctObj.put("display_name", active != null && active.displayName != null ? active.displayName : "");
                    acctObj.put("state", ManagedAccountVault.exists(app) ? "saved" : "empty");
                    acctObj.put("device_bound", managedDeviceBound);
                    acctObj.put("model_count", 0);
                    acctObj.put("online", false);
                    result.put("account", acctObj);
                    result.put("update", cfg.updateConfigForCore().put("state", "idle"));
                    reply.put("ok", true);
                    reply.put("result", result);
                } catch (Exception e) {
                    try { reply.put("ok", false).put("error_code", "runtime_error"); } catch (JSONException ignored) {}
                }
            }
            postCallback(callback, reply);
        });
    }

    static void saveServiceConfig(Context app, String method, Consumer<ConfigVault.ServiceConfig> change,
                                  Consumer<JSONObject> callback) {
        WORKER.execute(() -> {
            JSONObject reply;
            try {
                ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
                change.accept(cfg);
                ConfigVault.saveServiceConfig(app, cfg);
                JSONObject params = "update.config".equals(method) ? cfg.updateConfigForCore() :
                    new JSONObject().put("max_queue_size", cfg.queueMaxSize)
                        .put("queue_timeout_ms", (long) cfg.queueTimeoutSec * 1000L);
                reply = owner != null ? sendControlSync(method, params) :
                    new JSONObject().put("ok", true).put("result", params);
            } catch (Exception e) {
                reply = new JSONObject();
                try { reply.put("ok", false).put("error_code", "config_save_failed"); }
                catch (JSONException ignored) {}
            }
            postCallback(callback, reply);
        });
    }

    static void pollControlEvents(Consumer<JSONArray> callback) {
        CONTROL_FAST.execute(() -> {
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
            postCallback(callback, events);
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
            postCallback(callback, result);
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
            postCallback(callback, out);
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
                            postCallback(callback, false);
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
            postCallback(callback, ok);
        });
    }

    static void verifyManagedAccount(Context context, String accountId, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        CompanionService requestOwner = owner;
        long generation = SERVICE_GEN.get();
        NETWORK.execute(() -> {
            byte[] creds = null;
            JSONObject out;
            try {
                creds = ManagedAccountVault.loadCredentials(app, accountId);
                JSONObject p = new JSONObject();
                p.put("account_id", accountId);
                p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
                out = sendControlSync("account.verify", p);
                if ((requestOwner != null && requestOwner.destroyed) || requestOwner != owner || generation != SERVICE_GEN.get()) {
                    out = new JSONObject().put("ok", false).put("error_code", "cancelled");
                } else if (out.optBoolean("ok") && out.optJSONObject("result") != null) {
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
            postCallback(callback, out);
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
                            postCallback(callback, out);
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
            postCallback(callback, out);
        });
    }

    static void updateProxyConfig(Context context, ConfigVault.ProxySettings proxy, boolean forceCancel, Consumer<JSONObject> callback) {
        updateProxyConfig(context, proxy, forceCancel, false, callback);
    }

    static void updateProxyConfig(Context context, ConfigVault.ProxySettings proxy, boolean forceCancel,
                                  boolean preserveExistingCredentials, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        WORKER.execute(() -> {
            byte[] creds = null;
            JSONObject out;
            try {
                ConfigVault.ProxySettings effective = proxy != null ? proxy.copy() : new ConfigVault.ProxySettings();
                if (preserveExistingCredentials &&
                        ("http".equalsIgnoreCase(effective.mode) || "socks5".equalsIgnoreCase(effective.mode)) &&
                        (effective.password == null || effective.password.isEmpty())) {
                    ConfigVault.ProxySettings saved = ConfigVault.loadProxy(app);
                    if (!saved.loadFailed) {
                        if (effective.username == null || effective.username.isEmpty()) effective.username = saved.username;
                        effective.password = saved.password;
                    }
                }
                if (owner != null) {
                    JSONObject p = new JSONObject();
                    p.put("proxy", effective.toCoreJson(detectSystemProxy(app)));
                    p.put("force_cancel", forceCancel);
                    ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                    if (active != null) {
                        creds = ManagedAccountVault.loadCredentials(app, active.id);
                        p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
                    }
                    out = sendControlSync("config.update_proxy", p);
                    if (out.optBoolean("ok")) {
                        ConfigVault.saveProxy(app, effective);
                    }
                } else {
                    out = sendControlSync("config.validate_proxy",
                        new JSONObject().put("proxy", effective.toCoreJson(detectSystemProxy(app))));
                    if (out.optBoolean("ok")) ConfigVault.saveProxy(app, effective);
                }
            } catch (Exception e) {
                out = new JSONObject();
                try { out.put("ok", false).put("error_code", "proxy_config_error"); } catch (JSONException ignored) {}
            } finally {
                if (creds != null) Arrays.fill(creds, (byte) 0);
            }
            postCallback(callback, out);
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
            postCallback(callback, result);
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
            postCallback(callback, managedStatus);
        });
    }

    static void managedAccountStatus(Context context, Consumer<String> callback) {
        Context app = context.getApplicationContext();
        CONTROL_FAST.execute(() -> {
            if (owner != null) {
                String nextState = parseStatusReply(managedAccountNative(ACCOUNT_STATUS, null));
                managedStatus = nextState;
                ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
                if (active != null && !"empty".equals(nextState) &&
                        (!nextState.equals(active.state) || active.modelCount != managedModels || active.deviceBound != managedDeviceBound)) {
                    long verifiedMs = "online_ready".equals(nextState) && !"online_ready".equals(active.state)
                        ? System.currentTimeMillis() : 0;
                    ManagedAccountVault.updateMetadata(app, active.id, nextState, managedModels, managedDeviceBound, null, verifiedMs, 0);
                }
            }
            String result = managedStatus;
            if (owner == null && ManagedAccountVault.exists(app) &&
                ("empty".equals(result) || "mock_ready".equals(result) || "verifying".equals(result) ||
                 "online_ready".equals(result) || "network_error".equals(result) || "rate_limited".equals(result))) {
                result = "saved";
                managedModels = 0;
            }
            postCallback(callback, result);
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

    private static synchronized void loadCore() {
        if (!loaded) {
            ClassLoader loader = CompanionService.class.getClassLoader();
            if (Build.SUPPORTED_ABIS.length != 0 && Build.SUPPORTED_ABIS[0].startsWith("x86") &&
                    loader instanceof BaseDexClassLoader) {
                String library = ((BaseDexClassLoader) loader).findLibrary("ais");
                if (library != null && (library.contains("/lib/arm64/") || library.contains("/lib/arm64-v8a/"))) {
                    throw new UnsatisfiedLinkError("This x86 device requires an x86 build of the companion core.");
                }
            }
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
            postCallback(callback, session);
        });
    }

    static void diagnostics(Context context, Consumer<JSONObject> callback) {
        Context app = context.getApplicationContext();
        CONTROL_FAST.execute(() -> {
            JSONObject result;
            try {
                result = loaded ? readNativeReport() : new JSONObject();
                result.put("service", "ais-companion");
                if (owner == null || !result.has("state")) result.put("state", state);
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
                result.put("android_wakelock_active", wakeLockActive ||
                    (owner != null && owner.networkRecoveryDeadline > SystemClock.elapsedRealtime()));
                result.put("android_wakelock_acquires", WAKELOCK_ACQUIRES.get());
                result.put("android_network_changes", NETWORK_CHANGES.get());
                result.put("android_doze_exits", DOZE_EXITS.get());
                result.put("android_task_removals", TASK_REMOVALS.get());
                result.put("android_service_recoveries", SERVICE_RECOVERIES.get());
                result.put("test_account", AccountVault.inspect(app, System.currentTimeMillis()).state.name().toLowerCase(Locale.ROOT));
            } catch (Exception | LinkageError e) {
                result = null;
            }
            postCallback(callback, result);
        });
    }

    static void saveDiagnostics(Context context, Uri destination, String report, Consumer<Boolean> callback) {
        Context app = context.getApplicationContext();
        CONTROL_FAST.execute(() -> {
            boolean saved = false;
            try (OutputStream output = app.getContentResolver().openOutputStream(destination, "wt")) {
                if (output == null) throw new IllegalStateException("Missing diagnostics output");
                output.write(report.getBytes(StandardCharsets.UTF_8));
                saved = true;
            } catch (Exception e) {
                saved = false;
            }
            postCallback(callback, saved);
        });
    }

    private static JSONObject readNativeReport() throws JSONException {
        byte[] raw = diagnosticsNative();
        if (raw == null || raw.length == 0) return new JSONObject();
        return new JSONObject(new String(raw, StandardCharsets.UTF_8));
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
                                boolean netUp = hasActiveNetwork(CompanionService.this) &&
                                    caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET);
                                handleSystemNetworkEvent(netUp, "android_transport_changed");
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
            try {
                if (available) acquireNetworkRecoveryWakeLock();
                JSONObject p = new JSONObject();
                p.put("available", available);
                p.put("reason", reason);
                p.put("system_proxy_hint", proxyHint);
                JSONObject res = sendControlSync("network.changed", p).optJSONObject("result");
                pendingRecoverySequence = available && res != null ? res.optLong("sequence", 0) : 0;
                if (pendingRecoverySequence == 0) releaseNetworkRecoveryWakeLock();
            } catch (Exception ignored) {
                releaseNetworkRecoveryWakeLock();
            }
        });
    }

    private void acquireNetworkRecoveryWakeLock() {
        try {
            if (networkRecoveryWakeLock == null) {
                PowerManager pm = getSystemService(PowerManager.class);
                if (pm == null) return;
                networkRecoveryWakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "ais-companion:net-recover");
                networkRecoveryWakeLock.setReferenceCounted(false);
            }
            networkRecoveryWakeLock.acquire(20_000L);
            networkRecoveryDeadline = SystemClock.elapsedRealtime() + 20_000L;
            WAKELOCK_ACQUIRES.incrementAndGet();
        } catch (RuntimeException ignored) {}
    }

    private void releaseNetworkRecoveryWakeLock() {
        if (networkRecoveryWakeLock != null && networkRecoveryWakeLock.isHeld()) {
            networkRecoveryWakeLock.release();
        }
        networkRecoveryDeadline = 0;
    }

    private void syncLifecycleStateFromCore() {
        if (destroyed || owner != this || "stopping".equals(state)) return;
        long generation = SERVICE_GEN.get();
        try {
            JSONObject res = sendControlSync("service.status", null).optJSONObject("result");
            if (res != null && generation == SERVICE_GEN.get() && !"stopping".equals(state)) {
                String coreState = res.optString("service_state", state);
                if (!coreState.equals(state)) {
                    MAIN.post(() -> {
                        if (destroyed || owner != this || generation != SERVICE_GEN.get() || "stopping".equals(state)) return;
                        switch (coreState) {
                        case "reauth_required": update(coreState, "账户需要重新认证，请重新导入凭据"); break;
                        case "network_recovering": update(coreState, "网络变化，正在恢复连接…"); break;
                        case "runtime_recovering": update(coreState, "正在恢复核心运行时…"); break;
                        case "running": update(coreState, "本地服务运行中"); break;
                        }
                    });
                }
                JSONObject recovery = res.optJSONObject("recovery");
                if (pendingRecoverySequence != 0 && recovery != null &&
                        recovery.optLong("completed_sequence", 0) >= pendingRecoverySequence &&
                        !recovery.optBoolean("in_progress")) {
                    boolean retry = recovery.optBoolean("network_available") &&
                        recovery.optBoolean("rebuild_recommended") && !rebuildAfterProxyChange();
                    if (!retry) {
                        pendingRecoverySequence = 0;
                        releaseNetworkRecoveryWakeLock();
                    }
                }
            }
            if (!EVENT_LISTENERS.isEmpty() && loaded && !destroyed && owner == this) {
                byte[] rawEvents = pollEventsNative();
                if (rawEvents != null && rawEvents.length > 2) {
                    try {
                        JSONArray arr = new JSONArray(new String(rawEvents, StandardCharsets.UTF_8));
                        if (arr.length() > 0) {
                            MAIN.post(() -> {
                                for (int i = 0; i < arr.length(); i++) {
                                    JSONObject evt = arr.optJSONObject(i);
                                    if (evt == null) continue;
                                    for (Consumer<JSONObject> listener : EVENT_LISTENERS) {
                                        try { listener.accept(evt); } catch (Exception ignored) {}
                                    }
                                }
                            });
                        }
                    } catch (Exception ignored) {}
                }
            }
        } finally {
            if (networkRecoveryDeadline != 0 && SystemClock.elapsedRealtime() >= networkRecoveryDeadline) {
                releaseNetworkRecoveryWakeLock();
            }
            if (!destroyed && owner == this && !"stopping".equals(state)) {
                MAIN.postDelayed(pollLifecycle, 1000);
            }
        }
    }

    private boolean rebuildAfterProxyChange() {
        Context app = getApplicationContext();
        ConfigVault.ProxySettings cfg = ConfigVault.loadProxy(app);
        ManagedAccountVault.AccountRecord active = ManagedAccountVault.getActiveAccount(app);
        if (!"system".equals(cfg.mode) || active == null) return true;
        byte[] creds = null;
        try {
            creds = ManagedAccountVault.loadCredentials(app, active.id);
            JSONObject p = new JSONObject();
            p.put("proxy", cfg.toCoreJson(detectSystemProxy(app)));
            p.put("credentials_base64", Base64.encodeToString(creds, Base64.NO_WRAP));
            p.put("force_cancel", false);
            return !"busy".equals(sendControlSync("config.update_proxy", p).optString("error_code"));
        } catch (Exception ignored) {
            return true;
        } finally {
            if (creds != null) Arrays.fill(creds, (byte) 0);
        }
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        final boolean recovery = intent == null;
        final String action = recovery ? START : intent.getAction();
        final long gen = SERVICE_GEN.incrementAndGet();
        if (recovery && !wasRunning(this)) {
            stopSelf(startId);
            return START_NOT_STICKY;
        }
        try {
            String initState = START.equals(action) && owner != this ? "starting" : state;
            String initMsg = START.equals(action) && owner != this
                ? (recovery ? "正在恢复本地服务…" : "正在启动伴侣核心…") : status;
            startForeground(41891, notification(initState, initMsg));
        } catch (RuntimeException e) {
            if (START.equals(action) && wasRunning(this)) {
                getSharedPreferences("companion-service", MODE_PRIVATE).edit()
                    .putBoolean("boot_recovery_deferred", true).commit();
            }
            stopSelf(startId);
            return START_NOT_STICKY;
        }
        if (!START.equals(action)) {
            stopStartedService(gen, startId, FORGET.equals(action));
            return START_NOT_STICKY;
        }
        if (owner != this) startingOwner = this;
        WORKER.execute(() -> {
            if (destroyed || SERVICE_GEN.get() != gen) return;
            if (recovery) SERVICE_RECOVERIES.incrementAndGet();
            if (!startOffline(recovery, gen) && SERVICE_GEN.get() == gen) {
                if (startingOwner == this) startingOwner = null;
                MAIN.post(() -> {
                    if (!destroyed && owner != this) {
                        try { stopForeground(STOP_FOREGROUND_REMOVE); } catch (Exception ignored) {}
                    }
                    stopSelf(startId);
                });
            }
        });
        return START_STICKY;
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
        byte[] payload = null;
        try {
            JSONObject cfg = new JSONObject();
            cfg.put("pairingKey", key);
            cfg.put("listenPort", svcCfg.listenPort);
            cfg.put("fixtureSessionExpiry", session.expiresAt);
            cfg.put("cacheDir", cacheDir);
            cfg.put("proxyConfig", proxyCfg.toCoreJson(systemProxy));
            cfg.put("locale", Locale.getDefault().toLanguageTag());
            cfg.put("timezone", TimeZone.getDefault().getID());
            cfg.put("updateConfig", svcCfg.updateConfigForCore());
            cfg.put("maxQueueSize", svcCfg.queueMaxSize);
            cfg.put("queueTimeoutMs", (long) svcCfg.queueTimeoutSec * 1000L);
            payload = cfg.toString().getBytes(StandardCharsets.UTF_8);
            startRes = startConfigNative(payload);
        } catch (JSONException | LinkageError e) {
            lastStartError = "core_initialization_failed";
            update("fatal_error", "核心初始化失败，请导出诊断报告。");
            return false;
        } finally {
            if (payload != null) Arrays.fill(payload, (byte) 0);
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
        startingOwner = null;
        MAIN.post(pollLifecycle);
        runWithBoundedRecoveryWakeLock(getApplicationContext(), "startup-restore", () -> restoreManagedAccount(this));
        if (destroyed || SERVICE_GEN.get() != gen) return false;
        getSharedPreferences("companion-service", MODE_PRIVATE).edit()
            .putBoolean("boot_recovery_deferred", false).putBoolean("restore", true).commit();
        if ("expired".equals(managedStatus) || "restricted".equals(managedStatus)) {
            update("reauth_required", "账户需要重新认证，请重新导入凭据");
        } else {
            update("running", "本地服务运行中");
        }
        return true;
    }

    private static void stopOffline() {
        CompanionService service = owner;
        owner = null;
        if (service != null) {
            MAIN.removeCallbacks(service.pollLifecycle);
            service.releaseNetworkRecoveryWakeLock();
            stopNative();
        }
        managedModels = 0;
    }

    private void refreshForegroundNotification(String nextState, String message) {
        MAIN.post(() -> {
            if (destroyed || owner != this) return;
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
        int smallIcon = getResources().getIdentifier("ic_stat_ais_bloom", "drawable", getPackageName());
        if (smallIcon == 0) smallIcon = android.R.drawable.ic_dialog_info;
        return new Notification.Builder(this, CHANNEL)
            .setSmallIcon(smallIcon)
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
            } else if (startingOwner == this) {
                startingOwner = null;
                if ("starting".equals(state)) update("stopped", "启动已中断，可以重新启动。");
            }
        });
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return localBinder; }
}
