using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Globalization;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Encodings.Web;
using System.Text.Json;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;
using Microsoft.Win32;

namespace AisCompanion {
    internal sealed class DesktopShellForm : Form {
        private const string VirtualOrigin = "https://ais-ui.local/";
        private const string VirtualIndexUrl = "https://ais-ui.local/index.html";
        private static readonly Color DarkMonolithBg = Color.FromArgb(0x13, 0x13, 0x14);
        private static readonly Color DarkInkFg = Color.FromArgb(0xE3, 0xE3, 0xE3);
        private static readonly Color LightMonolithBg = Color.FromArgb(0xFF, 0xFF, 0xFF);
        private static readonly Color LightInkFg = Color.FromArgb(0x1F, 0x1F, 0x1F);
        private static readonly JsonSerializerOptions BridgeJson = new JsonSerializerOptions {
            Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping,
            IncludeFields = true,
            WriteIndented = false,
        };

        private const uint MONITOR_DEFAULTTONEAREST = 2;

        [StructLayout(LayoutKind.Sequential)]
        private struct NativePoint {
            public int X;
            public int Y;
        }

        [DllImport("dwmapi.dll")]
        private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attr, ref int attrValue, int attrSize);

        [DllImport("user32.dll", SetLastError = true)]
        private static extern bool DestroyIcon(IntPtr hIcon);

        [DllImport("user32.dll")]
        private static extern IntPtr MonitorFromPoint(NativePoint pt, uint dwFlags);

        [DllImport("shcore.dll")]
        private static extern int GetDpiForMonitor(IntPtr hmonitor, int dpiType, out uint dpiX, out uint dpiY);

        private readonly CompanionController controller;
        private readonly string dataDirectory;
        private readonly string diagnosticsDirectory;
        private readonly bool resumeServiceOnStart;
        private readonly bool autostartLaunch;
        private readonly bool registerSingleInstance;

        private WebView2 webView;
        private byte[] embeddedHtmlBytes;
        private Icon baseAppIcon;
        private Icon currentTrayIcon;
        private NotifyIcon trayIcon;
        private ContextMenuStrip trayMenu;
        private ToolStripMenuItem trayStatusItem;
        private ToolStripMenuItem trayStartItem;
        private ToolStripMenuItem trayStopItem;

        private System.Windows.Forms.Timer clearClipboardTimer;
        private string copiedPairingKey;
        private EventWaitHandle showWindowSignal;
        private RegisteredWaitHandle showWindowWaitHandle;
        private EventWaitHandle shutdownSignal;
        private RegisteredWaitHandle shutdownWaitHandle;
        private volatile bool shutdownRequested;
        private bool explicitExit;
        private int cleanupOnce;
        private bool webReady;
        private bool isLightTheme;
        private string themePreference = "system";
        private Rectangle lastNormalBounds;
        private bool lastWasMaximized;
        private bool pendingInitialMaximize;
        private bool boundsTrackingReady;

        private sealed class SavedWindowPlacement {
            public int? window_x { get; set; }
            public int? window_y { get; set; }
            public int window_width { get; set; }
            public int window_height { get; set; }
            public bool window_maximized { get; set; }
        }

