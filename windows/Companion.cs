using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Net.NetworkInformation;
using System.Reflection;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Microsoft.Win32;

[assembly: AssemblyTitle("AIS 本地伴侣")]
[assembly: AssemblyVersion("0.5.4.0")]

namespace AisCompanion {
    internal static class Program {
        private const string InstanceMutexName = "Local\\AisCompanionPrototype";
        private const string ShowWindowEventName = "Local\\AisCompanionShowWindow";

        [STAThread]
        private static void Main(string[] args) {
            bool first;
            using (var instance = new Mutex(true, InstanceMutexName, out first)) {
                if (!first) {
                    try {
                        using (var showSignal = EventWaitHandle.OpenExisting(ShowWindowEventName)) {
                            showSignal.Set();
                        }
                    } catch (Exception) {
                        MessageBox.Show("AIS 本地伴侣已在运行。", "AIS 本地伴侣");
                    }
                    return;
                }
                bool resumeService = false;
                bool autostart = false;
                for (int i = 0; i < args.Length; i++) {
                    if (args[i] == "--resume-service") resumeService = true;
                    else if (args[i] == "--autostart") autostart = true;
                }
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                Application.Run(new CompanionForm(resumeService, null, null, autostart, true));
            }
        }
    }

    internal sealed class OfflineAccount {
        private static readonly byte[] Purpose = Encoding.UTF8.GetBytes("AIS Companion Offline Account v1");
        private readonly string file;

        internal OfflineAccount(string path) { file = path; }

        internal string State(DateTime utcNow, out long expiresAtMillis) {
            expiresAtMillis = 0;
            if (!File.Exists(file)) return "cleared";
            byte[] raw = ProtectedData.Unprotect(File.ReadAllBytes(file), Purpose, DataProtectionScope.CurrentUser);
            try {
                if (raw.Length == 1 && raw[0] == 0) return "signed_out";
                if (raw.Length == 1 && raw[0] == 2) return "expired";
                if (raw.Length != 41 || raw[0] != 1) return "invalid";
                long expires = BitConverter.ToInt64(raw, 1);
                if (expires <= DateTime.MinValue.Ticks || expires > DateTime.MaxValue.Ticks) return "invalid";
                if (utcNow.Ticks >= expires) {
                    Write(new byte[] { 2 });
                    return "expired";
                }
                if (expires - utcNow.Ticks > TimeSpan.FromHours(24).Ticks) return "invalid";
                expiresAtMillis = new DateTimeOffset(expires, TimeSpan.Zero).ToUnixTimeMilliseconds();
                return "valid";
            } finally { Array.Clear(raw, 0, raw.Length); }
        }

        internal void SignIn(DateTime utcNow) {
            byte[] credential = new byte[32];
            byte[] raw = new byte[41];
            try {
                using (var random = RandomNumberGenerator.Create()) random.GetBytes(credential);
                raw[0] = 1;
                Buffer.BlockCopy(BitConverter.GetBytes(utcNow.AddHours(24).Ticks), 0, raw, 1, 8);
                Buffer.BlockCopy(credential, 0, raw, 9, credential.Length);
                Write(raw);
            } finally {
                Array.Clear(credential, 0, credential.Length);
                Array.Clear(raw, 0, raw.Length);
            }
        }

        internal void SignOut() { if (File.Exists(file)) Write(new byte[] { 0 }); }

        internal void Clear() {
            File.Delete(file + ".new");
            File.Delete(file);
        }

        private void Write(byte[] raw) {
            Directory.CreateDirectory(Path.GetDirectoryName(file));
            string staging = file + ".new";
            try {
                File.WriteAllBytes(staging, ProtectedData.Protect(raw, Purpose, DataProtectionScope.CurrentUser));
                if (File.Exists(file)) File.Replace(staging, file, null);
                else File.Move(staging, file);
            } finally { File.Delete(staging); }
        }
    }

    internal sealed partial class CompanionForm : Form {
        private const string Version = "0.5.4";
        private const string DiagnosticsPrefix = "diagnostics ";
        private const string CtrlReplyPrefix = "ctrl_reply ";
        private const string CtrlEventPrefix = "ctrl_event ";
        private static readonly int[] WorkerRecoveryBackoffMs = { 1000, 3000, 8000 };
        private static readonly string[] DiagnosticFields = {
            "service", "version", "core_version", "abi", "engine", "mode", "state", "service_state", "uptime_ms",
            "base_url", "listen_port", "spidermonkey", "request_path", "successful", "failed", "cancelled", "active",
            "last_error", "last_error_explanation", "last_retry", "last_usage_source", "last_schema_mode", "cleanup",
            "fixture_session_active", "account_id", "account_state", "account_device_bound", "session_risk_hint",
            "online_models", "queue", "proxy", "recovery", "health", "dropped_events", "history_count", "memory"
        };
        private static readonly string[] MemoryFields = {
            "go_heap_objects_bytes", "go_heap_free_bytes", "go_heap_unused_bytes", "go_heap_released_bytes",
            "go_mapped_bytes", "go_last_gc_live_bytes", "go_gc_cycles", "go_goroutines"
        };

        private readonly string dataDirectory;
        private readonly string pairingStore;
        private readonly string runtimeCacheDirectory;
        private readonly OfflineAccount account;
        private readonly AppSettingsStore configStore;
        private readonly string reportDirectory;
        private readonly Label status, accountStatus, diagnosticSummary;
        private readonly TextBox endpointBox;
        private readonly Button start, stop, refresh, export;
        private readonly System.Windows.Forms.Timer clearClipboard;
        private readonly System.Windows.Forms.Timer diagnosticTimeout;
        private readonly System.Windows.Forms.Timer accountExpiry;
        private readonly System.Windows.Forms.Timer workerRecoveryTimer;
        private readonly CompanionController controller;
        private AppSettings appSettings;
        private NetworkProxyConfig proxyConfig;
        private NotifyIcon trayIcon;
        private ToolStripMenuItem trayStatusItem;
        private ToolStripMenuItem trayStartItem;
        private ToolStripMenuItem trayStopItem;
        private EventWaitHandle showWindowSignal;
        private RegisteredWaitHandle showWindowWaitHandle;
        private EventWaitHandle shutdownSignal;
        private RegisteredWaitHandle shutdownWaitHandle;
        private bool explicitExit;
        private bool userRequestedStop;
        private bool systemEventsRegistered;
        private int workerRecoveryAttempts;
        private DateTime workerRunningSinceUtc = DateTime.MinValue;
        private readonly bool autostartLaunch;
        private string copiedPairingKey;
        private WorkerSession worker;
        private Dictionary<string, object> lastDiagnostic;
        private string serviceState = "not_started";
        private string serviceError = "";
        private bool exportPending;
        private long fixtureSessionExpiry;
        private long ctrlSeq;
        private int proxyRebuildInFlight;

        internal CompanionController Controller { get { return controller; } }
        internal int CurrentPort { get { return appSettings != null ? appSettings.ListenPort : 41891; } }
        internal string CurrentEndpoint {
            get { return "http://127.0.0.1:" + CurrentPort.ToString(CultureInfo.InvariantCulture) + "/v1"; }
        }

        private sealed class WorkerSession {
            internal readonly Process Process;
            internal volatile string LatestDiagnostic;
            internal volatile string StartError;
            internal volatile bool Exited;
            internal readonly object AccountReplyLock = new object();
            internal string AccountReply;
            internal readonly object CtrlLock = new object();
            internal readonly Dictionary<string, string> CtrlReplies = new Dictionary<string, string>();
            internal WorkerSession(Process process) { Process = process; }
        }

        internal CompanionForm(bool resumeService, string accountDirectory = null, string diagnosticsDirectory = null)
            : this(resumeService, accountDirectory, diagnosticsDirectory, false, false) {}

        internal CompanionForm(bool resumeService, string accountDirectory, string diagnosticsDirectory, bool autostart, bool registerSingleInstanceSignal) {
            autostartLaunch = autostart;
            dataDirectory = accountDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AIS Companion Prototype");
            pairingStore = Path.Combine(dataDirectory, "pairing.dpapi");
            runtimeCacheDirectory = Path.Combine(dataDirectory, "runtime-cache");
            account = new OfflineAccount(Path.Combine(dataDirectory, "offline-account.dpapi"));
            configStore = new AppSettingsStore(dataDirectory);
            appSettings = configStore.LoadSettings();
            proxyConfig = configStore.LoadProxy();
            reportDirectory = diagnosticsDirectory ?? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments), "AIS Companion");
            controller = new CompanionController(this);

