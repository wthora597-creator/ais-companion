using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Web.Script.Serialization;

namespace AisCompanion {
    public sealed class BrowserProfileInfo {
        public string ProfileKey = "";
        public string Browser = "";
        public string BrowserName = "";
        public string ProfileDir = "";
        public string ProfileName = "";
        public string DisplayName = "";
        public string ExecutablePath = "";
        public bool ExtensionInstalled = false;
        public bool AutoLaunch = false;

        public Dictionary<string, object> ToDictionary() {
            return new Dictionary<string, object> {
                { "profileKey", ProfileKey ?? "" },
                { "browser", Browser ?? "" },
                { "browserName", BrowserName ?? "" },
                { "profileDir", ProfileDir ?? "" },
                { "profileName", ProfileName ?? "" },
                { "displayName", DisplayName ?? "" },
                { "extensionInstalled", ExtensionInstalled },
                { "autoLaunch", AutoLaunch }
            };
        }
    }

    internal static class BrowserKeepAliveHost {
        internal const string ChromeExtensionId = "fcfaijebhjnofkikoamkedmabfmmfgam";
        internal const string FirefoxExtensionId = "keepalive@ais-companion.local";
        internal const string AiStudioPgUrl = "https://aistudio.google.com/prompts/new_chat";

        private static readonly string[] CoreAnchorPriority = new[] {
            "SAPISID",
            "__Secure-3PAPISID",
            "__Secure-1PAPISID",
            "SID",
            "__Secure-3PSID",
            "__Secure-1PSID"
        };

        /// <summary>
        /// Derives the exact same non-sensitive 16-hex SHA-256 session anchor as Go core.ComputeSessionAnchor.
        /// </summary>
        internal static string ComputeSessionAnchor(byte[] raw) {
            if (raw == null || raw.Length == 0 || raw.Length > ManagedAccountVault.MaxBytes) return "";
            try {
                string text = Encoding.UTF8.GetString(raw).TrimStart('\uFEFF').Trim();
                if (String.IsNullOrEmpty(text)) return "";
                var byName = ExtractCookieMap(text);
                for (int i = 0; i < CoreAnchorPriority.Length; i++) {
                    string key = CoreAnchorPriority[i];
                    string val;
                    if (byName.TryGetValue(key, out val) && !String.IsNullOrWhiteSpace(val)) {
                        byte[] material = Encoding.UTF8.GetBytes("ais-companion-anchor-v1:" + key + ":" + val.Trim());
                        using (var sha = SHA256.Create()) {
                            byte[] hash = sha.ComputeHash(material);
                            var sb = new StringBuilder(16);
                            for (int b = 0; b < 8; b++) {
                                sb.Append(hash[b].ToString("x2", CultureInfo.InvariantCulture));
                            }
                            return sb.ToString();
                        }
                    }
                }
            } catch (Exception) {}
            return "";
        }

