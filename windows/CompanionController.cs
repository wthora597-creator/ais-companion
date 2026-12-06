using System;
using System.Collections.Generic;
using System.Globalization;
using System.Threading;
using System.Web.Script.Serialization;

namespace AisCompanion {
    public sealed class ControlRpcReply {
        public string Id = "";
        public bool Ok = false;
        public object Result = null;
        public string ErrorCode = "";
        public string Error = "";
        public Dictionary<string, object> Explanation = null;
    }

    public sealed class ControlEventArgs : EventArgs {
        public string EventType { get; private set; }
        public long TimestampMs { get; private set; }
        public long Seq { get; private set; }
        public object Payload { get; private set; }

        public ControlEventArgs(string eventType, long timestampMs, object payload)
            : this(eventType, timestampMs, payload, 0) {}

        internal ControlEventArgs(string eventType, long timestampMs, object payload, long seq) {
            Seq = seq;
            EventType = eventType;
            TimestampMs = timestampMs;
            Payload = payload;
        }
    }

    /// <summary>
    /// Decoupled, thread-safe Windows business controller facade for independent UI integration
    /// (WinForms, WPF, WinUI, or WebView2). All blocking I/O / IPC / DPAPI methods execute on the
    /// caller's thread without synchronous UI-thread Invoke deadlocks, while ControlEvent is
    /// dispatched asynchronously to the attached UI SynchronizationContext.
    /// </summary>
    public sealed class CompanionController : IDisposable {
        private readonly CompanionForm host;
        private readonly bool ownsHost;
        private readonly object seqLock = new object();
        private volatile SynchronizationContext uiContext;
        private long deliveredSeq;
        private long workerSeq;

        internal CompanionController(CompanionForm owner, bool ownsHostInstance = false, SynchronizationContext uiSyncContext = null) {
            host = owner;
            ownsHost = ownsHostInstance;
            uiContext = uiSyncContext ?? SynchronizationContext.Current;
        }

        /// <summary>
        /// Creates a UI-independent headless controller instance that does not build legacy WinForms controls
        /// or show MessageBox dialogs, enabling clean integration with any new desktop UI shell.
        /// </summary>
        public static CompanionController CreateHeadless(
            string dataDirectory = null,
            string diagnosticsDirectory = null,
            SynchronizationContext uiContext = null
        ) {
            var headlessHost = CompanionForm.CreateHeadlessHost(dataDirectory, diagnosticsDirectory, uiContext);
            return headlessHost.Controller;
        }

        public void AttachUiContext(SynchronizationContext context) {
            uiContext = context;
        }

        public event EventHandler<ControlEventArgs> ControlEvent;

        internal void BeginWorkerEventStream() {
            lock (seqLock) {
                workerSeq = 0;
            }
        }

        internal long TranslateWorkerSequence(long seq) {
            lock (seqLock) {
                return TranslateWorkerSequenceLocked(seq);
            }
        }

        private long TranslateWorkerSequenceLocked(long seq) {
            return deliveredSeq + Math.Max(0, seq - workerSeq);
        }

        internal void RaiseControlEvent(string eventType, long timestampMs, object payload, long seq = 0) {
            long eventSeq;
            lock (seqLock) {
                if (seq > 0) {
                    if (seq <= workerSeq) return;
                    deliveredSeq = TranslateWorkerSequenceLocked(seq);
                    workerSeq = seq;
                } else {
                    deliveredSeq++;
                }
                eventSeq = deliveredSeq;
                var map = payload as Dictionary<string, object>;
                if (eventType == "events_overflow" && map != null) TranslateSequenceFieldLocked(map, "latest_seq");
            }
            var handler = ControlEvent;
            if (handler == null) return;
            var args = new ControlEventArgs(eventType, timestampMs, payload, eventSeq);
            SynchronizationContext sync = uiContext;
            if (sync != null && SynchronizationContext.Current != sync) {
                try {
                    sync.Post(delegate {
                        var h = ControlEvent;
                        if (h != null) h(this, args);
                    }, null);
                    return;
                } catch (Exception) {}
            }
            host.DispatchControlEventToUi(delegate {
                var h = ControlEvent;
                if (h != null) h(this, args);
            });
        }

        internal void TranslateSequenceField(Dictionary<string, object> map, string key) {
            lock (seqLock) {
                TranslateSequenceFieldLocked(map, key);
            }
        }

        private void TranslateSequenceFieldLocked(Dictionary<string, object> map, string key) {
            object raw;
            long seq;
            if (map != null && map.TryGetValue(key, out raw) &&
                Int64.TryParse(Convert.ToString(raw, CultureInfo.InvariantCulture), out seq)) {
                map[key] = TranslateWorkerSequenceLocked(seq);
            }
        }