            Text = "AIS 本地伴侣";
            StartPosition = FormStartPosition.CenterScreen;
            MinimumSize = new Size(540, 500);
            Font = new Font("Microsoft YaHei UI", 10);
            Size = new Size(640, 740);
            var layout = new FlowLayoutPanel {
                Dock = DockStyle.Fill, Padding = new Padding(24), AutoScroll = true,
                FlowDirection = FlowDirection.TopDown, WrapContents = false
            };
            Controls.Add(layout);
            layout.Controls.Add(new Label {
                Text = "AIS 本地伴侣", AutoSize = true, Font = new Font(Font.FontFamily, 22)
            });
            layout.Controls.Add(new Label { Text = Version + " · 完整在线版", AutoSize = true });
            AddManagedAccountControls(layout, dataDirectory);
            accountStatus = new Label { AutoSize = true, MaximumSize = new Size(515, 0), Margin = new Padding(3, 14, 3, 4) };
            layout.Controls.Add(accountStatus);
            var accountControls = new FlowLayoutPanel { AutoSize = true, Width = 515, WrapContents = true };
            layout.Controls.Add(accountControls);
            AddButton(accountControls, "创建测试会话", delegate { ChangeAccount(delegate { account.SignIn(DateTime.UtcNow); }); });
            AddButton(accountControls, "退出测试账户", delegate { ChangeAccount(account.SignOut); });
            AddButton(accountControls, "清除账户数据", delegate { ChangeAccount(account.Clear); });
            status = new Label { Text = "服务已停止", AutoSize = true, Margin = new Padding(3, 16, 3, 8) };
            layout.Controls.Add(status);
            endpointBox = new TextBox { Text = CurrentEndpoint, ReadOnly = true, Width = 420 };
            layout.Controls.Add(endpointBox);
            layout.Controls.Add(new Label {
                Text = "在本机酒馆选择 Custom (OpenAI-compatible)，填入端点和配对密钥，刷新后选择真实 Gemini 模型（离线验证可选 ais-offline）。",
                AutoSize = true, MaximumSize = new Size(500, 0), Margin = new Padding(3, 6, 3, 10)
            });
            var controls = new FlowLayoutPanel { AutoSize = true, Width = 515, WrapContents = true };
            layout.Controls.Add(controls);
            start = AddButton(controls, "启动服务", StartWorker);
            stop = AddButton(controls, "停止服务", delegate { StopWorker(); status.Text = "服务已停止"; UpdateTrayState(); });
            AddButton(controls, "复制端点", delegate { Copy(CurrentEndpoint); });
            AddButton(controls, "复制配对密钥", delegate {
                try {
                    copiedPairingKey = PairingKey();
                    Copy(copiedPairingKey);
                    clearClipboard.Stop();
                    clearClipboard.Start();
                } catch (Exception) { status.Text = "无法读取配对密钥。"; }
            });
            AddButton(controls, "删除密钥并停止", Forget);
            AddButton(controls, "服务与网络配置", OpenSettingsDialog);
            stop.Enabled = false;
            var diagnosticControls = new FlowLayoutPanel { AutoSize = true, Width = 515, WrapContents = true, Margin = new Padding(3, 12, 3, 2) };
            layout.Controls.Add(diagnosticControls);
            refresh = AddButton(diagnosticControls, "刷新诊断", delegate { ReadDiagnostics(false); });
            export = AddButton(diagnosticControls, "导出诊断报告", delegate { ReadDiagnostics(true); });
            diagnosticSummary = new Label { AutoSize = true, MaximumSize = new Size(515, 0), Margin = new Padding(3, 4, 3, 8) };
            layout.Controls.Add(diagnosticSummary);

            InitializeTray();
            if (registerSingleInstanceSignal) RegisterShowWindowSignal();
            RegisterShutdownSignal();

