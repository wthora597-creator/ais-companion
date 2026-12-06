package app.ais.local.companion;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import java.lang.ref.WeakReference;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Decoupled Android business controller facade mirroring Windows CompanionController.
 * Independent UI code (including separate .ui packages, ViewModels, or Compose screens)
 * can call these public methods directly without touching JNI or encrypted storage internals.
 * All async callbacks are delivered on the Android main thread and are null-safe.
 */
public final class CompanionController {
    private static final ExecutorService IO_EXEC = Executors.newSingleThreadExecutor();
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private final Context app;
    private final WeakReference<Activity> activity;

    public CompanionController(Context context) {
        this.app = context.getApplicationContext();
        this.activity = new WeakReference<>(context instanceof Activity ? (Activity) context : null);
    }

    private static <T> void postMain(Consumer<T> callback, T value) {
        if (callback != null) MAIN.post(() -> callback.accept(value));
    }

    private static JSONObject errorJson(String code, String message) {
        JSONObject obj = new JSONObject();
        try {
            obj.put("ok", false);
            obj.put("error_code", code != null ? code : "runtime_error");
            obj.put("error", message != null ? message : "");
        } catch (JSONException ignored) {}
        return obj;
    }

    public String getServiceState() { return CompanionService.state; }
    public String getServiceStatusMessage() { return CompanionService.status; }
    public int getListenPort() { return CompanionService.currentPort(app); }
    public String getBaseUrl() { return CompanionService.currentEndpoint(app); }
    public boolean isAccountIndexUnreadable() { return ManagedAccountVault.isIndexUnreadable(app); }

    public void getServiceStatus(Consumer<JSONObject> callback) {
        CompanionService.getServiceStatus(app, callback);
    }

    public boolean startService() {
        try {
            app.startForegroundService(new Intent(app, CompanionService.class).setAction(CompanionService.START));
            return true;
        } catch (RuntimeException restricted) {
            app.getSharedPreferences("companion-service", Context.MODE_PRIVATE)
                .edit().putBoolean("boot_recovery_deferred", true).commit();
            return false;
        }
    }

    public void stopService() {
        CompanionService.requestStop(app);
    }

    public void addServiceListener(Runnable listener) { CompanionService.listen(listener); }
    public void removeServiceListener(Runnable listener) { CompanionService.unlisten(listener); }

    public void addControlEventListener(Consumer<JSONObject> listener) {
        CompanionService.addControlEventListener(listener);
    }

    public void removeControlEventListener(Consumer<JSONObject> listener) {
        CompanionService.removeControlEventListener(listener);
    }

    public void getPairingKey(Consumer<String> callback) {
        IO_EXEC.execute(() -> {
            String key = null;
            try { key = PairingVault.getOrCreate(app); } catch (Exception ignored) {}
            postMain(callback, key);
        });
    }

    public void forgetPairing(Runnable onDone) {
        try {
            app.startForegroundService(new Intent(app, CompanionService.class).setAction(CompanionService.FORGET));
            if (onDone != null) MAIN.post(onDone);
        } catch (RuntimeException restricted) {
            IO_EXEC.execute(() -> {
                try { PairingVault.remove(app); } catch (Exception ignored) {}
                if (onDone != null) MAIN.post(onDone);
            });
        }
    }

    public void getOfflineTestSession(Consumer<JSONObject> callback) {
        CompanionService.account(app, CompanionService.AccountAction.READ, session -> postMain(callback, sessionToJson(session)));
    }

    public void signInOfflineTestSession(Consumer<JSONObject> callback) {
        CompanionService.account(app, CompanionService.AccountAction.SIGN_IN, session -> postMain(callback, sessionToJson(session)));
    }

    public void clearOfflineTestSession(Consumer<JSONObject> callback) {
        CompanionService.account(app, CompanionService.AccountAction.CLEAR, session -> postMain(callback, sessionToJson(session)));
    }

    private static JSONObject sessionToJson(AccountVault.Session session) {
        JSONObject obj = new JSONObject();
        try {
            obj.put("state", session != null && session.state != null
                ? session.state.name().toLowerCase(Locale.ROOT) : "unavailable");
            obj.put("expires_at_ms", session != null ? session.expiresAt : 0L);
        } catch (JSONException ignored) {}
        return obj;
    }

