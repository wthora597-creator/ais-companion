package app.ais.local.companion;

import android.content.Context;
import android.content.Intent;
import java.util.List;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Decoupled Android business controller facade mirroring Windows CompanionController.
 * Independent UI code can call these methods directly without touching JNI or
 * encrypted storage internals. All callbacks are delivered on the Android main thread.
 */
public final class CompanionController {
    private final Context app;

    public CompanionController(Context context) {
        this.app = context.getApplicationContext();
    }

    public String getServiceState() { return CompanionService.state; }
    public String getServiceStatusMessage() { return CompanionService.status; }
    public int getListenPort() { return CompanionService.currentPort(app); }
    public String getBaseUrl() { return CompanionService.currentEndpoint(app); }

    public void startService() {
        app.startForegroundService(new Intent(app, CompanionService.class).setAction(CompanionService.START));
    }

    public void stopService() {
        app.startForegroundService(new Intent(app, CompanionService.class).setAction(CompanionService.STOP));
    }

    public void addServiceListener(Runnable listener) { CompanionService.listen(listener); }
    public void removeServiceListener(Runnable listener) { CompanionService.unlisten(listener); }

    public List<ManagedAccountVault.AccountRecord> listAccounts() {
        return ManagedAccountVault.listAccounts(app);
    }

    public ManagedAccountVault.AccountRecord getActiveAccount() {
        return ManagedAccountVault.getActiveAccount(app);
    }

