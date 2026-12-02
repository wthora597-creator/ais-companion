using System;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Windows.Forms;

namespace AisCompanion {
    internal sealed class ManagedAccountVault {
        internal const int MaxBytes = 256 * 1024;
        private static readonly byte[] Purpose = Encoding.UTF8.GetBytes("AIS Companion Managed Account v1");
        private readonly string file;

        internal ManagedAccountVault(string directory) {
            file = Path.Combine(directory, "managed-account.dpapi");
        }

        internal bool Exists { get { return File.Exists(file) || File.Exists(file + ".new"); } }

        internal static byte[] ReadBounded(string path, int maxBytes) {
            using (var input = File.OpenRead(path)) {
                if (input.Length <= 0 || input.Length > maxBytes) throw new InvalidDataException();
                var bytes = new byte[(int)input.Length];
                try {
                    for (int offset = 0; offset < bytes.Length;) {
                        int read = input.Read(bytes, offset, bytes.Length - offset);
                        if (read == 0) throw new InvalidDataException();
                        offset += read;
                    }
                    return bytes;
                } catch {
                    Array.Clear(bytes, 0, bytes.Length);
                    throw;
                }
            }
        }

        internal byte[] Load() {
            return ProtectedData.Unprotect(ReadBounded(file, MaxBytes + 4096), Purpose, DataProtectionScope.CurrentUser);
        }

        internal void Save(byte[] input) {
            if (input.Length == 0 || input.Length > MaxBytes) throw new InvalidDataException();
            Directory.CreateDirectory(Path.GetDirectoryName(file));
            string stage = file + ".new";
            try {
                File.WriteAllBytes(stage, ProtectedData.Protect(input, Purpose, DataProtectionScope.CurrentUser));
                if (File.Exists(file)) File.Replace(stage, file, null);
                else File.Move(stage, file);
            } finally {
                File.Delete(stage);
            }
        }

        internal void Clear() {
            File.Delete(file + ".new");
            File.Delete(file);
        }
    }

    internal sealed partial class CompanionForm {
        private ManagedAccountVault managedAccount;
        private Label managedAccountStatus;
        private Button refreshManagedAccount;
        private Button clearManagedAccount;
        private string managedAccountState;
        private int managedModelCount;
        private bool managedDeviceBound;
        private System.Windows.Forms.Timer managedAccountPoll;

        private void AddManagedAccountControls(Control layout, string directory) {
            managedAccount = new ManagedAccountVault(directory);
            layout.Controls.Add(new Label { Text = "本机账户", AutoSize = true, Margin = new Padding(3, 12, 3, 2) });
            managedAccountStatus = new Label { AutoSize = true, MaximumSize = new Size(515, 0) };
            layout.Controls.Add(managedAccountStatus);
            var buttons = new FlowLayoutPanel { AutoSize = true, Width = 525, WrapContents = true };
            layout.Controls.Add(buttons);
            AddButton(buttons, "导入会话文件", ImportManagedFile);
            AddButton(buttons, "输入 Cookie", ImportManagedCookie);
            refreshManagedAccount = AddButton(buttons, "验证 / 刷新模型", RefreshManagedAccount);
            clearManagedAccount = AddButton(buttons, "退出并清除本机账户", ClearManagedAccount);
            managedAccountPoll = new System.Windows.Forms.Timer { Interval = 1500 };
            managedAccountPoll.Tick += delegate {
                if (worker == null || (managedAccountState != "mock_ready" && managedAccountState != "verifying" && managedAccountState != "online_ready")) return;
                try { worker.Process.StandardInput.WriteLine("account_status"); }
                catch (IOException) { managedAccountPoll.Stop(); }
                catch (InvalidOperationException) { managedAccountPoll.Stop(); }
            };
            SetManagedAccountStatus(managedAccount.Exists ? "saved" : "empty", 0);
            layout.Controls.Add(new Label { Text = "离线测试入口", AutoSize = true, Margin = new Padding(3, 12, 3, 0) });
        }