        public string ServiceState { get { return host.GetServiceState(); } }
        public string BaseUrl { get { return host.CurrentEndpoint; } }
        public int ListenPort { get { return host.CurrentPort; } }
        public bool IndexUnreadable { get { return host.ControllerIndexUnreadable(); } }
        public string MigrationError { get { return host.ControllerMigrationError(); } }

        public void StartService() { host.ControllerStartService(); }
        public void StopService() { host.ControllerStopService(); }

        public ControlRpcReply GetServiceStatus() { return host.ControllerGetServiceStatus(); }

        public string GetPairingKey() { return host.ControllerGetPairingKey(); }
        public ControlRpcReply ForgetPairing() { return host.ControllerForgetPairing(); }

        public Dictionary<string, object> GetOfflineAccountStatus() { return host.ControllerGetOfflineAccountStatus(); }
        public Dictionary<string, object> SignInOfflineAccount() { return host.ControllerSignInOfflineAccount(); }
        public Dictionary<string, object> SignOutOfflineAccount() { return host.ControllerSignOutOfflineAccount(); }
        public Dictionary<string, object> ClearOfflineAccount() { return host.ControllerClearOfflineAccount(); }

        public AppSettings GetAppSettings() { return host.ControllerGetAppSettings(); }
        public void UpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            host.ControllerUpdateBackgroundSettings(minimizeToTray, closeToTray, autoStartEnabled, autoStartService);
        }
        public ControlRpcReply TryUpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            return host.ControllerTryUpdateBackgroundSettings(minimizeToTray, closeToTray, autoStartEnabled, autoStartService);
        }

        public ControlRpcReply UpdateListenPort(int port) { return host.ControllerUpdateListenPort(port); }

        public Dictionary<string, object> GetProxyConfigRedacted() { return host.ControllerGetProxyRedacted(); }
        public ControlRpcReply UpdateProxyConfig(NetworkProxyConfig config, bool forceCancel) {
            return host.ControllerUpdateProxy(config, forceCancel, false);
        }
        public ControlRpcReply UpdateProxyConfig(NetworkProxyConfig config, bool forceCancel, bool preserveExistingCredentials) {
            return host.ControllerUpdateProxy(config, forceCancel, preserveExistingCredentials);
        }
        public ControlRpcReply TestProxyConfig(NetworkProxyConfig config) {
            return host.ControllerTestProxy(config);
        }
        public ControlRpcReply ResetProxyConfig() {
            return host.ControllerResetProxy();
        }

        public List<AccountRecord> ListAccounts() { return host.ControllerListAccounts(); }
        public AccountRecord GetActiveAccount() { return host.ControllerGetActiveAccount(); }
        public AccountRecord AddAccount(string displayName, byte[] credentials, bool setActive) {
            return host.ControllerAddAccount(displayName, credentials, setActive);
        }
        public AccountRecord UpdateAccountCredentials(string accountId, byte[] credentials) {
            return host.ControllerUpdateAccountCredentials(accountId, credentials);
        }
        public AccountRecord RenameAccount(string accountId, string displayName) {
            return host.ControllerRenameAccount(accountId, displayName);
        }
        public ControlRpcReply SwitchActiveAccount(string accountId, bool forceCancel) {
            return host.ControllerSwitchActiveAccount(accountId, forceCancel);
        }
        public bool DeleteAccount(string accountId, bool forceCancel) {
            return host.ControllerDeleteAccount(accountId, forceCancel);
        }
        public ControlRpcReply ClearAllAccounts() {
            return host.ControllerClearAllAccounts();
        }
        public ControlRpcReply VerifyAccount(string accountId) {
            return host.ControllerVerifyAccount(accountId);
        }
        public ControlRpcReply RefreshActiveAccount() {
            return host.ControllerSendControl("account.refresh", null);
        }
        public ControlRpcReply ClearAccountCache(string accountId) {
            return host.ControllerSendControl("account.clear_cache", new Dictionary<string, object> { { "account_id", accountId ?? "" } });
        }

        public ControlRpcReply ListModels(string accountId) {
            return host.ControllerSendControl("models.list", new Dictionary<string, object> { { "account_id", accountId ?? "" } });
        }
        public ControlRpcReply SetModelHidden(string accountId, string modelId, bool hidden) {
            return host.ControllerSendControl("models.set_hidden", new Dictionary<string, object> {
                { "account_id", accountId ?? "" },
                { "model_id", modelId ?? "" },
                { "hidden", hidden }
            });
        }
        public ControlRpcReply ResetModelStates(string accountId, bool includeHidden) {
            return host.ControllerSendControl("models.reset_states", new Dictionary<string, object> {
                { "account_id", accountId ?? "" },
                { "include_hidden", includeHidden }
            });
        }

        public ControlRpcReply GetQueueStatus() { return host.ControllerSendControl("queue.status", null); }
        public ControlRpcReply UpdateSchedulerConfig(int maxQueueSize, int queueTimeoutSec) {
            return host.ControllerUpdateSchedulerConfig(maxQueueSize, queueTimeoutSec);
        }
        public ControlRpcReply CancelActiveRequest() { return host.ControllerSendControl("queue.cancel_active", null); }
        public ControlRpcReply CancelQueuedRequest(string requestId) {
            return host.ControllerSendControl("queue.cancel_queued", new Dictionary<string, object> { { "request_id", requestId ?? "" } });
        }

        public ControlRpcReply ListRequestHistory(int limit) {
            return host.ControllerSendControl("history.list", new Dictionary<string, object> { { "limit", limit } });
        }
        public ControlRpcReply ClearRequestHistory() { return host.ControllerSendControl("history.clear", null); }

        public ControlRpcReply GetErrorCatalog() { return host.ControllerSendControl("errors.catalog", null); }
        public ControlRpcReply ExplainError(string code) {
            return host.ControllerSendControl("errors.explain", new Dictionary<string, object> { { "code", code ?? "" } });
        }
        public ControlRpcReply ExportDiagnostics() { return host.ControllerExportDiagnostics(); }
        public Dictionary<string, object> GetDiagnosticReport() { return host.ControllerBuildDiagnosticReport(); }
        public string SaveDiagnosticReport() { return host.ControllerSaveDiagnosticReport(); }

        // v0.5.4 backward-compatible stability, health, recovery, event sync, and update APIs.
        public ControlRpcReply HealthCheck(bool probeNetwork) {
            return host.ControllerSendControl("service.health_check", new Dictionary<string, object> { { "probe_network", probeNetwork } });
        }
        public ControlRpcReply RecoverService(string reason, bool forceRebuild) {
            return host.ControllerSendControl("service.recover", new Dictionary<string, object> {
                { "reason", reason ?? "manual_recover" },
                { "force_rebuild", forceRebuild }
            });
        }
        public ControlRpcReply NotifyNetworkChanged(bool available, string reason) {
            return host.ControllerSendControl("network.changed", new Dictionary<string, object> {
                { "available", available },
                { "reason", reason ?? "network_changed" }
            });
        }
        public ControlRpcReply GetEventStreamStatus() {
            var reply = host.ControllerSendControl("events.status", null);
            if (reply == null) {
                return new ControlRpcReply { Ok = false, ErrorCode = "service_not_running", Error = "本地服务未启动。" };
            }
            var result = reply.Result as Dictionary<string, object>;
            if (reply.Ok && result != null) TranslateSequenceField(result, "latest_seq");
            return reply;
        }
        public ControlRpcReply GetUpdateStatus() {
            return host.ControllerSendControl("update.status", null);
        }
        public ControlRpcReply ConfigureUpdates(string channel, bool autoCheckEnabled, int checkIntervalHours) {
            return host.ControllerConfigureUpdates(channel, autoCheckEnabled, checkIntervalHours);
        }
        public ControlRpcReply CheckForUpdates(string channel) {
            return host.ControllerSendControl("update.check", new Dictionary<string, object> {
                { "channel", channel ?? "" },
                { "platform", "windows-x64" }
            });
        }
        public ControlRpcReply DownloadUpdate(string destDir, string url, string assetName, string expectedSha256) {
            return host.ControllerSendControl("update.download", new Dictionary<string, object> {
                { "dest_dir", destDir ?? "" },
                { "url", url ?? "" },
                { "asset_name", assetName ?? "" },
                { "expected_sha256", expectedSha256 ?? "" }
            });
        }
        public ControlRpcReply CancelUpdateDownload() {
            return host.ControllerSendControl("update.cancel", null);
        }
        public ControlRpcReply ApplyDownloadedUpdate(string packageDirectory, string trustedSignerSha256, bool forceDuringGeneration) {
            return host.ControllerApplyDownloadedUpdate(packageDirectory, trustedSignerSha256, forceDuringGeneration);
        }

        public void Dispose() {
            if (ownsHost) {
                host.DisposeHeadlessHost();
            }
        }

        internal static ControlRpcReply ParseReply(string json) {
            if (String.IsNullOrEmpty(json)) return null;
            try {
                var map = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(json);
                if (map == null) return null;
                var reply = new ControlRpcReply();
                object v;
                if (map.TryGetValue("id", out v) && v != null) reply.Id = Convert.ToString(v, CultureInfo.InvariantCulture);
                if (map.TryGetValue("ok", out v) && v != null) reply.Ok = Convert.ToBoolean(v, CultureInfo.InvariantCulture);
                if (map.TryGetValue("result", out v)) reply.Result = v;
                if (map.TryGetValue("error_code", out v) && v != null) reply.ErrorCode = Convert.ToString(v, CultureInfo.InvariantCulture);
                if (map.TryGetValue("error", out v) && v != null) reply.Error = Convert.ToString(v, CultureInfo.InvariantCulture);
                if (map.TryGetValue("explanation", out v)) reply.Explanation = v as Dictionary<string, object>;
                return reply;
            } catch (Exception) {
                return null;
            }
        }
    }
}
