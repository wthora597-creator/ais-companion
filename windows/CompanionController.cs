using System;
using System.Collections.Generic;
using System.Globalization;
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
        public object Payload { get; private set; }

        public ControlEventArgs(string eventType, long timestampMs, object payload) {
            EventType = eventType;
            TimestampMs = timestampMs;
            Payload = payload;
        }
    }

    /// <summary>
    /// Decoupled Windows business controller facade for independent UI integration.
    /// Exposes service lifecycle, multi-account CRUD, model availability, queue status,
    /// request history, proxy/port configuration, tray/autostart preferences, and
    /// redacted diagnostics without coupling to WinForms layout controls.
    /// </summary>
    public sealed class CompanionController {
        private readonly CompanionForm host;
        internal CompanionController(CompanionForm owner) { host = owner; }

        public event EventHandler<ControlEventArgs> ControlEvent;

        internal void RaiseControlEvent(string eventType, long timestampMs, object payload) {
            var handler = ControlEvent;
            if (handler != null) handler(this, new ControlEventArgs(eventType, timestampMs, payload));
        }

        public string ServiceState { get { return host.GetServiceState(); } }
        public string BaseUrl { get { return host.CurrentEndpoint; } }
        public int ListenPort { get { return host.CurrentPort; } }

        public void StartService() { host.ControllerStartService(); }
        public void StopService() { host.ControllerStopService(); }

        public AppSettings GetAppSettings() { return host.ControllerGetAppSettings(); }
        public void UpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            host.ControllerUpdateBackgroundSettings(minimizeToTray, closeToTray, autoStartEnabled, autoStartService);
        }

        public ControlRpcReply UpdateListenPort(int port) { return host.ControllerUpdateListenPort(port); }

        public Dictionary<string, object> GetProxyConfigRedacted() { return host.ControllerGetProxyRedacted(); }
        public ControlRpcReply UpdateProxyConfig(NetworkProxyConfig config, bool forceCancel) {
            return host.ControllerUpdateProxy(config, forceCancel);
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
        public ControlRpcReply ExportDiagnostics() { return host.ControllerSendControl("diagnostics.export", null); }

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
