using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Reflection;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

[assembly: AssemblyTitle("AIS 本地伴侣")]
[assembly: AssemblyVersion("0.5.2.0")]

namespace AisCompanion {
    internal static class Program {
        [STAThread]
        private static void Main(string[] args) {
            bool first;
            using (var instance = new Mutex(true, "Local\\AisCompanionPrototype", out first)) {
                if (!first) {
                    MessageBox.Show("AIS 本地伴侣已打开。", "AIS 本地伴侣");
                    return;
                }
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                Application.Run(new CompanionForm(args.Length == 1 && args[0] == "--resume-service"));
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
        private const string Version = "0.5.2";
        private const string Endpoint = "http://127.0.0.1:41891/v1";
        private const string DiagnosticsPrefix = "diagnostics ";
        private static readonly string[] DiagnosticFields = {
            "service", "version", "core_version", "abi", "engine", "mode", "state", "spidermonkey",
            "request_path", "successful", "failed", "cancelled", "active", "last_error", "cleanup",
            "fixture_session_active", "account_state", "account_device_bound", "online_models", "memory"
        };
        private static readonly string[] MemoryFields = {
            "go_heap_objects_bytes", "go_heap_free_bytes", "go_heap_unused_bytes", "go_heap_released_bytes",
            "go_mapped_bytes", "go_last_gc_live_bytes", "go_gc_cycles", "go_goroutines"
        };
        private readonly string pairingStore;
        private readonly string runtimeCacheDirectory;
        private readonly OfflineAccount account;
        private readonly string reportDirectory;
        private readonly Label status, accountStatus, diagnosticSummary;
        private readonly Button start, stop, refresh, export;
        private readonly System.Windows.Forms.Timer clearClipboard;
        private readonly System.Windows.Forms.Timer diagnosticTimeout;
        private readonly System.Windows.Forms.Timer accountExpiry;
        private string copiedPairingKey;
        private WorkerSession worker;
        private Dictionary<string, object> lastDiagnostic;
        private string serviceState = "stopped";
        private string serviceError = "";
        private bool exportPending;
        private long fixtureSessionExpiry;

        private sealed class WorkerSession {
            internal readonly Process Process;
            internal volatile string LatestDiagnostic;
            internal volatile string StartError;
            internal readonly object AccountReplyLock = new object();
            internal string AccountReply;
            internal WorkerSession(Process process) { Process = process; }
        }

        internal CompanionForm(bool resumeService, string accountDirectory = null, string diagnosticsDirectory = null) {
            string dataDirectory = accountDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AIS Companion Prototype");
            pairingStore = Path.Combine(dataDirectory, "pairing.dpapi");
            runtimeCacheDirectory = Path.Combine(dataDirectory, "runtime-cache");
            account = new OfflineAccount(Path.Combine(dataDirectory, "offline-account.dpapi"));
            reportDirectory = diagnosticsDirectory ?? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments), "AIS Companion");
            Text = "AIS 本地伴侣";
            StartPosition = FormStartPosition.CenterScreen;
            MinimumSize = new Size(510, 460);
            Font = new Font("Microsoft YaHei UI", 10);
            Size = new Size(620, 690);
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
            layout.Controls.Add(new TextBox { Text = Endpoint, ReadOnly = true, Width = 420 });
            layout.Controls.Add(new Label {
                Text = "在本机酒馆选择 Custom (OpenAI-compatible)，填入端点和配对密钥，刷新后选择真实 Gemini 模型（离线验证可选 ais-offline）。",
                AutoSize = true, MaximumSize = new Size(500, 0), Margin = new Padding(3, 6, 3, 10)
            });
            var controls = new FlowLayoutPanel { AutoSize = true, Width = 515, WrapContents = true };
            layout.Controls.Add(controls);
            start = AddButton(controls, "启动服务", StartWorker);
            stop = AddButton(controls, "停止服务", delegate { StopWorker(); status.Text = "服务已停止"; });
            AddButton(controls, "复制端点", delegate { Copy(Endpoint); });
            AddButton(controls, "复制配对密钥", delegate {
                try {
                    copiedPairingKey = PairingKey();
                    Copy(copiedPairingKey);
                    clearClipboard.Stop();
                    clearClipboard.Start();
                } catch (Exception) { status.Text = "无法读取配对密钥。"; }
            });
            AddButton(controls, "删除密钥并停止", Forget);
            stop.Enabled = false;
            var diagnosticControls = new FlowLayoutPanel { AutoSize = true, Width = 515, WrapContents = true, Margin = new Padding(3, 12, 3, 2) };
            layout.Controls.Add(diagnosticControls);
            refresh = AddButton(diagnosticControls, "刷新诊断", delegate { ReadDiagnostics(false); });
            export = AddButton(diagnosticControls, "导出诊断报告", delegate { ReadDiagnostics(true); });
            diagnosticSummary = new Label { AutoSize = true, MaximumSize = new Size(515, 0), Margin = new Padding(3, 4, 3, 8) };
            layout.Controls.Add(diagnosticSummary);
            clearClipboard = new System.Windows.Forms.Timer { Interval = 60000 };
            clearClipboard.Tick += delegate { ClearPairingClipboard(); };
            diagnosticTimeout = new System.Windows.Forms.Timer { Interval = 3000 };
            diagnosticTimeout.Tick += delegate {
                CompleteDiagnosticRequest();
                diagnosticSummary.Text = "诊断读取超时。请稍后重试。";
            };
            accountExpiry = new System.Windows.Forms.Timer { Interval = 24 * 60 * 60 * 1000 };
            accountExpiry.Tick += delegate { accountExpiry.Stop(); RefreshAccount(); };
            Activated += delegate { RefreshAccount(); };
            FormClosing += delegate { managedAccountPoll.Stop(); ClearPairingClipboard(); CompleteDiagnosticRequest(); StopWorker(); };
            if (resumeService) Shown += delegate { StartWorker(); };
            RefreshAccount();
            ShowDiagnostics();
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
                    if (args.Data == "ready " + Endpoint) {
                        OnWorker(session, delegate {
                            serviceState = "running";
                            status.Text = "本地服务运行中";
                            SetFixtureSession(fixtureSessionExpiry);
                            if (worker == session) {
                                RestoreManagedAccount();
                                ReadDiagnostics(false);
                            }
                        });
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
                };
                process.Exited += delegate { OnWorker(session, WorkerExited); };
                worker = session;
                serviceState = "starting";
                serviceError = "";
                lastDiagnostic = null;
                status.Text = "正在启动伴侣核心…";
                start.Enabled = false;
                stop.Enabled = true;
                ShowDiagnostics();
                process.Start();
                process.BeginOutputReadLine();
                process.BeginErrorReadLine();
                process.StandardInput.WriteLine(new JavaScriptSerializer().Serialize(new {
                    pairingKey = key,
                    fixtureSessionExpiry = fixtureSessionExpiry,
                    cacheDir = runtimeCacheDirectory
                }));
                process.StandardInput.Flush();
            } catch (Exception) {
                StopWorker();
                serviceState = "failed";
                serviceError = "worker_start_failed";
                status.Text = "无法启动工作进程或读取配对密钥。";
                ShowDiagnostics();
            }
        }