        private static Dictionary<string, string> ExtractCookieMap(string text) {
            var map = new Dictionary<string, string>(StringComparer.Ordinal);
            if (text[0] == '[') {
                try {
                    var arr = new JavaScriptSerializer().Deserialize<object[]>(text);
                    if (arr != null) {
                        foreach (object item in arr) {
                            var d = item as Dictionary<string, object>;
                            if (d == null) continue;
                            string n = ReadDictString(d, "name");
                            string v = ReadDictString(d, "value");
                            if (!String.IsNullOrEmpty(n) && !String.IsNullOrEmpty(v) && !map.ContainsKey(n)) map[n] = v;
                        }
                        return map;
                    }
                } catch (Exception) {}
            } else if (text[0] == '{') {
                try {
                    var obj = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(text);
                    object cookiesObj;
                    if (obj != null && obj.TryGetValue("cookies", out cookiesObj)) {
                        var arr = cookiesObj as System.Collections.IEnumerable;
                        if (arr != null) {
                            foreach (object item in arr) {
                                var d = item as Dictionary<string, object>;
                                if (d == null) continue;
                                string n = ReadDictString(d, "name");
                                string v = ReadDictString(d, "value");
                                if (!String.IsNullOrEmpty(n) && !String.IsNullOrEmpty(v) && !map.ContainsKey(n)) map[n] = v;
                            }
                            return map;
                        }
                    }
                } catch (Exception) {}
            }

            string[] lines = text.Split(new[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
            foreach (string rawLine in lines) {
                string trimmed = rawLine.Trim();
                if (String.IsNullOrEmpty(trimmed)) continue;
                if (trimmed.StartsWith("#", StringComparison.Ordinal) && !trimmed.StartsWith("#HttpOnly_", StringComparison.Ordinal)) continue;
                if (trimmed.StartsWith("#HttpOnly_", StringComparison.Ordinal)) {
                    trimmed = trimmed.Substring("#HttpOnly_".Length);
                }
                string[] tabs = trimmed.Split('\t');
                if (tabs.Length >= 7) {
                    string n = tabs[5].Trim();
                    string v = tabs[6].Trim();
                    if (!String.IsNullOrEmpty(n) && !String.IsNullOrEmpty(v) && !map.ContainsKey(n)) map[n] = v;
                    continue;
                }
                if (trimmed.StartsWith("Cookie:", StringComparison.OrdinalIgnoreCase)) {
                    trimmed = trimmed.Substring("Cookie:".Length).Trim();
                }
                string[] pairs = trimmed.Split(';');
                foreach (string pair in pairs) {
                    int eq = pair.IndexOf('=');
                    if (eq <= 0) continue;
                    string n = pair.Substring(0, eq).Trim();
                    string v = pair.Substring(eq + 1).Trim();
                    if (!String.IsNullOrEmpty(n) && !String.IsNullOrEmpty(v) && !map.ContainsKey(n)) map[n] = v;
                }
            }
            return map;
        }

        private static string ReadDictString(Dictionary<string, object> d, string key) {
            object v;
            if (d.TryGetValue(key, out v) && v != null) return Convert.ToString(v, CultureInfo.InvariantCulture) ?? "";
            return "";
        }

        internal static string FindExtensionsRootDirectory() {
            string baseDir = AppDomain.CurrentDomain.BaseDirectory;
            string installed = Path.Combine(baseDir, "extensions");
            if (Directory.Exists(installed)) return installed;

            // Development fallback: walk up up to 4 parent directories
            string cur = baseDir.TrimEnd('\\', '/');
            for (int i = 0; i < 5 && !String.IsNullOrEmpty(cur); i++) {
                string cand = Path.Combine(cur, "extensions");
                if (Directory.Exists(cand)) return cand;
                cur = Path.GetDirectoryName(cur);
            }
            return installed;
        }

        internal static string FindFirefoxExecutable(out string editionLabel) {
            editionLabel = "Mozilla Firefox";
            string pf = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles);
            string pfx86 = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86);
            string local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);

            var candidates = new List<KeyValuePair<string, string>> {
                new KeyValuePair<string, string>("Firefox Developer Edition", Path.Combine(pf, @"Firefox Developer Edition\firefox.exe")),
                new KeyValuePair<string, string>("Firefox Developer Edition", Path.Combine(pfx86, @"Firefox Developer Edition\firefox.exe")),
                new KeyValuePair<string, string>("Firefox Developer Edition", Path.Combine(local, @"Firefox Developer Edition\firefox.exe")),
                new KeyValuePair<string, string>("Firefox Nightly", Path.Combine(pf, @"Firefox Nightly\firefox.exe")),
                new KeyValuePair<string, string>("Firefox Nightly", Path.Combine(local, @"Firefox Nightly\firefox.exe")),
                new KeyValuePair<string, string>("Mozilla Firefox", Path.Combine(pf, @"Mozilla Firefox\firefox.exe")),
                new KeyValuePair<string, string>("Mozilla Firefox", Path.Combine(pfx86, @"Mozilla Firefox\firefox.exe")),
                new KeyValuePair<string, string>("Mozilla Firefox", Path.Combine(local, @"Mozilla Firefox\firefox.exe"))
            };

            foreach (var kv in candidates) {
                if (!String.IsNullOrEmpty(kv.Value) && File.Exists(kv.Value)) {
                    editionLabel = kv.Key;
                    return kv.Value;
                }
            }
            return null;
        }

