using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Net.NetworkInformation;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Microsoft.Win32;

[assembly: AssemblyTitle("AIS 本地伴侣")]
[assembly: AssemblyVersion("1.3.0.0")]

namespace AisCompanion {
    internal sealed class ChildProcessJob : IDisposable {
        private const int JobObjectExtendedLimitInformation = 9;
        private const uint JobObjectLimitKillOnJobClose = 0x00002000;
        private IntPtr handle;

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
            public long PerProcessUserTimeLimit;
            public long PerJobUserTimeLimit;
            public uint LimitFlags;
            public UIntPtr MinimumWorkingSetSize;
            public UIntPtr MaximumWorkingSetSize;
            public uint ActiveProcessLimit;
            public UIntPtr Affinity;
            public uint PriorityClass;
            public uint SchedulingClass;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct IO_COUNTERS {
            public ulong ReadOperationCount;
            public ulong WriteOperationCount;
            public ulong OtherOperationCount;
            public ulong ReadTransferCount;
            public ulong WriteTransferCount;
            public ulong OtherTransferCount;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
            public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
            public IO_COUNTERS IoInfo;
            public UIntPtr ProcessMemoryLimit;
            public UIntPtr JobMemoryLimit;
            public UIntPtr PeakProcessMemoryUsed;
            public UIntPtr PeakJobMemoryUsed;
        }

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern IntPtr CreateJobObject(IntPtr lpJobAttributes, string lpName);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool SetInformationJobObject(IntPtr hJob, int infoType, IntPtr lpJobObjectInfo, uint cbJobObjectInfoLength);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool CloseHandle(IntPtr hObject);

        internal ChildProcessJob() {
            IntPtr h = CreateJobObject(IntPtr.Zero, null);
            if (h == IntPtr.Zero) return;
            var info = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
            info.BasicLimitInformation.LimitFlags = JobObjectLimitKillOnJobClose;
            int length = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
            IntPtr ptr = Marshal.AllocHGlobal(length);
            try {
                Marshal.StructureToPtr(info, ptr, false);
                if (SetInformationJobObject(h, JobObjectExtendedLimitInformation, ptr, (uint)length)) {
                    handle = h;
                } else {
                    CloseHandle(h);
                }
            } finally {
                Marshal.FreeHGlobal(ptr);
            }
        }

        internal void AddProcess(Process process) {
            if (handle == IntPtr.Zero || process == null) return;
            try { AssignProcessToJobObject(handle, process.Handle); }
            catch (Exception) {}
        }

        public void Dispose() {
            IntPtr h = Interlocked.Exchange(ref handle, IntPtr.Zero);
            if (h != IntPtr.Zero) CloseHandle(h);
        }
    }

    internal static class SensitiveClipboard {
        private const uint CF_UNICODETEXT = 13;
        private const uint GMEM_MOVEABLE = 0x0002;

        [DllImport("user32.dll", SetLastError = true)]
        private static extern bool OpenClipboard(IntPtr hWndNewOwner);

        [DllImport("user32.dll", SetLastError = true)]
        private static extern bool CloseClipboard();

        [DllImport("user32.dll", SetLastError = true)]
        private static extern bool EmptyClipboard();

        [DllImport("user32.dll", SetLastError = true)]
        private static extern IntPtr SetClipboardData(uint uFormat, IntPtr hMem);

        [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern uint RegisterClipboardFormat(string lpszFormat);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr GlobalAlloc(uint uFlags, UIntPtr dwBytes);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr GlobalLock(IntPtr hMem);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool GlobalUnlock(IntPtr hMem);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr GlobalFree(IntPtr hMem);

        private static bool SetGlobalBytes(uint format, byte[] data) {
            IntPtr hMem = GlobalAlloc(GMEM_MOVEABLE, (UIntPtr)data.Length);
            if (hMem == IntPtr.Zero) return false;
            IntPtr ptr = GlobalLock(hMem);
            if (ptr == IntPtr.Zero) {
                GlobalFree(hMem);
                return false;
            }
            try {
                Marshal.Copy(data, 0, ptr, data.Length);
            } finally {
                GlobalUnlock(hMem);
            }
            if (SetClipboardData(format, hMem) == IntPtr.Zero) {
                GlobalFree(hMem);
                return false;
            }
            return true;
        }

        internal static bool TrySetTextExcludedFromHistory(string text) {
            if (text == null) return false;
            if (!OpenClipboard(IntPtr.Zero)) return false;
            try {
                if (!EmptyClipboard()) return false;
                byte[] utf16 = Encoding.Unicode.GetBytes(text + "\0");
                try {
                    if (!SetGlobalBytes(CF_UNICODETEXT, utf16)) return false;
                } finally {
                    Array.Clear(utf16, 0, utf16.Length);
                }
                byte[] zeroDword = new byte[4];
                uint noMonitor = RegisterClipboardFormat("ExcludeClipboardContentFromMonitorProcessing");
                if (noMonitor != 0) SetGlobalBytes(noMonitor, zeroDword);
                uint noHistory = RegisterClipboardFormat("CanIncludeInClipboardHistory");
                if (noHistory != 0) SetGlobalBytes(noHistory, zeroDword);
                uint noCloud = RegisterClipboardFormat("CanUploadToCloudClipboard");
                if (noCloud != 0) SetGlobalBytes(noCloud, zeroDword);
                return true;
            } finally {
                CloseClipboard();
            }
        }
    }

#if !DESKTOP_HOST
    internal static class Program {
        private const string InstanceMutexName = "Local\\AisCompanionPrototype";
        private const string ShowWindowEventName = "Local\\AisCompanionShowWindow";

        [STAThread]
        private static void Main(string[] args) {
            using (var instance = new Mutex(false, InstanceMutexName)) {
                bool acquired = false;
                try {
                    acquired = instance.WaitOne(1500);
                } catch (AbandonedMutexException) {
                    acquired = true;
                }
                if (!acquired) {
                    try {
                        using (var showSignal = EventWaitHandle.OpenExisting(ShowWindowEventName)) {
                            showSignal.Set();
                        }
                    } catch (Exception) {
                        MessageBox.Show("AIS 本地伴侣已在运行。", "AIS 本地伴侣");
                    }
                    return;
                }
                try {
                    bool resumeService = false;
                    bool autostart = false;
                    for (int i = 0; i < args.Length; i++) {
                        if (args[i] == "--resume-service") resumeService = true;
                        else if (args[i] == "--autostart") autostart = true;
                    }
                    Application.EnableVisualStyles();
                    Application.SetCompatibleTextRenderingDefault(false);
                    Application.Run(new CompanionForm(resumeService, null, null, autostart, true));
                } finally {
                    try { instance.ReleaseMutex(); } catch (Exception) {}
                }
            }
        }
    }
#endif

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
        private const string Version = "1.3.0";
        internal static string AppVersion { get { return Version; } }
        private const string DiagnosticsPrefix = "diagnostics ";
        private const string CtrlReplyPrefix = "ctrl_reply ";
        private const string CtrlEventPrefix = "ctrl_event ";
        private static readonly int[] WorkerRecoveryBackoffMs = { 1000, 3000, 8000 };
        private static readonly string[] DiagnosticFields = {
            "service", "version", "core_version", "abi", "engine", "mode", "state", "service_state", "uptime_ms",
            "base_url", "listen_port", "spidermonkey", "request_path", "successful", "failed", "cancelled", "active",
            "last_error", "last_error_explanation", "last_retry", "last_usage_source", "last_schema_mode", "cleanup",
            "fixture_session_active", "account_id", "account_state", "account_device_bound", "account_environment",
            "session_risk_hint", "online_models", "queue", "proxy", "recovery", "health", "dropped_events",
            "history_count", "memory"
        };
        private static readonly string[] MemoryFields = {
            "go_heap_objects_bytes", "go_heap_free_bytes", "go_heap_unused_bytes", "go_heap_released_bytes",
            "go_mapped_bytes", "go_last_gc_live_bytes", "go_gc_cycles", "go_goroutines"
        };

        private readonly bool headlessMode;
        private readonly object stateLock = new object();
        private readonly object workerLifecycleLock = new object();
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
        private System.Threading.Timer workerRecoveryTimer;
        private System.Threading.Timer proxyRebuildTimer;
        private readonly CompanionController controller;
        private ChildProcessJob childProcessJob;
        private AppSettings appSettings;
        private NetworkProxyConfig proxyConfig;
        private NotifyIcon trayIcon;
        private ContextMenuStrip trayMenu;
        private ToolStripMenuItem trayStatusItem;
        private ToolStripMenuItem trayStartItem;
        private ToolStripMenuItem trayStopItem;
        private EventWaitHandle showWindowSignal;
        private RegisteredWaitHandle showWindowWaitHandle;
        private EventWaitHandle shutdownSignal;
        private RegisteredWaitHandle shutdownWaitHandle;
        private volatile bool shutdownRequested;
        private int disposedFlag;
        private bool explicitExit;
        private bool userRequestedStop;
        private bool systemEventsRegistered;
        private int workerRecoveryAttempts;
        private DateTime workerRunningSinceUtc = DateTime.MinValue;
        private readonly bool autostartLaunch;
        private string copiedPairingKey;
        private volatile WorkerSession worker;
        private Dictionary<string, object> lastDiagnostic;
        private volatile string serviceState = "not_started";
        private volatile string serviceError = "";
        private bool exportPending;
        private long fixtureSessionExpiry;
        private long ctrlSeq;
        private int browserWakeInFlight;

        internal CompanionController Controller { get { return controller; } }
        internal int CurrentPort { get { lock (stateLock) { return appSettings != null ? appSettings.ListenPort : 41891; } } }
        internal string CurrentEndpoint {
            get { return "http://127.0.0.1:" + CurrentPort.ToString(CultureInfo.InvariantCulture) + "/v1"; }
        }

        internal static CompanionForm CreateHeadlessHost(string accountDirectory, string diagnosticsDirectory, SynchronizationContext uiSyncContext) {
            return new CompanionForm(accountDirectory, diagnosticsDirectory, uiSyncContext, true);
        }