    public List<ManagedAccountVault.AccountRecord> listAccounts() {
        return ManagedAccountVault.listAccounts(app);
    }

    public void listAccountsAsync(Consumer<List<ManagedAccountVault.AccountRecord>> callback) {
        IO_EXEC.execute(() -> postMain(callback, ManagedAccountVault.listAccounts(app)));
    }

    public ManagedAccountVault.AccountRecord getActiveAccount() {
        return ManagedAccountVault.getActiveAccount(app);
    }

    public void getActiveAccountAsync(Consumer<ManagedAccountVault.AccountRecord> callback) {
        IO_EXEC.execute(() -> postMain(callback, ManagedAccountVault.getActiveAccount(app)));
    }

    public ManagedAccountVault.AccountRecord renameAccount(String accountId, String newDisplayName) throws Exception {
        return ManagedAccountVault.renameAccount(app, accountId, newDisplayName);
    }

    public void renameAccountAsync(String accountId, String newDisplayName, Consumer<JSONObject> callback) {
        IO_EXEC.execute(() -> {
            JSONObject out = new JSONObject();
            try {
                ManagedAccountVault.AccountRecord rec = ManagedAccountVault.renameAccount(app, accountId, newDisplayName);
                if (rec == null) {
                    out = errorJson("not_found", "Account not found.");
                } else {
                    out.put("ok", true);
                    out.put("result", rec.toJson());
                }
            } catch (Exception e) {
                out = errorJson("invalid_input", e.getMessage());
            }
            postMain(callback, out);
        });
    }

    public void addAccount(String displayName, byte[] credentials, boolean setActive, Consumer<JSONObject> callback) {
        if (credentials == null || credentials.length == 0) {
            postMain(callback, errorJson("invalid_input", "Account credentials are required."));
            return;
        }
        final byte[] copy = Arrays.copyOf(credentials, credentials.length);
        Arrays.fill(credentials, (byte) 0);
        CompanionService.importManagedAccount(app, displayName, true, ctx -> copy, status -> {
            boolean ok = status != null && (status.startsWith("stored_offline") || status.startsWith("verifying")
                || status.startsWith("mock_ready") || status.startsWith("online_ready"));
            JSONObject out = new JSONObject();
            try {
                out.put("ok", ok);
                out.put("state", status != null ? status : "invalid");
                if (!ok) out.put("error_code", "invalid_input");
            } catch (JSONException ignored) {}
            postMain(callback, out);
        });
    }

    public void updateAccountCredentials(String accountId, byte[] credentials, Consumer<JSONObject> callback) {
        if (credentials == null || credentials.length == 0) {
            postMain(callback, errorJson("invalid_input", "Account credentials are required."));
            return;
        }
        final byte[] copy = Arrays.copyOf(credentials, credentials.length);
        Arrays.fill(credentials, (byte) 0);
        CompanionService.importManagedAccount(app, null, false, ctx -> copy, status -> {
            boolean ok = status != null && (status.startsWith("stored_offline") || status.startsWith("verifying")
                || status.startsWith("mock_ready") || status.startsWith("online_ready"));
            JSONObject out = new JSONObject();
            try {
                out.put("ok", ok);
                out.put("state", status != null ? status : "invalid");
                if (!ok) out.put("error_code", "invalid_input");
            } catch (JSONException ignored) {}
            postMain(callback, out);
        });
    }

    public void clearAccounts(Consumer<JSONObject> callback) {
        CompanionService.clearManagedAccount(app, status -> {
            boolean ok = "empty".equals(status);
            JSONObject out = new JSONObject();
            try {
                out.put("ok", ok);
                out.put("state", status != null ? status : "clear_failed");
                if (!ok) out.put("error_code", "clear_failed");
            } catch (JSONException ignored) {}
            postMain(callback, out);
        });
    }

    public void switchActiveAccount(String accountId, boolean forceCancel, Consumer<JSONObject> callback) {
        CompanionService.switchManagedAccount(app, accountId, forceCancel, callback);
    }