        internal static string FindChromiumExecutable(string family) {
            string pf = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles);
            string pfx86 = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86);
            string local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
            string[] paths = family == "edge"
                ? new[] {
                    Path.Combine(pfx86, @"Microsoft\Edge\Application\msedge.exe"),
                    Path.Combine(pf, @"Microsoft\Edge\Application\msedge.exe"),
                    Path.Combine(local, @"Microsoft\Edge\Application\msedge.exe")
                }
                : new[] {
                    Path.Combine(pf, @"Google\Chrome\Application\chrome.exe"),
                    Path.Combine(pfx86, @"Google\Chrome\Application\chrome.exe"),
                    Path.Combine(local, @"Google\Chrome\Application\chrome.exe")
                };
            foreach (string p in paths) {
                if (!String.IsNullOrEmpty(p) && File.Exists(p)) return p;
            }
            return null;
        }

        /// <summary>
        /// Discovers local Firefox (Developer Edition / Nightly / ESR / Release prioritized first)
        /// and Chrome / Edge profiles on Windows.
        /// </summary>
        internal static List<BrowserProfileInfo> DiscoverProfiles(List<string> selectedKeys) {
            var selected = new HashSet<string>(selectedKeys ?? new List<string>(), StringComparer.OrdinalIgnoreCase);
            var list = new List<BrowserProfileInfo>();

            // 1. Primary: Firefox profiles (%APPDATA%\Mozilla\Firefox\profiles.ini)
            string ffEdition;
            string ffExe = FindFirefoxExecutable(out ffEdition);
            string ffRoot = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), @"Mozilla\Firefox");
            string profilesIni = Path.Combine(ffRoot, "profiles.ini");
            if (File.Exists(profilesIni)) {
                try {
                    string[] lines = File.ReadAllLines(profilesIni, Encoding.UTF8);
                    string curName = null;
                    string curPath = null;
                    bool curRelative = true;
                    Action flushSection = delegate {
                        if (String.IsNullOrEmpty(curName) || String.IsNullOrEmpty(curPath)) return;
                        string resolvedDir = curRelative
                            ? Path.Combine(ffRoot, curPath.Replace('/', '\\'))
                            : curPath;
                        if (!Directory.Exists(resolvedDir)) return;

                        bool hasExt = false;
                        string xpiFile = Path.Combine(resolvedDir, "extensions", FirefoxExtensionId + ".xpi");
                        string xpiDir = Path.Combine(resolvedDir, "extensions", FirefoxExtensionId);
                        if (File.Exists(xpiFile) || Directory.Exists(xpiDir)) {
                            hasExt = true;
                        } else {
                            string extJson = Path.Combine(resolvedDir, "extensions.json");
                            if (File.Exists(extJson)) {
                                try {
                                    string raw = File.ReadAllText(extJson, Encoding.UTF8);
                                    if (raw.IndexOf(FirefoxExtensionId, StringComparison.OrdinalIgnoreCase) >= 0) hasExt = true;
                                } catch (Exception) {}
                            }
                        }

                        string key = "firefox:" + curName;
                        string labelPrefix = ffEdition ?? "Firefox";
                        list.Add(new BrowserProfileInfo {
                            ProfileKey = key,
                            Browser = "firefox",
                            BrowserName = labelPrefix,
                            ProfileDir = curName,
                            ProfileName = curName,
                            DisplayName = labelPrefix + " · " + curName,
                            ExecutablePath = ffExe ?? "",
                            ExtensionInstalled = hasExt,
                            AutoLaunch = selected.Contains(key)
                        });
                    };

                    foreach (string rawLine in lines) {
                        string line = rawLine.Trim();
                        if (line.StartsWith("[", StringComparison.Ordinal) && line.EndsWith("]", StringComparison.Ordinal)) {
                            flushSection();
                            curName = null;
                            curPath = null;
                            curRelative = true;
                            continue;
                        }
                        int eq = line.IndexOf('=');
                        if (eq <= 0) continue;
                        string k = line.Substring(0, eq).Trim();
                        string v = line.Substring(eq + 1).Trim();
                        if (k.Equals("Name", StringComparison.OrdinalIgnoreCase)) curName = v;
                        else if (k.Equals("Path", StringComparison.OrdinalIgnoreCase)) curPath = v;
                        else if (k.Equals("IsRelative", StringComparison.OrdinalIgnoreCase)) curRelative = v != "0";
                    }
                    flushSection();
                } catch (Exception) {}
            }

            // Sort Firefox profiles: extension-installed and dev-edition profiles first
            list.Sort((a, b) => {
                if (a.ExtensionInstalled != b.ExtensionInstalled) return a.ExtensionInstalled ? -1 : 1;
                bool aDev = a.ProfileName.IndexOf("dev-edition", StringComparison.OrdinalIgnoreCase) >= 0;
                bool bDev = b.ProfileName.IndexOf("dev-edition", StringComparison.OrdinalIgnoreCase) >= 0;
                if (aDev != bDev) return aDev ? -1 : 1;
                return String.Compare(a.DisplayName, b.DisplayName, StringComparison.OrdinalIgnoreCase);
            });

            // 2. Secondary: Edge & Chrome profiles (only profiles where our unpacked extension is detected or Default)
            string localApp = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
            DiscoverChromiumFamily(list, selected, "edge", "Microsoft Edge",
                Path.Combine(localApp, @"Microsoft\Edge\User Data"), FindChromiumExecutable("edge"));
            DiscoverChromiumFamily(list, selected, "chrome", "Google Chrome",
                Path.Combine(localApp, @"Google\Chrome\User Data"), FindChromiumExecutable("chrome"));

            return list;
        }

        private static void DiscoverChromiumFamily(
            List<BrowserProfileInfo> list,
            HashSet<string> selected,
            string family,
            string browserName,
            string userDataDir,
            string exePath
        ) {
            if (String.IsNullOrEmpty(exePath) || !Directory.Exists(userDataDir)) return;
            try {
                Dictionary<string, object> infoCache = null;
                string localState = Path.Combine(userDataDir, "Local State");
                if (File.Exists(localState)) {
                    try {
                        var root = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(File.ReadAllText(localState, Encoding.UTF8));
                        object profObj;
                        if (root != null && root.TryGetValue("profile", out profObj)) {
                            var profMap = profObj as Dictionary<string, object>;
                            object cacheObj;
                            if (profMap != null && profMap.TryGetValue("info_cache", out cacheObj)) {
                                infoCache = cacheObj as Dictionary<string, object>;
                            }
                        }
                    } catch (Exception) {}
                }

                string shortName = family == "edge" ? "Edge" : "Chrome";
                foreach (string subDir in Directory.GetDirectories(userDataDir)) {
                    string dirName = Path.GetFileName(subDir);
                    if (dirName != "Default" && !dirName.StartsWith("Profile ", StringComparison.Ordinal)) continue;

                    bool hasExt = false;
                    foreach (string prefFile in new[] { "Secure Preferences", "Preferences" }) {
                        string fp = Path.Combine(subDir, prefFile);
                        if (!File.Exists(fp)) continue;
                        try {
                            string raw = File.ReadAllText(fp, Encoding.UTF8);
                            if (raw.IndexOf(ChromeExtensionId, StringComparison.OrdinalIgnoreCase) >= 0) {
                                hasExt = true;
                                break;
                            }
                        } catch (Exception) {}
                    }
                    if (!hasExt && dirName != "Default") continue;

                    string displayProfName = dirName;
                    if (infoCache != null) {
                        object entryObj;
                        if (infoCache.TryGetValue(dirName, out entryObj)) {
                            var entryMap = entryObj as Dictionary<string, object>;
                            if (entryMap != null) {
                                string n = ReadDictString(entryMap, "name");
                                if (!String.IsNullOrEmpty(n)) displayProfName = n;
                            }
                        }
                    }
                    string key = family + ":" + dirName;
                    list.Add(new BrowserProfileInfo {
                        ProfileKey = key,
                        Browser = family,
                        BrowserName = browserName,
                        ProfileDir = dirName,
                        ProfileName = displayProfName,
                        DisplayName = shortName + " · " + displayProfName,
                        ExecutablePath = exePath,
                        ExtensionInstalled = hasExt,
                        AutoLaunch = selected.Contains(key)
                    });
                }
            } catch (Exception) {}
        }

        private static bool IsSafeProfileToken(string token) {
            if (String.IsNullOrWhiteSpace(token) || token.Length > 96) return false;
            if (token.StartsWith("-", StringComparison.Ordinal) || token.Contains("..")) return false;
            char[] forbidden = new[] { '\r', '\n', '\0', '"', ';', '|', '&', '`', '<', '>', '*', '?', '/', '\\', ':' };
            return token.IndexOfAny(forbidden) < 0;
        }

        /// <summary>
        /// Launches the user-selected browser profile(s) without forcing any AI Studio web page open
        /// when openAiStudioPage is false (so the extension starts silently in the background).
        /// </summary>
        internal static Dictionary<string, object> LaunchProfiles(List<string> profileKeys, bool openAiStudioPage) {
            var all = DiscoverProfiles(profileKeys);
            var targetKeys = new HashSet<string>(profileKeys ?? new List<string>(), StringComparer.OrdinalIgnoreCase);
            var launched = new List<string>();
            var errors = new List<string>();

            foreach (var prof in all) {
                if (targetKeys.Count > 0) {
                    if (!targetKeys.Contains(prof.ProfileKey)) continue;
                } else {
                    // Fallback: launch first installed Firefox profile if user pressed manual launch with none ticked
                    if (prof.Browser != "firefox" || !prof.ExtensionInstalled) continue;
                }

                if (String.IsNullOrEmpty(prof.ExecutablePath) || !File.Exists(prof.ExecutablePath)) {
                    errors.Add("未找到浏览器可执行文件：" + prof.BrowserName);
                    continue;
                }
                if (!IsSafeProfileToken(prof.ProfileDir)) {
                    errors.Add("非法的浏览器配置名：" + prof.ProfileDir);
                    continue;
                }

                try {
                    string args;
                    if (prof.Browser == "firefox") {
                        // Start Firefox with the chosen profile; omit URL during silent startup so no extra AI Studio tab is opened!
                        args = "-P \"" + prof.ProfileDir + "\"";
                        if (openAiStudioPage) {
                            args += " -new-tab \"" + AiStudioPgUrl + "\"";
                        }
                    } else {
                        args = "--profile-directory=\"" + prof.ProfileDir + "\"";
                        if (openAiStudioPage) {
                            args += " -- \"" + AiStudioPgUrl + "\"";
                        } else {
                            // Chromium supports completely windowless background startup for extensions!
                            args += " --no-startup-window";
                        }
                    }
                    var psi = new ProcessStartInfo(prof.ExecutablePath, args) {
                        UseShellExecute = false,
                        CreateNoWindow = !openAiStudioPage
                    };
                    using (Process.Start(psi)) {}
                    launched.Add(prof.DisplayName);
                    if (targetKeys.Count == 0) break;
                } catch (Exception ex) {
                    errors.Add(prof.DisplayName + ": " + ex.Message);
                }
            }

            return new Dictionary<string, object> {
                { "ok", launched.Count > 0 },
                { "launched", launched },
                { "errors", errors }
            };
        }

        internal static Dictionary<string, object> OpenExtensionInstallGuide(string targetBrowser) {
            string extRoot = FindExtensionsRootDirectory();
            bool isFirefox = !String.Equals(targetBrowser, "chrome-edge", StringComparison.OrdinalIgnoreCase);
            string subDir = Path.Combine(extRoot, isFirefox ? "firefox" : "chrome-edge");
            string xpiPath = Path.Combine(subDir, "ais-companion-keepalive.xpi");
            string manifestPath = Path.Combine(subDir, "manifest.json");

            string targetToHighlight = isFirefox
                ? (File.Exists(xpiPath) ? xpiPath : manifestPath)
                : subDir;

            try {
                if (File.Exists(targetToHighlight)) {
                    using (Process.Start(new ProcessStartInfo("explorer.exe", "/select,\"" + targetToHighlight + "\"") { UseShellExecute = true })) {}
                } else if (Directory.Exists(subDir)) {
                    using (Process.Start(new ProcessStartInfo("explorer.exe", "\"" + subDir + "\"") { UseShellExecute = true })) {}
                }
            } catch (Exception) {}

            return new Dictionary<string, object> {
                { "ok", Directory.Exists(subDir) },
                { "browser", isFirefox ? "firefox" : "chrome-edge" },
                { "directory", subDir },
                { "xpiPath", File.Exists(xpiPath) ? xpiPath : "" },
                { "clipboardText", isFirefox ? "about:debugging#/runtime/this-firefox" : subDir }
            };
        }
    }
}
