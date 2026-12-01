using System;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Reflection;
using System.Security.Cryptography;
using System.Threading;
using System.Windows.Forms;

[assembly: AssemblyTitle("AIS 本地伴侣")]
[assembly: AssemblyVersion("0.1.0.0")]

namespace AisCompanion {
    internal static class Program {
        [STAThread]
        private static void Main() {
            bool first;
            using (var instance = new Mutex(true, "Local\\AisCompanionPrototype", out first)) {
                if (!first) {
                    MessageBox.Show("AIS 本地伴侣已打开。", "AIS 本地伴侣");
                    return;
                }
                Application.EnableVisualStyles();
                Application.SetCompatibleTextRenderingDefault(false);
                Application.Run(new CompanionForm());
            }
        }
    }

    internal sealed class CompanionForm : Form {
        private const string Endpoint = "http://127.0.0.1:41891/v1";
        private static readonly string Store = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "AIS Companion Prototype", "pairing.dpapi");
        private readonly Label status;
        private readonly Button start, stop, forget;
        private readonly System.Windows.Forms.Timer clearClipboard;
        private string copiedPairingKey;
        private Process worker;

        internal CompanionForm() {
            Text = "AIS 本地伴侣";
            StartPosition = FormStartPosition.CenterScreen;
            MinimumSize = new Size(520, 380);
            Font = new Font("Microsoft YaHei UI", 10);
            Size = MinimumSize;
            var layout = new FlowLayoutPanel {
                Dock = DockStyle.Fill, Padding = new Padding(24), AutoScroll = true,
                FlowDirection = FlowDirection.TopDown, WrapContents = false
            };
            Controls.Add(layout);
            layout.Controls.Add(new Label {
                Text = "AIS 本地伴侣", AutoSize = true, Font = new Font(Font.FontFamily, 22)
            });
            layout.Controls.Add(new Label { Text = "离线原型", AutoSize = true });
            status = new Label { Text = "服务已停止", AutoSize = true, Margin = new Padding(3, 16, 3, 8) };
            layout.Controls.Add(status);
            layout.Controls.Add(new TextBox { Text = Endpoint, ReadOnly = true, Width = 420 });
            layout.Controls.Add(new Label {
                Text = "在本机酒馆选择 Custom (OpenAI-compatible)，填入端点和配对密钥后选择 ais-offline。",
                AutoSize = true, MaximumSize = new Size(420, 0), Margin = new Padding(3, 6, 3, 10)
            });
            var controls = new FlowLayoutPanel { AutoSize = true, Width = 420, WrapContents = true };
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
            forget = AddButton(controls, "删除密钥并停止", Forget);
            stop.Enabled = false;
            clearClipboard = new System.Windows.Forms.Timer { Interval = 60000 };
            clearClipboard.Tick += delegate { ClearPairingClipboard(); };
            FormClosing += delegate { ClearPairingClipboard(); StopWorker(); };
        }

        private static Button AddButton(Control parent, string text, Action action) {
            var button = new Button { Text = text, AutoSize = true, Height = 32 };
            button.Click += delegate { action(); };
            parent.Controls.Add(button);
            return button;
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

        private static string PairingKey() {
            byte[] raw;
            if (File.Exists(Store)) {
                raw = ProtectedData.Unprotect(File.ReadAllBytes(Store), null, DataProtectionScope.CurrentUser);
            } else {
                Directory.CreateDirectory(Path.GetDirectoryName(Store));
                raw = new byte[32];
                using (var random = RandomNumberGenerator.Create()) random.GetBytes(raw);
                string temporary = Store + "." + Guid.NewGuid().ToString("N");
                try {
                    File.WriteAllBytes(temporary, ProtectedData.Protect(raw, null, DataProtectionScope.CurrentUser));
                    File.Move(temporary, Store);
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
                string key = PairingKey();
                string executable = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "ais-service.exe");
                var process = new Process {
                    StartInfo = new ProcessStartInfo(executable) {
                        UseShellExecute = false, CreateNoWindow = true,
                        RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true
                    },
                    EnableRaisingEvents = true
                };
                process.OutputDataReceived += delegate(object sender, DataReceivedEventArgs args) {
                    if (args.Data == "ready " + Endpoint) UpdateWorker(process, "离线服务运行中", false);
                };
                process.Exited += delegate { UpdateWorker(process, "服务已退出。可重新启动。", true); };
                worker = process;
                status.Text = "正在启动离线核心…";
                start.Enabled = false;
                stop.Enabled = true;
                process.Start();
                process.BeginOutputReadLine();
                process.BeginErrorReadLine();
                process.StandardInput.WriteLine("{\"pairingKey\":\"" + key + "\"}");
                process.StandardInput.Flush();
            } catch (Exception) {
                StopWorker();
                status.Text = "启动失败。检查本地端口是否占用，或重置配对密钥。";
            }
        }

        private void UpdateWorker(Process process, string message, bool exited) {
            try {
                BeginInvoke((Action)delegate {
                    if (worker != process) return;
                    if (exited) StopWorker();
                    status.Text = message;
                });
            } catch (InvalidOperationException) {}
        }

        private void StopWorker() {
            Process process = worker;
            worker = null;
            if (process != null) {
                try {
                    if (!process.HasExited) {
                        process.StandardInput.Close();
                        if (!process.WaitForExit(4500)) {
                            process.Kill();
                            process.WaitForExit(1000);
                        }
                    }
                } catch (InvalidOperationException) {}
                finally { process.Dispose(); }
            }
            start.Enabled = true;
            stop.Enabled = false;
        }

        private void Forget() {
            StopWorker();
            ClearPairingClipboard();
            try {
                File.Delete(Store);
                status.Text = "配对密钥已删除";
            } catch (IOException) { status.Text = "配对密钥删除失败"; }
            catch (UnauthorizedAccessException) { status.Text = "配对密钥删除失败"; }
        }
    }
}