        private void HandleManagedAccountPush(string payload) {
            if (String.IsNullOrEmpty(payload)) return;
            string[] parts = payload.Split(new[] { ' ' }, StringSplitOptions.RemoveEmptyEntries);
            if (parts.Length == 0) return;
            string nextState = parts[0];
            int count = managedModelCount;
            bool bound = managedDeviceBound;
            if (parts.Length > 1) {
                int parsed;
                if (Int32.TryParse(parts[1], NumberStyles.Integer, CultureInfo.InvariantCulture, out parsed)) count = parsed;
            } else if (nextState != "online_ready") {
                count = 0;
            }
            if (parts.Length > 2) {
                bound = parts[2] == "1" || parts[2] == "bound";
            } else if (nextState == "empty" || nextState == "mock_ready") {
                bound = false;
            }
            if (nextState == "empty" && managedAccount.Exists && serviceState != "running") {
                SetManagedAccountStatus("saved", 0, bound);
                return;
            }
            if (nextState != managedAccountState || count != managedModelCount || bound != managedDeviceBound) {
                SetManagedAccountStatus(nextState, count, bound);
                if (serviceState == "running" && (nextState == "online_ready" || nextState == "expired" || nextState == "restricted")) {
                    ReadDiagnostics(false);
                }
            }
        }

        private void SetManagedAccountStatus(string state, int modelCount = 0, bool? deviceBound = null) {
            managedAccountState = state;
            managedModelCount = modelCount;
            if (deviceBound.HasValue) managedDeviceBound = deviceBound.Value;
            else if (state == "empty" || state == "mock_ready") managedDeviceBound = false;
            clearManagedAccount.Enabled = managedAccount.Exists || state == "clear_failed";
            refreshManagedAccount.Enabled = serviceState == "running" && managedAccount.Exists &&
                state != "verifying" && state != "mock_ready";
            managedAccountPoll.Enabled = serviceState == "running" &&
                (state == "mock_ready" || state == "verifying" || state == "online_ready");
            string boundSuffix = managedDeviceBound
                ? "\n提示：当前为设备绑定会话（含 __Secure-1PSIDRTS），约 2 小时后可能失效，失效后重新导入即可。"
                : "";
            switch (state) {
                case "empty":
                    managedAccountStatus.Text = "尚未导入账户。请导入本人 Google AI Studio 的 Cookie 或会话文件。";
                    break;
                case "saved":
                    managedAccountStatus.Text = "账户材料已加密保存，启动服务后读取。" + boundSuffix;
                    break;
                case "stored_offline":
                    managedAccountStatus.Text = "会话格式已检查并加密保存。启动服务后将自动在线验证并获取真实模型。" + boundSuffix;
                    break;
                case "verifying":
                    managedAccountStatus.Text = "正在在线验证 Google 账户并获取真实模型列表…" + boundSuffix;
                    break;
                case "online_ready":
                    managedAccountStatus.Text = String.Format(CultureInfo.InvariantCulture,
                        "账户已在线就绪（已获取 {0} 个真实模型）。请在酒馆刷新模型并选择真实模型聊天。", modelCount) + boundSuffix;
                    break;
                case "mock_ready":
                    managedAccountStatus.Text = "虚拟会话已就绪。刷新酒馆模型，选择 ais-account-mock。";
                    break;
                case "expired":
                    managedAccountStatus.Text = "账户登录状态已失效或已过期。请重新导入最新的 Cookie 或会话文件。"
                        + (managedDeviceBound ? "\n（设备绑定会话通常约 2 小时后到期，属正常现象。）" : "");
                    break;
                case "restricted":
                    managedAccountStatus.Text = "当前 Google 账户被 AI Studio 限制访问，请检查账户状态或更换账户。";
                    break;
                case "network_error":
                    managedAccountStatus.Text = "在线验证失败（网络或代理异常）。请检查网络或系统代理后点击「验证 / 刷新模型」。" + boundSuffix;
                    break;
                case "clear_failed":
                    managedAccountStatus.Text = "生成会话已撤销。未能删除本机记录，请重试清除。";
                    break;
                case "unsynced":
                    managedAccountStatus.Text = "记录已保存，核心未确认恢复。请重新启动服务。";
                    break;
                default:
                    managedAccountStatus.Text = "无法恢复账户材料。可以重新导入或清除记录。";
                    break;
            }
        }