    public ManagedAccountVault.AccountRecord renameAccount(String accountId, String newDisplayName) throws Exception {
        return ManagedAccountVault.renameAccount(app, accountId, newDisplayName);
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
        } catch (JSONException ignored) {}
    }

    public void listModels(String accountId, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("models.list",
                new JSONObject().put("account_id", accountId != null ? accountId : ""), callback);
        } catch (JSONException ignored) {}
    }

    public void setModelHidden(String accountId, String modelId, boolean hidden, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("account_id", accountId != null ? accountId : "");
            p.put("model_id", modelId != null ? modelId : "");
            p.put("hidden", hidden);
            CompanionService.sendControl("models.set_hidden", p, callback);
        } catch (JSONException ignored) {}
    }

    public void resetModelStates(String accountId, boolean includeHidden, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("account_id", accountId != null ? accountId : "");
            p.put("include_hidden", includeHidden);
            CompanionService.sendControl("models.reset_states", p, callback);
        } catch (JSONException ignored) {}
    }

    public void getQueueStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("queue.status", null, callback);
    }

    public void updateSchedulerConfig(int maxQueueSize, int queueTimeoutSec, Consumer<JSONObject> callback) {
        try {
            ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
            cfg.queueMaxSize = maxQueueSize;
            cfg.queueTimeoutSec = queueTimeoutSec;
            ConfigVault.saveServiceConfig(app, cfg);
            JSONObject p = new JSONObject();
            p.put("max_queue_size", cfg.queueMaxSize);
            p.put("queue_timeout_ms", (long) cfg.queueTimeoutSec * 1000L);
            CompanionService.sendControl("config.update_scheduler", p, callback);
        } catch (Exception ignored) {}
    }

    public void cancelActiveRequest(Consumer<JSONObject> callback) {
        CompanionService.sendControl("queue.cancel_active", null, callback);
    }

    public void cancelQueuedRequest(String requestId, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("queue.cancel_queued",
                new JSONObject().put("request_id", requestId != null ? requestId : ""), callback);
        } catch (JSONException ignored) {}
    }

    public void listRequestHistory(int limit, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("history.list", new JSONObject().put("limit", limit), callback);
        } catch (JSONException ignored) {}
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
        CompanionService.updateProxyConfig(app, proxy, forceCancel, callback);
    }

    public void testProxyConfig(ConfigVault.ProxySettings proxy, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject().put("proxy", proxy.toCoreJson(CompanionService.detectSystemProxy(app)));
            CompanionService.sendControl("config.test_proxy", p, callback);
        } catch (JSONException ignored) {}
    }

    public void resetProxyConfig(Consumer<JSONObject> callback) {
        CompanionService.updateProxyConfig(app, new ConfigVault.ProxySettings(), false, callback);
    }

    public void getErrorCatalog(Consumer<JSONObject> callback) {
        CompanionService.sendControl("errors.catalog", null, callback);
    }

    public void explainError(String code, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("errors.explain", new JSONObject().put("code", code != null ? code : ""), callback);
        } catch (JSONException ignored) {}
    }

    public void getDiagnostics(Consumer<JSONObject> callback) {
        CompanionService.diagnostics(app, callback);
    }

    public void exportDiagnostics(Consumer<JSONObject> callback) {
        CompanionService.sendControl("diagnostics.export", null, callback);
    }

    public void pollEvents(Consumer<JSONArray> callback) {
        CompanionService.pollControlEvents(callback);
    }

    // v0.5.4 backward-compatible stability, health, recovery, event sync, and update APIs.
    public void healthCheck(boolean probeNetwork, Consumer<JSONObject> callback) {
        try {
            CompanionService.sendControl("service.health_check",
                new JSONObject().put("probe_network", probeNetwork), callback);
        } catch (JSONException ignored) {}
    }

    public void recoverService(String reason, boolean forceRebuild, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("reason", reason != null ? reason : "manual_recover");
            p.put("force_rebuild", forceRebuild);
            CompanionService.sendControl("service.recover", p, callback);
        } catch (JSONException ignored) {}
    }

    public void notifyNetworkChanged(boolean available, String reason, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("available", available);
            p.put("reason", reason != null ? reason : "network_changed");
            p.put("system_proxy_hint", CompanionService.detectSystemProxy(app));
            CompanionService.sendControl("network.changed", p, callback);
        } catch (JSONException ignored) {}
    }

    public void getEventStreamStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("events.status", null, callback);
    }

    public void getUpdateStatus(Consumer<JSONObject> callback) {
        CompanionService.sendControl("update.status", null, callback);
    }

    public void configureUpdates(String channel, boolean autoCheckEnabled, int checkIntervalHours, Consumer<JSONObject> callback) {
        try {
            ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
            cfg.updateChannel = "prerelease".equals(channel) ? "prerelease" : "stable";
            cfg.autoCheckUpdates = autoCheckEnabled;
            cfg.updateCheckIntervalHours = checkIntervalHours;
            ConfigVault.saveServiceConfig(app, cfg);
            JSONObject p = new JSONObject();
            p.put("channel", cfg.updateChannel);
            p.put("auto_check_enabled", cfg.autoCheckUpdates);
            p.put("check_interval_hours", cfg.updateCheckIntervalHours);
            CompanionService.sendControl("update.config", p, callback);
        } catch (Exception ignored) {}
    }

    public void checkForUpdates(String channel, Consumer<JSONObject> callback) {
        try {
            JSONObject p = new JSONObject();
            p.put("channel", channel != null ? channel : "");
            p.put("platform", "android-arm64");
            CompanionService.sendControl("update.check", p, callback);
        } catch (JSONException ignored) {}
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
        } catch (JSONException ignored) {}
    }

    public void cancelUpdateDownload(Consumer<JSONObject> callback) {
        CompanionService.sendControl("update.cancel", null, callback);
    }

    public void validateDownloadedApk(String apkPath, String expectedSha256, Consumer<JSONObject> callback) {
        new Thread(() -> {
            JSONObject res = UpdateApkValidator.validateApk(app, apkPath, expectedSha256);
            new android.os.Handler(android.os.Looper.getMainLooper()).post(() -> callback.accept(res));
        }, "ais-apk-validate").start();
    }

    public void installDownloadedApk(String apkPath, String expectedSha256, Consumer<JSONObject> callback) {
        new Thread(() -> {
            JSONObject res = UpdateApkValidator.launchSystemInstaller(app, apkPath, expectedSha256);
            new android.os.Handler(android.os.Looper.getMainLooper()).post(() -> callback.accept(res));
        }, "ais-apk-install").start();
    }
}