        private void OnWorker(WorkerSession session, Action callback) {
            try { BeginInvoke((Action)delegate { if (worker == session) callback(); }); }
            catch (InvalidOperationException) {}
        }

        private void WorkerExited() {
            bool starting = serviceState == "starting";
            WorkerSession session = worker;
            StopWorker();
            serviceState = "failed";
            serviceError = session.StartError ?? (starting ? "worker_start_failed" : "worker_exited");
            switch (serviceError) {
            case "port_unavailable": status.Text = "启动失败，本地端口 41891 被占用。"; break;
            case "core_initialization_failed": status.Text = "核心初始化失败，请导出诊断报告。"; break;
            default: status.Text = "工作进程已退出，可重新启动。"; break;
            }
            ShowDiagnostics();
        }

        private void StopWorker() {
            WorkerSession session = worker;
            worker = null;
            if (session != null) {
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
                managedAccountState == "verifying" || managedAccountState == "network_error") {
                SetManagedAccountStatus(managedAccount.Exists ? "saved" : "empty", 0);
            }
            CompleteDiagnosticRequest();
            ShowDiagnostics();
            start.Enabled = true;
            stop.Enabled = false;
        }

        private void ReadDiagnostics(bool save) {
            if (serviceState != "running" || worker == null) {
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
            if (String.IsNullOrEmpty(json) || json.Length > 16000) return;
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
            diagnosticSummary.Text = String.Format(CultureInfo.InvariantCulture,
                "ABI {0} · 核心 {1}\n运行模式 {2} · 服务 {3} · 账户 {4}（在线模型 {5}{14}）\nSpiderMonkey {6}\n请求链 {7}\n成功 {8} · 失败 {9} · 已取消 {10} · 进行中 {11}\n最近错误 {12} · 资源回收 {13}",
                DiagnosticValue(values, "abi", "未知"), DiagnosticValue(values, "core_version", "待启动"),
                DiagnosticValue(values, "mode", "未知"), DiagnosticValue(values, "state", "未知"),
                DiagnosticValue(values, "account_state", managedAccountState ?? "empty"),
                DiagnosticValue(values, "online_models", "0"),
                DiagnosticValue(values, "spidermonkey", "待启动"), DiagnosticValue(values, "request_path", "待启动"),
                DiagnosticValue(values, "successful", "—"), DiagnosticValue(values, "failed", "—"),
                DiagnosticValue(values, "cancelled", "—"), DiagnosticValue(values, "active", "—"),
                DiagnosticValue(values, "last_error", "无"), DiagnosticValue(values, "cleanup", "待启动"),
                boundLabel);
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