    public void deleteAccount(String accountId, boolean forceCancel, Consumer<Boolean> callback) {
        CompanionService.deleteManagedAccount(app, accountId, forceCancel, callback);
    }

    public void verifyAccount(String accountId, Consumer<JSONObject> callback) {
        CompanionService.verifyManagedAccount(app, accountId, callback);
    }

    public void refreshActiveAccount(Consumer<String> callback) {
        CompanionService.refreshManagedAccount(app, callback);
    }

    public void clearAccountCache(String accountId, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("account.clear_cache",
                new JSONObject().put("account_id", accountId != null ? accountId : ""), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void listModels(String accountId, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("models.list",
                new JSONObject().put("account_id", accountId != null ? accountId : ""), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void setModelHidden(String accountId, String modelId, boolean hidden, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("account_id", accountId != null ? accountId : "");
            p.put("model_id", modelId != null ? modelId : "");
            p.put("hidden", hidden);
            CompanionService.sendControl("models.set_hidden", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void resetModelStates(String accountId, boolean includeHidden, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("account_id", accountId != null ? accountId : "");
            p.put("include_hidden", includeHidden);
            CompanionService.sendControl("models.reset_states", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void getQueueStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("queue.status", null, callback);
    }

    public void updateSchedulerConfig(int maxQueueSize, int queueTimeoutSec, Consumer<JSONObject> callback) {
        CompanionService.saveServiceConfig(app, "config.update_scheduler", cfg -> {
            cfg.queueMaxSize = maxQueueSize;
            cfg.queueTimeoutSec = queueTimeoutSec;
        }, callback);
    }

    public void cancelActiveRequest(Consumer<JSONObject> callback) {
        CompanionService.sendControl("queue.cancel_active", null, callback);
    }

    public void cancelQueuedRequest(String requestId, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("queue.cancel_queued",
                new JSONObject().put("request_id", requestId != null ? requestId : ""), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void listRequestHistory(int limit, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("history.list", new JSONObject().put("limit", limit), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void clearRequestHistory(Consumer<JSONObject> callback) {
        CompanionService.sendControl("history.clear", null, callback);
    }

    public void updateListenPort(int port, Consumer<JSONObject> callback) {
        CompanionService.updateListenPort(app, port, callback);
    }

    public JSONObject getProxyConfigRedacted() {
        try {
            return ConfigVault.loadProxy(app).toRedactedJson();
        } catch (JSONException e) {
            return new JSONObject();
        }
    }

    public void updateProxyConfig(ConfigVault.ProxySettings proxy, boolean forceCancel, Consumer<JSONObject> callback) {
        CompanionService.updateProxyConfig(app, proxy != null ? proxy : new ConfigVault.ProxySettings(), forceCancel, false, callback);
    }

    public void updateProxyConfig(ConfigVault.ProxySettings proxy, boolean forceCancel,
                                  boolean preserveExistingCredentials, Consumer<JSONObject> callback) {
        CompanionService.updateProxyConfig(app, proxy != null ? proxy : new ConfigVault.ProxySettings(),
            forceCancel, preserveExistingCredentials, callback);
    }

    public void testProxyConfig(ConfigVault.ProxySettings proxy, Consumer<JSONObject> callback) {
        try {
            ConfigVault.ProxySettings effective = proxy != null ? proxy : new ConfigVault.ProxySettings();
            JSONObject p = new JSONObject().put("proxy", effective.toCoreJson(CompanionService.detectSystemProxy(app)));
            CompanionService.sendControl("config.test_proxy", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("proxy_config_error", e.getMessage()));
        }
    }

    public void resetProxyConfig(Consumer<JSONObject> callback) {
        CompanionService.updateProxyConfig(app, new ConfigVault.ProxySettings(), false, false, callback);
    }

    public void getErrorCatalog(Consumer<JSONObject> callback) {
        CompanionService.sendControl("errors.catalog", null, callback);
    }

    public void explainError(String code, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("errors.explain", new JSONObject().put("code", code != null ? code : ""), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void getDiagnostics(Consumer<JSONObject> callback) {
        CompanionService.diagnostics(app, callback);
    }

    public void exportDiagnostics(Consumer<JSONObject> callback) {
        CompanionService.sendControl("diagnostics.export", null, reply -> {
            if (reply != null && reply.optBoolean("ok")) {
                postMain(callback, reply);
            } else {
                CompanionService.diagnostics(app, fallback -> {
                    JSONObject wrapped = new JSONObject();
                    try {
                        wrapped.put("ok", fallback != null);
                        if (fallback != null) wrapped.put("result", fallback);
                        else wrapped.put("error_code", "runtime_error");
                    } catch (JSONException ignored) {}
                    postMain(callback, wrapped);
                });
            }
        });
    }

    public void saveDiagnostics(Uri destination, String report, Consumer<Boolean> callback) {
        if (destination == null || report == null) {
            postMain(callback, false);
            return;
        }
        CompanionService.saveDiagnostics(app, destination, report, callback);
    }

    public void pollEvents(Consumer<JSONArray> callback) {
        CompanionService.pollControlEvents(callback);
    }

    // v0.5.4 backward-compatible stability, health, recovery, event sync, and update APIs.
    public void healthCheck(boolean probeNetwork, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("service.health_check",
                new JSONObject().put("probe_network", probeNetwork), callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void recoverService(String reason, boolean forceRebuild, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("reason", reason != null ? reason : "manual_recover");
            p.put("force_rebuild", forceRebuild);
            CompanionService.sendControl("service.recover", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void notifyNetworkChanged(boolean available, String reason, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("available", available);
            p.put("reason", reason != null ? reason : "network_changed");
            p.put("system_proxy_hint", CompanionService.detectSystemProxy(app));
            CompanionService.sendControl("network.changed", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void getEventStreamStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("events.status", null, callback);
    }

    public void getUpdateStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("update.status", null, callback);
    }

    public void configureUpdates(String channel, boolean autoCheckEnabled, int checkIntervalHours, Consumer<JSONObject> callback) {
        CompanionService.saveServiceConfig(app, "update.config", cfg -> {
            cfg.updateChannel = channel;
            cfg.autoCheckUpdates = autoCheckEnabled;
            cfg.updateCheckIntervalHours = checkIntervalHours;
        }, callback);
    }

    public void checkForUpdates(String channel, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("channel", channel != null ? channel : "");
            CompanionService.sendControl("update.check", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void downloadUpdate(String url, String assetName, String expectedSha256, Consumer<JSONObject> callback) {
        try {
            java.io.File destDir = new java.io.File(app.getNoBackupFilesDir(), "updates");
            JSONObject p = new JSONObject();
            p.put("dest_dir", destDir.getAbsolutePath());
            p.put("url", url != null ? url : "");
            p.put("asset_name", assetName != null ? assetName : "");
            p.put("expected_sha256", expectedSha256 != null ? expectedSha256 : "");
            CompanionService.sendControl("update.download", p, callback);
        } catch (JSONException e) {
            postMain(callback, errorJson("invalid_input", e.getMessage()));
        }
    }

    public void cancelUpdateDownload(Consumer<JSONObject> callback) {
        CompanionService.sendControl("update.cancel", null, callback);
    }

    public void validateDownloadedApk(String apkPath, String expectedSha256, Consumer<JSONObject> callback) {
        IO_EXEC.execute(() -> {
            JSONObject res = UpdateApkValidator.validateApk(app, apkPath, expectedSha256);
            postMain(callback, res);
        });
    }

    public void installDownloadedApk(String apkPath, String expectedSha256, Consumer<JSONObject> callback) {
        IO_EXEC.execute(() -> UpdateApkValidator.launchSystemInstaller(app, activity, apkPath, expectedSha256, callback));
    }

    public void installDownloadedApk(Activity foregroundActivity, String apkPath, String expectedSha256, Consumer<JSONObject> callback) {
        WeakReference<Activity> ref = foregroundActivity != null ? new WeakReference<>(foregroundActivity) : activity;
        IO_EXEC.execute(() -> UpdateApkValidator.launchSystemInstaller(app, ref, apkPath, expectedSha256, callback));
    }
}
