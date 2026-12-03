using System;
using System.Collections.Generic;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Web.Script.Serialization;
using Microsoft.Win32;

namespace AisCompanion {
    public sealed class AppSettings {
        public int SchemaVersion = 1;
        public int ListenPort = 41891;
        public bool MinimizeToTray = false;
        public bool CloseToTray = false;
        public bool AutoStartEnabled = false;
        public bool AutoStartService = false;
        public int QueueMaxSize = 4;
        public int QueueTimeoutSec = 60;
        public string UpdateChannel = "stable";
        public bool AutoCheckUpdates = false;
        public int UpdateCheckIntervalHours = 24;

        public AppSettings Clone() {
            return new AppSettings {
                SchemaVersion = SchemaVersion,
                ListenPort = ListenPort,
                MinimizeToTray = MinimizeToTray,
                CloseToTray = CloseToTray,
                AutoStartEnabled = AutoStartEnabled,
                AutoStartService = AutoStartService,
                QueueMaxSize = QueueMaxSize,
                QueueTimeoutSec = QueueTimeoutSec,
                UpdateChannel = UpdateChannel ?? "stable",
                AutoCheckUpdates = AutoCheckUpdates,
                UpdateCheckIntervalHours = UpdateCheckIntervalHours
            };
        }

        public void Normalize() {
            if (ListenPort < 1024 || ListenPort > 65535) ListenPort = 41891;
            if (QueueMaxSize < 0) QueueMaxSize = 0;
            if (QueueMaxSize > 32) QueueMaxSize = 32;
            if (QueueTimeoutSec < 1) QueueTimeoutSec = 60;
            if (QueueTimeoutSec > 300) QueueTimeoutSec = 300;
            if (UpdateChannel != "prerelease") UpdateChannel = "stable";
            if (UpdateCheckIntervalHours < 1) UpdateCheckIntervalHours = 24;
            if (UpdateCheckIntervalHours > 168) UpdateCheckIntervalHours = 168;
        }
    }

    public sealed class NetworkProxyConfig {
        public string Mode = "system";
        public string Scheme = "";
        public string Host = "";
        public int Port = 0;
        public string Username = "";
        public string Password = "";

        public NetworkProxyConfig Clone() {
            return new NetworkProxyConfig {
                Mode = Mode ?? "system",
                Scheme = Scheme ?? "",
                Host = Host ?? "",
                Port = Port,
                Username = Username ?? "",
                Password = Password ?? ""
            };
        }

        public Dictionary<string, object> ToCoreObject() {
            return new Dictionary<string, object> {
                { "mode", Mode ?? "system" },
                { "scheme", Scheme ?? "" },
                { "host", Host ?? "" },
                { "port", Port },
                { "username", Username ?? "" },
                { "password", Password ?? "" }
            };
        }

        public Dictionary<string, object> ToRedactedObject() {
            return new Dictionary<string, object> {
                { "mode", Mode ?? "system" },
                { "scheme", Scheme ?? "" },
                { "host", Host ?? "" },
                { "port", Port },
                { "has_auth", !String.IsNullOrEmpty(Username) || !String.IsNullOrEmpty(Password) }
            };
        }
    }

    internal sealed class AppSettingsStore {
        private readonly string file;
        private readonly string proxyFile;
        private static readonly byte[] ProxyPurpose = Encoding.UTF8.GetBytes("AIS Companion Network Proxy v1");

        internal AppSettingsStore(string dataDirectory) {
            file = Path.Combine(dataDirectory, "app-config.json");
            proxyFile = Path.Combine(dataDirectory, "network-config.dpapi");
        }

        internal AppSettings LoadSettings() {
            var settings = new AppSettings();
            if (!File.Exists(file)) return settings;
            try {
                string text = File.ReadAllText(file, Encoding.UTF8);
                var data = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(text);
                if (data != null) {
                    settings.ListenPort = ReadInt(data, "listenPort", 41891);
                    settings.MinimizeToTray = ReadBool(data, "minimizeToTray", false);
                    settings.CloseToTray = ReadBool(data, "closeToTray", false);
                    settings.AutoStartEnabled = ReadBool(data, "autoStartEnabled", false);
                    settings.AutoStartService = ReadBool(data, "autoStartService", false);
                    settings.QueueMaxSize = ReadInt(data, "queueMaxSize", 4);
                    settings.QueueTimeoutSec = ReadInt(data, "queueTimeoutSec", 60);
                    settings.UpdateChannel = ReadString(data, "updateChannel", "stable");
                    settings.AutoCheckUpdates = ReadBool(data, "autoCheckUpdates", false);
                    settings.UpdateCheckIntervalHours = ReadInt(data, "updateCheckIntervalHours", 24);
                }
            } catch (Exception) {
                return new AppSettings();
            }
            settings.Normalize();
            return settings;
        }