            clearClipboard = new System.Windows.Forms.Timer { Interval = 60000 };
            clearClipboard.Tick += delegate { ClearPairingClipboard(); };
            diagnosticTimeout = new System.Windows.Forms.Timer { Interval = 3000 };
            diagnosticTimeout.Tick += delegate {
                CompleteDiagnosticRequest();
                diagnosticSummary.Text = "诊断读取超时。请稍后重试。";
            };
            accountExpiry = new System.Windows.Forms.Timer { Interval = 24 * 60 * 60 * 1000 };
            accountExpiry.Tick += delegate { accountExpiry.Stop(); RefreshAccount(); };
            workerRecoveryTimer = new System.Windows.Forms.Timer { Interval = 1000 };
            workerRecoveryTimer.Tick += delegate {
                workerRecoveryTimer.Stop();
                if (!userRequestedStop && worker == null && !IsDisposed) {
                    StartWorkerInternal(true);
                }
            };
            RegisterSystemEvents();
            Activated += delegate { RefreshAccount(); };
            Resize += delegate {
                if (WindowState == FormWindowState.Minimized && appSettings.MinimizeToTray && trayIcon != null) {
                    HideToTray();
                }
            };
            FormClosing += OnFormClosingHandler;
            FormClosed += delegate { CleanupTrayAndSignals(); };
            Shown += delegate {
                if (resumeService || (autostartLaunch && appSettings.AutoStartService)) {
                    StartWorker();
                }
                if (autostartLaunch && appSettings.MinimizeToTray) {
                    HideToTray();
                }
            };
            RefreshAccount();
            ShowDiagnostics();
            UpdateTrayState();
        }

        private void InitializeTray() {
            var menu = new ContextMenuStrip();
            var showItem = new ToolStripMenuItem("显示主窗口");
            showItem.Click += delegate { RestoreFromTray(); };
            trayStatusItem = new ToolStripMenuItem("状态：服务已停止") { Enabled = false };
            trayStartItem = new ToolStripMenuItem("启动服务");
            trayStartItem.Click += delegate { StartWorker(); };
            trayStopItem = new ToolStripMenuItem("停止服务") { Enabled = false };
            trayStopItem.Click += delegate { StopWorker(); status.Text = "服务已停止"; UpdateTrayState(); };
            var exitItem = new ToolStripMenuItem("退出程序");
            exitItem.Click += delegate { ExplicitExit(); };
            menu.Items.AddRange(new ToolStripItem[] {
                showItem,
                new ToolStripSeparator(),
                trayStatusItem,
                trayStartItem,
                trayStopItem,
                new ToolStripSeparator(),
                exitItem
            });
            trayIcon = new NotifyIcon {
                Icon = SystemIcons.Application,
                Text = "AIS 本地伴侣",
                ContextMenuStrip = menu,
                Visible = true
            };
            trayIcon.DoubleClick += delegate { RestoreFromTray(); };
        }

        private void RegisterShowWindowSignal() {
            try {
                bool created;
                showWindowSignal = new EventWaitHandle(false, EventResetMode.AutoReset, "Local\\AisCompanionShowWindow", out created);
                showWindowWaitHandle = ThreadPool.RegisterWaitForSingleObject(
                    showWindowSignal,
                    delegate {
                        try { BeginInvoke((Action)RestoreFromTray); }
                        catch (InvalidOperationException) {}
                    },
                    null,
                    -1,
                    false);
            } catch (Exception) {}
        }

        private void RegisterShutdownSignal() {
            try {
                bool created;
                shutdownSignal = new EventWaitHandle(false, EventResetMode.AutoReset, "Local\\AisCompanionShutdown", out created);
                shutdownWaitHandle = ThreadPool.RegisterWaitForSingleObject(
                    shutdownSignal,
                    delegate {
                        try { BeginInvoke((Action)ExplicitExit); }
                        catch (InvalidOperationException) {}
                    },
                    null,
                    -1,
                    false);
            } catch (Exception) {}
        }

        internal void HideToTray() {
            Hide();
            ShowInTaskbar = false;
            UpdateTrayState();
        }

        internal void RestoreFromTray() {
            ShowInTaskbar = true;
            Show();
            if (WindowState == FormWindowState.Minimized) WindowState = FormWindowState.Normal;
            Activate();
            BringToFront();
        }

        internal void ExplicitExit() {
            explicitExit = true;
            Close();
        }

        private void OnFormClosingHandler(object sender, FormClosingEventArgs e) {
            if (!explicitExit && appSettings != null && appSettings.CloseToTray && e.CloseReason == CloseReason.UserClosing) {
                e.Cancel = true;
                HideToTray();
                return;
            }
            managedAccountPoll.Stop();
            ClearPairingClipboard();
            CompleteDiagnosticRequest();
            StopWorker();
        }

        private void RegisterSystemEvents() {
            if (systemEventsRegistered) return;
            try {
                NetworkChange.NetworkAddressChanged += OnSystemNetworkAddressChanged;
                NetworkChange.NetworkAvailabilityChanged += OnSystemNetworkAvailabilityChanged;
                SystemEvents.PowerModeChanged += OnSystemPowerModeChanged;
                systemEventsRegistered = true;
            } catch (Exception) {}
        }

        private void UnregisterSystemEvents() {
            if (!systemEventsRegistered) return;
            systemEventsRegistered = false;
            try { NetworkChange.NetworkAddressChanged -= OnSystemNetworkAddressChanged; } catch (Exception) {}
            try { NetworkChange.NetworkAvailabilityChanged -= OnSystemNetworkAvailabilityChanged; } catch (Exception) {}
            try { SystemEvents.PowerModeChanged -= OnSystemPowerModeChanged; } catch (Exception) {}
        }

        private void OnSystemNetworkAddressChanged(object sender, EventArgs e) {
            bool avail = true;
            try { avail = NetworkInterface.GetIsNetworkAvailable(); } catch (Exception) {}
            NotifyWorkerNetworkChangeAsync(avail, "windows_network_address_changed");
        }

        private void OnSystemNetworkAvailabilityChanged(object sender, NetworkAvailabilityEventArgs e) {
            NotifyWorkerNetworkChangeAsync(e.IsAvailable, e.IsAvailable ? "windows_network_available" : "windows_network_lost");
        }

        private void OnSystemPowerModeChanged(object sender, PowerModeChangedEventArgs e) {
            if (e.Mode == PowerModes.Resume) {
                bool avail = true;
                try { avail = NetworkInterface.GetIsNetworkAvailable(); } catch (Exception) {}
                NotifyWorkerNetworkChangeAsync(avail, "windows_power_resume");
            }
        }

        private void NotifyWorkerNetworkChangeAsync(bool available, string reason) {
            if (worker == null || !IsWorkerResponsiveState()) return;
            ThreadPool.QueueUserWorkItem(delegate {
                SendControlRequest("network.changed", new Dictionary<string, object> {
                    { "available", available },
                    { "reason", reason ?? "windows_network_changed" }
                });
            });
        }

        private void CleanupTrayAndSignals() {
            UnregisterSystemEvents();
            if (workerRecoveryTimer != null) {
                try { workerRecoveryTimer.Stop(); workerRecoveryTimer.Dispose(); } catch (Exception) {}
            }
            if (shutdownWaitHandle != null) {
                try { shutdownWaitHandle.Unregister(null); } catch (Exception) {}
                shutdownWaitHandle = null;
            }
            if (shutdownSignal != null) {
                try { shutdownSignal.Dispose(); } catch (Exception) {}
                shutdownSignal = null;
            }
            if (showWindowWaitHandle != null) {
                try { showWindowWaitHandle.Unregister(null); } catch (Exception) {}
                showWindowWaitHandle = null;
            }
            if (showWindowSignal != null) {
                try { showWindowSignal.Dispose(); } catch (Exception) {}
                showWindowSignal = null;
            }
            if (trayIcon != null) {
                try {
                    trayIcon.Visible = false;
                    trayIcon.Dispose();
                } catch (Exception) {}
                trayIcon = null;
            }
        }

        private bool IsWorkerResponsiveState() {
            return serviceState == "running" ||
                   serviceState == "network_recovering" ||
                   serviceState == "runtime_recovering" ||
                   serviceState == "reauth_required";
        }

        private void UpdateTrayState() {
            if (trayIcon == null) return;
            string label;
            switch (serviceState) {
            case "running":
                label = "运行中 (127.0.0.1:" + CurrentPort.ToString(CultureInfo.InvariantCulture) + ")";
                break;
            case "starting":
                label = "启动中…";
                break;
            case "network_recovering":
                label = "网络恢复中…";
                break;
            case "runtime_recovering":
                label = "核心恢复中…";
                break;
            case "reauth_required":
                label = "需要重新认证";
                break;
            case "stopping":
                label = "停止中…";
                break;
            case "fatal_error":
            case "failed":
                label = "故障已停止";
                break;
            default:
                label = "已停止";
                break;
            }
            trayStatusItem.Text = "状态：" + label;
            bool busyOrActive = serviceState == "running" || serviceState == "starting" ||
                                serviceState == "network_recovering" || serviceState == "runtime_recovering" ||
                                serviceState == "reauth_required" || serviceState == "stopping";
            trayStartItem.Enabled = !busyOrActive;
            trayStopItem.Enabled = busyOrActive;
            string tip = "AIS 本地伴侣 - " + label;
            trayIcon.Text = tip.Length > 63 ? tip.Substring(0, 63) : tip;
        }

        private void OpenSettingsDialog() {
            using (var dialog = new Form {
                Text = "服务与网络配置", StartPosition = FormStartPosition.CenterParent,
                ClientSize = new Size(460, 410), FormBorderStyle = FormBorderStyle.FixedDialog,
                MaximizeBox = false, MinimizeBox = false, ShowInTaskbar = false
            }) {
                int y = 14;
                dialog.Controls.Add(new Label { Text = "监听端口 (127.0.0.1, 1024-65535)：", Left = 14, Top = y + 3, AutoSize = true });
                var portBox = new TextBox { Left = 260, Top = y, Width = 175, Text = appSettings.ListenPort.ToString(CultureInfo.InvariantCulture) };
                dialog.Controls.Add(portBox);
                y += 34;

                dialog.Controls.Add(new Label { Text = "队列容量 (0-32) / 超时秒数：", Left = 14, Top = y + 3, AutoSize = true });
                var queueSizeBox = new TextBox { Left = 260, Top = y, Width = 80, Text = appSettings.QueueMaxSize.ToString(CultureInfo.InvariantCulture) };
                var queueTimeoutBox = new TextBox { Left = 350, Top = y, Width = 85, Text = appSettings.QueueTimeoutSec.ToString(CultureInfo.InvariantCulture) };
                dialog.Controls.AddRange(new Control[] { queueSizeBox, queueTimeoutBox });
                y += 38;

                dialog.Controls.Add(new Label { Text = "代理模式：", Left = 14, Top = y + 3, AutoSize = true });
                var proxyModeBox = new ComboBox { Left = 120, Top = y, Width = 150, DropDownStyle = ComboBoxStyle.DropDownList };
                proxyModeBox.Items.AddRange(new object[] { "system", "direct", "http", "socks5" });
                proxyModeBox.SelectedItem = proxyConfig.Mode ?? "system";
                if (proxyModeBox.SelectedIndex < 0) proxyModeBox.SelectedIndex = 0;
                var proxySchemeBox = new ComboBox { Left = 280, Top = y, Width = 155, DropDownStyle = ComboBoxStyle.DropDownList };
                proxySchemeBox.Items.AddRange(new object[] { "http", "https", "socks5" });
                proxySchemeBox.SelectedItem = String.IsNullOrEmpty(proxyConfig.Scheme) ? "http" : proxyConfig.Scheme;
                if (proxySchemeBox.SelectedIndex < 0) proxySchemeBox.SelectedIndex = 0;
                dialog.Controls.AddRange(new Control[] { proxyModeBox, proxySchemeBox });
                y += 34;

                dialog.Controls.Add(new Label { Text = "代理主机 / 端口：", Left = 14, Top = y + 3, AutoSize = true });
                var proxyHostBox = new TextBox { Left = 140, Top = y, Width = 195, Text = proxyConfig.Host ?? "" };
                var proxyPortBox = new TextBox { Left = 345, Top = y, Width = 90, Text = proxyConfig.Port > 0 ? proxyConfig.Port.ToString(CultureInfo.InvariantCulture) : "" };
                dialog.Controls.AddRange(new Control[] { proxyHostBox, proxyPortBox });
                y += 34;

                dialog.Controls.Add(new Label { Text = "代理用户 / 密码：", Left = 14, Top = y + 3, AutoSize = true });
                var proxyUserBox = new TextBox { Left = 140, Top = y, Width = 135, Text = proxyConfig.Username ?? "" };
                var proxyPassBox = new TextBox { Left = 285, Top = y, Width = 150, Text = proxyConfig.Password ?? "", UseSystemPasswordChar = true };
                dialog.Controls.AddRange(new Control[] { proxyUserBox, proxyPassBox });
                y += 40;

                var minTrayCheck = new CheckBox { Text = "最小化时隐藏到系统托盘", Left = 14, Top = y, AutoSize = true, Checked = appSettings.MinimizeToTray };
                dialog.Controls.Add(minTrayCheck);
                y += 28;
                var closeTrayCheck = new CheckBox { Text = "关闭窗口时隐藏到系统托盘而不停止服务", Left = 14, Top = y, AutoSize = true, Checked = appSettings.CloseToTray };
                dialog.Controls.Add(closeTrayCheck);
                y += 28;
                var autoStartCheck = new CheckBox { Text = "开机自动启动（当前用户）", Left = 14, Top = y, AutoSize = true, Checked = appSettings.AutoStartEnabled };
                dialog.Controls.Add(autoStartCheck);
                y += 28;
                var autoServiceCheck = new CheckBox { Text = "开机启动后自动运行本地服务", Left = 14, Top = y, AutoSize = true, Checked = appSettings.AutoStartService };
                dialog.Controls.Add(autoServiceCheck);
                y += 40;

                var testProxyBtn = new Button { Text = "测试代理", Left = 14, Top = y, Width = 96 };
                var resetProxyBtn = new Button { Text = "恢复默认代理", Left = 118, Top = y, Width = 110 };
                var saveBtn = new Button { Text = "保存并应用", Left = 248, Top = y, Width = 96, DialogResult = DialogResult.OK };
                var cancelBtn = new Button { Text = "取消", Left = 352, Top = y, Width = 84, DialogResult = DialogResult.Cancel };

                Func<NetworkProxyConfig> readProxyFromDialog = delegate {
                    int pPort = 0;
                    Int32.TryParse(proxyPortBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out pPort);
                    return new NetworkProxyConfig {
                        Mode = Convert.ToString(proxyModeBox.SelectedItem) ?? "system",
                        Scheme = Convert.ToString(proxySchemeBox.SelectedItem) ?? "http",
                        Host = proxyHostBox.Text.Trim(),
                        Port = pPort,
                        Username = proxyUserBox.Text,
                        Password = proxyPassBox.Text
                    };
                };

                testProxyBtn.Click += delegate {
                    var reply = ControllerTestProxy(readProxyFromDialog());
                    string msg = reply != null && reply.Ok ? ExtractResultString(reply, "message", "代理测试完成。")
                        : (reply != null && !String.IsNullOrEmpty(reply.Error) ? reply.Error : "请先启动本地服务后测试代理连接。");
                    MessageBox.Show(dialog, msg, "代理连接检测", MessageBoxButtons.OK, MessageBoxIcon.Information);
                };
                resetProxyBtn.Click += delegate {
                    proxyModeBox.SelectedItem = "system";
                    proxySchemeBox.SelectedItem = "http";
                    proxyHostBox.Text = "";
                    proxyPortBox.Text = "";
                    proxyUserBox.Text = "";
                    proxyPassBox.Text = "";
                };

                dialog.Controls.AddRange(new Control[] { testProxyBtn, resetProxyBtn, saveBtn, cancelBtn });
                dialog.AcceptButton = saveBtn;
                dialog.CancelButton = cancelBtn;
                if (dialog.ShowDialog(this) != DialogResult.OK) return;

                int nextPort;
                if (!Int32.TryParse(portBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out nextPort) || nextPort < 1024 || nextPort > 65535) {
                    MessageBox.Show(this, "监听端口必须是 1024 到 65535 之间的整数。", "配置错误", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                    return;
                }
                int nextQueueSize = appSettings.QueueMaxSize;
                Int32.TryParse(queueSizeBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out nextQueueSize);
                int nextQueueTimeout = appSettings.QueueTimeoutSec;
                Int32.TryParse(queueTimeoutBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out nextQueueTimeout);

                if (nextPort != appSettings.ListenPort) {
                    var portReply = ControllerUpdateListenPort(nextPort);
                    if (portReply != null && !portReply.Ok) {
                        MessageBox.Show(this, "端口变更失败（可能已被占用），已恢复原端口 " + appSettings.ListenPort + "。", "端口配置", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                        return;
                    }
                    MessageBox.Show(this, "本地端点已更新为 " + CurrentEndpoint + "。\n请在酒馆（SillyTavern / TauriTavern）中更新 API 地址配置。", "端口已更新", MessageBoxButtons.OK, MessageBoxIcon.Information);
                }

                ControllerUpdateSchedulerConfig(nextQueueSize, nextQueueTimeout);
                var proxyReply = ControllerUpdateProxy(readProxyFromDialog(), false);
                if (proxyReply != null && !proxyReply.Ok) {
                    MessageBox.Show(this, "代理配置无效或无法应用：" + proxyReply.Error, "代理配置", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                }
                ControllerUpdateBackgroundSettings(minTrayCheck.Checked, closeTrayCheck.Checked, autoStartCheck.Checked, autoServiceCheck.Checked);
            }
        }

        private static Button AddButton(Control parent, string text, Action action) {
            var button = new Button { Text = text, AutoSize = true, Height = 32 };
            button.Click += delegate { action(); };
            parent.Controls.Add(button);
            return button;
        }

        private void ChangeAccount(Action change) {
            try { change(); }
            catch (Exception) {
                SetFixtureSession(0);
                accountStatus.Text = "无法修改本地测试账户，请检查账户数据目录后重试。";
                return;
            }
            RefreshAccount();
        }

        private void RefreshAccount() {
            accountExpiry.Stop();
            string state;
            long expiresAtMillis;
            DateTime utcNow = DateTime.UtcNow;
            try { state = account.State(utcNow, out expiresAtMillis); }
            catch (Exception) {
                SetFixtureSession(0);
                accountStatus.Text = "无法验证本地测试会话，请清除账户数据后重试。";
                return;
            }
            SetFixtureSession(expiresAtMillis);
            switch (state) {
            case "valid":
                accountStatus.Text = "本地测试会话有效。启动服务后在酒馆刷新模型，选择 ais-session-fixture。";
                accountExpiry.Interval = (int)Math.Max(1, expiresAtMillis - new DateTimeOffset(utcNow).ToUnixTimeMilliseconds());
                accountExpiry.Start();
                break;
            case "expired":
                accountStatus.Text = "本地测试会话已过期，可重新创建。";
                break;
            case "signed_out":
                accountStatus.Text = "本地测试账户已退出。";
                break;
            case "invalid":
                accountStatus.Text = "本地测试会话无效，请清除账户数据后重试。";
                break;
            default:
                accountStatus.Text = "尚未创建本地测试会话。无需录入真实账户。";
                break;
            }
        }

        private void SetFixtureSession(long expiry) {
            fixtureSessionExpiry = expiry;
            if (worker == null || serviceState != "running") return;
            try {
                worker.Process.StandardInput.WriteLine("fixture_session " + expiry.ToString(CultureInfo.InvariantCulture));
                worker.Process.StandardInput.Flush();
            } catch (IOException) {
                StopWorker();
                status.Text = "账户状态同步失败，已停止服务。";
            } catch (InvalidOperationException) {
                StopWorker();
                status.Text = "账户状态同步失败，已停止服务。";
            }
        }

        private void Copy(string value) {
            try { Clipboard.SetText(value); }
            catch (System.Runtime.InteropServices.ExternalException) { status.Text = "剪贴板忙，请重试。"; }
        }

        private void ClearPairingClipboard() {
            clearClipboard.Stop();
            try {
                if (copiedPairingKey != null && Clipboard.GetText() == copiedPairingKey) Clipboard.Clear();
            } catch (System.Runtime.InteropServices.ExternalException) {}
            copiedPairingKey = null;
        }

        private string PairingKey() {
            byte[] raw;
            if (File.Exists(pairingStore)) {
                raw = ProtectedData.Unprotect(File.ReadAllBytes(pairingStore), null, DataProtectionScope.CurrentUser);
            } else {
                Directory.CreateDirectory(Path.GetDirectoryName(pairingStore));
                raw = new byte[32];
                using (var random = RandomNumberGenerator.Create()) random.GetBytes(raw);
                string temporary = pairingStore + "." + Guid.NewGuid().ToString("N");
                try {
                    File.WriteAllBytes(temporary, ProtectedData.Protect(raw, null, DataProtectionScope.CurrentUser));
                    File.Move(temporary, pairingStore);
                } finally {
                    if (File.Exists(temporary)) File.Delete(temporary);
                }
            }
            try {
                if (raw.Length != 32) throw new CryptographicException("Invalid pairing key");
                return Convert.ToBase64String(raw).TrimEnd('=').Replace('+', '-').Replace('/', '_');
            } finally { Array.Clear(raw, 0, raw.Length); }
        }

        private void StartWorker() {
            userRequestedStop = false;
            workerRecoveryAttempts = 0;
            if (workerRecoveryTimer != null) workerRecoveryTimer.Stop();
            StartWorkerInternal(false);
        }

        private void StartWorkerInternal(bool isRecovery) {
            if (worker != null) return;
            try {
                RefreshAccount();
                string key = PairingKey();
                string executable = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe");
                var process = new Process {
                    StartInfo = new ProcessStartInfo(executable) {
                        UseShellExecute = false, CreateNoWindow = true,
                        RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true
                    },
                    EnableRaisingEvents = true
                };
                var session = new WorkerSession(process);
                process.OutputDataReceived += delegate(object sender, DataReceivedEventArgs args) {
                    if (args.Data == null) return;
                    if (args.Data.StartsWith("ready ", StringComparison.Ordinal)) {
                        string announced = args.Data.Substring("ready ".Length).Trim();
                        OnWorker(session, delegate {
                            serviceState = "running";
                            workerRunningSinceUtc = DateTime.UtcNow;
                            if (!String.IsNullOrEmpty(announced)) endpointBox.Text = announced;
                            status.Text = "本地服务运行中";
                            UpdateTrayState();
                            SetFixtureSession(fixtureSessionExpiry);
                            if (worker == session) {
                                RestoreManagedAccount();
                                ReadDiagnostics(false);
                            }
                        });
                    } else if (args.Data.StartsWith(CtrlReplyPrefix, StringComparison.Ordinal)) {
                        string body = args.Data.Substring(CtrlReplyPrefix.Length);
                        var parsed = CompanionController.ParseReply(body);
                        if (parsed != null && !String.IsNullOrEmpty(parsed.Id)) {
                            lock (session.CtrlLock) {
                                session.CtrlReplies[parsed.Id] = body;
                                Monitor.PulseAll(session.CtrlLock);
                            }
                        }
                    } else if (args.Data.StartsWith(CtrlEventPrefix, StringComparison.Ordinal)) {
                        string body = args.Data.Substring(CtrlEventPrefix.Length);
                        OnWorker(session, delegate { DispatchControlEvent(body); });
                    } else if (args.Data.StartsWith("account_result ", StringComparison.Ordinal)) {
                        lock (session.AccountReplyLock) {
                            session.AccountReply = args.Data.Substring("account_result ".Length);
                            Monitor.Pulse(session.AccountReplyLock);
                        }
                    } else if (args.Data.StartsWith("account_status ", StringComparison.Ordinal)) {
                        string payload = args.Data.Substring("account_status ".Length);
                        OnWorker(session, delegate {
                            HandleManagedAccountPush(payload);
                        });
                    } else if (args.Data.StartsWith(DiagnosticsPrefix, StringComparison.Ordinal)) {
                        session.LatestDiagnostic = args.Data.Substring(DiagnosticsPrefix.Length);
                        OnWorker(session, delegate {
                            TakeDiagnostic(session.LatestDiagnostic);
                            ShowDiagnostics();
                            bool save = exportPending;
                            CompleteDiagnosticRequest();
                            if (save) SaveReport();
                        });
                    }
                };
                process.ErrorDataReceived += delegate(object sender, DataReceivedEventArgs args) {
                    if (args.Data == "start_error local_port_unavailable" || args.Data == "start_error port_unavailable")
                        session.StartError = "port_unavailable";
                    else if (args.Data == "start_error core_initialization_failed")
                        session.StartError = "core_initialization_failed";
                    else if (args.Data == "start_error proxy_config_error")
                        session.StartError = "proxy_config_error";
                };
                process.Exited += delegate {
                    session.Exited = true;
                    lock (session.CtrlLock) { Monitor.PulseAll(session.CtrlLock); }
                    OnWorker(session, WorkerExited);
                };
                worker = session;
                serviceState = isRecovery ? "runtime_recovering" : "starting";
                serviceError = "";
                lastDiagnostic = null;
                status.Text = isRecovery ? "正在自动恢复伴侣工作进程…" : "正在启动伴侣核心…";
                start.Enabled = false;
                stop.Enabled = true;
                UpdateTrayState();
                ShowDiagnostics();
                process.Start();
                process.BeginOutputReadLine();
                process.BeginErrorReadLine();
                process.StandardInput.WriteLine(new JavaScriptSerializer().Serialize(new Dictionary<string, object> {
                    { "pairingKey", key },
                    { "listen", "127.0.0.1:" + CurrentPort.ToString(CultureInfo.InvariantCulture) },
                    { "fixtureSessionExpiry", fixtureSessionExpiry },
                    { "cacheDir", runtimeCacheDirectory },
                    { "proxyConfig", proxyConfig.ToCoreObject() },
                    { "maxQueueSize", appSettings.QueueMaxSize },
                    { "queueTimeoutMs", (long)appSettings.QueueTimeoutSec * 1000L },
                    { "eventsSubscribe", true }
                }));
                process.StandardInput.Flush();
            } catch (Exception) {
                StopWorkerInternal(false);
                serviceState = "fatal_error";
                serviceError = "worker_start_failed";
                status.Text = "无法启动工作进程或读取配对密钥。";
                UpdateTrayState();
                ShowDiagnostics();
            }
        }

        private void DispatchControlEvent(string json) {
            try {
                var map = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(json);
                if (map == null) return;
                string type = DiagnosticValue(map, "type", "");
                long ts = 0;
                object tsObj;
                if (map.TryGetValue("timestamp_ms", out tsObj) && tsObj != null) {
                    try { ts = Convert.ToInt64(tsObj, CultureInfo.InvariantCulture); } catch (Exception) {}
                }
                object payload = null;
                map.TryGetValue("payload", out payload);
                var payloadMap = payload as Dictionary<string, object>;
                if (type == "service_state_changed" && payloadMap != null) {
                    string nextState = DiagnosticValue(payloadMap, "state", "");
                    if (!String.IsNullOrEmpty(nextState) && worker != null) {
                        serviceState = nextState;
                        if (nextState == "running") status.Text = "本地服务运行中";
                        else if (nextState == "network_recovering") status.Text = "检测到网络变化，正在恢复连接…";
                        else if (nextState == "runtime_recovering") status.Text = "正在恢复核心运行时…";
                        else if (nextState == "reauth_required") status.Text = "账户需要重新认证，请重新导入凭据。";
                        UpdateTrayState();
                    }
                } else if (type == "recovery_state_changed" && payloadMap != null) {
                    bool rebuild = DiagnosticValue(payloadMap, "rebuild_recommended", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                    bool inProgress = DiagnosticValue(payloadMap, "in_progress", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                    if (rebuild && !inProgress && proxyConfig != null && proxyConfig.Mode == "system" &&
                        Interlocked.CompareExchange(ref proxyRebuildInFlight, 1, 0) == 0) {
                        ThreadPool.QueueUserWorkItem(delegate {
                            try {
                                ControllerUpdateProxy(proxyConfig.Clone(), false);
                            } catch (Exception) {}
                            finally { Interlocked.Exchange(ref proxyRebuildInFlight, 0); }
                        });
                    }
                }
                controller.RaiseControlEvent(type, ts, payload);
            } catch (Exception) {}
        }

        internal ControlRpcReply SendControlRequest(string method, Dictionary<string, object> parameters) {
            WorkerSession current = worker;
            if (current == null || current.Exited || !IsWorkerResponsiveState()) {
                return new ControlRpcReply { Ok = false, ErrorCode = "service_not_running", Error = "本地服务未启动。" };
            }
            string id = "c" + Interlocked.Increment(ref ctrlSeq).ToString(CultureInfo.InvariantCulture);
            var envelope = new Dictionary<string, object> {
                { "id", id },
                { "method", method }
            };
            if (parameters != null) envelope["params"] = parameters;
            string line = "ctrl " + new JavaScriptSerializer().Serialize(envelope);
            try {
                lock (current.CtrlLock) {
                    current.CtrlReplies.Remove(id);
                    current.Process.StandardInput.WriteLine(line);
                    current.Process.StandardInput.Flush();
                    long deadline = Environment.TickCount + 8000;
                    string replyJson;
                    while (!current.CtrlReplies.TryGetValue(id, out replyJson)) {
                        if (current.Exited || worker != current) {
                            return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "service_not_running", Error = "工作进程已退出。" };
                        }
                        int remaining = (int)(deadline - Environment.TickCount);
                        if (remaining <= 0) return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "request_timeout", Error = "控制请求超时。" };
                        Monitor.Wait(current.CtrlLock, Math.Min(remaining, 250));
                    }
                    current.CtrlReplies.Remove(id);
                    return CompanionController.ParseReply(replyJson);
                }
            } catch (Exception) {
                return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "service_not_running", Error = "工作进程通信中断。" };
            }
        }

        private static string ExtractResultString(ControlRpcReply reply, string key, string fallback) {
            if (reply == null || reply.Result == null) return fallback;
            var map = reply.Result as Dictionary<string, object>;
            if (map == null) return fallback;
            return DiagnosticValue(map, key, fallback);
        }

        // CompanionController bridge methods
        internal string GetServiceState() { return serviceState; }
        internal void ControllerStartService() { StartWorker(); }
        internal void ControllerStopService() { StopWorker(); status.Text = "服务已停止"; UpdateTrayState(); }
        internal AppSettings ControllerGetAppSettings() { return appSettings.Clone(); }
        internal Dictionary<string, object> ControllerGetProxyRedacted() { return proxyConfig.ToRedactedObject(); }
        internal List<AccountRecord> ControllerListAccounts() { return managedAccount.ListAccounts(); }
        internal AccountRecord ControllerGetActiveAccount() { return managedAccount.GetActiveAccount(); }
        internal ControlRpcReply ControllerSendControl(string method, Dictionary<string, object> parameters) { return SendControlRequest(method, parameters); }

        internal void ControllerUpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            appSettings.MinimizeToTray = minimizeToTray;
            appSettings.CloseToTray = closeToTray;
            appSettings.AutoStartEnabled = autoStartEnabled;
            appSettings.AutoStartService = autoStartService;
            configStore.SaveSettings(appSettings);
            try {
                AutoStartManager.SetEnabled(autoStartEnabled, Application.ExecutablePath);
            } catch (Exception) {}
        }

        internal ControlRpcReply ControllerUpdateListenPort(int port) {
            if (port < 1024 || port > 65535) {
                return new ControlRpcReply { Ok = false, ErrorCode = "invalid_input", Error = "端口范围必须在 1024-65535 之间。" };
            }
            if (port == appSettings.ListenPort) {
                return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "listen_port", port }, { "base_url", CurrentEndpoint } } };
            }
            if (IsWorkerResponsiveState()) {
                var reply = SendControlRequest("config.update_port", new Dictionary<string, object> { { "port", port } });
                if (reply == null || !reply.Ok) return reply ?? new ControlRpcReply { Ok = false, ErrorCode = "port_unavailable" };
            }
            appSettings.ListenPort = port;
            configStore.SaveSettings(appSettings);
            endpointBox.Text = CurrentEndpoint;
            UpdateTrayState();
            ShowDiagnostics();
            return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "listen_port", port }, { "base_url", CurrentEndpoint }, { "reconfigure_client_hint", true } } };
        }

        internal ControlRpcReply ControllerUpdateSchedulerConfig(int maxQueueSize, int queueTimeoutSec) {
            appSettings.QueueMaxSize = maxQueueSize;
            appSettings.QueueTimeoutSec = queueTimeoutSec;
            appSettings.Normalize();
            configStore.SaveSettings(appSettings);
            if (IsWorkerResponsiveState()) {
                return SendControlRequest("config.update_scheduler", new Dictionary<string, object> {
                    { "max_queue_size", appSettings.QueueMaxSize },
                    { "queue_timeout_ms", (long)appSettings.QueueTimeoutSec * 1000L }
                });
            }
            return new ControlRpcReply { Ok = true };
        }

        internal ControlRpcReply ControllerUpdateProxy(NetworkProxyConfig cfg, bool forceCancel) {
            if (cfg == null) cfg = new NetworkProxyConfig();
            if (IsWorkerResponsiveState()) {
                var parameters = new Dictionary<string, object> {
                    { "proxy", cfg.ToCoreObject() },
                    { "force_cancel", forceCancel }
                };
                var active = managedAccount.GetActiveAccount();
                byte[] creds = null;
                try {
                    if (active != null) {
                        creds = managedAccount.LoadCredentials(active.Id);
                        parameters["credentials_base64"] = Convert.ToBase64String(creds);
                    }
                    var reply = SendControlRequest("config.update_proxy", parameters);
                    if (reply != null && reply.Ok) {
                        proxyConfig = cfg.Clone();
                        configStore.SaveProxy(proxyConfig);
                    }
                    return reply;
                } finally {
                    if (creds != null) Array.Clear(creds, 0, creds.Length);
                }
            }
            proxyConfig = cfg.Clone();
            configStore.SaveProxy(proxyConfig);
            return new ControlRpcReply { Ok = true, Result = proxyConfig.ToRedactedObject() };
        }

        internal ControlRpcReply ControllerTestProxy(NetworkProxyConfig cfg) {
            return SendControlRequest("config.test_proxy", new Dictionary<string, object> { { "proxy", (cfg ?? new NetworkProxyConfig()).ToCoreObject() } });
        }

        internal ControlRpcReply ControllerResetProxy() {
            return ControllerUpdateProxy(new NetworkProxyConfig(), false);
        }

        internal AccountRecord ControllerAddAccount(string displayName, byte[] credentials, bool setActive) {
            string checkRaw = CheckManagedAccount(credentials) ?? "invalid";
            bool bound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
            string result = bound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
            if (result != "stored_offline" && result != "mock_ready") throw new InvalidDataException("Invalid account credentials.");
            var rec = managedAccount.AddAccount(displayName, credentials, bound, setActive);
            RefreshAccountSelector();
            if (setActive && IsWorkerResponsiveState()) {
                SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", rec.Id },
                    { "display_name", rec.DisplayName },
                    { "credentials_base64", Convert.ToBase64String(credentials) },
                    { "force_cancel", true }
                });
            }
            return rec;
        }

        internal AccountRecord ControllerUpdateAccountCredentials(string accountId, byte[] credentials) {
            string checkRaw = CheckManagedAccount(credentials) ?? "invalid";
            bool bound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
            string result = bound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
            if (result != "stored_offline" && result != "mock_ready") throw new InvalidDataException("Invalid account credentials.");
            var rec = managedAccount.UpdateCredentials(accountId, credentials, bound);
            RefreshAccountSelector();
            if (rec.Active && IsWorkerResponsiveState()) {
                SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", rec.Id },
                    { "display_name", rec.DisplayName },
                    { "credentials_base64", Convert.ToBase64String(credentials) },
                    { "force_cancel", true }
                });
            }
            return rec;
        }

        internal AccountRecord ControllerRenameAccount(string accountId, string displayName) {
            var rec = managedAccount.RenameAccount(accountId, displayName);
            RefreshAccountSelector();
            return rec;
        }

        internal ControlRpcReply ControllerSwitchActiveAccount(string accountId, bool forceCancel) {
            var target = managedAccount.GetAccount(accountId);
            if (target == null) return new ControlRpcReply { Ok = false, ErrorCode = "not_found", Error = "Account not found." };
            byte[] creds = null;
            try {
                creds = managedAccount.LoadCredentials(accountId);
                if (IsWorkerResponsiveState()) {
                    var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                        { "account_id", target.Id },
                        { "display_name", target.DisplayName },
                        { "credentials_base64", Convert.ToBase64String(creds) },
                        { "force_cancel", forceCancel }
                    });
                    if (reply != null && reply.Ok) {
                        managedAccount.SetActiveAccount(accountId);
                        RefreshAccountSelector();
                    }
                    return reply;
                }
                managedAccount.SetActiveAccount(accountId);
                RefreshAccountSelector();
                return new ControlRpcReply { Ok = true };
            } finally {
                if (creds != null) Array.Clear(creds, 0, creds.Length);
            }
        }

        internal bool ControllerDeleteAccount(string accountId, bool forceCancel) {
            var target = managedAccount.GetAccount(accountId);
            if (target == null) return false;
            if (target.Active && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.clear_active", new Dictionary<string, object> { { "force_cancel", forceCancel } });
                if (reply != null && !reply.Ok && reply.ErrorCode == "busy") return false;
            }
            bool wasActive;
            string nextActiveId;
            bool ok = managedAccount.DeleteAccount(accountId, out wasActive, out nextActiveId);
            RefreshAccountSelector();
            if (ok && wasActive && !String.IsNullOrEmpty(nextActiveId)) {
                ControllerSwitchActiveAccount(nextActiveId, true);
            }
            return ok;
        }

        internal ControlRpcReply ControllerVerifyAccount(string accountId) {
            byte[] creds = null;
            try {
                creds = managedAccount.LoadCredentials(accountId);
                return SendControlRequest("account.verify", new Dictionary<string, object> {
                    { "account_id", accountId },
                    { "credentials_base64", Convert.ToBase64String(creds) }
                });
            } finally {
                if (creds != null) Array.Clear(creds, 0, creds.Length);
            }
        }

        internal ControlRpcReply ControllerConfigureUpdates(string channel, bool autoCheckEnabled, int checkIntervalHours) {
            appSettings.UpdateChannel = channel == "prerelease" ? "prerelease" : "stable";
            appSettings.AutoCheckUpdates = autoCheckEnabled;
            appSettings.UpdateCheckIntervalHours = checkIntervalHours;
            appSettings.Normalize();
            configStore.SaveSettings(appSettings);
            if (IsWorkerResponsiveState()) {
                return SendControlRequest("update.config", new Dictionary<string, object> {
                    { "channel", appSettings.UpdateChannel },
                    { "auto_check_enabled", appSettings.AutoCheckUpdates },
                    { "check_interval_hours", appSettings.UpdateCheckIntervalHours }
                });
            }
            return new ControlRpcReply {
                Ok = true,
                Result = new Dictionary<string, object> {
                    { "channel", appSettings.UpdateChannel },
                    { "auto_check_enabled", appSettings.AutoCheckUpdates },
                    { "check_interval_hours", appSettings.UpdateCheckIntervalHours }
                }
            };
        }

        internal ControlRpcReply ControllerApplyDownloadedUpdate(string packageDirectory, string trustedSignerSha256, bool forceDuringGeneration) {
            if (String.IsNullOrEmpty(packageDirectory) || !Directory.Exists(packageDirectory)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "更新解包目录不存在。" };
            }
            if (String.IsNullOrEmpty(trustedSignerSha256)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "必须提供独立可信签名证书 SHA-256 指纹，拒绝无签名升级。" };
            }
            string[] pins = trustedSignerSha256.Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries);
            if (pins.Length == 0) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "签名证书指纹格式无效。" };
            }
            foreach (string rawPin in pins) {
                if (!Regex.IsMatch(rawPin.Trim(), "^[a-fA-F0-9]{64}$")) {
                    return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "签名证书 SHA-256 指纹格式无效。" };
                }
            }
            // Never interrupt an active generation automatically.
            if (!forceDuringGeneration && IsWorkerResponsiveState()) {
                var qReply = SendControlRequest("queue.status", null);
                if (qReply != null && qReply.Ok && qReply.Result is Dictionary<string, object>) {
                    var qMap = (Dictionary<string, object>)qReply.Result;
                    int runningCount = 0;
                    Int32.TryParse(DiagnosticValue(qMap, "running", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out runningCount);
                    if (runningCount > 0) {
                        return new ControlRpcReply {
                            Ok = false,
                            ErrorCode = "update_busy_generating",
                            Error = "当前存在正在执行的模型生成请求，请待生成完成后再执行升级。"
                        };
                    }
                }
            }
            string updaterScript = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "Update.ps1");
            if (!File.Exists(updaterScript)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "未找到已安装的签名更新脚本 Update.ps1。" };
            }
            try {
                string args = "-NoProfile -ExecutionPolicy Bypass -File \"" + updaterScript +
                    "\" -PackageDirectory \"" + packageDirectory + "\" -SignerSha256 \"" + trustedSignerSha256.Trim() + "\"";
                Process.Start(new ProcessStartInfo("powershell.exe", args) {
                    UseShellExecute = false,
                    CreateNoWindow = true,
                    WorkingDirectory = Path.GetDirectoryName(AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\')) ?? Environment.CurrentDirectory
                });
                return new ControlRpcReply {
                    Ok = true,
                    Result = new Dictionary<string, object> { { "launched", true }, { "updater", updaterScript } }
                };
            } catch (Exception e) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "无法启动更新程序：" + e.Message };
            }
        }

        private void OnWorker(WorkerSession session, Action callback) {
            try { BeginInvoke((Action)delegate { if (worker == session) callback(); }); }
            catch (InvalidOperationException) {}
        }

        private void WorkerExited() {
            bool wasStarting = serviceState == "starting";
            bool wasRunning = serviceState == "running" || serviceState == "network_recovering";
            WorkerSession session = worker;
            string startErr = session != null ? session.StartError : null;
            StopWorkerInternal(false);

            // Reset backoff counter if the worker stayed healthy for at least 5 minutes.
            if (workerRunningSinceUtc != DateTime.MinValue && (DateTime.UtcNow - workerRunningSinceUtc).TotalMinutes >= 5.0) {
                workerRecoveryAttempts = 0;
            }
            workerRunningSinceUtc = DateTime.MinValue;

            bool nonRecoverable = userRequestedStop ||
                startErr == "port_unavailable" ||
                startErr == "proxy_config_error" ||
                startErr == "core_initialization_failed" ||
                managedAccountState == "expired" ||
                managedAccountState == "restricted";

            if (!nonRecoverable && wasRunning && workerRecoveryAttempts < WorkerRecoveryBackoffMs.Length) {
                int delayMs = WorkerRecoveryBackoffMs[workerRecoveryAttempts];
                workerRecoveryAttempts++;
                serviceState = "runtime_recovering";
                serviceError = "worker_exited";
                status.Text = String.Format(CultureInfo.InvariantCulture,
                    "工作进程意外退出，将于 {0} 秒后执行第 {1}/{2} 次自动恢复…",
                    delayMs / 1000, workerRecoveryAttempts, WorkerRecoveryBackoffMs.Length);
                start.Enabled = false;
                stop.Enabled = true;
                UpdateTrayState();
                ShowDiagnostics();
                controller.RaiseControlEvent("service_state_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                    new Dictionary<string, object> {
                        { "state", "runtime_recovering" },
                        { "reason", "worker_exited" },
                        { "attempt", workerRecoveryAttempts },
                        { "max_attempts", WorkerRecoveryBackoffMs.Length }
                    });
                workerRecoveryTimer.Interval = delayMs;
                workerRecoveryTimer.Start();
                return;
            }

            serviceState = (startErr != null || workerRecoveryAttempts >= WorkerRecoveryBackoffMs.Length) ? "fatal_error" : "failed";
            serviceError = startErr ?? (wasStarting ? "worker_start_failed" : "worker_exited");
            switch (serviceError) {
            case "port_unavailable": status.Text = "启动失败，本地端口 " + CurrentPort.ToString(CultureInfo.InvariantCulture) + " 被占用。"; break;
            case "proxy_config_error": status.Text = "启动失败，代理配置无效，请检查服务与网络配置。"; break;
            case "core_initialization_failed": status.Text = "核心初始化失败，请导出诊断报告。"; break;
            default:
                status.Text = workerRecoveryAttempts >= WorkerRecoveryBackoffMs.Length
                    ? "工作进程多次异常退出，已停止自动重启，请导出诊断报告。"
                    : "工作进程已退出，可重新启动。";
                break;
            }
            UpdateTrayState();
            ShowDiagnostics();
            controller.RaiseControlEvent("service_state_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                new Dictionary<string, object> { { "state", serviceState }, { "reason", serviceError } });
        }

        private void StopWorker() {
            StopWorkerInternal(true);
        }

        private void StopWorkerInternal(bool byUser) {
            if (byUser) {
                userRequestedStop = true;
                workerRecoveryAttempts = 0;
                if (workerRecoveryTimer != null) workerRecoveryTimer.Stop();
            }
            WorkerSession session = worker;
            worker = null;
            if (session != null) {
                session.Exited = true;
                serviceState = "stopping";
                UpdateTrayState();
                lock (session.CtrlLock) { Monitor.PulseAll(session.CtrlLock); }
                Process process = session.Process;
                try {
                    if (!process.HasExited) {
                        process.StandardInput.Close();
                        if (!process.WaitForExit(5000)) {
                            process.Kill();
                            process.WaitForExit(1000);
                            serviceError = "worker_force_stopped";
                        }
                    }
                    if (process.HasExited) {
                        process.WaitForExit();
                        TakeDiagnostic(session.LatestDiagnostic);
                    }
                } catch (InvalidOperationException) { serviceError = "worker_stop_unconfirmed"; }
                catch (System.ComponentModel.Win32Exception) { serviceError = "worker_stop_unconfirmed"; }
                finally { process.Dispose(); }
            }
            serviceState = "stopped";
            managedAccountPoll.Stop();
            if (managedAccountState == "mock_ready" || managedAccountState == "online_ready" ||
                managedAccountState == "verifying" || managedAccountState == "network_error" || managedAccountState == "rate_limited") {
                SetManagedAccountStatus(managedAccount.Exists ? "saved" : "empty", 0);
            }
            CompleteDiagnosticRequest();
            ShowDiagnostics();
            start.Enabled = true;
            stop.Enabled = false;
            UpdateTrayState();
        }

        private void ReadDiagnostics(bool save) {
            if (!IsWorkerResponsiveState() || worker == null) {
                ShowDiagnostics();
                if (save) SaveReport();
                return;
            }
            try {
                exportPending = save;
                refresh.Enabled = export.Enabled = false;
                diagnosticTimeout.Start();
                worker.Process.StandardInput.WriteLine("diagnostics");
                worker.Process.StandardInput.Flush();
            } catch (IOException) {
                CompleteDiagnosticRequest();
                diagnosticSummary.Text = "工作进程已断开，无法刷新诊断。";
            } catch (InvalidOperationException) {
                CompleteDiagnosticRequest();
                diagnosticSummary.Text = "工作进程已断开，无法刷新诊断。";
            }
        }

        private void CompleteDiagnosticRequest() {
            diagnosticTimeout.Stop();
            exportPending = false;
            refresh.Enabled = export.Enabled = true;
        }

        private void TakeDiagnostic(string json) {
            if (String.IsNullOrEmpty(json) || json.Length > 32000) return;
            try { lastDiagnostic = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(json); }
            catch (ArgumentException) {}
        }

        private Dictionary<string, object> Report() {
            var values = new Dictionary<string, object>();
            if (lastDiagnostic != null) {
                foreach (string name in DiagnosticFields) {
                    object value;
                    if (!lastDiagnostic.TryGetValue(name, out value)) continue;
                    if (name == "memory") {
                        var measured = value as Dictionary<string, object>;
                        if (measured == null) continue;
                        var memory = new Dictionary<string, object>();
                        foreach (string field in MemoryFields) {
                            object number;
                            if (measured.TryGetValue(field, out number) &&
                                (number is int || number is long || number is decimal)) memory.Add(field, number);
                        }
                        values.Add(name, memory);
                    } else values.Add(name, value);
                }
            }
            if (!values.ContainsKey("abi")) values["abi"] = Environment.Is64BitProcess ? "amd64" : "386";
            values["service"] = "ais-companion";
            values["version"] = Version;
            values["listen_port"] = CurrentPort;
            values["base_url"] = CurrentEndpoint;
            if (!values.ContainsKey("proxy")) values["proxy"] = proxyConfig.ToRedactedObject();
            if (!values.ContainsKey("mode")) values["mode"] = managedAccountState == "online_ready" ? "online" : "offline-fixture";
            values["state"] = serviceState;
            if (serviceError != "") values["last_error"] = serviceError;
            if (serviceState == "failed" || serviceError == "worker_force_stopped" || serviceError == "worker_stop_unconfirmed")
                values["cleanup"] = "unconfirmed";
            return values;
        }

        private static string DiagnosticValue(Dictionary<string, object> values, string name, string fallback) {
            object value;
            if (!values.TryGetValue(name, out value) || value == null) return fallback;
            string result = Convert.ToString(value, CultureInfo.InvariantCulture);
            return result == "" ? fallback : result;
        }

        private void ShowDiagnostics() {
            var values = Report();
            string boundLabel = DiagnosticValue(values, "account_device_bound", "False").Equals("True", StringComparison.OrdinalIgnoreCase)
                ? " · 设备绑定" : "";
            string queueLabel = "—";
            object qObj;
            if (values.TryGetValue("queue", out qObj)) {
                var q = qObj as Dictionary<string, object>;
                if (q != null) {
                    queueLabel = String.Format(CultureInfo.InvariantCulture, "执行 {0} / 排队 {1}/{2}",
                        DiagnosticValue(q, "running", "0"),
                        DiagnosticValue(q, "queued", "0"),
                        DiagnosticValue(q, "max_queue_size", "4"));
                }
            }
            diagnosticSummary.Text = String.Format(CultureInfo.InvariantCulture,
                "ABI {0} · 核心 {1} · 端口 {15}\n运行模式 {2} · 服务 {3} · 账户 {4}（在线模型 {5}{14}）\nSpiderMonkey {6} · 队列 {16}\n请求链 {7}\n成功 {8} · 失败 {9} · 已取消 {10} · 进行中 {11}\n最近错误 {12} · 资源回收 {13}",
                DiagnosticValue(values, "abi", "未知"), DiagnosticValue(values, "core_version", "待启动"),
                DiagnosticValue(values, "mode", "未知"), DiagnosticValue(values, "state", "未知"),
                DiagnosticValue(values, "account_state", managedAccountState ?? "empty"),
                DiagnosticValue(values, "online_models", "0"),
                DiagnosticValue(values, "spidermonkey", "待启动"), DiagnosticValue(values, "request_path", "待启动"),
                DiagnosticValue(values, "successful", "—"), DiagnosticValue(values, "failed", "—"),
                DiagnosticValue(values, "cancelled", "—"), DiagnosticValue(values, "active", "—"),
                DiagnosticValue(values, "last_error", "无"), DiagnosticValue(values, "cleanup", "待启动"),
                boundLabel, CurrentPort, queueLabel);
        }

        private void SaveReport() {
            try {
                Directory.CreateDirectory(reportDirectory);
                var report = new JavaScriptSerializer().Serialize(Report());
                string fileName = "ais-diagnostics-" + DateTime.Now.ToString("yyyyMMdd-HHmmss-fffffff", CultureInfo.InvariantCulture) + ".json";
                string path = Path.Combine(reportDirectory, fileName);
                using (var file = new FileStream(path, FileMode.CreateNew))
                using (var writer = new StreamWriter(file, new UTF8Encoding(false))) writer.Write(report);
                diagnosticSummary.Text += "\n报告已保存到 " + path;
            } catch (IOException) { diagnosticSummary.Text += "\n无法保存报告，请检查文档目录。"; }
            catch (UnauthorizedAccessException) { diagnosticSummary.Text += "\n无法保存报告，请检查文档目录权限。"; }
        }

        private void Forget() {
            StopWorker();
            ClearPairingClipboard();
            try {
                File.Delete(pairingStore);
                status.Text = "配对密钥已删除";
            } catch (IOException) { status.Text = "配对密钥删除失败"; }
            catch (UnauthorizedAccessException) { status.Text = "配对密钥删除失败"; }
        }
    }
}