        internal DesktopShellForm(
            bool resumeService,
            string accountDirectory,
            string diagDirectory,
            bool autostart,
            bool registerSingleInstanceSignal
        ) {
            resumeServiceOnStart = resumeService;
            autostartLaunch = autostart;
            registerSingleInstance = registerSingleInstanceSignal;
            dataDirectory = accountDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "AIS Companion Prototype");
            diagnosticsDirectory = diagDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments),
                "AIS Companion");

            themePreference = LoadSavedThemePreference();
            isLightTheme = ResolveIsLightTheme(themePreference);

            Text = "AIS 本地伴侣";
            StartPosition = FormStartPosition.Manual;
            AutoScaleMode = AutoScaleMode.None;
            BackColor = isLightTheme ? LightMonolithBg : DarkMonolithBg;
            ForeColor = isLightTheme ? LightInkFg : DarkInkFg;
            ApplyDpiScaledOrRememberedBounds();

            LoadEmbeddedAssets();
            if (baseAppIcon != null) Icon = baseAppIcon;

            var syncCtx = SynchronizationContext.Current ?? new WindowsFormsSynchronizationContext();
            controller = CompanionController.CreateHeadless(dataDirectory, diagnosticsDirectory, syncCtx);
            controller.ControlEvent += OnControllerEvent;

            webView = new WebView2 {
                Dock = DockStyle.Fill,
                DefaultBackgroundColor = isLightTheme ? LightMonolithBg : DarkMonolithBg,
            };
            Controls.Add(webView);
            SystemEvents.UserPreferenceChanged += OnUserPreferenceChanged;

            clearClipboardTimer = new System.Windows.Forms.Timer { Interval = 60000 };
            clearClipboardTimer.Tick += delegate { ClearPairingClipboard(); };

            InitializeTray();
            if (registerSingleInstance) RegisterShowWindowSignal();
            RegisterShutdownSignal();

            Resize += delegate {
                var s = controller.GetAppSettings();
                if (WindowState == FormWindowState.Minimized && s.MinimizeToTray && trayIcon != null) {
                    HideToTray();
                    return;
                }
                CaptureCurrentWindowPlacement();
            };
            ResizeEnd += OnFormResizeEnd;
            SizeChanged += OnFormSizeChanged;
            LocationChanged += OnFormLocationChanged;
            FormClosing += OnFormClosingHandler;
            FormClosed += delegate { CleanupResources(); };
            Shown += OnShownHandler;
            UpdateTrayState();
        }

        protected override void OnHandleCreated(EventArgs e) {
            base.OnHandleCreated(e);
            ApplyCeramicTitlebar(isLightTheme);
            if (shutdownRequested && !IsDisposed) {
                try { BeginInvoke((Action)ExplicitExit); } catch (InvalidOperationException) {}
            }
        }

        protected override void OnDpiChanged(DpiChangedEventArgs e) {
            base.OnDpiChanged(e);
            float nextScale = Math.Max(1.0f, e.DeviceDpiNew / 96.0f);
            Rectangle work = Screen.FromControl(this).WorkingArea;
            int minW = Math.Min((int)Math.Round(460 * nextScale), Math.Max(360, work.Width - 40));
            int minH = Math.Min((int)Math.Round(560 * nextScale), Math.Max(420, work.Height - 40));
            MinimumSize = new Size(minW, minH);
        }

        private float ResolveMonitorScale(Point screenPt) {
            try {
                var pt = new NativePoint { X = screenPt.X, Y = screenPt.Y };
                IntPtr hMon = MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
                if (hMon != IntPtr.Zero) {
                    uint dpiX, dpiY;
                    if (GetDpiForMonitor(hMon, 0 /* MDT_EFFECTIVE_DPI */, out dpiX, out dpiY) == 0 && dpiX >= 96) {
                        return Math.Max(1.0f, dpiX / 96.0f);
                    }
                }
            } catch (Exception) {}
            return Math.Max(1.0f, DeviceDpi / 96.0f);
        }

        private string WindowPlacementFilePath() {
            return Path.Combine(dataDirectory, "window-placement.json");
        }

        private SavedWindowPlacement LoadWindowPlacementPreference() {
            try {
                string path = WindowPlacementFilePath();
                if (File.Exists(path)) {
                    string raw = File.ReadAllText(path, Encoding.UTF8);
                    if (!string.IsNullOrWhiteSpace(raw)) {
                        return JsonSerializer.Deserialize<SavedWindowPlacement>(raw);
                    }
                }
            } catch (Exception) {}
            return null;
        }

        private void PersistWindowPlacementPreference() {
            if (lastNormalBounds.Width < 320 || lastNormalBounds.Height < 320) return;
            try {
                Directory.CreateDirectory(dataDirectory);
                var dto = new SavedWindowPlacement {
                    window_x = lastNormalBounds.X,
                    window_y = lastNormalBounds.Y,
                    window_width = lastNormalBounds.Width,
                    window_height = lastNormalBounds.Height,
                    window_maximized = lastWasMaximized,
                };
                string json = JsonSerializer.Serialize(dto, BridgeJson);
                File.WriteAllText(WindowPlacementFilePath(), json, new UTF8Encoding(false));
            } catch (Exception) {}
        }

        private void ApplyDpiScaledOrRememberedBounds() {
            Point probePt = Cursor.Position;
            SavedWindowPlacement saved = LoadWindowPlacementPreference();
            if (saved != null && saved.window_width >= 320 && saved.window_height >= 320 &&
                saved.window_x.HasValue && saved.window_y.HasValue) {
                var savedHeader = new Rectangle(
                    saved.window_x.Value,
                    saved.window_y.Value,
                    Math.Min(saved.window_width, 240),
                    Math.Min(saved.window_height, 80));
                Screen[] screens = Screen.AllScreens;
                for (int i = 0; i < screens.Length; i++) {
                    if (screens[i].WorkingArea.IntersectsWith(savedHeader)) {
                        probePt = new Point(saved.window_x.Value + 80, saved.window_y.Value + 24);
                        break;
                    }
                }
            }

            float scale = ResolveMonitorScale(probePt);
            Rectangle work = Screen.FromPoint(probePt).WorkingArea;
            int minW = Math.Min((int)Math.Round(460 * scale), Math.Max(360, work.Width - 40));
            int minH = Math.Min((int)Math.Round(560 * scale), Math.Max(420, work.Height - 40));
            MinimumSize = new Size(minW, minH);

            int defaultW = Math.Max(minW, Math.Min((int)Math.Round(1220 * scale), (int)Math.Round(work.Width * 0.90)));
            int defaultH = Math.Max(minH, Math.Min((int)Math.Round(820 * scale), (int)Math.Round(work.Height * 0.88)));

            if (saved != null && saved.window_width >= 320 && saved.window_height >= 320) {
                int initX = saved.window_x.HasValue
                    ? saved.window_x.Value
                    : (work.Left + Math.Max(0, (work.Width - saved.window_width) / 2));
                int initY = saved.window_y.HasValue
                    ? saved.window_y.Value
                    : (work.Top + Math.Max(0, (work.Height - saved.window_height) / 2));
                Rectangle clamped = ClampWindowBoundsToScreens(
                    initX, initY, saved.window_width, saved.window_height, MinimumSize, work);
                Bounds = clamped;
                lastNormalBounds = clamped;
                lastWasMaximized = saved.window_maximized;
                if (saved.window_maximized) {
                    pendingInitialMaximize = true;
                }
            } else {
                int defX = work.Left + Math.Max(0, (work.Width - defaultW) / 2);
                int defY = work.Top + Math.Max(0, (work.Height - defaultH) / 2);
                var defRect = new Rectangle(defX, defY, defaultW, defaultH);
                Bounds = defRect;
                lastNormalBounds = defRect;
                lastWasMaximized = false;
            }
        }

        private static Rectangle ClampWindowBoundsToScreens(
            int x,
            int y,
            int width,
            int height,
            Size minSize,
            Rectangle fallbackWorkArea
        ) {
            int w = Math.Max(minSize.Width, width);
            int h = Math.Max(minSize.Height, height);
            var candidate = new Rectangle(x, y, w, h);

            bool visibleOnAnyScreen = false;
            Rectangle targetWorkArea = fallbackWorkArea;
            Screen[] screens = Screen.AllScreens;
            for (int i = 0; i < screens.Length; i++) {
                Rectangle wa = screens[i].WorkingArea;
                var headerProbe = new Rectangle(x, y, Math.Min(w, 240), Math.Min(h, 80));
                if (wa.IntersectsWith(headerProbe) || wa.IntersectsWith(candidate)) {
                    visibleOnAnyScreen = true;
                    targetWorkArea = Screen.FromRectangle(candidate).WorkingArea;
                    break;
                }
            }

            w = Math.Max(minSize.Width, Math.Min(w, targetWorkArea.Width));
            h = Math.Max(minSize.Height, Math.Min(h, targetWorkArea.Height));

            if (!visibleOnAnyScreen) {
                int cx = targetWorkArea.Left + Math.Max(0, (targetWorkArea.Width - w) / 2);
                int cy = targetWorkArea.Top + Math.Max(0, (targetWorkArea.Height - h) / 2);
                return new Rectangle(cx, cy, w, h);
            }

            int clampedX = Math.Max(targetWorkArea.Left - Math.Max(0, w - 160), Math.Min(x, targetWorkArea.Right - Math.Min(w, 160)));
            int clampedY = Math.Max(targetWorkArea.Top, Math.Min(y, targetWorkArea.Bottom - Math.Min(h, 80)));
            return new Rectangle(clampedX, clampedY, w, h);
        }

        private bool CaptureCurrentWindowPlacement() {
            if (!boundsTrackingReady || IsDisposed || !Visible) return false;
            FormWindowState ws = WindowState;
            if (ws == FormWindowState.Minimized) return false;

            bool changed = false;
            if (ws == FormWindowState.Normal) {
                Rectangle cur = Bounds;
                if (cur.Width >= MinimumSize.Width && cur.Height >= MinimumSize.Height && cur.X > -16000 && cur.Y > -16000) {
                    if (cur != lastNormalBounds) {
                        lastNormalBounds = cur;
                        changed = true;
                    }
                }
                if (lastWasMaximized) {
                    lastWasMaximized = false;
                    changed = true;
                }
            } else if (ws == FormWindowState.Maximized) {
                Rectangle rb = RestoreBounds;
                if (rb.Width >= MinimumSize.Width && rb.Height >= MinimumSize.Height && rb.X > -16000 && rb.Y > -16000) {
                    if (rb != lastNormalBounds) {
                        lastNormalBounds = rb;
                        changed = true;
                    }
                }
                if (!lastWasMaximized) {
                    lastWasMaximized = true;
                    changed = true;
                }
            }
            return changed;
        }

        private void OnFormResizeEnd(object sender, EventArgs e) {
            if (CaptureCurrentWindowPlacement()) {
                PersistWindowPlacementPreference();
            }
        }

        private void OnFormSizeChanged(object sender, EventArgs e) {
            if (!boundsTrackingReady || IsDisposed || !Visible) return;
            bool prevMaximized = lastWasMaximized;
            if (CaptureCurrentWindowPlacement() && lastWasMaximized != prevMaximized) {
                PersistWindowPlacementPreference();
            }
        }

        private void OnFormLocationChanged(object sender, EventArgs e) {
            if (!boundsTrackingReady || IsDisposed || !Visible) return;
            CaptureCurrentWindowPlacement();
        }

        private static bool DetectWindowsLightTheme() {
            try {
                object val = Registry.GetValue(
                    @"HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize",
                    "AppsUseLightTheme",
                    0);
                if (val is int intVal) return intVal != 0;
            } catch (Exception) {}
            return false;
        }

        private string ThemeHintFilePath() {
            return Path.Combine(dataDirectory, "ui-theme.txt");
        }

        private string LoadSavedThemePreference() {
            try {
                string path = ThemeHintFilePath();
                if (File.Exists(path)) {
                    string raw = (File.ReadAllText(path, Encoding.UTF8) ?? "").Trim().ToLowerInvariant();
                    if (raw == "light" || raw == "dark" || raw == "system") return raw;
                }
            } catch (Exception) {}
            return "system";
        }

        private void SaveThemePreference(string pref) {
            try {
                if (pref != "light" && pref != "dark" && pref != "system") pref = "system";
                Directory.CreateDirectory(dataDirectory);
                File.WriteAllText(ThemeHintFilePath(), pref, Encoding.UTF8);
            } catch (Exception) {}
        }

        private static bool ResolveIsLightTheme(string pref) {
            if (pref == "light") return true;
            if (pref == "dark") return false;
            return DetectWindowsLightTheme();
        }

        private void OnUserPreferenceChanged(object sender, UserPreferenceChangedEventArgs e) {
            if (e.Category != UserPreferenceCategory.General || IsDisposed) return;
            if (!string.Equals(themePreference, "system", StringComparison.OrdinalIgnoreCase)) return;
            bool nextLight = DetectWindowsLightTheme();
            if (nextLight == isLightTheme) return;
            try {
                if (IsHandleCreated) BeginInvoke((Action)(() => ApplyThemeChrome(nextLight)));
            } catch (InvalidOperationException) {}
        }

        private void ApplyThemeChrome(bool light) {
            isLightTheme = light;
            Color bg = light ? LightMonolithBg : DarkMonolithBg;
            Color fg = light ? LightInkFg : DarkInkFg;
            BackColor = bg;
            ForeColor = fg;
            if (webView != null && !webView.IsDisposed) {
                try { webView.DefaultBackgroundColor = bg; } catch (Exception) {}
            }
            if (IsHandleCreated) {
                ApplyCeramicTitlebar(light);
            }
        }

        private void ApplyCeramicTitlebar(bool light) {
            try {
                int dark = light ? 0 : 1;
                DwmSetWindowAttribute(Handle, 20 /* DWMWA_USE_IMMERSIVE_DARK_MODE */, ref dark, sizeof(int));
                int captionBgr = light ? 0x00F9F4F0 : 0x00201F1E; // #F0F4F9 (M3 Light Rail) vs #1E1F20 (M3 Dark Rail)
                DwmSetWindowAttribute(Handle, 35 /* DWMWA_CAPTION_COLOR */, ref captionBgr, sizeof(int));
                int textBgr = light ? 0x001F1F1F : 0x00E3E3E3; // #1F1F1F vs #E3E3E3
                DwmSetWindowAttribute(Handle, 36 /* DWMWA_TEXT_COLOR */, ref textBgr, sizeof(int));
                int borderBgr = light ? 0x00C5C7C4 : 0x0043403C; // #C4C7C5 vs #3C4043
                DwmSetWindowAttribute(Handle, 34 /* DWMWA_BORDER_COLOR */, ref borderBgr, sizeof(int));
            } catch (Exception) {}
        }

        private void LoadEmbeddedAssets() {
            Assembly asm = Assembly.GetExecutingAssembly();
            using (Stream html = asm.GetManifestResourceStream("AisCompanion.ui.html")) {
                if (html != null) {
                    using (var ms = new MemoryStream()) {
                        html.CopyTo(ms);
                        embeddedHtmlBytes = ms.ToArray();
                    }
                }
            }
            using (Stream ico = asm.GetManifestResourceStream("AisCompanion.app.ico")) {
                if (ico != null) {
                    baseAppIcon = new Icon(ico);
                }
            }
        }

        private async void OnShownHandler(object sender, EventArgs e) {
            if (shutdownRequested) {
                ExplicitExit();
                return;
            }
            controller.AttachUiContext(SynchronizationContext.Current);
            var settings = controller.GetAppSettings();
            bool hideImmediately = autostartLaunch && settings.MinimizeToTray;
            if (hideImmediately) {
                HideToTray();
                boundsTrackingReady = true;
            } else {
                if (pendingInitialMaximize) {
                    pendingInitialMaximize = false;
                    if (WindowState != FormWindowState.Maximized) {
                        WindowState = FormWindowState.Maximized;
                    }
                }
                boundsTrackingReady = true;
            }
            if (resumeServiceOnStart || (autostartLaunch && settings.AutoStartService)) {
                Task.Run(delegate { controller.StartService(); });
            }
            await InitializeWebViewAsync();
        }

        private async Task InitializeWebViewAsync() {
            try {
                string userDataDir = Path.Combine(dataDirectory, "webview2-cache");
                Directory.CreateDirectory(userDataDir);
                var env = await CoreWebView2Environment.CreateAsync(null, userDataDir);
                await webView.EnsureCoreWebView2Async(env);

                var core = webView.CoreWebView2;
                bool enableDevTools = string.Equals(
                    Environment.GetEnvironmentVariable("AIS_UI_DEVTOOLS"),
                    "1",
                    StringComparison.Ordinal);
                core.Settings.AreDevToolsEnabled = enableDevTools;
                core.Settings.AreDefaultContextMenusEnabled = enableDevTools;
                core.Settings.IsStatusBarEnabled = false;
                core.Settings.IsZoomControlEnabled = false;
                core.Settings.IsBuiltInErrorPageEnabled = false;

                core.AddWebResourceRequestedFilter(VirtualOrigin + "*", CoreWebView2WebResourceContext.All);
                core.WebResourceRequested += delegate(object s, CoreWebView2WebResourceRequestedEventArgs args) {
                    if (string.Equals(args.Request.Uri, VirtualIndexUrl, StringComparison.OrdinalIgnoreCase) ||
                        string.Equals(args.Request.Uri, VirtualOrigin, StringComparison.OrdinalIgnoreCase)) {
                        var stream = new MemoryStream(embeddedHtmlBytes ?? Encoding.UTF8.GetBytes("<html><body>UI asset missing</body></html>"));
                        args.Response = core.Environment.CreateWebResourceResponse(
                            stream, 200, "OK", "Content-Type: text/html; charset=utf-8\r\nCache-Control: no-store");
                    } else {
                        args.Response = core.Environment.CreateWebResourceResponse(
                            Stream.Null, 404, "Not Found", "Content-Type: text/plain");
                    }
                };
                core.NavigationStarting += delegate(object s, CoreWebView2NavigationStartingEventArgs args) {
                    if (!args.Uri.StartsWith(VirtualOrigin, StringComparison.OrdinalIgnoreCase)) {
                        args.Cancel = true;
                    }
                };
                core.NewWindowRequested += delegate(object s, CoreWebView2NewWindowRequestedEventArgs args) {
                    args.Handled = true;
                };
                core.WebMessageReceived += OnWebMessageReceived;
                webReady = true;
                core.Navigate(VirtualIndexUrl);
            } catch (Exception ex) {
                MessageBox.Show(
                    this,
                    "无法初始化 Edge WebView2 运行时，请确认系统已安装 Microsoft Edge WebView2 Runtime。\n\n详情：" + ex.Message,
                    "AIS 本地伴侣",
                    MessageBoxButtons.OK,
                    MessageBoxIcon.Error);
            }
        }

        private void OnControllerEvent(object sender, ControlEventArgs e) {
            UpdateTrayState();
            if (!webReady || IsDisposed || webView == null || webView.CoreWebView2 == null) return;
            try {
                var envelope = new Dictionary<string, object> {
                    { "kind", "event" },
                    { "event", new Dictionary<string, object> {
                        { "seq", e.Seq },
                        { "type", e.EventType ?? "" },
                        { "timestamp_ms", e.TimestampMs },
                        { "payload", e.Payload }
                    } }
                };
                string json = JsonSerializer.Serialize(envelope, BridgeJson);
                if (InvokeRequired) {
                    BeginInvoke((Action)(() => PostJsonSafe(json)));
                } else {
                    PostJsonSafe(json);
                }
            } catch (Exception) {}
        }

        private void PostJsonSafe(string json) {
            if (!webReady || IsDisposed || webView == null || webView.CoreWebView2 == null) return;
            try { webView.CoreWebView2.PostWebMessageAsJson(json); }
            catch (Exception) {}
        }

        private void OnWebMessageReceived(object sender, CoreWebView2WebMessageReceivedEventArgs args) {
            if (!String.Equals(args.Source, VirtualIndexUrl, StringComparison.OrdinalIgnoreCase) &&
                !String.Equals(args.Source, VirtualOrigin, StringComparison.OrdinalIgnoreCase)) return;
            string raw;
            try {
                raw = args.TryGetWebMessageAsString();
            } catch (Exception) {
                raw = args.WebMessageAsJson;
            }
            if (string.IsNullOrWhiteSpace(raw)) return;

            string id = "";
            string action = "";
            Dictionary<string, object> parameters = null;
            try {
                using (JsonDocument doc = JsonDocument.Parse(raw)) {
                    var root = doc.RootElement;
                    if (root.TryGetProperty("id", out JsonElement idEl)) id = idEl.GetString() ?? "";
                    if (root.TryGetProperty("action", out JsonElement actEl)) action = actEl.GetString() ?? "";
                    if (root.TryGetProperty("params", out JsonElement pEl) && pEl.ValueKind == JsonValueKind.Object) {
                        parameters = System.Web.Script.Serialization.JavaScriptSerializer.ConvertElement(pEl) as Dictionary<string, object>;
                    }
                }
            } catch (Exception) {
                return;
            }
            if (string.IsNullOrEmpty(id) || string.IsNullOrEmpty(action)) return;
            parameters = parameters ?? new Dictionary<string, object>();

            // UI-thread-only native actions (Theme Sync / File Picker / Clipboard)
            if (action == "ui.theme_changed") {
                string pref = GetString(parameters, "preference", "system").Trim().ToLowerInvariant();
                string resolved = GetString(parameters, "resolved", "").Trim().ToLowerInvariant();
                if (pref == "light" || pref == "dark" || pref == "system") {
                    themePreference = pref;
                    SaveThemePreference(pref);
                }
                bool nextLight = resolved == "light" || (resolved != "dark" && ResolveIsLightTheme(themePreference));
                ApplyThemeChrome(nextLight);
                return;
            }
            if (action == "accounts.import_file") {
                HandleImportFileOnUiThread(id, parameters);
                return;
            }
            if (action == "clipboard.copy_endpoint") {
                bool ok = CopyPlainText(controller.BaseUrl);
                SendReply(id, ok, new Dictionary<string, object> { { "copied", ok } }, ok ? "" : "clipboard_busy", ok ? "" : "剪贴板忙，请重试。");
                return;
            }
            if (action == "clipboard.copy_pairing_key") {
                HandleCopyPairingOnUiThread(id);
                return;
            }
            if (action == "keepalive.open_guide") {
                string targetBrowser = GetString(parameters, "browser", "firefox");
                var res = controller.OpenExtensionGuide(targetBrowser);
                object clipVal;
                if (res != null && res.TryGetValue("clipboardText", out clipVal) && clipVal != null) {
                    CopyPlainText(Convert.ToString(clipVal, CultureInfo.InvariantCulture) ?? "");
                }
                SendReply(id, true, res);
                return;
            }

            // All controller / IPC / DPAPI / Network actions execute on ThreadPool to never block UI message loop.
            Task.Run(() => ExecuteActionAsync(id, action, parameters));
        }

        private void ExecuteActionAsync(string id, string action, Dictionary<string, object> p) {
            try {
                switch (action) {
                    case "host.bootstrap":
                        SendReply(id, true, BuildBootstrapPayload());
                        break;

                    case "service.start":
                        controller.StartService();
                        UpdateTrayState();
                        SendReply(id, true, new Dictionary<string, object> { { "state", controller.ServiceState } });
                        break;

                    case "service.stop":
                        controller.StopService();
                        UpdateTrayState();
                        SendReply(id, true, new Dictionary<string, object> { { "state", controller.ServiceState } });
                        break;

                    case "service.status":
                        ForwardRpc(id, controller.GetServiceStatus());
                        break;

                    case "service.health_check":
                        ForwardRpc(id, controller.HealthCheck(GetBool(p, "probe_network", false)));
                        break;

                    case "service.recover":
                        ForwardRpc(id, controller.RecoverService(GetString(p, "reason", "manual_recover"), GetBool(p, "force_rebuild", false)));
                        break;

                    case "pairing.get": {
                        string key = controller.GetPairingKey();
                        SendReply(id, true, new Dictionary<string, object> { { "key", key } });
                        break;
                    }

                    case "pairing.forget": {
                        BeginInvoke((Action)ClearPairingClipboard);
                        ForwardRpc(id, controller.ForgetPairing());
                        UpdateTrayState();
                        break;
                    }

                    case "shell.open_url": {
                        string url = GetString(p, "url", "");
                        if (Uri.TryCreate(url, UriKind.Absolute, out Uri parsed) &&
                            (parsed.Scheme == Uri.UriSchemeHttps || parsed.Scheme == Uri.UriSchemeHttp)) {
                            Process.Start(new ProcessStartInfo(parsed.AbsoluteUri) { UseShellExecute = true });
                            SendReply(id, true, new Dictionary<string, object> { { "opened", true } });
                        } else {
                            SendReply(id, false, null, "invalid_input", "无效的外部链接地址。");
                        }
                        break;
                    }

                    case "shell.open_diagnostics_dir": {
                        Directory.CreateDirectory(diagnosticsDirectory);
                        Process.Start(new ProcessStartInfo(diagnosticsDirectory) { UseShellExecute = true });
                        SendReply(id, true, new Dictionary<string, object> { { "opened", true } });
                        break;
                    }

                    case "offline.sign_in":
                        SendReply(id, true, controller.SignInOfflineAccount());
                        break;

                    case "offline.sign_out":
                        SendReply(id, true, controller.SignOutOfflineAccount());
                        break;

                    case "offline.clear":
                        SendReply(id, true, controller.ClearOfflineAccount());
                        break;

                    case "accounts.list":
                        SendReply(id, true, new Dictionary<string, object> {
                            { "accounts", SerializeAccounts(controller.ListAccounts()) },
                            { "indexUnreadable", controller.IndexUnreadable }
                        });
                        break;

                    case "accounts.import_text": {
                        string text = GetString(p, "text", "");
                        bool addAsNew = GetBool(p, "addAsNew", true);
                        string displayName = GetString(p, "displayName", "");
                        byte[] raw = Encoding.UTF8.GetBytes(text);
                        try {
                            HandleImportBytes(id, raw, addAsNew, displayName);
                        } finally {
                            Array.Clear(raw, 0, raw.Length);
                        }
                        break;
                    }

                    case "accounts.switch":
                        ForwardRpc(id, controller.SwitchActiveAccount(GetString(p, "accountId", ""), GetBool(p, "forceCancel", false)));
                        break;

                    case "accounts.rename": {
                        var renamed = controller.RenameAccount(GetString(p, "accountId", ""), GetString(p, "displayName", ""));
                        if (renamed == null) SendReply(id, false, null, "not_found", "未找到指定账户。");
                        else SendReply(id, true, SerializeAccount(renamed));
                        break;
                    }

                    case "accounts.delete": {
                        bool deleted = controller.DeleteAccount(GetString(p, "accountId", ""), GetBool(p, "forceCancel", true));
                        SendReply(id, deleted, new Dictionary<string, object> { { "deleted", deleted } },
                            deleted ? "" : "delete_failed", deleted ? "" : "删除账户失败，请稍后重试。");
                        break;
                    }

                    case "accounts.set_enabled": {
                        var res = controller.SetAccountEnabled(
                            GetString(p, "accountId", ""),
                            GetBool(p, "enabled", true),
                            GetBool(p, "forceCancel", true));
                        if (res == null) {
                            SendReply(id, false, null, "not_found", "未找到指定账户。");
                        } else {
                            var rec = res.ContainsKey("account") ? res["account"] as AccountRecord : null;
                            SendReply(id, true, new Dictionary<string, object> {
                                { "account", rec != null ? SerializeAccount(rec) : null },
                                { "activeAccountId", res.ContainsKey("activeAccountId") ? res["activeAccountId"] : "" },
                                { "switchedToNext", res.ContainsKey("switchedToNext") && Convert.ToBoolean(res["switchedToNext"], CultureInfo.InvariantCulture) },
                                { "allDisabled", res.ContainsKey("allDisabled") && Convert.ToBoolean(res["allDisabled"], CultureInfo.InvariantCulture) }
                            });
                        }
                        break;
                    }

                    case "accounts.batch_set_enabled": {
                        var res = controller.BatchSetAccountsEnabled(
                            GetBool(p, "enabled", true),
                            GetBool(p, "forceCancel", true));
                        SendReply(id, true, res);
                        break;
                    }

                    case "accounts.clear_all":
                        ForwardRpc(id, controller.ClearAllAccounts());
                        break;

                    case "accounts.verify":
                        ForwardRpc(id, controller.VerifyAccount(GetString(p, "accountId", "")));
                        break;

                    case "accounts.refresh":
                        ForwardRpc(id, controller.RefreshActiveAccount());
                        break;

                    case "accounts.clear_cache":
                        ForwardRpc(id, controller.ClearAccountCache(GetString(p, "accountId", "")));
                        break;

                    case "models.list":
                        ForwardRpc(id, controller.ListModels(GetString(p, "accountId", "")));
                        break;

                    case "models.set_hidden":
                        ForwardRpc(id, controller.SetModelHidden(
                            GetString(p, "accountId", ""),
                            GetString(p, "modelId", ""),
                            GetBool(p, "hidden", false)));
                        break;

                    case "models.reset_states":
                        ForwardRpc(id, controller.ResetModelStates(
                            GetString(p, "accountId", ""),
                            GetBool(p, "includeHidden", false)));
                        break;

                    case "queue.cancel_active":
                        ForwardRpc(id, controller.CancelActiveRequest());
                        break;

                    case "history.list":
                        ForwardRpc(id, controller.ListRequestHistory(GetInt(p, "limit", 50)));
                        break;

                    case "history.clear":
                        ForwardRpc(id, controller.ClearRequestHistory());
                        break;

                    case "errors.explain":
                        ForwardRpc(id, controller.ExplainError(GetString(p, "code", "")));
                        break;

                    case "diagnostics.get":
                        SendReply(id, true, controller.GetDiagnosticReport());
                        break;

                    case "diagnostics.save": {
                        string savedPath = controller.SaveDiagnosticReport();
                        SendReply(id, true, new Dictionary<string, object> { { "path", savedPath } });
                        break;
                    }

                    case "config.update_port":
                        ForwardRpc(id, controller.UpdateListenPort(GetInt(p, "port", 41891)));
                        UpdateTrayState();
                        break;

                    case "config.update_scheduler":
                        ForwardRpc(id, controller.UpdateSchedulerConfig(
                            GetInt(p, "maxQueueSize", 4),
                            GetInt(p, "queueTimeoutSec", 60)));
                        break;

                    case "config.update_proxy": {
                        var cfg = ParseProxy(p);
                        bool forceCancel = GetBool(p, "forceCancel", false);
                        bool preserve = GetBool(p, "preserveExistingCredentials", false);
                        ForwardRpc(id, controller.UpdateProxyConfig(cfg, forceCancel, preserve));
                        break;
                    }

                    case "config.test_proxy":
                        ForwardRpc(id, controller.TestProxyConfig(ParseProxy(p)));
                        break;

                    case "config.reset_proxy":
                        ForwardRpc(id, controller.ResetProxyConfig());
                        break;

                    case "config.update_background": {
                        var reply = controller.TryUpdateBackgroundSettings(
                            GetBool(p, "minimizeToTray", false),
                            GetBool(p, "closeToTray", false),
                            GetBool(p, "autoStartEnabled", false),
                            GetBool(p, "autoStartService", false));
                        if (reply != null && reply.Ok) {
                            SendReply(id, true, SerializeAppSettings(controller.GetAppSettings()));
                        } else {
                            SendReply(id, false, null, reply?.ErrorCode ?? "autostart_update_failed", reply?.Error ?? "更新桌面设置失败。");
                        }
                        break;
                    }

                    case "update.status":
                        ForwardRpc(id, controller.GetUpdateStatus());
                        break;

                    case "update.config":
                        ForwardRpc(id, controller.ConfigureUpdates(
                            GetString(p, "channel", "stable"),
                            GetBool(p, "autoCheckEnabled", false),
                            GetInt(p, "checkIntervalHours", 24)));
                        break;

                    case "update.check":
                        ForwardRpc(id, controller.CheckForUpdates(GetString(p, "channel", "stable")));
                        break;

                    case "update.download": {
                        string updatesDir = Path.Combine(dataDirectory, "updates");
                        Directory.CreateDirectory(updatesDir);
                        ForwardRpc(id, controller.DownloadUpdate(
                            updatesDir,
                            GetString(p, "url", ""),
                            GetString(p, "assetName", ""),
                            GetString(p, "expectedSha256", "")));
                        break;
                    }

                    case "update.cancel":
                        ForwardRpc(id, controller.CancelUpdateDownload());
                        break;

                    case "keepalive.status":
                        SendReply(id, true, controller.GetKeepaliveStatus());
                        break;

                    case "keepalive.update_config": {
                        var profileKeys = GetStringList(p, "autoLaunchProfileKeys");
                        ForwardRpc(id, controller.UpdateKeepaliveConfig(
                            GetBool(p, "enabled", true),
                            GetInt(p, "syncIntervalMinutes", 30),
                            GetBool(p, "autoLaunchBrowserOnStartup", false),
                            profileKeys,
                            GetBool(p, "autoSwitchOnQuota", true)));
                        break;
                    }

                    case "keepalive.trigger_refresh":
                        ForwardRpc(id, controller.TriggerExtensionRefresh());
                        break;

                    case "keepalive.trigger_import":
                        ForwardRpc(id, controller.TriggerExtensionImport());
                        break;

                    case "keepalive.launch_browsers":
                        SendReply(id, true, controller.LaunchKeepaliveBrowsers(GetBool(p, "openAiStudioPage", false)));
                        break;

                    default:
                        SendReply(id, false, null, "not_found", "未知的控制操作：" + action);
                        break;
                }
            } catch (Exception ex) {
                SendReply(id, false, null, "runtime_error", ex.Message);
            }
        }

        private void HandleImportFileOnUiThread(string id, Dictionary<string, object> p) {
            bool addAsNew = GetBool(p, "addAsNew", true);
            string displayName = GetString(p, "displayName", "");
            string selectedPath = null;
            using (var picker = new OpenFileDialog {
                Title = "选择自己的会话文件",
                Filter = "会话文件 (*.json;*.txt)|*.json;*.txt|所有文件 (*.*)|*.*",
                Multiselect = false,
                CheckFileExists = true,
                RestoreDirectory = true
            }) {
                if (picker.ShowDialog(this) != DialogResult.OK) {
                    SendReply(id, true, new Dictionary<string, object> { { "cancelled", true } });
                    return;
                }
                selectedPath = picker.FileName;
            }
            Task.Run(() => {
                byte[] bytes = null;
                try {
                    string root = Path.GetPathRoot(selectedPath);
                    if (root.StartsWith("\\\\", StringComparison.Ordinal) || new DriveInfo(root).DriveType == DriveType.Network) {
                        SendReply(id, false, null, "invalid_input", "请选择此设备上的本地会话文件。");
                        return;
                    }
                    bytes = ManagedAccountVault.ReadBounded(selectedPath, ManagedAccountVault.MaxBytes);
                    HandleImportBytes(id, bytes, addAsNew, displayName);
                } catch (IOException) {
                    SendReply(id, false, null, "invalid_input", "无法读取会话文件，文件大小上限为 256 KiB。");
                } catch (UnauthorizedAccessException) {
                    SendReply(id, false, null, "invalid_input", "没有权限读取所选会话文件。");
                } catch (Exception ex) {
                    SendReply(id, false, null, "runtime_error", ex.Message);
                } finally {
                    if (bytes != null) Array.Clear(bytes, 0, bytes.Length);
                }
            });
        }

        private void HandleImportBytes(string id, byte[] raw, bool addAsNew, string displayName) {
            if (raw == null || raw.Length == 0 || raw.Length > ManagedAccountVault.MaxBytes) {
                SendReply(id, false, null, "invalid_input", "凭据为空或超过 256 KiB 上限。");
                return;
            }
            try {
                var outcome = controller.ImportAccounts(raw, addAsNew, displayName);
                var primary = outcome != null && outcome.ContainsKey("primary") ? outcome["primary"] as AccountRecord : controller.GetActiveAccount();
                var records = outcome != null && outcome.ContainsKey("records") ? outcome["records"] as List<AccountRecord> : new List<AccountRecord>();
                bool deviceBound = outcome != null && outcome.ContainsKey("deviceBound") && Convert.ToBoolean(outcome["deviceBound"], CultureInfo.InvariantCulture);
                int importedCount = outcome != null && outcome.ContainsKey("importedCount") ? Convert.ToInt32(outcome["importedCount"], CultureInfo.InvariantCulture) : 0;
                int updatedCount = outcome != null && outcome.ContainsKey("updatedCount") ? Convert.ToInt32(outcome["updatedCount"], CultureInfo.InvariantCulture) : 0;
                int totalSplitCount = outcome != null && outcome.ContainsKey("totalSplitCount") ? Convert.ToInt32(outcome["totalSplitCount"], CultureInfo.InvariantCulture) : (records != null ? records.Count : 1);
                int skipped403 = outcome != null && outcome.ContainsKey("skipped403") ? Convert.ToInt32(outcome["skipped403"], CultureInfo.InvariantCulture) : 0;

                SendReply(id, true, new Dictionary<string, object> {
                    { "account", primary != null ? SerializeAccount(primary) : null },
                    { "accounts", SerializeAccounts(records) },
                    { "importedCount", importedCount },
                    { "updatedCount", updatedCount },
                    { "totalSplitCount", totalSplitCount },
                    { "skipped403", skipped403 },
                    { "deviceBound", deviceBound },
                    { "state", primary != null ? (primary.State ?? "saved") : "saved" }
                });
            } catch (InvalidDataException) {
                SendReply(id, false, null, "invalid_input", "无法识别会话格式，或缺少所需的 Google 登录 Cookie（如 __Secure-1PSID / SAPISID）。");
            } catch (Exception ex) {
                SendReply(id, false, null, "runtime_error", ex.Message);
            }
        }

        private void HandleCopyPairingOnUiThread(string id) {
            try {
                string secret = controller.GetPairingKey();
                bool ok = SensitiveClipboard.TrySetTextExcludedFromHistory(secret) || CopyPlainText(secret);
                if (ok) {
                    copiedPairingKey = secret;
                    clearClipboardTimer.Stop();
                    clearClipboardTimer.Interval = 60000;
                    clearClipboardTimer.Start();
                    SendReply(id, true, new Dictionary<string, object> { { "copied", true }, { "expiresInSec", 60 } });
                } else {
                    SendReply(id, false, null, "clipboard_busy", "剪贴板忙，请重试。");
                }
            } catch (Exception) {
                SendReply(id, false, null, "pairing_read_failed", "无法读取配对密钥。");
            }
        }

        private static bool CopyPlainText(string text) {
            try { Clipboard.SetText(text); return true; }
            catch (ExternalException) { return false; }
        }

        private void ClearPairingClipboard() {
            if (clearClipboardTimer != null) clearClipboardTimer.Stop();
            if (copiedPairingKey == null) return;
            try {
                if (Clipboard.ContainsText() && Clipboard.GetText() == copiedPairingKey) {
                    Clipboard.Clear();
                }
                copiedPairingKey = null;
            } catch (ExternalException) {
                if (clearClipboardTimer != null && !IsDisposed) {
                    clearClipboardTimer.Interval = 5000;
                    clearClipboardTimer.Start();
                }
            }
        }

        private Dictionary<string, object> BuildBootstrapPayload() {
            var statusReply = controller.GetServiceStatus();
            object svcStatus = statusReply != null && statusReply.Ok && statusReply.Result != null
                ? statusReply.Result
                : new Dictionary<string, object> {
                    { "state", controller.ServiceState },
                    { "service_state", controller.ServiceState },
                    { "listen_port", controller.ListenPort },
                    { "base_url", controller.BaseUrl }
                };

            return new Dictionary<string, object> {
                { "version", CompanionForm.AppVersion },
                { "serviceStatus", svcStatus },
                { "accounts", SerializeAccounts(controller.ListAccounts()) },
                { "indexUnreadable", controller.IndexUnreadable },
                { "migrationError", controller.MigrationError ?? "" },
                { "appSettings", SerializeAppSettings(controller.GetAppSettings()) },
                { "proxy", controller.GetProxyConfigRedacted() },
                { "offlineSession", controller.GetOfflineAccountStatus() },
                { "diagnostics", controller.GetDiagnosticReport() },
                { "keepalive", controller.GetKeepaliveStatus() },
                { "hostCapabilities", new Dictionary<string, object> {
                    { "kind", "windows-desktop" },
                    { "supportsTray", true },
                    { "supportsAutoLaunch", true },
                    { "supportsAppUpdater", true },
                    { "supportsOpenDiagnosticsDir", true }
                } }
            };
        }

        private static List<Dictionary<string, object>> SerializeAccounts(List<AccountRecord> list) {
            var res = new List<Dictionary<string, object>>();
            if (list == null) return res;
            foreach (var a in list) res.Add(SerializeAccount(a));
            return res;
        }

        private static Dictionary<string, object> SerializeAccount(AccountRecord a) {
            return new Dictionary<string, object> {
                { "id", a.Id ?? "" },
                { "displayName", a.DisplayName ?? "" },
                { "email", a.Email ?? "" },
                { "authUser", a.AuthUser },
                { "benefitTier", a.BenefitTier ?? "" },
                { "customNamed", a.CustomNamed },
                { "sessionAnchor", a.SessionAnchor ?? "" },
                { "createdAtMs", a.CreatedAtMs },
                { "lastUsedAtMs", a.LastUsedAtMs },
                { "lastVerifiedAtMs", a.LastVerifiedAtMs },
                { "state", a.State ?? "saved" },
                { "deviceBound", a.DeviceBound },
                { "lastError", a.LastError ?? "" },
                { "modelCount", a.ModelCount },
                { "enabled", a.Enabled },
                { "active", a.Active },
                { "ownerBrowserLabel", a.OwnerBrowserLabel ?? "" },
                { "lastKeepaliveSyncAtMs", a.LastKeepaliveSyncAtMs },
                { "hasExtensionBinding", !string.IsNullOrEmpty(a.OwnerInstanceId) || !string.IsNullOrEmpty(a.OwnerBrowserLabel) }
            };
        }

        private static Dictionary<string, object> SerializeAppSettings(AppSettings s) {
            return new Dictionary<string, object> {
                { "listenPort", s.ListenPort },
                { "minimizeToTray", s.MinimizeToTray },
                { "closeToTray", s.CloseToTray },
                { "autoStartEnabled", s.AutoStartEnabled },
                { "autoStartService", s.AutoStartService },
                { "queueMaxSize", s.QueueMaxSize },
                { "queueTimeoutSec", s.QueueTimeoutSec },
                { "updateChannel", s.UpdateChannel ?? "stable" },
                { "autoCheckUpdates", s.AutoCheckUpdates },
                { "updateCheckIntervalHours", s.UpdateCheckIntervalHours },
                { "keepaliveEnabled", s.KeepaliveEnabled },
                { "keepaliveIntervalMinutes", s.KeepaliveIntervalMinutes },
                { "autoLaunchBrowserOnStartup", s.AutoLaunchBrowserOnStartup },
                { "autoLaunchProfileKeys", s.AutoLaunchProfileKeys ?? new List<string>() }
            };
        }

        private static NetworkProxyConfig ParseProxy(Dictionary<string, object> p) {
            return new NetworkProxyConfig {
                Mode = GetString(p, "mode", "system"),
                Scheme = GetString(p, "scheme", ""),
                Host = GetString(p, "host", ""),
                Port = GetInt(p, "port", 0),
                Username = GetString(p, "username", ""),
                Password = GetString(p, "password", "")
            };
        }

        private void ForwardRpc(string id, ControlRpcReply reply) {
            if (reply == null) {
                SendReply(id, false, null, "runtime_error", "本地控制器未返回响应。");
                return;
            }
            SendReply(id, reply.Ok, reply.Result, reply.ErrorCode ?? "", reply.Error ?? "", reply.Explanation);
        }

        private void SendReply(string id, bool ok, object result, string errorCode = "", string error = "", object explanation = null) {
            var envelope = new Dictionary<string, object> {
                { "kind", "reply" },
                { "id", id },
                { "ok", ok },
                { "result", result },
                { "error_code", errorCode ?? "" },
                { "error", error ?? "" },
                { "explanation", explanation }
            };
            string json = JsonSerializer.Serialize(envelope, BridgeJson);
            if (IsDisposed || !IsHandleCreated) return;
            try {
                if (InvokeRequired) BeginInvoke((Action)(() => PostJsonSafe(json)));
                else PostJsonSafe(json);
            } catch (Exception) {}
        }

        // --- System Tray & Single-Instance Signals ---

        private void InitializeTray() {
            trayMenu = new ContextMenuStrip();
            var showItem = new ToolStripMenuItem("显示主窗口");
            showItem.Click += delegate { RestoreFromTray(); };
            trayStatusItem = new ToolStripMenuItem("状态：未启动") { Enabled = false };
            trayStartItem = new ToolStripMenuItem("启动服务");
            trayStartItem.Click += delegate { Task.Run(delegate { controller.StartService(); }); };
            trayStopItem = new ToolStripMenuItem("停止服务") { Enabled = false };
            trayStopItem.Click += delegate { Task.Run(delegate { controller.StopService(); }); };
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
                Icon = baseAppIcon ?? SystemIcons.Application,
                Text = "AIS 本地伴侣",
                ContextMenuStrip = trayMenu,
                Visible = true
            };
            trayIcon.DoubleClick += delegate { RestoreFromTray(); };
        }

        private void UpdateTrayState() {
            if (IsDisposed) return;
            Action apply = delegate {
                if (trayIcon == null || IsDisposed) return;
                string st = controller.ServiceState ?? "not_started";
                string label;
                Color dotColor;
                switch (st) {
                    case "running":
                        label = "运行中 (127.0.0.1:" + controller.ListenPort.ToString(CultureInfo.InvariantCulture) + ")";
                        dotColor = Color.FromArgb(0x4F, 0xA3, 0x81);
                        break;
                    case "starting":
                        label = "启动中…";
                        dotColor = Color.FromArgb(0xD4, 0x9B, 0x4B);
                        break;
                    case "network_recovering":
                        label = "网络恢复中…";
                        dotColor = Color.FromArgb(0xD4, 0x9B, 0x4B);
                        break;
                    case "runtime_recovering":
                        label = "核心恢复中…";
                        dotColor = Color.FromArgb(0xD4, 0x9B, 0x4B);
                        break;
                    case "reauth_required":
                        label = "需要重新认证";
                        dotColor = Color.FromArgb(0xC9, 0x5B, 0x61);
                        break;
                    case "stopping":
                        label = "停止中…";
                        dotColor = Color.FromArgb(0xD4, 0x9B, 0x4B);
                        break;
                    case "fatal_error":
                    case "failed":
                        label = "故障已停止";
                        dotColor = Color.FromArgb(0xC9, 0x5B, 0x61);
                        break;
                    default:
                        label = "已停止";
                        dotColor = Color.FromArgb(0x7C, 0x7E, 0x8D);
                        break;
                }
                if (trayStatusItem != null) trayStatusItem.Text = "状态：" + label;
                bool active = st == "running" || st == "starting" || st == "network_recovering" ||
                              st == "runtime_recovering" || st == "reauth_required" || st == "stopping";
                if (trayStartItem != null) trayStartItem.Enabled = !active;
                if (trayStopItem != null) trayStopItem.Enabled = active;
                string tip = "AIS 本地伴侣 - " + label;
                trayIcon.Text = tip.Length > 63 ? tip.Substring(0, 63) : tip;
                UpdateBadgedTrayIcon(dotColor);
            };
            if (IsHandleCreated && InvokeRequired) {
                try { BeginInvoke(apply); } catch (InvalidOperationException) {}
            } else {
                apply();
            }
        }

        private void UpdateBadgedTrayIcon(Color dotColor) {
            if (baseAppIcon == null || trayIcon == null) return;
            try {
                using (var bmp = new Bitmap(32, 32))
                using (var g = Graphics.FromImage(bmp)) {
                    g.SmoothingMode = SmoothingMode.AntiAlias;
                    g.DrawIcon(baseAppIcon, new Rectangle(0, 0, 32, 32));
                    using (var border = new SolidBrush(DarkMonolithBg)) {
                        g.FillEllipse(border, 19, 19, 12, 12);
                    }
                    using (var fill = new SolidBrush(dotColor)) {
                        g.FillEllipse(fill, 21, 21, 8, 8);
                    }
                    IntPtr hIcon = bmp.GetHicon();
                    Icon next = Icon.FromHandle(hIcon);
                    Icon cloned = (Icon)next.Clone();
                    DestroyIcon(hIcon);
                    next.Dispose();
                    Icon prev = currentTrayIcon;
                    currentTrayIcon = cloned;
                    trayIcon.Icon = cloned;
                    if (prev != null) prev.Dispose();
                }
            } catch (Exception) {}
        }

        private void RegisterShowWindowSignal() {
            try {
                bool created;
                showWindowSignal = new EventWaitHandle(false, EventResetMode.AutoReset, "Local\\AisCompanionShowWindow", out created);
                showWindowWaitHandle = ThreadPool.RegisterWaitForSingleObject(
                    showWindowSignal,
                    delegate {
                        if (!IsDisposed && IsHandleCreated) {
                            try { BeginInvoke((Action)RestoreFromTray); } catch (InvalidOperationException) {}
                        }
                    },
                    null, -1, false);
            } catch (Exception) {}
        }

        private void RegisterShutdownSignal() {
            try {
                bool created;
                string eventName = CompanionForm.ShutdownEventNameForDirectory(AppDomain.CurrentDomain.BaseDirectory);
                shutdownSignal = new EventWaitHandle(false, EventResetMode.AutoReset, eventName, out created);
                shutdownWaitHandle = ThreadPool.RegisterWaitForSingleObject(
                    shutdownSignal,
                    delegate {
                        shutdownRequested = true;
                        explicitExit = true;
                        if (!IsDisposed && IsHandleCreated) {
                            try { BeginInvoke((Action)ExplicitExit); } catch (InvalidOperationException) {}
                        }
                    },
                    null, -1, false);
            } catch (Exception) {}
        }

        private void HideToTray() {
            CaptureCurrentWindowPlacement();
            PersistWindowPlacementPreference();
            Hide();
            ShowInTaskbar = false;
            UpdateTrayState();
        }

        private void RestoreFromTray() {
            ShowInTaskbar = true;
            Show();
            pendingInitialMaximize = false;
            FormWindowState desiredState = lastWasMaximized ? FormWindowState.Maximized : FormWindowState.Normal;
            if (WindowState == FormWindowState.Minimized || WindowState != desiredState) {
                WindowState = desiredState;
            }
            Activate();
            BringToFront();
        }

        private void ExplicitExit() {
            CaptureCurrentWindowPlacement();
            PersistWindowPlacementPreference();
            explicitExit = true;
            Close();
        }

        private void OnFormClosingHandler(object sender, FormClosingEventArgs e) {
            CaptureCurrentWindowPlacement();
            PersistWindowPlacementPreference();
            var settings = controller.GetAppSettings();
            if (!explicitExit && settings != null && settings.CloseToTray && e.CloseReason == CloseReason.UserClosing) {
                e.Cancel = true;
                HideToTray();
                return;
            }
            ClearPairingClipboard();
        }

        private void CleanupResources() {
            if (Interlocked.Exchange(ref cleanupOnce, 1) != 0) return;
            try { SystemEvents.UserPreferenceChanged -= OnUserPreferenceChanged; } catch (Exception) {}
            try { controller.ControlEvent -= OnControllerEvent; } catch (Exception) {}
            try { controller.Dispose(); } catch (Exception) {}
            try { clearClipboardTimer?.Stop(); clearClipboardTimer?.Dispose(); } catch (Exception) {}
            try { shutdownWaitHandle?.Unregister(null); shutdownSignal?.Dispose(); } catch (Exception) {}
            try { showWindowWaitHandle?.Unregister(null); showWindowSignal?.Dispose(); } catch (Exception) {}
            try { if (trayIcon != null) { trayIcon.Visible = false; trayIcon.Dispose(); } } catch (Exception) {}
            try { trayMenu?.Dispose(); } catch (Exception) {}
            try { currentTrayIcon?.Dispose(); baseAppIcon?.Dispose(); } catch (Exception) {}
        }

        private static string GetString(Dictionary<string, object> p, string key, string fallback) {
            if (p != null && p.TryGetValue(key, out object v) && v != null) return Convert.ToString(v, CultureInfo.InvariantCulture) ?? fallback;
            return fallback;
        }

        private static int GetInt(Dictionary<string, object> p, string key, int fallback) {
            if (p != null && p.TryGetValue(key, out object v) && v != null) {
                try { return Convert.ToInt32(v, CultureInfo.InvariantCulture); } catch (Exception) {}
            }
            return fallback;
        }

        private static bool GetBool(Dictionary<string, object> p, string key, bool fallback) {
            if (p != null && p.TryGetValue(key, out object v) && v != null) {
                try { return Convert.ToBoolean(v, CultureInfo.InvariantCulture); } catch (Exception) {}
            }
            return fallback;
        }

        private static List<string> GetStringList(Dictionary<string, object> p, string key) {
            var res = new List<string>();
            if (p != null && p.TryGetValue(key, out object v) && v != null && !(v is string)) {
                var enumerable = v as System.Collections.IEnumerable;
                if (enumerable != null) {
                    foreach (object item in enumerable) {
                        string s = Convert.ToString(item, CultureInfo.InvariantCulture);
                        if (!string.IsNullOrWhiteSpace(s)) res.Add(s.Trim());
                    }
                }
            }
            return res;
        }
    }
}