        internal void SaveSettings(AppSettings settings) {
            settings.Normalize();
            Directory.CreateDirectory(Path.GetDirectoryName(file));
            var payload = new Dictionary<string, object> {
                { "schemaVersion", 1 },
                { "listenPort", settings.ListenPort },
                { "minimizeToTray", settings.MinimizeToTray },
                { "closeToTray", settings.CloseToTray },
                { "autoStartEnabled", settings.AutoStartEnabled },
                { "autoStartService", settings.AutoStartService },
                { "queueMaxSize", settings.QueueMaxSize },
                { "queueTimeoutSec", settings.QueueTimeoutSec },
                { "updateChannel", settings.UpdateChannel },
                { "autoCheckUpdates", settings.AutoCheckUpdates },
                { "updateCheckIntervalHours", settings.UpdateCheckIntervalHours }
            };
            AtomicWriteBytes(file, Encoding.UTF8.GetBytes(new JavaScriptSerializer().Serialize(payload)));
        }

        internal NetworkProxyConfig LoadProxy() {
            var cfg = new NetworkProxyConfig();
            if (!File.Exists(proxyFile)) return cfg;
            byte[] raw = null;
            try {
                byte[] sealedBytes = ManagedAccountVault.ReadBounded(proxyFile, 64 * 1024);
                raw = ProtectedData.Unprotect(sealedBytes, ProxyPurpose, DataProtectionScope.CurrentUser);
                string text = Encoding.UTF8.GetString(raw);
                var data = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(text);
                if (data != null) {
                    cfg.Mode = ReadString(data, "mode", "system");
                    cfg.Scheme = ReadString(data, "scheme", "");
                    cfg.Host = ReadString(data, "host", "");
                    cfg.Port = ReadInt(data, "port", 0);
                    cfg.Username = ReadString(data, "username", "");
                    cfg.Password = ReadString(data, "password", "");
                }
            } catch (Exception) {
                return new NetworkProxyConfig();
            } finally {
                if (raw != null) Array.Clear(raw, 0, raw.Length);
            }
            return cfg;
        }

        internal void SaveProxy(NetworkProxyConfig cfg) {
            if (cfg == null) cfg = new NetworkProxyConfig();
            Directory.CreateDirectory(Path.GetDirectoryName(proxyFile));
            string json = new JavaScriptSerializer().Serialize(cfg.ToCoreObject());
            byte[] plain = Encoding.UTF8.GetBytes(json);
            try {
                byte[] encrypted = ProtectedData.Protect(plain, ProxyPurpose, DataProtectionScope.CurrentUser);
                AtomicWriteBytes(proxyFile, encrypted);
            } finally {
                Array.Clear(plain, 0, plain.Length);
            }
        }

        internal void ResetProxy() {
            SaveProxy(new NetworkProxyConfig());
        }

        internal static void AtomicWriteBytes(string path, byte[] data) {
            Directory.CreateDirectory(Path.GetDirectoryName(path));
            string stage = path + ".new";
            try {
                File.WriteAllBytes(stage, data);
                if (File.Exists(path)) File.Replace(stage, path, null);
                else File.Move(stage, path);
            } finally {
                if (File.Exists(stage)) File.Delete(stage);
            }
        }

        private static int ReadInt(Dictionary<string, object> data, string key, int fallback) {
            object val;
            if (!data.TryGetValue(key, out val) || val == null) return fallback;
            try { return Convert.ToInt32(val); }
            catch (Exception) { return fallback; }
        }

        private static bool ReadBool(Dictionary<string, object> data, string key, bool fallback) {
            object val;
            if (!data.TryGetValue(key, out val) || val == null) return fallback;
            try { return Convert.ToBoolean(val); }
            catch (Exception) { return fallback; }
        }

        private static string ReadString(Dictionary<string, object> data, string key, string fallback) {
            object val;
            if (!data.TryGetValue(key, out val) || val == null) return fallback;
            return Convert.ToString(val) ?? fallback;
        }
    }

    public static class AutoStartManager {
        private const string RunSubKey = @"Software\Microsoft\Windows\CurrentVersion\Run";
        public const string ValueName = "AISCompanion";

        public static string BuildCommand(string executablePath) {
            return "\"" + executablePath + "\" --autostart";
        }

        public static bool IsEnabled(string executablePath) {
            try {
                using (var key = Registry.CurrentUser.OpenSubKey(RunSubKey, false)) {
                    if (key == null) return false;
                    string existing = key.GetValue(ValueName) as string;
                    if (String.IsNullOrEmpty(existing)) return false;
                    if (String.IsNullOrEmpty(executablePath)) return true;
                    return existing.IndexOf(executablePath, StringComparison.OrdinalIgnoreCase) >= 0;
                }
            } catch (Exception) {
                return false;
            }
        }

        public static void SetEnabled(bool enabled, string executablePath) {
            using (var key = Registry.CurrentUser.CreateSubKey(RunSubKey)) {
                if (key == null) throw new InvalidOperationException("Cannot open HKCU Run key.");
                if (enabled) {
                    if (String.IsNullOrEmpty(executablePath)) throw new ArgumentException("executablePath is required");
                    key.SetValue(ValueName, BuildCommand(executablePath), RegistryValueKind.String);
                } else {
                    if (key.GetValue(ValueName) != null) key.DeleteValue(ValueName, false);
                }
            }
        }
    }
}