        private CompanionForm(string accountDirectory, string diagnosticsDirectory, SynchronizationContext uiSyncContext, bool headless) {
            headlessMode = headless;
            dataDirectory = accountDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AIS Companion Prototype");
            pairingStore = Path.Combine(dataDirectory, "pairing.dpapi");
            runtimeCacheDirectory = Path.Combine(dataDirectory, "runtime-cache");
            account = new OfflineAccount(Path.Combine(dataDirectory, "offline-account.dpapi"));
            configStore = new AppSettingsStore(dataDirectory);
            appSettings = configStore.LoadSettings();
            proxyConfig = configStore.LoadProxy();
            managedAccount = new ManagedAccountVault(dataDirectory);
            managedAccountState = managedAccount.Exists ? "saved" : "empty";
            reportDirectory = diagnosticsDirectory ?? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments), "AIS Companion");
            controller = new CompanionController(this, true, uiSyncContext);
            childProcessJob = new ChildProcessJob();
            InitBackgroundTimers();
            RegisterSystemEvents();
        }

        internal void DisposeHeadlessHost() {
            StopWorker();
            CleanupTrayAndSignals();
            try { Dispose(); } catch (Exception) {}
        }

        private void InitBackgroundTimers() {
            proxyRebuildTimer = new System.Threading.Timer(delegate { TryRebuildSystemProxy(); }, null, Timeout.Infinite, Timeout.Infinite);
            workerRecoveryTimer = new System.Threading.Timer(delegate {
                bool shouldStart;
                lock (stateLock) {
                    shouldStart = !userRequestedStop && worker == null && disposedFlag == 0;
                }
                if (shouldStart) StartWorkerInternal(true);
            }, null, Timeout.Infinite, Timeout.Infinite);
        }

        internal void PostToUi(Action action) {
            if (action == null || headlessMode || disposedFlag != 0 || IsDisposed) return;
            try {
                if (InvokeRequired) {
                    if (IsHandleCreated && !IsDisposed) BeginInvoke(action);
                } else if (!IsDisposed) {
                    action();
                }
            } catch (InvalidOperationException) {}
        }

        internal void DispatchControlEventToUi(Action action) {
            if (action == null || disposedFlag != 0) return;
            if (!headlessMode && !IsDisposed && IsHandleCreated && InvokeRequired) {
                try { BeginInvoke(action); return; }
                catch (InvalidOperationException) {}
            }
            action();
        }

        internal static string ShutdownEventNameForDirectory(string directory) {
            string normalized = AutoStartManager.NormalizeExecutablePath(directory);
            byte[] hash;
            using (var sha = SHA256.Create()) {
                hash = sha.ComputeHash(Encoding.UTF8.GetBytes(normalized.ToUpperInvariant()));
            }
            var sb = new StringBuilder("Local\\AisCompanionShutdown_", 44);
            for (int i = 0; i < 8; i++) sb.Append(hash[i].ToString("x2", CultureInfo.InvariantCulture));
            return sb.ToString();
        }

        private sealed class WorkerSession {
            internal readonly Process Process;
            internal volatile string LatestDiagnostic;
            internal volatile string StartError;
            internal volatile bool Exited;
            internal readonly object AccountReplyLock = new object();
            internal string AccountReply;
            internal readonly object InputLock = new object();
            internal StreamWriter Input;

            internal void WriteLine(string line) {
                lock (InputLock) {
                    Input.WriteLine(line);
                    Input.Flush();
                }
            }

            internal readonly object CtrlLock = new object();
            internal readonly HashSet<string> PendingControls = new HashSet<string>();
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
            childProcessJob = new ChildProcessJob();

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
                    string secret = PairingKey();
                    if (CopySensitive(secret)) {
                        copiedPairingKey = secret;
                        clearClipboard.Stop();
                        clearClipboard.Start();
                    }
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
            InitBackgroundTimers();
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
                if (shutdownRequested) {
                    ExplicitExit();
                    return;
                }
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

        protected override void OnHandleCreated(EventArgs e) {
            base.OnHandleCreated(e);
            if (shutdownRequested && !IsDisposed) {
                try { BeginInvoke((Action)ExplicitExit); } catch (InvalidOperationException) {}
            }
        }

        protected override void Dispose(bool disposing) {
            if (disposing) {
                CleanupTrayAndSignals();
            }
            base.Dispose(disposing);
        }

        private void InitializeTray() {
            trayMenu = new ContextMenuStrip();
            var showItem = new ToolStripMenuItem("显示主窗口");
            showItem.Click += delegate { RestoreFromTray(); };
            trayStatusItem = new ToolStripMenuItem("状态：服务已停止") { Enabled = false };
            trayStartItem = new ToolStripMenuItem("启动服务");
            trayStartItem.Click += delegate { StartWorker(); };
            trayStopItem = new ToolStripMenuItem("停止服务") { Enabled = false };
            trayStopItem.Click += delegate { StopWorker(); status.Text = "服务已停止"; UpdateTrayState(); };
            var exitItem = new ToolStripMenuItem("退出程序");
            exitItem.Click += delegate { ExplicitExit(); };
            trayMenu.Items.AddRange(new ToolStripItem[] {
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
                ContextMenuStrip = trayMenu,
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
                        PostToUi(RestoreFromTray);
                    },
                    null,
                    -1,
                    false);
            } catch (Exception) {}
        }

        private void RegisterShutdownSignal() {
            try {
                bool created;
                string eventName = ShutdownEventNameForDirectory(AppDomain.CurrentDomain.BaseDirectory);
                shutdownSignal = new EventWaitHandle(false, EventResetMode.AutoReset, eventName, out created);
                shutdownWaitHandle = ThreadPool.RegisterWaitForSingleObject(
                    shutdownSignal,
                    delegate {
                        shutdownRequested = true;
                        explicitExit = true;
                        PostToUi(ExplicitExit);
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
            if (Interlocked.Exchange(ref disposedFlag, 1) != 0) return;
            UnregisterSystemEvents();
            if (workerRecoveryTimer != null) {
                try { workerRecoveryTimer.Dispose(); } catch (Exception) {}
                workerRecoveryTimer = null;
            }
            if (proxyRebuildTimer != null) {
                try { proxyRebuildTimer.Dispose(); } catch (Exception) {}
                proxyRebuildTimer = null;
            }
            if (clearClipboard != null) {
                try { clearClipboard.Stop(); clearClipboard.Dispose(); } catch (Exception) {}
            }
            if (diagnosticTimeout != null) {
                try { diagnosticTimeout.Stop(); diagnosticTimeout.Dispose(); } catch (Exception) {}
            }
            if (accountExpiry != null) {
                try { accountExpiry.Stop(); accountExpiry.Dispose(); } catch (Exception) {}
            }
            if (managedAccountPoll != null) {
                try { managedAccountPoll.Stop(); managedAccountPoll.Dispose(); } catch (Exception) {}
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
            if (trayMenu != null) {
                try { trayMenu.Dispose(); } catch (Exception) {}
                trayMenu = null;
            }
            if (childProcessJob != null) {
                try { childProcessJob.Dispose(); } catch (Exception) {}
                childProcessJob = null;
            }
        }

        private bool IsWorkerResponsiveState() {
            WorkerSession session = worker;
            return session != null && !session.Exited && IsRecoveryEligibleState();
        }

        private bool IsRecoveryEligibleState() {
            return serviceState == "running" ||
                   serviceState == "network_recovering" ||
                   serviceState == "runtime_recovering" ||
                   serviceState == "reauth_required";
        }

        private void UpdateTrayState() {
            PostToUi(delegate {
                if (trayIcon == null) return;
                string curState = serviceState;
                string label;
                switch (curState) {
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
                if (trayStatusItem != null) trayStatusItem.Text = "状态：" + label;
                bool busyOrActive = curState == "running" || curState == "starting" ||
                                    curState == "network_recovering" || curState == "runtime_recovering" ||
                                    curState == "reauth_required" || curState == "stopping";
                if (trayStartItem != null) trayStartItem.Enabled = !busyOrActive;
                if (trayStopItem != null) trayStopItem.Enabled = busyOrActive;
                string tip = "AIS 本地伴侣 - " + label;
                trayIcon.Text = tip.Length > 63 ? tip.Substring(0, 63) : tip;
            });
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
                int nextQueueSize, nextQueueTimeout;
                if (!Int32.TryParse(queueSizeBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out nextQueueSize) ||
                    nextQueueSize < 0 || nextQueueSize > 32 ||
                    !Int32.TryParse(queueTimeoutBox.Text.Trim(), NumberStyles.Integer, CultureInfo.InvariantCulture, out nextQueueTimeout) ||
                    nextQueueTimeout < 1 || nextQueueTimeout > 300) {
                    MessageBox.Show(this, "队列容量须为 0 到 32，超时须为 1 到 300 秒。", "配置错误", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                    return;
                }

                if (nextPort != appSettings.ListenPort) {
                    var portReply = ControllerUpdateListenPort(nextPort);
                    if (portReply != null && !portReply.Ok) {
                        MessageBox.Show(this, "端口变更失败（可能已被占用），已恢复原端口 " + appSettings.ListenPort + "。", "端口配置", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                        return;
                    }
                    MessageBox.Show(this, "本地端点已更新为 " + CurrentEndpoint + "。\n请在酒馆（SillyTavern / TauriTavern）中更新 API 地址配置。", "端口已更新", MessageBoxButtons.OK, MessageBoxIcon.Information);
                }

                ControllerUpdateSchedulerConfig(nextQueueSize, nextQueueTimeout);
                var proxyReply = ControllerUpdateProxy(readProxyFromDialog(), false, false);
                if (proxyReply != null && !proxyReply.Ok) {
                    MessageBox.Show(this, "代理配置无效或无法应用：" + proxyReply.Error, "代理配置", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                }
                var bgReply = ControllerTryUpdateBackgroundSettings(minTrayCheck.Checked, closeTrayCheck.Checked, autoStartCheck.Checked, autoServiceCheck.Checked);
                if (bgReply != null && !bgReply.Ok) {
                    MessageBox.Show(this, bgReply.Error, "开机自启配置", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                }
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
            if (accountExpiry != null) PostToUi(delegate { accountExpiry.Stop(); });
            string state;
            long expiresAtMillis;
            DateTime utcNow = DateTime.UtcNow;
            try { state = account.State(utcNow, out expiresAtMillis); }
            catch (Exception) {
                SetFixtureSession(0);
                PostToUi(delegate { if (accountStatus != null) accountStatus.Text = "无法验证本地测试会话，请清除账户数据后重试。"; });
                return;
            }
            SetFixtureSession(expiresAtMillis);
            string capturedState = state;
            long capturedExpiry = expiresAtMillis;
            PostToUi(delegate {
                if (accountStatus == null) return;
                switch (capturedState) {
                case "valid":
                    accountStatus.Text = "本地测试会话有效。启动服务后在酒馆刷新模型，选择 ais-session-fixture。";
                    if (accountExpiry != null) {
                        accountExpiry.Interval = (int)Math.Max(1, Math.Min(Int32.MaxValue, capturedExpiry - new DateTimeOffset(utcNow).ToUnixTimeMilliseconds()));
                        accountExpiry.Start();
                    }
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
            });
        }

        private void SetFixtureSession(long expiry) {
            fixtureSessionExpiry = expiry;
            if (worker == null || !IsWorkerResponsiveState()) return;
            try {
                worker.WriteLine("fixture_session " + expiry.ToString(CultureInfo.InvariantCulture));
            } catch (IOException) {
                StopWorker();
                status.Text = "账户状态同步失败，已停止服务。";
            } catch (InvalidOperationException) {
                StopWorker();
                status.Text = "账户状态同步失败，已停止服务。";
            }
        }

        private bool Copy(string value) {
            try { Clipboard.SetText(value); return true; }
            catch (System.Runtime.InteropServices.ExternalException) {
                PostToUi(delegate { if (status != null) status.Text = "剪贴板忙，请重试。"; });
                return false;
            }
        }

        private bool CopySensitive(string value) {
            if (SensitiveClipboard.TrySetTextExcludedFromHistory(value)) return true;
            return Copy(value);
        }

        private void ClearPairingClipboard() {
            if (clearClipboard != null) clearClipboard.Stop();
            if (copiedPairingKey == null) return;
            try {
                if (Clipboard.ContainsText() && Clipboard.GetText() == copiedPairingKey) {
                    Clipboard.Clear();
                }
                copiedPairingKey = null;
            } catch (System.Runtime.InteropServices.ExternalException) {
                // Retry clearing once the clipboard lock is released rather than dropping the tracked secret.
                if (clearClipboard != null && disposedFlag == 0) {
                    clearClipboard.Interval = 5000;
                    clearClipboard.Start();
                }
            }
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
            lock (stateLock) {
                userRequestedStop = false;
                workerRecoveryAttempts = 0;
            }
            if (workerRecoveryTimer != null) {
                try { workerRecoveryTimer.Change(Timeout.Infinite, Timeout.Infinite); } catch (ObjectDisposedException) {}
            }
            StartWorkerInternal(false);
        }

        private void StartWorkerInternal(bool isRecovery) {
            lock (workerLifecycleLock) {
                if (worker != null || disposedFlag != 0) return;
                try {
                    RefreshAccount();
                    string key = PairingKey();
                    string executable = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe");
                    var process = new Process {
                        StartInfo = new ProcessStartInfo(executable) {
                            UseShellExecute = false, CreateNoWindow = true,
                            RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true,
                            StandardOutputEncoding = Encoding.UTF8, StandardErrorEncoding = Encoding.UTF8
                        },
                        EnableRaisingEvents = true
                    };
                    var session = new WorkerSession(process);
                    process.OutputDataReceived += delegate(object sender, DataReceivedEventArgs args) {
                        if (args.Data == null) return;
                        if (args.Data.StartsWith("ready ", StringComparison.Ordinal)) {
                            string announced = args.Data.Substring("ready ".Length).Trim();
                            OnWorker(session, delegate {
                                SetControllerLifecycleState("running");
                                lock (stateLock) { workerRunningSinceUtc = DateTime.UtcNow; }
                                PostToUi(delegate {
                                    if (!String.IsNullOrEmpty(announced) && endpointBox != null) endpointBox.Text = announced;
                                    if (status != null) status.Text = "本地服务运行中";
                                });
                                UpdateTrayState();
                                SetFixtureSession(fixtureSessionExpiry);
                                if (worker == session) {
                                    SyncAccountAnchorsToWorker();
                                    RestoreManagedAccount();
                                    ReadDiagnostics(false);
                                    ScheduleSmartBrowserAutoLaunch(session);
                                }
                            });
                        } else if (args.Data.StartsWith(CtrlReplyPrefix, StringComparison.Ordinal)) {
                            string body = args.Data.Substring(CtrlReplyPrefix.Length);
                            var parsed = CompanionController.ParseReply(body);
                            if (parsed != null && !String.IsNullOrEmpty(parsed.Id)) {
                                lock (session.CtrlLock) {
                                    if (session.PendingControls.Contains(parsed.Id)) {
                                        session.CtrlReplies[parsed.Id] = body;
                                        Monitor.PulseAll(session.CtrlLock);
                                    }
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
                        lock (session.AccountReplyLock) { Monitor.PulseAll(session.AccountReplyLock); }
                        OnWorker(session, WorkerExited);
                    };
                    worker = session;
                    SetControllerLifecycleState(isRecovery ? "runtime_recovering" : "starting");
                    controller.BeginWorkerEventStream();
                    serviceError = "";
                    lock (stateLock) { lastDiagnostic = null; }
                    PostToUi(delegate {
                        if (status != null) status.Text = isRecovery ? "正在自动恢复伴侣工作进程…" : "正在启动伴侣核心…";
                        if (start != null) start.Enabled = false;
                        if (stop != null) stop.Enabled = true;
                    });
                    UpdateTrayState();
                    ShowDiagnostics();
                    process.Start();
                    if (childProcessJob != null) childProcessJob.AddProcess(process);
                    session.Input = new StreamWriter(process.StandardInput.BaseStream, new UTF8Encoding(false));
                    process.BeginOutputReadLine();
                    process.BeginErrorReadLine();
                    Dictionary<string, object> startPayload;
                    lock (stateLock) {
                        startPayload = new Dictionary<string, object> {
                            { "pairingKey", key },
                            { "listen", "127.0.0.1:" + CurrentPort.ToString(CultureInfo.InvariantCulture) },
                            { "fixtureSessionExpiry", fixtureSessionExpiry },
                            { "cacheDir", runtimeCacheDirectory },
                            { "proxyConfig", proxyConfig.ToCoreObject() },
                            { "maxQueueSize", appSettings.QueueMaxSize },
                            { "queueTimeoutMs", (long)appSettings.QueueTimeoutSec * 1000L },
                            { "updateConfig", UpdateConfigForCoreLocked() },
                            { "keepaliveConfig", KeepaliveConfigForCoreLocked() },
                            { "eventsSubscribe", true }
                        };
                    }
                    session.WriteLine(new JavaScriptSerializer().Serialize(startPayload));
                } catch (Exception) {
                    StopWorkerInternal(false);
                    SetControllerLifecycleState("fatal_error");
                    serviceError = "worker_start_failed";
                    PostToUi(delegate { if (status != null) status.Text = "无法启动工作进程或读取配对密钥。"; });
                    UpdateTrayState();
                    ShowDiagnostics();
                }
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
                        string captured = nextState;
                        PostToUi(delegate {
                            if (status == null) return;
                            if (captured == "running") status.Text = "本地服务运行中";
                            else if (captured == "network_recovering") status.Text = "检测到网络变化，正在恢复连接…";
                            else if (captured == "runtime_recovering") status.Text = "正在恢复核心运行时…";
                            else if (captured == "reauth_required") status.Text = "账户需要重新认证，请重新导入凭据。";
                        });
                        UpdateTrayState();
                    }
                } else if (type == "recovery_state_changed" && payloadMap != null) {
                    bool rebuild = DiagnosticValue(payloadMap, "rebuild_recommended", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                    bool inProgress = DiagnosticValue(payloadMap, "in_progress", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                    bool isSystemMode;
                    lock (stateLock) { isSystemMode = proxyConfig != null && proxyConfig.Mode == "system"; }
                    if (rebuild && !inProgress && isSystemMode) {
                        if (proxyRebuildTimer != null) {
                            try { proxyRebuildTimer.Change(1000, 1000); } catch (ObjectDisposedException) {}
                        }
                        ThreadPool.QueueUserWorkItem(delegate { TryRebuildSystemProxy(); });
                    }
                } else if (type == "extension_cookies_synced" && payloadMap != null) {
                    HandleExtensionCookiesSyncedEvent(payloadMap);
                    return; // Private owner IPC. Never forward credentials to the WebView.
                } else if (type == "extension_wake_browser_requested" && payloadMap != null) {
                    HandleExtensionWakeBrowserRequestedEvent(payloadMap);
                    return; // Private host wakeup IPC. Never forward to the WebView.
                } else if (type == "extension_import_accounts" && payloadMap != null) {
                    HandleExtensionImportAccountsEvent(payloadMap);
                    return; // Private owner IPC. Never forward credentials to the WebView.
                } else if (type == "quota_failover_activated" && payloadMap != null) {
                    string selected = DiagnosticValue(payloadMap, "account_id", "");
                    if (managedAccount != null && managedAccount.SetActiveAccount(selected, true)) {
                        RefreshAccountSelector();
                        SyncAccountAnchorsToWorker();
                        controller.RaiseControlEvent("accounts_changed", ts, new Dictionary<string, object> {
                            { "source", "quota_failover" }, { "accountId", selected }
                        });
                    }
                    return;
                } else if (type == "quota_failover_requested" && payloadMap != null) {
                    HandleQuotaFailoverRequestedEvent(payloadMap);
                    return; // Private owner IPC. Never forward credentials to the WebView.
                }
                long seq;
                Int64.TryParse(DiagnosticValue(map, "seq", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out seq);
                controller.RaiseControlEvent(type, ts, payload, seq);
            } catch (Exception) {}
        }

        private void TryRebuildSystemProxy() {
            WorkerSession session = worker;
            NetworkProxyConfig snapshot = null;
            lock (stateLock) {
                if (proxyConfig != null && proxyConfig.Mode == "system") snapshot = proxyConfig.Clone();
            }
            if (session == null || snapshot == null || disposedFlag != 0) {
                if (proxyRebuildTimer != null) {
                    try { proxyRebuildTimer.Change(Timeout.Infinite, Timeout.Infinite); } catch (ObjectDisposedException) {}
                }
                return;
            }
            bool busy = false;
            try {
                var reply = ControllerUpdateProxy(snapshot, false, false);
                busy = reply != null && !reply.Ok && reply.ErrorCode == "busy";
            } catch (Exception) {}
            if (!busy && proxyRebuildTimer != null) {
                try { proxyRebuildTimer.Change(Timeout.Infinite, Timeout.Infinite); } catch (ObjectDisposedException) {}
            }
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
                    current.PendingControls.Add(id);
                    current.WriteLine(line);
                    int timeoutMs = method == "account.verify" ? 95000 :
                        (method == "extension.trigger_refresh" || method == "extension.trigger_import") ? 45000 :
                        (method == "update.check" || method == "account.probe_subaccounts") ? 35000 : 8000;
                    var timer = Stopwatch.StartNew();
                    string replyJson;
                    while (!current.CtrlReplies.TryGetValue(id, out replyJson)) {
                        if (current.Exited || worker != current) {
                            return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "service_not_running", Error = "工作进程已退出。" };
                        }
                        int remaining = timeoutMs - (int)timer.ElapsedMilliseconds;
                        if (remaining <= 0) return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "request_timeout", Error = "控制请求超时。" };
                        Monitor.Wait(current.CtrlLock, Math.Min(remaining, 250));
                    }
                    current.CtrlReplies.Remove(id);
                    return CompanionController.ParseReply(replyJson) ??
                        new ControlRpcReply { Id = id, Ok = false, ErrorCode = "runtime_error", Error = "工作进程返回了无效的控制响应。" };
                }
            } catch (Exception) {
                return new ControlRpcReply { Id = id, Ok = false, ErrorCode = "service_not_running", Error = "工作进程通信中断。" };
            } finally {
                lock (current.CtrlLock) {
                    current.PendingControls.Remove(id);
                    current.CtrlReplies.Remove(id);
                }
            }
        }

        private static string ExtractResultString(ControlRpcReply reply, string key, string fallback) {
            if (reply == null || reply.Result == null) return fallback;
            var map = reply.Result as Dictionary<string, object>;
            if (map == null) return fallback;
            return DiagnosticValue(map, key, fallback);
        }

        private void SetControllerLifecycleState(string value) {
            if (serviceState == value) return;
            serviceState = value;
            controller.RaiseControlEvent("service_state_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                new Dictionary<string, object> { { "state", value } });
        }

        internal ControlRpcReply ControllerGetServiceStatus() {
            if (worker != null && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("service.status", null);
                if (reply == null) {
                    return new ControlRpcReply { Ok = false, ErrorCode = "service_not_running", Error = "本地服务未响应。" };
                }
                var result = reply.Result as Dictionary<string, object>;
                if (reply.Ok && result != null) controller.TranslateSequenceField(result, "latest_event_seq");
                return reply;
            }
            AppSettings cfgSnap;
            NetworkProxyConfig proxySnap;
            lock (stateLock) {
                cfgSnap = appSettings.Clone();
                proxySnap = proxyConfig.Clone();
            }
            var active = managedAccount != null ? managedAccount.GetActiveAccount() : null;
            var accountSnap = new Dictionary<string, object> {
                { "account_id", active != null ? active.Id : "" },
                { "display_name", active != null ? active.DisplayName : "" },
                { "state", managedAccountState ?? (managedAccount != null && managedAccount.Exists ? "saved" : "empty") },
                { "device_bound", managedDeviceBound },
                { "model_count", managedModelCount },
                { "online", false },
                { "last_error", active != null ? (active.LastError ?? "") : "" }
            };
            var recoverySnap = new Dictionary<string, object> {
                { "state", serviceState },
                { "in_progress", serviceState == "network_recovering" || serviceState == "runtime_recovering" },
                { "rebuild_recommended", false }
            };
            var updateSnap = new Dictionary<string, object> {
                { "state", "idle" },
                { "channel", cfgSnap.UpdateChannel },
                { "auto_check_enabled", cfgSnap.AutoCheckUpdates },
                { "check_interval_hours", cfgSnap.UpdateCheckIntervalHours },
                { "current_version", Version }
            };
            return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> {
                { "state", serviceState },
                { "service_state", serviceState },
                { "listen_port", CurrentPort },
                { "base_url", CurrentEndpoint },
                { "latest_event_seq", controller.TranslateWorkerSequence(0) },
                { "dropped_events", 0 },
                { "proxy", proxySnap.ToRedactedObject() },
                { "account", accountSnap },
                { "recovery", recoverySnap },
                { "update", updateSnap }
            } };
        }

        internal string GetServiceState() { return serviceState; }
        internal bool ControllerIndexUnreadable() { return managedAccount != null && managedAccount.IndexUnreadable; }
        internal string ControllerMigrationError() { return managedAccount != null ? (managedAccount.MigrationError ?? "") : ""; }
        internal void ControllerStartService() { StartWorker(); }
        internal void ControllerStopService() {
            StopWorker();
            PostToUi(delegate { if (status != null) status.Text = "服务已停止"; });
            UpdateTrayState();
        }
        internal string ControllerGetPairingKey() { return PairingKey(); }
        internal ControlRpcReply ControllerForgetPairing() {
            StopWorker();
            PostToUi(ClearPairingClipboard);
            try {
                if (File.Exists(pairingStore)) File.Delete(pairingStore);
                PostToUi(delegate { if (status != null) status.Text = "配对密钥已删除"; });
                return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "forgotten", true } } };
            } catch (Exception e) {
                PostToUi(delegate { if (status != null) status.Text = "配对密钥删除失败"; });
                return new ControlRpcReply { Ok = false, ErrorCode = "pairing_clear_failed", Error = "配对密钥删除失败：" + e.Message };
            }
        }
        internal Dictionary<string, object> ControllerGetOfflineAccountStatus() {
            long expiresAt = 0;
            string st;
            try { st = account.State(DateTime.UtcNow, out expiresAt); }
            catch (Exception) { st = "invalid"; expiresAt = 0; }
            return new Dictionary<string, object> { { "state", st }, { "expires_at_ms", expiresAt } };
        }
        internal Dictionary<string, object> ControllerSignInOfflineAccount() {
            account.SignIn(DateTime.UtcNow);
            RefreshAccount();
            return ControllerGetOfflineAccountStatus();
        }
        internal Dictionary<string, object> ControllerSignOutOfflineAccount() {
            account.SignOut();
            RefreshAccount();
            return ControllerGetOfflineAccountStatus();
        }
        internal Dictionary<string, object> ControllerClearOfflineAccount() {
            account.Clear();
            RefreshAccount();
            return ControllerGetOfflineAccountStatus();
        }
        internal AppSettings ControllerGetAppSettings() { lock (stateLock) { return appSettings.Clone(); } }
        internal Dictionary<string, object> ControllerGetProxyRedacted() { lock (stateLock) { return proxyConfig.ToRedactedObject(); } }
        internal List<AccountRecord> ControllerListAccounts() { return managedAccount.ListAccounts(); }
        internal AccountRecord ControllerGetActiveAccount() { return managedAccount.GetActiveAccount(); }
        internal ControlRpcReply ControllerSendControl(string method, Dictionary<string, object> parameters) { return SendControlRequest(method, parameters); }

        internal void ControllerUpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            ControllerTryUpdateBackgroundSettings(minimizeToTray, closeToTray, autoStartEnabled, autoStartService);
        }

        internal ControlRpcReply ControllerTryUpdateBackgroundSettings(bool minimizeToTray, bool closeToTray, bool autoStartEnabled, bool autoStartService) {
            bool prevAutoStart;
            lock (stateLock) { prevAutoStart = appSettings.AutoStartEnabled; }
            string autoStartErr = "";
            bool effectiveAutoStart = autoStartEnabled;
            try {
                AutoStartManager.SetEnabled(autoStartEnabled, Application.ExecutablePath);
            } catch (Exception ex) {
                effectiveAutoStart = prevAutoStart;
                autoStartErr = ex.Message;
            }
            AppSettings saved;
            lock (stateLock) {
                appSettings.MinimizeToTray = minimizeToTray;
                appSettings.CloseToTray = closeToTray;
                appSettings.AutoStartEnabled = effectiveAutoStart;
                appSettings.AutoStartService = autoStartService;
                configStore.SaveSettings(appSettings);
                saved = appSettings.Clone();
            }
            if (!String.IsNullOrEmpty(autoStartErr)) {
                return new ControlRpcReply {
                    Ok = false,
                    ErrorCode = "autostart_update_failed",
                    Error = "更新开机自启注册表失败，已保留原自启设置：" + autoStartErr,
                    Result = saved
                };
            }
            return new ControlRpcReply { Ok = true, Result = saved };
        }

        internal ControlRpcReply ControllerUpdateListenPort(int port) {
            if (port < 1024 || port > 65535) {
                return new ControlRpcReply { Ok = false, ErrorCode = "invalid_input", Error = "端口范围必须在 1024-65535 之间。" };
            }
            if (port == CurrentPort) {
                return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "listen_port", port }, { "base_url", CurrentEndpoint } } };
            }
            if (IsWorkerResponsiveState()) {
                var reply = SendControlRequest("config.update_port", new Dictionary<string, object> { { "port", port } });
                if (reply == null || !reply.Ok) return reply ?? new ControlRpcReply { Ok = false, ErrorCode = "port_unavailable" };
            }
            lock (stateLock) {
                appSettings.ListenPort = port;
                configStore.SaveSettings(appSettings);
            }
            string endpoint = CurrentEndpoint;
            PostToUi(delegate { if (endpointBox != null) endpointBox.Text = endpoint; });
            UpdateTrayState();
            ShowDiagnostics();
            return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "listen_port", port }, { "base_url", endpoint }, { "reconfigure_client_hint", true } } };
        }

        internal ControlRpcReply ControllerUpdateSchedulerConfig(int maxQueueSize, int queueTimeoutSec) {
            int normSize;
            int normTimeout;
            lock (stateLock) {
                appSettings.QueueMaxSize = maxQueueSize;
                appSettings.QueueTimeoutSec = queueTimeoutSec;
                appSettings.Normalize();
                configStore.SaveSettings(appSettings);
                normSize = appSettings.QueueMaxSize;
                normTimeout = appSettings.QueueTimeoutSec;
            }
            if (IsWorkerResponsiveState()) {
                return SendControlRequest("config.update_scheduler", new Dictionary<string, object> {
                    { "max_queue_size", normSize },
                    { "queue_timeout_ms", (long)normTimeout * 1000L }
                });
            }
            return new ControlRpcReply { Ok = true };
        }

        internal ControlRpcReply ControllerUpdateProxy(NetworkProxyConfig cfg, bool forceCancel, bool preserveExistingCredentials) {
            NetworkProxyConfig effective = cfg != null ? cfg.Clone() : new NetworkProxyConfig();
            if (preserveExistingCredentials && (effective.Mode == "http" || effective.Mode == "socks5")) {
                lock (stateLock) {
                    if (proxyConfig != null && String.IsNullOrEmpty(effective.Password)) {
                        if (String.IsNullOrEmpty(effective.Username)) effective.Username = proxyConfig.Username ?? "";
                        effective.Password = proxyConfig.Password ?? "";
                    }
                }
            }
            if (IsWorkerResponsiveState()) {
                var parameters = new Dictionary<string, object> {
                    { "proxy", effective.ToCoreObject() },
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
                        lock (stateLock) {
                            proxyConfig = effective.Clone();
                            configStore.SaveProxy(proxyConfig);
                        }
                    }
                    return reply;
                } finally {
                    if (creds != null) Array.Clear(creds, 0, creds.Length);
                }
            }
            if (!ValidateProxyWhileStopped(effective)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "proxy_config_error", Error = "代理配置无效，设置未保存。" };
            }
            lock (stateLock) {
                proxyConfig = effective.Clone();
                configStore.SaveProxy(proxyConfig);
                return new ControlRpcReply { Ok = true, Result = proxyConfig.ToRedactedObject() };
            }
        }

        private bool ValidateProxyWhileStopped(NetworkProxyConfig cfg) {
            var startInfo = new ProcessStartInfo(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe"), "--validate-proxy") {
                UseShellExecute = false, CreateNoWindow = true, RedirectStandardInput = true,
                RedirectStandardOutput = true, StandardOutputEncoding = Encoding.UTF8
            };
            try {
                using (var check = Process.Start(startInfo)) {
                    using (var input = new StreamWriter(check.StandardInput.BaseStream, new UTF8Encoding(false))) {
                        input.Write(new JavaScriptSerializer().Serialize(cfg.ToCoreObject()));
                    }
                    if (check.WaitForExit(4000)) return check.ExitCode == 0 && check.StandardOutput.ReadLine() == "ok";
                    check.Kill();
                }
            } catch (Exception) {}
            return false;
        }

        internal ControlRpcReply ControllerTestProxy(NetworkProxyConfig cfg) {
            return SendControlRequest("config.test_proxy", new Dictionary<string, object> { { "proxy", (cfg ?? new NetworkProxyConfig()).ToCoreObject() } });
        }

        internal ControlRpcReply ControllerResetProxy() {
            return ControllerUpdateProxy(new NetworkProxyConfig(), false, false);
        }

        internal AccountRecord ControllerAddAccount(string displayName, byte[] credentials, bool setActive) {
            string checkRaw = CheckManagedAccount(credentials) ?? "invalid";
            bool bound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
            string result = bound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
            if (result != "stored_offline" && result != "mock_ready") throw new InvalidDataException("Invalid account credentials.");
            var rec = managedAccount.AddAccount(displayName, credentials, bound, setActive);
            RefreshAccountSelector();
            SyncAccountAnchorsToWorker();
            if (rec.Active && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", rec.Id },
                    { "display_name", rec.DisplayName },
                    { "auth_user", rec.AuthUser },
                    { "credentials_base64", Convert.ToBase64String(credentials) },
                    { "force_cancel", true }
                });
                if (!AccountActivationAccepted(reply)) {
                    StopWorker();
                    SetManagedAccountStatus("unsynced", 0, false);
                    throw new InvalidOperationException("账户已保存，核心未确认启用。请重新启动服务。");
                }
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
            SyncAccountAnchorsToWorker();
            if (rec.Active && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", rec.Id },
                    { "display_name", rec.DisplayName },
                    { "auth_user", rec.AuthUser },
                    { "credentials_base64", Convert.ToBase64String(credentials) },
                    { "force_cancel", true }
                });
                if (!AccountActivationAccepted(reply)) {
                    StopWorker();
                    SetManagedAccountStatus("unsynced", 0, false);
                    throw new InvalidOperationException("账户凭据已更新，核心未确认启用。请重新启动服务。");
                }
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
                        { "auth_user", target.AuthUser },
                        { "credentials_base64", Convert.ToBase64String(creds) },
                        { "force_cancel", forceCancel }
                    });
                    if (AccountActivationAccepted(reply)) {
                        managedAccount.SetActiveAccount(accountId);
                        RefreshAccountSelector();
                        SyncAccountAnchorsToWorker();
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

        private static bool AccountActivationAccepted(ControlRpcReply reply) {
            if (reply == null || !reply.Ok) return false;
            string state = ExtractResultString(reply, "state", "");
            return state.Length != 0 && state != "invalid" && state != "unsupported" && state != "empty";
        }

        internal bool ControllerDeleteAccount(string accountId, bool forceCancel) {
            var target = managedAccount.GetAccount(accountId);
            if (target == null) return false;
            if (target.Active && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.clear_active", new Dictionary<string, object> { { "force_cancel", forceCancel } });
                if (reply == null || !reply.Ok) return false;
            }
            bool wasActive;
            string nextActiveId;
            bool ok = managedAccount.DeleteAccount(accountId, out wasActive, out nextActiveId);
            RefreshAccountSelector();
            SyncAccountAnchorsToWorker();
            if (ok && wasActive && !String.IsNullOrEmpty(nextActiveId)) {
                ControllerSwitchActiveAccount(nextActiveId, true);
            }
            return ok;
        }

        internal Dictionary<string, object> ControllerSetAccountEnabled(string accountId, bool enabled, bool forceCancel) {
            bool wasActiveDisabled;
            string nextActiveId;
            var updated = managedAccount.SetAccountEnabled(accountId, enabled, out wasActiveDisabled, out nextActiveId);
            if (updated == null) return null;

            RefreshAccountSelector();
            SyncAccountAnchorsToWorker();

            bool switchedToNext = false;
            bool allDisabled = String.IsNullOrEmpty(nextActiveId);

            if (wasActiveDisabled) {
                if (!allDisabled) {
                    ControllerSwitchActiveAccount(nextActiveId, forceCancel);
                    switchedToNext = true;
                } else if (IsWorkerResponsiveState()) {
                    SendControlRequest("account.clear_active", new Dictionary<string, object> { { "force_cancel", forceCancel } });
                    SetManagedAccountStatus("saved", 0, false);
                }
            } else if (enabled && nextActiveId == accountId && IsWorkerResponsiveState() &&
                       (managedAccountState == "empty" || managedAccountState == "saved" || String.IsNullOrEmpty(managedAccountState))) {
                ControllerSwitchActiveAccount(accountId, false);
            }

            var fresh = managedAccount.GetAccount(accountId) ?? updated;
            return new Dictionary<string, object> {
                { "account", fresh },
                { "activeAccountId", nextActiveId ?? "" },
                { "switchedToNext", switchedToNext },
                { "allDisabled", allDisabled }
            };
        }

        internal Dictionary<string, object> ControllerBatchSetAccountsEnabled(bool enabled, bool forceCancel) {
            string nextActiveId;
            int count = managedAccount.BatchSetAccountsEnabled(enabled, out nextActiveId);
            RefreshAccountSelector();
            SyncAccountAnchorsToWorker();

            if (!enabled) {
                if (IsWorkerResponsiveState()) {
                    SendControlRequest("account.clear_active", new Dictionary<string, object> { { "force_cancel", forceCancel } });
                    SetManagedAccountStatus("saved", 0, false);
                }
            } else if (!String.IsNullOrEmpty(nextActiveId) && IsWorkerResponsiveState() &&
                       (managedAccountState == "empty" || managedAccountState == "saved" || String.IsNullOrEmpty(managedAccountState))) {
                ControllerSwitchActiveAccount(nextActiveId, false);
            }

            return new Dictionary<string, object> {
                { "enabled", enabled },
                { "activeAccountId", nextActiveId ?? "" },
                { "count", count }
            };
        }

        internal ControlRpcReply ControllerClearAllAccounts() {
            if (IsWorkerResponsiveState() && SendManagedCommand("account_clear") != "empty") {
                StopWorker();
            }
            try {
                managedAccount.Clear();
                try {
                    if (Directory.Exists(runtimeCacheDirectory)) Directory.Delete(runtimeCacheDirectory, true);
                } catch (IOException) {}
                catch (UnauthorizedAccessException) {}
                RefreshAccountSelector();
                SyncAccountAnchorsToWorker();
                SetManagedAccountStatus("empty", 0, false);
                ShowDiagnostics();
                return new ControlRpcReply { Ok = true, Result = new Dictionary<string, object> { { "cleared", true } } };
            } catch (Exception e) {
                SetManagedAccountStatus("clear_failed", 0);
                return new ControlRpcReply { Ok = false, ErrorCode = "clear_failed", Error = "清除本机账户失败：" + e.Message };
            }
        }

        internal ControlRpcReply ControllerVerifyAccount(string accountId) {
            var target = managedAccount.GetAccount(accountId);
            byte[] creds = null;
            try {
                creds = managedAccount.LoadCredentials(accountId);
                return SendControlRequest("account.verify", new Dictionary<string, object> {
                    { "account_id", accountId },
                    { "auth_user", target != null ? target.AuthUser : 0 },
                    { "credentials_base64", Convert.ToBase64String(creds) }
                });
            } finally {
                if (creds != null) Array.Clear(creds, 0, creds.Length);
            }
        }

        private Dictionary<string, object> ProbeSubAccountsForImport(byte[] credentials) {
            if (credentials == null || credentials.Length == 0 || credentials.Length > ManagedAccountVault.MaxBytes) {
                return null;
            }
            string b64 = Convert.ToBase64String(credentials);
            if (IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.probe_subaccounts", new Dictionary<string, object> {
                    { "credentials_base64", b64 }
                });
                var resMap = reply != null && reply.Ok ? reply.Result as Dictionary<string, object> : null;
                if (resMap != null) {
                    return resMap;
                }
            }
            NetworkProxyConfig proxySnap;
            lock (stateLock) { proxySnap = proxyConfig != null ? proxyConfig.Clone() : new NetworkProxyConfig(); }
            var startInfo = new ProcessStartInfo(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe"), "--probe-subaccounts") {
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                StandardOutputEncoding = Encoding.UTF8,
                StandardErrorEncoding = Encoding.UTF8
            };
            startInfo.EnvironmentVariables["GOTRACEBACK"] = "none";
            try {
                using (var proc = Process.Start(startInfo)) {
                    proc.ErrorDataReceived += delegate {};
                    proc.BeginErrorReadLine();
                    var reqPayload = new Dictionary<string, object> {
                        { "credentials_base64", b64 },
                        { "proxy_config", proxySnap.ToCoreObject() }
                    };
                    using (var writer = new StreamWriter(proc.StandardInput.BaseStream, new UTF8Encoding(false))) {
                        writer.Write(new JavaScriptSerializer().Serialize(reqPayload));
                    }
                    if (!proc.WaitForExit(22000)) {
                        try { proc.Kill(); } catch (Exception) {}
                        return null;
                    }
                    if (proc.ExitCode != 0) return null;
                    string line = proc.StandardOutput.ReadToEnd();
                    if (String.IsNullOrWhiteSpace(line)) return null;
                    return new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(line.Trim());
                }
            } catch (Exception) {
                return null;
            }
        }

        internal Dictionary<string, object> ControllerImportAccounts(byte[] credentials, bool addAsNew, string customNamePrefix) {
            if (credentials == null || credentials.Length == 0 || credentials.Length > ManagedAccountVault.MaxBytes) {
                throw new InvalidDataException("Invalid account credentials.");
            }
            string customPrefix = String.IsNullOrWhiteSpace(customNamePrefix) ? "" : customNamePrefix.Trim();
            var probed = ProbeSubAccountsForImport(credentials);

            string stateStr = "";
            bool deviceBound = false;
            string sessionAnchor = "";
            bool probeReachable = false;
            int skipped403 = 0;
            System.Collections.IEnumerable subAccountsEnum = null;

            if (probed != null) {
                stateStr = DiagnosticValue(probed, "state", "");
                deviceBound = DiagnosticValue(probed, "device_bound", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                sessionAnchor = DiagnosticValue(probed, "session_anchor", "");
                probeReachable = DiagnosticValue(probed, "probe_reachable", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                Int32.TryParse(DiagnosticValue(probed, "skipped_403", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out skipped403);
                object subsObj;
                if (probed.TryGetValue("sub_accounts", out subsObj) && subsObj != null) {
                    subAccountsEnum = subsObj as System.Collections.IEnumerable;
                }
            } else {
                string checkRaw = CheckManagedAccount(credentials) ?? "invalid";
                deviceBound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
                stateStr = deviceBound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
                sessionAnchor = BrowserKeepAliveHost.ComputeSessionAnchor(credentials);
            }

            if (stateStr != "stored_offline" && stateStr != "mock_ready") {
                throw new InvalidDataException("Invalid account credentials.");
            }

            var subMaps = new List<Dictionary<string, object>>();
            if (subAccountsEnum != null) {
                foreach (object item in subAccountsEnum) {
                    var m = item as Dictionary<string, object>;
                    if (m != null) subMaps.Add(m);
                }
            }

            var savedRecords = new List<AccountRecord>();
            int createdCount = 0;
            int updatedCount = 0;
            var prevActive = managedAccount.GetActiveAccount();

            if (subMaps.Count > 0) {
                var excludedIds = new HashSet<string>(StringComparer.Ordinal);
                long nowMs = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
                for (int i = 0; i < subMaps.Count; i++) {
                    var sub = subMaps[i];
                    int authUser = 0;
                    Int32.TryParse(DiagnosticValue(sub, "auth_user", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out authUser);
                    string email = DiagnosticValue(sub, "email", "").Trim().ToLowerInvariant();
                    string tier = DiagnosticValue(sub, "benefit_tier", "Free");
                    bool isTrial = DiagnosticValue(sub, "is_trial", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                    if (isTrial && (tier == "Pro" || tier == "Ultra")) tier = tier + " (试用)";

                    bool hasCustom = !String.IsNullOrEmpty(customPrefix);
                    string dispName;
                    if (!String.IsNullOrEmpty(email)) {
                        dispName = hasCustom
                            ? (subMaps.Count > 1 ? (customPrefix + " (" + email + ")") : customPrefix)
                            : email;
                    } else {
                        string baseLabel = hasCustom ? customPrefix : "Google 账号";
                        dispName = (subMaps.Count > 1 || authUser > 0)
                            ? (baseLabel + " (u/" + authUser.ToString(CultureInfo.InvariantCulture) + ")")
                            : baseLabel;
                    }

                    bool forceActive = addAsNew && (i == 0);
                    bool createdNew;
                    var rec = managedAccount.UpsertImportedSubAccount(
                        dispName, email, authUser, tier, credentials, sessionAnchor, deviceBound,
                        "", "", nowMs, hasCustom, forceActive, excludedIds, out createdNew);
                    if (createdNew) createdCount++;
                    else updatedCount++;
                    savedRecords.Add(rec);
                }
            } else {
                if (probeReachable && skipped403 > 0) {
                    throw new InvalidOperationException("检测到 Google 登录，但该 Cookie 内的全部子账号均未开通 Google AI Studio 权限（HTTP 403 已自动跳过）。");
                }
                AccountRecord single;
                if (!addAsNew && prevActive != null) {
                    single = managedAccount.UpdateCredentials(prevActive.Id, credentials, deviceBound);
                    updatedCount = 1;
                } else {
                    bool createdNew;
                    single = managedAccount.UpsertImportedSubAccount(
                        customPrefix, "", 0, "Free", credentials, sessionAnchor, deviceBound,
                        "", "", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                        !String.IsNullOrEmpty(customPrefix), true, null, out createdNew);
                    if (createdNew) createdCount = 1;
                    else updatedCount = 1;
                }
                savedRecords.Add(single);
            }

            RefreshAccountSelector();
            SyncAccountAnchorsToWorker();

            var curActive = managedAccount.GetActiveAccount();
            bool shouldActivateOnWorker = false;
            if (curActive != null && IsWorkerResponsiveState()) {
                for (int i = 0; i < savedRecords.Count; i++) {
                    if (savedRecords[i].Id == curActive.Id) {
                        shouldActivateOnWorker = true;
                        break;
                    }
                }
            }
            if (shouldActivateOnWorker && curActive != null) {
                var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", curActive.Id },
                    { "display_name", curActive.DisplayName },
                    { "auth_user", curActive.AuthUser },
                    { "credentials_base64", Convert.ToBase64String(credentials) },
                    { "force_cancel", true }
                });
                if (!AccountActivationAccepted(reply)) {
                    StopWorker();
                    SetManagedAccountStatus("unsynced", 0, false);
                    throw new InvalidOperationException("账户已保存，核心未确认启用。请重新启动服务。");
                }
            }

            AccountRecord primary = curActive ?? (savedRecords.Count > 0 ? savedRecords[0] : null);
            return new Dictionary<string, object> {
                { "primary", primary },
                { "records", savedRecords },
                { "importedCount", createdCount },
                { "updatedCount", updatedCount },
                { "totalSplitCount", savedRecords.Count },
                { "skipped403", skipped403 },
                { "deviceBound", deviceBound },
                { "probeReachable", probeReachable }
            };
        }

        internal ControlRpcReply ControllerExportDiagnostics() {
            if (worker != null && IsWorkerResponsiveState()) {
                var reply = SendControlRequest("diagnostics.export", null);
                if (reply != null && reply.Ok) return reply;
            }
            return new ControlRpcReply { Ok = true, Result = Report() };
        }

        internal Dictionary<string, object> ControllerBuildDiagnosticReport() {
            return Report();
        }

        internal string ControllerSaveDiagnosticReport() {
            Directory.CreateDirectory(reportDirectory);
            var report = new JavaScriptSerializer().Serialize(Report());
            string fileName = "ais-diagnostics-" + DateTime.Now.ToString("yyyyMMdd-HHmmss-fffffff", CultureInfo.InvariantCulture) + ".json";
            string path = Path.Combine(reportDirectory, fileName);
            using (var file = new FileStream(path, FileMode.CreateNew))
            using (var writer = new StreamWriter(file, new UTF8Encoding(false))) writer.Write(report);
            return path;
        }

        internal ControlRpcReply ControllerConfigureUpdates(string channel, bool autoCheckEnabled, int checkIntervalHours) {
            Dictionary<string, object> payload;
            lock (stateLock) {
                appSettings.UpdateChannel = channel == "prerelease" ? "prerelease" : "stable";
                appSettings.AutoCheckUpdates = autoCheckEnabled;
                appSettings.UpdateCheckIntervalHours = checkIntervalHours;
                appSettings.Normalize();
                configStore.SaveSettings(appSettings);
                payload = UpdateConfigForCoreLocked();
            }
            if (IsWorkerResponsiveState()) {
                return SendControlRequest("update.config", payload);
            }
            return new ControlRpcReply { Ok = true, Result = payload };
        }

        private Dictionary<string, object> UpdateConfigForCoreLocked() {
            return new Dictionary<string, object> {
                { "channel", appSettings.UpdateChannel },
                { "auto_check_enabled", appSettings.AutoCheckUpdates },
                { "check_interval_hours", appSettings.UpdateCheckIntervalHours }
            };
        }

        private Dictionary<string, object> KeepaliveConfigForCoreLocked() {
            return new Dictionary<string, object> {
                { "enabled", appSettings.KeepaliveEnabled },
                { "sync_interval_minutes", appSettings.KeepaliveIntervalMinutes },
                { "auto_switch_on_quota", appSettings.AutoSwitchAccountOnQuota },
                { "host_wake_supported", true }
            };
        }

        private ControlRpcReply SyncLiveBrowsersToWorker() {
            if (worker == null || !IsWorkerResponsiveState()) return null;
            var openFamilies = BrowserKeepAliveHost.GetOpenBrowserFamilies();
            var reply = SendControlRequest("extension.sync_live_browsers", new Dictionary<string, object> {
                { "open_families", openFamilies }
            });
            if (reply != null && !reply.Ok && reply.ErrorCode == "not_found") {
                return SendControlRequest("extension.status", null);
            }
            return reply;
        }

        private static HashSet<string> ExtractConnectedBrowserFamilies(Dictionary<string, object> bridgeMap) {
            var connected = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
            if (bridgeMap == null) return connected;
            object instObj;
            if (!bridgeMap.TryGetValue("instances", out instObj) || instObj == null) return connected;
            var items = instObj as System.Collections.IEnumerable;
            if (items == null) return connected;
            foreach (object item in items) {
                var instMap = item as Dictionary<string, object>;
                if (instMap == null) continue;
                bool isOnline = false;
                object connObj;
                if (instMap.TryGetValue("connected", out connObj) && connObj != null) {
                    try { isOnline = Convert.ToBoolean(connObj, CultureInfo.InvariantCulture); } catch (Exception) {}
                }
                if (!isOnline) continue;
                string fam = BrowserKeepAliveHost.NormalizeBrowserFamily(DiagnosticValue(instMap, "browser_label", ""));
                if (String.IsNullOrEmpty(fam)) {
                    fam = BrowserKeepAliveHost.NormalizeBrowserFamily(DiagnosticValue(instMap, "browser_hint", ""));
                }
                if (!String.IsNullOrEmpty(fam)) {
                    connected.Add(fam);
                }
            }
            return connected;
        }

        private static bool HasLaunchedOrAlreadyOpen(Dictionary<string, object> launchRes) {
            if (launchRes == null) return false;
            object okVal;
            if (launchRes.TryGetValue("ok", out okVal) && okVal != null) {
                try { if (Convert.ToBoolean(okVal, CultureInfo.InvariantCulture)) return true; } catch (Exception) {}
            }
            return false;
        }

        private void WaitForConnectedFamilies(Func<HashSet<string>, bool> predicate, int timeoutMs) {
            var sw = Stopwatch.StartNew();
            while (sw.ElapsedMilliseconds < timeoutMs) {
                if (disposedFlag != 0 || !IsWorkerResponsiveState()) return;
                Thread.Sleep(300);
                if (disposedFlag != 0 || !IsWorkerResponsiveState()) return;
                var reply = SyncLiveBrowsersToWorker();
                var map = reply != null && reply.Ok ? reply.Result as Dictionary<string, object> : null;
                var connected = ExtractConnectedBrowserFamilies(map);
                if (predicate(connected)) return;
            }
        }

        private void EnsureBrowsersAwakeForExtension(
            bool isImportAll,
            string accountId,
            List<string> explicitFamilies
        ) {
            if (!IsWorkerResponsiveState()) return;

            var syncReply = SyncLiveBrowsersToWorker();
            var bridgeMap = syncReply != null && syncReply.Ok ? syncReply.Result as Dictionary<string, object> : null;
            HashSet<string> connectedFamilies = ExtractConnectedBrowserFamilies(bridgeMap);

            List<string> selectedKeys;
            lock (stateLock) {
                selectedKeys = appSettings.AutoLaunchProfileKeys != null
                    ? new List<string>(appSettings.AutoLaunchProfileKeys)
                    : new List<string>();
            }

            if (isImportAll) {
                if (connectedFamilies.Count > 0) return;
                var launchRes = BrowserKeepAliveHost.LaunchProfiles(selectedKeys, false, null);
                if (HasLaunchedOrAlreadyOpen(launchRes)) {
                    WaitForConnectedFamilies(delegate(HashSet<string> cur) {
                        return cur.Count > 0;
                    }, 18000);
                }
                return;
            }

            var requiredFamilies = new List<string>();
            var seenRequired = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
            if (explicitFamilies != null && explicitFamilies.Count > 0) {
                for (int i = 0; i < explicitFamilies.Count; i++) {
                    string nf = BrowserKeepAliveHost.NormalizeBrowserFamily(explicitFamilies[i]);
                    if (!String.IsNullOrEmpty(nf) && seenRequired.Add(nf)) {
                        requiredFamilies.Add(nf);
                    }
                }
            } else if (managedAccount != null) {
                if (!String.IsNullOrEmpty(accountId)) {
                    AccountRecord acc = managedAccount.GetAccount(accountId);
                    if (acc != null) {
                        string nf = BrowserKeepAliveHost.NormalizeBrowserFamily(acc.OwnerBrowserLabel);
                        if (!String.IsNullOrEmpty(nf) && seenRequired.Add(nf)) {
                            requiredFamilies.Add(nf);
                        }
                    }
                } else {
                    List<AccountRecord> allAccounts = managedAccount.ListAccounts();
                    bool anyEnabled = false;
                    for (int i = 0; i < allAccounts.Count; i++) {
                        if (allAccounts[i].Enabled) { anyEnabled = true; break; }
                    }
                    for (int i = 0; i < allAccounts.Count; i++) {
                        AccountRecord acc = allAccounts[i];
                        if (anyEnabled && !acc.Enabled) continue;
                        string nf = BrowserKeepAliveHost.NormalizeBrowserFamily(acc.OwnerBrowserLabel);
                        if (!String.IsNullOrEmpty(nf) && seenRequired.Add(nf)) {
                            requiredFamilies.Add(nf);
                        }
                    }
                }
            }

            var missingFamilies = new List<string>();
            for (int i = 0; i < requiredFamilies.Count; i++) {
                if (!connectedFamilies.Contains(requiredFamilies[i])) {
                    missingFamilies.Add(requiredFamilies[i]);
                }
            }

            if (missingFamilies.Count > 0) {
                var launchRes = BrowserKeepAliveHost.LaunchProfiles(selectedKeys, false, missingFamilies);
                if (HasLaunchedOrAlreadyOpen(launchRes)) {
                    List<string> targets = missingFamilies;
                    WaitForConnectedFamilies(delegate(HashSet<string> cur) {
                        for (int i = 0; i < targets.Count; i++) {
                            if (!cur.Contains(targets[i])) return false;
                        }
                        return true;
                    }, 18000);
                }
                return;
            }

            if (requiredFamilies.Count == 0 &&
                connectedFamilies.Count == 0 &&
                String.IsNullOrEmpty(accountId) &&
                (explicitFamilies == null || explicitFamilies.Count == 0)) {
                var launchRes = BrowserKeepAliveHost.LaunchProfiles(selectedKeys, false, null);
                if (HasLaunchedOrAlreadyOpen(launchRes)) {
                    WaitForConnectedFamilies(delegate(HashSet<string> cur) {
                        return cur.Count > 0;
                    }, 18000);
                }
            }
        }

        private void SyncAccountAnchorsToWorker() {
            if (managedAccount == null || !IsWorkerResponsiveState()) return;
            try {
                var list = managedAccount.BackfillAndListAnchors();
                var payloadList = new List<Dictionary<string, object>>(list.Count);
                for (int i = 0; i < list.Count; i++) {
                    var a = list[i];
                    payloadList.Add(new Dictionary<string, object> {
                        { "account_id", a.Id ?? "" },
                        { "display_name", a.DisplayName ?? "" },
                        { "email", a.Email ?? "" },
                        { "auth_user", a.AuthUser },
                        { "benefit_tier", a.BenefitTier ?? "" },
                        { "state", a.State ?? "saved" },
                        { "enabled", a.Enabled },
                        { "session_anchor", a.SessionAnchor ?? "" },
                        { "owner_instance_id", a.OwnerInstanceId ?? "" },
                        { "owner_browser_label", a.OwnerBrowserLabel ?? "" },
                        { "active", a.Active }
                    });
                }
                SendControlRequest("extension.sync_anchors", new Dictionary<string, object> {
                    { "accounts", payloadList }
                });
            } catch (Exception) {}
        }

        private void ScheduleSmartBrowserAutoLaunch(WorkerSession session) {
            bool shouldCheck;
            List<string> selectedKeys;
            lock (stateLock) {
                shouldCheck = appSettings.KeepaliveEnabled &&
                              appSettings.AutoLaunchBrowserOnStartup &&
                              appSettings.AutoLaunchProfileKeys != null &&
                              appSettings.AutoLaunchProfileKeys.Count > 0;
                selectedKeys = appSettings.AutoLaunchProfileKeys != null
                    ? new List<string>(appSettings.AutoLaunchProfileKeys)
                    : new List<string>();
            }
            if (!shouldCheck) return;
            ThreadPool.QueueUserWorkItem(delegate {
                Thread.Sleep(5000);
                if (disposedFlag != 0 || worker != session || !IsWorkerResponsiveState()) return;
                try {
                    var st = SyncLiveBrowsersToWorker();
                    var map = st != null && st.Ok ? st.Result as Dictionary<string, object> : null;
                    var connectedFamilies = ExtractConnectedBrowserFamilies(map);
                    var keysToLaunch = new List<string>();
                    for (int i = 0; i < selectedKeys.Count; i++) {
                        string key = selectedKeys[i];
                        string fam = !String.IsNullOrEmpty(key)
                            ? BrowserKeepAliveHost.NormalizeBrowserFamily(key.Split(':')[0])
                            : "";
                        if (!String.IsNullOrEmpty(fam) && connectedFamilies.Contains(fam)) continue;
                        keysToLaunch.Add(key);
                    }
                    // LaunchProfiles also skips any browser family that already owns an open Win32 window.
                    if (keysToLaunch.Count > 0) {
                        BrowserKeepAliveHost.LaunchProfiles(keysToLaunch, false);
                    }
                } catch (Exception) {}
            });
        }

        private void HandleExtensionWakeBrowserRequestedEvent(Dictionary<string, object> payloadMap) {
            if (payloadMap == null || disposedFlag != 0) return;
            string acctId = DiagnosticValue(payloadMap, "account_id", "");
            string ownerLabel = DiagnosticValue(payloadMap, "owner_browser_label", "");
            var famList = new List<string>();
            string[] arrayKeys = new[] { "browser_families", "families" };
            for (int k = 0; k < arrayKeys.Length; k++) {
                object famsObj;
                if (payloadMap.TryGetValue(arrayKeys[k], out famsObj) && famsObj != null && !(famsObj is string)) {
                    var enumerable = famsObj as System.Collections.IEnumerable;
                    if (enumerable != null) {
                        foreach (object item in enumerable) {
                            string norm = BrowserKeepAliveHost.NormalizeBrowserFamily(Convert.ToString(item, CultureInfo.InvariantCulture));
                            if (!String.IsNullOrEmpty(norm) && !famList.Contains(norm)) {
                                famList.Add(norm);
                            }
                        }
                    }
                }
            }
            if (!String.IsNullOrEmpty(ownerLabel)) {
                string normOwner = BrowserKeepAliveHost.NormalizeBrowserFamily(ownerLabel);
                if (!String.IsNullOrEmpty(normOwner) && !famList.Contains(normOwner)) {
                    famList.Add(normOwner);
                }
            }

            if (Interlocked.CompareExchange(ref browserWakeInFlight, 1, 0) != 0) return;
            ThreadPool.QueueUserWorkItem(delegate {
                try {
                    EnsureBrowsersAwakeForExtension(false, acctId, famList);
                } catch (Exception) {
                } finally {
                    Interlocked.Exchange(ref browserWakeInFlight, 0);
                }
            });
        }

        private void HandleExtensionCookiesSyncedEvent(Dictionary<string, object> payloadMap) {
            if (managedAccount == null) return;
            string accountId = DiagnosticValue(payloadMap, "account_id", "");
            string credsB64 = DiagnosticValue(payloadMap, "credentials_base64", "");
            string anchor = DiagnosticValue(payloadMap, "session_anchor", "");
            string instanceId = DiagnosticValue(payloadMap, "instance_id", "");
            string browserLabel = DiagnosticValue(payloadMap, "browser_label", "");
            bool deviceBound = DiagnosticValue(payloadMap, "device_bound", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
            long syncedAt = 0;
            Int64.TryParse(DiagnosticValue(payloadMap, "synced_at_ms", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out syncedAt);
            if (String.IsNullOrEmpty(accountId) || String.IsNullOrEmpty(credsB64)) return;

            byte[] raw = null;
            try {
                raw = Convert.FromBase64String(credsB64);
                if (managedAccount.ApplyExtensionSync(accountId, raw, anchor, deviceBound, instanceId, browserLabel, syncedAt)) {
                    RefreshAccountSelector();
                }
            } catch (Exception) {
            } finally {
                if (raw != null) Array.Clear(raw, 0, raw.Length);
            }
        }

        private void HandleExtensionImportAccountsEvent(Dictionary<string, object> payloadMap) {
            if (managedAccount == null) return;
            object arrObj;
            if (!payloadMap.TryGetValue("accounts", out arrObj) || arrObj == null) return;
            var items = arrObj as System.Collections.IEnumerable;
            if (items == null) return;

            long importedAt = 0;
            Int64.TryParse(DiagnosticValue(payloadMap, "imported_at", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out importedAt);
            bool anyChanged = false;
            bool activateImported = false;
            var excludedIds = new HashSet<string>(StringComparer.Ordinal);

            foreach (object item in items) {
                var map = item as Dictionary<string, object>;
                if (map == null) continue;
                string displayName = DiagnosticValue(map, "display_name", "");
                string email = DiagnosticValue(map, "email", "");
                int authUser = 0;
                Int32.TryParse(DiagnosticValue(map, "auth_user", "0"), NumberStyles.Integer, CultureInfo.InvariantCulture, out authUser);
                string benefitTier = DiagnosticValue(map, "benefit_tier", "");
                string credsB64 = DiagnosticValue(map, "credentials_base64", "");
                string anchor = DiagnosticValue(map, "session_anchor", "");
                string instanceId = DiagnosticValue(map, "instance_id", "");
                string browserLabel = DiagnosticValue(map, "browser_label", "");
                bool deviceBound = DiagnosticValue(map, "device_bound", "False").Equals("True", StringComparison.OrdinalIgnoreCase);
                if (String.IsNullOrEmpty(credsB64)) continue;

                byte[] raw = null;
                try {
                    raw = Convert.FromBase64String(credsB64);
                    bool createdNew;
                    var saved = managedAccount.UpsertImportedSubAccount(
                        displayName, email, authUser, benefitTier, raw, anchor, deviceBound,
                        instanceId, browserLabel, importedAt, false, false, excludedIds, out createdNew);
                    anyChanged = true;
                    if (saved != null && saved.Active &&
                        managedAccountState != "online_ready" && managedAccountState != "verifying") {
                        activateImported = true;
                    }
                } catch (Exception) {
                } finally {
                    if (raw != null) Array.Clear(raw, 0, raw.Length);
                }
            }

            if (anyChanged) {
                RefreshAccountSelector();
                SyncAccountAnchorsToWorker();
                if (activateImported && IsWorkerResponsiveState()) {
                    RestoreManagedAccount();
                }
                controller.RaiseControlEvent("accounts_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                    new Dictionary<string, object> { { "source", "extension_import" } });
            }
        }

        private void HandleQuotaFailoverRequestedEvent(Dictionary<string, object> payloadMap) {
            if (managedAccount == null) return;
            string reqId = DiagnosticValue(payloadMap, "request_id", "");
            string failedId = DiagnosticValue(payloadMap, "failed_account_id", "");
            string targetId = DiagnosticValue(payloadMap, "target_account_id", "");
            if (String.IsNullOrEmpty(reqId) || String.IsNullOrEmpty(targetId)) return;

            ThreadPool.QueueUserWorkItem(delegate {
                byte[] creds = null;
                try {
                    if (!String.IsNullOrEmpty(failedId)) {
                        var failedRec = managedAccount.GetAccount(failedId);
                        if (failedRec != null) {
                            managedAccount.UpdateMetadata(failedId, "rate_limited", failedRec.ModelCount, failedRec.DeviceBound, "quota", 0, 0);
                        }
                    }
                    var target = managedAccount.GetAccount(targetId);
                    if (target == null || !target.Enabled) {
                        SendControlRequest("account.quota_failover_supply", new Dictionary<string, object> {
                            { "request_id", reqId },
                            { "ok", false }
                        });
                        return;
                    }
                    creds = managedAccount.LoadCredentials(targetId);
                    // Commit the selection only after the core confirms activation.

                    SendControlRequest("account.quota_failover_supply", new Dictionary<string, object> {
                        { "request_id", reqId },
                        { "ok", true },
                        { "account_id", target.Id },
                        { "display_name", target.DisplayName },
                        { "auth_user", target.AuthUser },
                        { "credentials_base64", Convert.ToBase64String(creds) }
                    });
                } catch (Exception) {
                    try {
                        SendControlRequest("account.quota_failover_supply", new Dictionary<string, object> {
                            { "request_id", reqId },
                            { "ok", false }
                        });
                    } catch (Exception) {}
                } finally {
                    if (creds != null) Array.Clear(creds, 0, creds.Length);
                }
            });
        }

        internal Dictionary<string, object> ControllerGetKeepaliveStatus() {
            AppSettings snap;
            lock (stateLock) { snap = appSettings.Clone(); }
            var profiles = BrowserKeepAliveHost.DiscoverProfiles(snap.AutoLaunchProfileKeys);
            var serializedProfiles = new List<Dictionary<string, object>>(profiles.Count);
            for (int i = 0; i < profiles.Count; i++) serializedProfiles.Add(profiles[i].ToDictionary());

            Dictionary<string, object> bridgeMap = null;
            if (worker != null && IsWorkerResponsiveState()) {
                var reply = SyncLiveBrowsersToWorker();
                if (reply != null && reply.Ok) bridgeMap = reply.Result as Dictionary<string, object>;
            }

            bool connected = false;
            int connectedCount = 0;
            object instances = new List<object>();
            object quotaExhaustedIds = new List<object>();
            long lastSyncMs = 0;
            string lastSummary = "";
            if (bridgeMap != null) {
                object v;
                if (bridgeMap.TryGetValue("connected", out v) && v != null) {
                    try { connected = Convert.ToBoolean(v, CultureInfo.InvariantCulture); } catch (Exception) {}
                }
                if (bridgeMap.TryGetValue("connected_count", out v) && v != null) {
                    try { connectedCount = Convert.ToInt32(v, CultureInfo.InvariantCulture); } catch (Exception) {}
                }
                if (bridgeMap.TryGetValue("instances", out v) && v != null) instances = v;
                if (bridgeMap.TryGetValue("quota_exhausted_ids", out v) && v != null) quotaExhaustedIds = v;
                if (bridgeMap.TryGetValue("last_sync_ms", out v) && v != null) {
                    try { lastSyncMs = Convert.ToInt64(v, CultureInfo.InvariantCulture); } catch (Exception) {}
                }
                if (bridgeMap.TryGetValue("last_sync_summary", out v) && v != null) {
                    lastSummary = Convert.ToString(v, CultureInfo.InvariantCulture) ?? "";
                }
            }

            return new Dictionary<string, object> {
                { "enabled", snap.KeepaliveEnabled },
                { "syncIntervalMinutes", snap.KeepaliveIntervalMinutes },
                { "autoLaunchBrowserOnStartup", snap.AutoLaunchBrowserOnStartup },
                { "autoLaunchProfileKeys", snap.AutoLaunchProfileKeys ?? new List<string>() },
                { "autoSwitchOnQuota", snap.AutoSwitchAccountOnQuota },
                { "quotaExhaustedIds", quotaExhaustedIds },
                { "connected", connected },
                { "connectedCount", connectedCount },
                { "instances", instances },
                { "lastSyncMs", lastSyncMs },
                { "lastSyncSummary", lastSummary },
                { "profiles", serializedProfiles },
                { "extensionsRoot", BrowserKeepAliveHost.FindExtensionsRootDirectory() }
            };
        }

        internal ControlRpcReply ControllerUpdateKeepaliveConfig(
            bool enabled,
            int intervalMinutes,
            bool autoLaunchOnStartup,
            List<string> profileKeys,
            bool autoSwitchOnQuota
        ) {
            Dictionary<string, object> corePayload;
            lock (stateLock) {
                appSettings.KeepaliveEnabled = enabled;
                appSettings.KeepaliveIntervalMinutes = intervalMinutes;
                appSettings.AutoLaunchBrowserOnStartup = autoLaunchOnStartup;
                appSettings.AutoLaunchProfileKeys = profileKeys != null ? new List<string>(profileKeys) : new List<string>();
                appSettings.AutoSwitchAccountOnQuota = autoSwitchOnQuota;
                appSettings.Normalize();
                configStore.SaveSettings(appSettings);
                corePayload = KeepaliveConfigForCoreLocked();
            }
            if (IsWorkerResponsiveState()) {
                SendControlRequest("extension.update_config", corePayload);
            }
            return new ControlRpcReply { Ok = true, Result = ControllerGetKeepaliveStatus() };
        }

        internal ControlRpcReply ControllerTriggerExtensionRefresh() {
            SyncAccountAnchorsToWorker();
            EnsureBrowsersAwakeForExtension(false, "", null);
            return SendControlRequest("extension.trigger_refresh", new Dictionary<string, object> {
                { "account_id", "" },
                { "silent_fetch", true }
            });
        }

        internal ControlRpcReply ControllerTriggerExtensionImport() {
            SyncAccountAnchorsToWorker();
            EnsureBrowsersAwakeForExtension(true, "", null);
            return SendControlRequest("extension.trigger_import", null);
        }

        internal Dictionary<string, object> ControllerLaunchKeepaliveBrowsers(bool openAiStudioPage) {
            List<string> keys;
            lock (stateLock) {
                keys = appSettings.AutoLaunchProfileKeys != null
                    ? new List<string>(appSettings.AutoLaunchProfileKeys)
                    : new List<string>();
            }
            return BrowserKeepAliveHost.LaunchProfiles(keys, openAiStudioPage);
        }

        internal Dictionary<string, object> ControllerOpenExtensionGuide(string browser) {
            return BrowserKeepAliveHost.OpenExtensionInstallGuide(browser);
        }

        internal ControlRpcReply ControllerApplyDownloadedUpdate(string packageDirectory, string trustedSignerSha256, bool forceDuringGeneration) {
            if (String.IsNullOrEmpty(packageDirectory) || !Directory.Exists(packageDirectory)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "更新解包目录不存在。" };
            }
            if (String.IsNullOrEmpty(trustedSignerSha256) || Array.Exists(trustedSignerSha256.ToCharArray(), Char.IsControl)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "必须提供独立可信签名证书 SHA-256 指纹，拒绝无签名升级。" };
            }
            string[] pins = Array.ConvertAll(trustedSignerSha256.Split(','), pin => pin.Trim());
            if (pins.Length == 0) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "签名证书指纹格式无效。" };
            }
            foreach (string rawPin in pins) {
                if (!Regex.IsMatch(rawPin.Trim(), "^[a-fA-F0-9]{64}$")) {
                    return new ControlRpcReply { Ok = false, ErrorCode = "update_signature_invalid", Error = "签名证书 SHA-256 指纹格式无效。" };
                }
            }
            // Never interrupt an active generation automatically.
            if (!forceDuringGeneration && (worker != null || IsWorkerResponsiveState())) {
                var reply = SendControlRequest("queue.status", null);
                var queue = reply != null && reply.Ok ? reply.Result as Dictionary<string, object> : null;
                int running;
                if (queue == null || !Int32.TryParse(DiagnosticValue(queue, "running", ""), NumberStyles.Integer,
                        CultureInfo.InvariantCulture, out running) || running != 0) {
                    return new ControlRpcReply {
                        Ok = false, ErrorCode = "update_busy_generating",
                        Error = "无法确认生成队列已空闲，请待服务空闲后重试升级。"
                    };
                }
            }
            string updaterScript = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "Update.ps1");
            if (!File.Exists(updaterScript)) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "未找到已安装的签名更新脚本 Update.ps1。" };
            }
            try {
                if (packageDirectory.IndexOf('"') >= 0 || Array.Exists(packageDirectory.ToCharArray(), Char.IsControl)) {
                    return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "更新解包目录格式无效。" };
                }
                packageDirectory = Path.GetFullPath(packageDirectory);
                if (packageDirectory == Path.GetPathRoot(packageDirectory)) packageDirectory = Path.Combine(packageDirectory, ".");
                else packageDirectory = packageDirectory.TrimEnd('\\', '/');
                string installPath = AutoStartManager.NormalizeExecutablePath(AppDomain.CurrentDomain.BaseDirectory);
                if (!String.Equals(Path.GetFileName(installPath), "AIS Companion Prototype", StringComparison.OrdinalIgnoreCase)) {
                    return new ControlRpcReply {
                        Ok = false,
                        ErrorCode = "update_verify_failed",
                        Error = "当前以便携目录运行，暂不支持就地脚本升级。请解压新版覆盖便携目录，或通过 Install.ps1 安装后再使用应用内升级。"
                    };
                }
                string programsDirectory = Path.GetDirectoryName(installPath);
                if (String.IsNullOrEmpty(programsDirectory)) {
                    return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "无法确定程序安装目录。" };
                }
                string programsArg = programsDirectory.EndsWith("\\", StringComparison.Ordinal)
                    ? Path.Combine(programsDirectory, ".") : programsDirectory;
                string args = "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File \"" + updaterScript +
                    "\" -PackageDirectory \"" + packageDirectory + "\" -SignerSha256 \"" + String.Join(",", pins) +
                    "\" -ProgramsDirectory \"" + programsArg + "\"";
                string powershell = Path.Combine(Environment.SystemDirectory, @"WindowsPowerShell\v1.0\powershell.exe");
                var errBuf = new StringBuilder();
                var updater = new Process {
                    StartInfo = new ProcessStartInfo(powershell, args) {
                        UseShellExecute = false,
                        CreateNoWindow = true,
                        RedirectStandardError = true,
                        RedirectStandardOutput = true,
                        StandardErrorEncoding = Encoding.UTF8,
                        StandardOutputEncoding = Encoding.UTF8,
                        WorkingDirectory = programsDirectory
                    }
                };
                updater.ErrorDataReceived += delegate(object sender, DataReceivedEventArgs e) {
                    if (!String.IsNullOrEmpty(e.Data)) {
                        lock (errBuf) {
                            if (errBuf.Length < 1024) {
                                if (errBuf.Length > 0) errBuf.Append(' ');
                                errBuf.Append(e.Data.Trim());
                            }
                        }
                    }
                };
                updater.OutputDataReceived += delegate {};
                if (!updater.Start()) {
                    updater.Dispose();
                    return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "无法启动更新程序。" };
                }
                updater.BeginErrorReadLine();
                updater.BeginOutputReadLine();
                // Catch fast preflight/signature/version rejections instead of returning blind success.
                if (updater.WaitForExit(1500)) {
                    updater.WaitForExit();
                    int exitCode = updater.ExitCode;
                    updater.Dispose();
                    if (exitCode != 0) {
                        string detail;
                        lock (errBuf) { detail = errBuf.ToString().Trim(); }
                        return new ControlRpcReply {
                            Ok = false,
                            ErrorCode = detail.IndexOf("signature", StringComparison.OrdinalIgnoreCase) >= 0 ||
                                        detail.IndexOf("pin", StringComparison.OrdinalIgnoreCase) >= 0
                                ? "update_signature_invalid" : "update_verify_failed",
                            Error = String.IsNullOrEmpty(detail) ? "更新脚本前置校验失败。" : ("更新失败：" + detail)
                        };
                    }
                    return new ControlRpcReply {
                        Ok = true,
                        Result = new Dictionary<string, object> { { "launched", true }, { "completed", true }, { "updater", updaterScript } }
                    };
                }
                int pid = updater.Id;
                ThreadPool.QueueUserWorkItem(delegate {
                    try { updater.WaitForExit(); } catch (Exception) {}
                    finally { try { updater.Dispose(); } catch (Exception) {} }
                });
                return new ControlRpcReply {
                    Ok = true,
                    Result = new Dictionary<string, object> { { "launched", true }, { "pid", pid }, { "updater", updaterScript } }
                };
            } catch (Exception e) {
                return new ControlRpcReply { Ok = false, ErrorCode = "update_verify_failed", Error = "无法启动更新程序：" + e.Message };
            }
        }

        private void OnWorker(WorkerSession session, Action callback) {
            if (headlessMode) {
                ThreadPool.QueueUserWorkItem(delegate {
                    if (worker == session && disposedFlag == 0) callback();
                });
                return;
            }
            PostToUi(delegate { if (worker == session) callback(); });
        }

        private void WorkerExited() {
            bool wasStarting = serviceState == "starting";
            bool wasRunning = IsRecoveryEligibleState();
            WorkerSession session = worker;
            StopWorkerInternal(false);
            // StopWorkerInternal drains redirected output, including the final startup error.
            string startErr = session != null ? session.StartError : null;

            bool shouldRecover;
            int attemptNum = 0;
            int delayMs = 0;
            bool exhausted;
            lock (stateLock) {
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

                shouldRecover = !nonRecoverable && wasRunning && workerRecoveryAttempts < WorkerRecoveryBackoffMs.Length;
                if (shouldRecover) {
                    delayMs = WorkerRecoveryBackoffMs[workerRecoveryAttempts];
                    workerRecoveryAttempts++;
                    attemptNum = workerRecoveryAttempts;
                }
                exhausted = workerRecoveryAttempts >= WorkerRecoveryBackoffMs.Length;
            }

            if (shouldRecover) {
                serviceState = "runtime_recovering";
                serviceError = "worker_exited";
                int capturedDelay = delayMs;
                int capturedAttempt = attemptNum;
                PostToUi(delegate {
                    if (status != null) {
                        status.Text = String.Format(CultureInfo.InvariantCulture,
                            "工作进程意外退出，将于 {0} 秒后执行第 {1}/{2} 次自动恢复…",
                            capturedDelay / 1000, capturedAttempt, WorkerRecoveryBackoffMs.Length);
                    }
                    if (start != null) start.Enabled = false;
                    if (stop != null) stop.Enabled = true;
                });
                UpdateTrayState();
                ShowDiagnostics();
                controller.RaiseControlEvent("service_state_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                    new Dictionary<string, object> {
                        { "state", "runtime_recovering" },
                        { "reason", "worker_exited" },
                        { "attempt", attemptNum },
                        { "max_attempts", WorkerRecoveryBackoffMs.Length }
                    });
                if (workerRecoveryTimer != null && disposedFlag == 0) {
                    try { workerRecoveryTimer.Change(delayMs, Timeout.Infinite); } catch (ObjectDisposedException) {}
                }
                return;
            }

            serviceState = "fatal_error";
            serviceError = startErr ?? (wasStarting ? "worker_start_failed" : "worker_exited");
            string errCopy = serviceError;
            bool exhaustedCopy = exhausted;
            PostToUi(delegate {
                if (status == null) return;
                switch (errCopy) {
                case "port_unavailable": status.Text = "启动失败，本地端口 " + CurrentPort.ToString(CultureInfo.InvariantCulture) + " 被占用。"; break;
                case "proxy_config_error": status.Text = "启动失败，代理配置无效，请检查服务与网络配置。"; break;
                case "core_initialization_failed": status.Text = "核心初始化失败，请导出诊断报告。"; break;
                default:
                    status.Text = exhaustedCopy
                        ? "工作进程多次异常退出，已停止自动重启，请导出诊断报告。"
                        : "工作进程已退出，可重新启动。";
                    break;
                }
            });
            UpdateTrayState();
            ShowDiagnostics();
            controller.RaiseControlEvent("service_state_changed", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(),
                new Dictionary<string, object> { { "state", serviceState }, { "reason", serviceError } });
        }

        private void StopWorker() {
            StopWorkerInternal(true);
        }

        private void StopWorkerInternal(bool byUser) {
            lock (workerLifecycleLock) {
                if (byUser) {
                    lock (stateLock) {
                        userRequestedStop = true;
                        workerRecoveryAttempts = 0;
                    }
                    if (workerRecoveryTimer != null) {
                        try { workerRecoveryTimer.Change(Timeout.Infinite, Timeout.Infinite); } catch (ObjectDisposedException) {}
                    }
                }
                WorkerSession session = worker;
                worker = null;
                if (proxyRebuildTimer != null) {
                    try { proxyRebuildTimer.Change(Timeout.Infinite, Timeout.Infinite); } catch (ObjectDisposedException) {}
                }
                if (session != null) {
                    session.Exited = true;
                    if (byUser) SetControllerLifecycleState("stopping");
                    UpdateTrayState();
                    lock (session.CtrlLock) { Monitor.PulseAll(session.CtrlLock); }
                    lock (session.AccountReplyLock) { Monitor.PulseAll(session.AccountReplyLock); }
                    Process process = session.Process;
                    try {
                        if (!process.HasExited) {
                            lock (session.InputLock) {
                                if (session.Input != null) session.Input.Close();
                                else process.StandardInput.Close();
                            }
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
                if (byUser) SetControllerLifecycleState("stopped");
                PostToUi(delegate { if (managedAccountPoll != null) managedAccountPoll.Stop(); });
                if (managedAccountState == "mock_ready" || managedAccountState == "online_ready" ||
                    managedAccountState == "verifying" || managedAccountState == "network_error" || managedAccountState == "rate_limited") {
                    SetManagedAccountStatus(managedAccount.Exists ? "saved" : "empty", 0);
                }
                CompleteDiagnosticRequest();
                ShowDiagnostics();
                PostToUi(delegate {
                    if (start != null) start.Enabled = true;
                    if (stop != null) stop.Enabled = false;
                });
                UpdateTrayState();
            }
        }

        private void ReadDiagnostics(bool save) {
            if (!IsWorkerResponsiveState() || worker == null) {
                ShowDiagnostics();
                if (save) SaveReport();
                return;
            }
            try {
                exportPending = save;
                PostToUi(delegate {
                    if (refresh != null) refresh.Enabled = false;
                    if (export != null) export.Enabled = false;
                    if (diagnosticTimeout != null) diagnosticTimeout.Start();
                });
                worker.WriteLine("diagnostics");
            } catch (IOException) {
                CompleteDiagnosticRequest();
                PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text = "工作进程已断开，无法刷新诊断。"; });
            } catch (InvalidOperationException) {
                CompleteDiagnosticRequest();
                PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text = "工作进程已断开，无法刷新诊断。"; });
            }
        }

        private void CompleteDiagnosticRequest() {
            exportPending = false;
            PostToUi(delegate {
                if (diagnosticTimeout != null) diagnosticTimeout.Stop();
                if (refresh != null) refresh.Enabled = true;
                if (export != null) export.Enabled = true;
            });
        }

        private void TakeDiagnostic(string json) {
            if (String.IsNullOrEmpty(json) || json.Length > 32000) return;
            try {
                var parsed = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(json);
                lock (stateLock) { lastDiagnostic = parsed; }
            } catch (ArgumentException) {}
        }

        private Dictionary<string, object> Report() {
            var values = new Dictionary<string, object>();
            Dictionary<string, object> diagSnap;
            NetworkProxyConfig proxySnap;
            lock (stateLock) {
                diagSnap = lastDiagnostic;
                proxySnap = proxyConfig != null ? proxyConfig.Clone() : new NetworkProxyConfig();
            }
            if (diagSnap != null) {
                foreach (string name in DiagnosticFields) {
                    object value;
                    if (!diagSnap.TryGetValue(name, out value)) continue;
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
            if (!values.ContainsKey("proxy")) values["proxy"] = proxySnap.ToRedactedObject();
            if (!values.ContainsKey("mode")) values["mode"] = managedAccountState == "online_ready" ? "online" : "offline-fixture";
            values["state"] = serviceState;
            if (serviceError != "") values["last_error"] = serviceError;
            if (serviceState == "fatal_error" || serviceError == "worker_force_stopped" || serviceError == "worker_stop_unconfirmed")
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
            if (headlessMode) return;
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
            string summary = String.Format(CultureInfo.InvariantCulture,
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
            PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text = summary; });
        }

        private void SaveReport() {
            try {
                string path = ControllerSaveDiagnosticReport();
                PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text += "\n报告已保存到 " + path; });
            } catch (IOException) { PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text += "\n无法保存报告，请检查文档目录。"; }); }
            catch (UnauthorizedAccessException) { PostToUi(delegate { if (diagnosticSummary != null) diagnosticSummary.Text += "\n无法保存报告，请检查文档目录权限。"; }); }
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