        private void ImportManagedFile() {
            using (var picker = new OpenFileDialog {
                Title = "选择自己的会话文件", Filter = "会话文件 (*.json;*.txt)|*.json;*.txt|所有文件 (*.*)|*.*",
                Multiselect = false, CheckFileExists = true, RestoreDirectory = true
            }) {
                if (picker.ShowDialog(this) != DialogResult.OK) return;
                try {
                    string root = Path.GetPathRoot(picker.FileName);
                    if (root.StartsWith("\\\\", StringComparison.Ordinal) || new DriveInfo(root).DriveType == DriveType.Network) {
                        ShowManagedError("请选择此设备上的会话文件。");
                        return;
                    }
                    ImportManagedBytes(ManagedAccountVault.ReadBounded(picker.FileName, ManagedAccountVault.MaxBytes));
                }
                catch (IOException) { ShowManagedError("无法读取会话文件，文件上限为 256 KiB。"); }
                catch (UnauthorizedAccessException) { ShowManagedError("无法读取所选会话文件。"); }
            }
        }

        private void ImportManagedCookie() {
            using (var dialog = new Form {
                Text = "输入自己的 Cookie", StartPosition = FormStartPosition.CenterParent,
                ClientSize = new Size(440, 148), FormBorderStyle = FormBorderStyle.FixedDialog,
                MaximizeBox = false, MinimizeBox = false, ShowInTaskbar = false
            }) {
                var note = new Label { Text = "凭据仅保存在本机加密存储，启动服务后直连 Google AI Studio 验证。", Left = 12, Top = 12, AutoSize = true };
                var field = new TextBox { Left = 12, Top = 46, Width = 414, UseSystemPasswordChar = true, MaxLength = ManagedAccountVault.MaxBytes };
                var save = new Button { Text = "导入", Left = 252, Top = 96, DialogResult = DialogResult.OK };
                var cancel = new Button { Text = "取消", Left = 340, Top = 96, DialogResult = DialogResult.Cancel };
                dialog.Controls.AddRange(new Control[] { note, field, save, cancel });
                dialog.AcceptButton = save;
                dialog.CancelButton = cancel;
                if (dialog.ShowDialog(this) != DialogResult.OK) return;
                byte[] bytes = Encoding.UTF8.GetBytes(field.Text);
                field.Clear();
                ImportManagedBytes(bytes);
            }
        }

