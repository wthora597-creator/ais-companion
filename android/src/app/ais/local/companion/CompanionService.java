package app.ais.local.companion;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.Debug;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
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
    private static CompanionService owner;
    private volatile boolean destroyed;

    private static native int startNative(String key, long expiresAtMillis);
    private static native void setFixtureSessionNative(long expiresAtMillis);
    private static native void stopNative();
    private static native byte[] diagnosticsNative();

    static void listen(Runnable listener) { LISTENERS.add(listener); }
    static void unlisten(Runnable listener) { LISTENERS.remove(listener); }

    static void update(String nextState, String message) {
        state = nextState;
        status = message;
        MAIN.post(() -> { for (Runnable listener : LISTENERS) listener.run(); });
    }

    static boolean wasRunning(Context context) {
        return context.getSharedPreferences("companion-service", MODE_PRIVATE).getBoolean("restore", false);
    }

    private void saveRestore(boolean restore) {
        getSharedPreferences("companion-service", MODE_PRIVATE).edit().putBoolean("restore", restore).commit();
    }

    enum AccountAction { READ, SIGN_IN, CLEAR }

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
                    result.put("version", app.getPackageManager().getPackageInfo(app.getPackageName(), 0).versionName);
                    result.put("mode", "offline-fixture");
                    result.put("abi", "not_loaded");
                    result.put("core_version", "not_loaded");
                    result.put("spidermonkey", "not_started");
                    result.put("request_path", "none");
                    result.put("successful", 0);
                    result.put("failed", 0);
                    result.put("cancelled", 0);
                    result.put("active", false);
                    result.put("cleanup", "not_started");
                }
                result.put("android_sdk", Build.VERSION.SDK_INT);
                result.put("android_supported_abis", new JSONArray(Build.SUPPORTED_ABIS));
                result.put("android_process_pss_kib", Debug.getPss());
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
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        final boolean recovery = intent == null;
        final String action = recovery ? START : intent.getAction();
        startForeground(41891, notification());
        WORKER.execute(() -> {
            if (destroyed) return;
            if (START.equals(action)) {
                if (startOffline(recovery)) return;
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

    private boolean startOffline(boolean recovery) {
        if (recovery && !wasRunning(this)) return false;
        // Consume the restore flag before initializing so a native crash cannot
        // repeatedly restart a failing foreground service in a crash loop.
        saveRestore(false);
        lastStartError = "";
        update("starting", recovery ? "正在恢复离线服务…" : "正在启动离线核心…");
        try {
            if (!loaded) {
                System.loadLibrary("ais");
                loaded = true;
            }
        } catch (LinkageError | SecurityException e) {
            lastStartError = "native_load_failed";
            update("failed", "无法加载此设备的原生核心。请检查安装包 ABI。");
            return false;
        }
        String key;
        try {
            key = PairingVault.getOrCreate(this);
        } catch (Exception e) {
            lastStartError = "pairing_unavailable";
            update("failed", "无法读取配对密钥，请删除配对密钥后重试。");
            return false;
        }
        AccountVault.Session session = AccountVault.inspect(this, System.currentTimeMillis());
        if (startNative(key, session.expiresAt) != 0) {
            try { lastStartError = readNativeReport().optString("last_error", "core_initialization_failed"); }
            catch (JSONException e) { lastStartError = "core_initialization_failed"; }
            update("failed", "port_unavailable".equals(lastStartError)
                ? "本地端口 41891 已被占用，请关闭占用程序后重试。"
                : "离线核心初始化失败，请导出诊断报告。");
            return false;
        }
        owner = this;
        saveRestore(true);
        update("running", "离线服务运行中");
        return true;
    }

    private static void stopOffline() {
        if (owner != null) stopNative();
        owner = null;
    }

    private Notification notification() {
        int immutable = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), immutable);
        PendingIntent stop = PendingIntent.getService(this, 1,
            new Intent(this, CompanionService.class).setAction(STOP), immutable);
        return new Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_dialog_info)
            .setContentTitle("AIS 本地伴侣").setContentText("离线服务已启用，酒馆可连接本机端口")
            .setContentIntent(open).setOngoing(true)
            .addAction(new Notification.Action.Builder(null, "停止", stop).build())
            .build();
    }

    @Override public void onDestroy() {
        destroyed = true;
        WORKER.execute(() -> {
            if (owner == this) {
                stopOffline();
                update("stopped", "服务已停止，重新启动可恢复连接。");
            }
        });
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }
}