        private void ShowManagedError(string text) {
            MessageBox.Show(this, text, "本机账户", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }

        private void ImportManagedBytes(byte[] bytes) {
            try {
                if (managedAccount.Exists && MessageBox.Show(this, "替换本机现有的账户记录？", "本机账户",
                    MessageBoxButtons.OKCancel, MessageBoxIcon.Question) != DialogResult.OK) return;
                string checkRaw = CheckManagedAccount(bytes) ?? "invalid";
                bool deviceBound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
                string result = deviceBound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
                if (result != "stored_offline" && result != "mock_ready") {
                    ShowManagedError(result == "unsupported" ? "当前构建不支持此会话类型（如外部浏览器自动续签扩展）。"
                        : result == "expired" ? "此虚拟会话已失效。"
                        : "无法识别会话格式，或者缺少所需的 Google 登录 Cookie（如 __Secure-1PSID / SAPISID）。");
                    return;
                }
                managedAccount.Save(bytes);
                if (serviceState == "running") {
                    string applied = SendManagedCommand("account_load", bytes);
                    bool ok = applied == result || (result == "stored_offline" && applied == "verifying");
                    if (!ok) {
                        StopWorker();
                        SetManagedAccountStatus("unsynced", 0, false);
                        return;
                    }
                    SetManagedAccountStatus(applied, 0, deviceBound);
                } else {
                    SetManagedAccountStatus("saved", 0, deviceBound);
                }
                if (deviceBound) {
                    ShowManagedError("检测到此 Cookie 含设备绑定字段（__Secure-1PSIDRTS），已放行并继续验证。\n\n该会话绑定原浏览器设备，通常约 2 小时后可能失效，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 Google AI Studio 后导出。");
                }
            } catch (Exception) {
                ShowManagedError("无法检查或保存本机账户。");
            } finally {
                Array.Clear(bytes, 0, bytes.Length);
            }
        }

        private void RefreshManagedAccount() {
            if (serviceState != "running" || !managedAccount.Exists) return;
            if (managedAccountState == "online_ready" || managedAccountState == "network_error") {
                string reply = SendManagedCommand("account_refresh");
                if (reply == "verifying" || reply == "online_ready") {
                    SetManagedAccountStatus(reply, managedModelCount);
                    return;
                }
            }
            RestoreManagedAccount();
        }

        private static string CheckManagedAccount(byte[] input) {
            if (input.Length == 0 || input.Length > ManagedAccountVault.MaxBytes) return "invalid";
            var command = new ProcessStartInfo(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe"), "--check-account") {
                UseShellExecute = false, CreateNoWindow = true, RedirectStandardInput = true,
                RedirectStandardOutput = true, RedirectStandardError = true
            };
            command.EnvironmentVariables["GOTRACEBACK"] = "none";
            using (var check = Process.Start(command)) {
                check.ErrorDataReceived += delegate {};
                check.BeginErrorReadLine();
                check.StandardInput.BaseStream.Write(input, 0, input.Length);
                check.StandardInput.Close();
                if (!check.WaitForExit(4000)) {
                    check.Kill();
                    return "unavailable";
                }
                return check.ExitCode == 0 ? check.StandardOutput.ReadLine() : "unavailable";
            }
        }

        private string SendManagedCommand(string command, byte[] input = null) {
            WorkerSession current = worker;
            if (current == null) return "unavailable";
            try {
                lock (current.AccountReplyLock) {
                    current.AccountReply = null;
                    var stream = current.Process.StandardInput;
                    stream.Write(command);
                    if (input != null) {
                        char[] encoded = new char[((input.Length + 2) / 3) * 4];
                        try {
                            int size = Convert.ToBase64CharArray(input, 0, input.Length, encoded, 0);
                            stream.Write(' ');
                            stream.Write(encoded, 0, size);
                        } finally {
                            Array.Clear(encoded, 0, encoded.Length);
                        }
                    }
                    stream.WriteLine();
                    stream.Flush();
                    if (current.AccountReply == null) Monitor.Wait(current.AccountReplyLock, 4000);
                    return current.AccountReply ?? "unavailable";
                }
            } catch (IOException) { return "unavailable"; }
            catch (InvalidOperationException) { return "unavailable"; }
        }

        private void RestoreManagedAccount() {
            if (!managedAccount.Exists) return;
            byte[] bytes = null;
            try {
                bytes = managedAccount.Load();
                string checkRaw = CheckManagedAccount(bytes) ?? "";
                bool bound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
                SetManagedAccountStatus(SendManagedCommand("account_load", bytes), 0, bound);
            } catch (Exception) {
                SetManagedAccountStatus("unavailable", 0, false);
            } finally {
                if (bytes != null) Array.Clear(bytes, 0, bytes.Length);
            }
        }

        private void ClearManagedAccount() {
            if (MessageBox.Show(this, "退出并删除伴侣保存的账户记录？原始导入文件仍由你管理。", "本机账户",
                MessageBoxButtons.OKCancel, MessageBoxIcon.Question) != DialogResult.OK) return;
            if (serviceState == "running" && SendManagedCommand("account_clear") != "empty") StopWorker();
            try {
                managedAccount.Clear();
                try {
                    if (Directory.Exists(runtimeCacheDirectory)) Directory.Delete(runtimeCacheDirectory, true);
                } catch (IOException) {}
                catch (UnauthorizedAccessException) {}
                SetManagedAccountStatus("empty", 0);
                ShowDiagnostics();
            } catch (IOException) { SetManagedAccountStatus("clear_failed", 0); }
            catch (UnauthorizedAccessException) { SetManagedAccountStatus("clear_failed", 0); }
        }
    }
}
