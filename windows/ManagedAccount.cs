using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

namespace AisCompanion {
    public sealed class AccountRecord {
        public string Id = "";
        public string DisplayName = "";
        public string Email = "";
        public int AuthUser = 0;
        public string BenefitTier = "";
        public bool CustomNamed = false;
        public long CreatedAtMs = 0;
        public long LastUsedAtMs = 0;
        public long LastVerifiedAtMs = 0;
        public string State = "unverified";
        public bool DeviceBound = false;
        public string LastError = "";
        public int ModelCount = 0;
        public bool Enabled = true;
        public bool Active = false;
        public string SessionAnchor = "";
        public string OwnerInstanceId = "";
        public string OwnerBrowserLabel = "";
        public long LastKeepaliveSyncAtMs = 0;

        public AccountRecord Clone() {
            return new AccountRecord {
                Id = Id,
                DisplayName = DisplayName,
                Email = Email ?? "",
                AuthUser = AuthUser < 0 ? 0 : AuthUser,
                BenefitTier = BenefitTier ?? "",
                CustomNamed = CustomNamed,
                CreatedAtMs = CreatedAtMs,
                LastUsedAtMs = LastUsedAtMs,
                LastVerifiedAtMs = LastVerifiedAtMs,
                State = State,
                DeviceBound = DeviceBound,
                LastError = LastError,
                ModelCount = ModelCount,
                Enabled = Enabled,
                Active = Active,
                SessionAnchor = SessionAnchor ?? "",
                OwnerInstanceId = OwnerInstanceId ?? "",
                OwnerBrowserLabel = OwnerBrowserLabel ?? "",
                LastKeepaliveSyncAtMs = LastKeepaliveSyncAtMs
            };
        }
    }

    internal sealed class ManagedAccountVault {
        internal const int MaxBytes = 256 * 1024;
        private static readonly byte[] LegacyPurpose = Encoding.UTF8.GetBytes("AIS Companion Managed Account v1");
        private readonly string rootDirectory;
        private readonly string legacyFile;
        private readonly string indexFile;
        private readonly string accountsDirectory;
        private readonly object sync = new object();

        internal bool MigratedFromV1 { get; private set; }
        internal string MigrationError { get; private set; }

        internal ManagedAccountVault(string directory) {
            rootDirectory = directory;
            legacyFile = Path.Combine(directory, "managed-account.dpapi");
            indexFile = Path.Combine(directory, "accounts-v2.json");
            accountsDirectory = Path.Combine(directory, "accounts");
            MigrateLegacyIfNeeded();
        }

        private static byte[] AccountPurpose(string accountId) {
            return Encoding.UTF8.GetBytes("AIS Companion Managed Account v2:" + accountId);
        }

        private static bool IsSafeAccountId(string accountId) {
            if (String.IsNullOrEmpty(accountId) || accountId.Length > 64) return false;
            for (int i = 0; i < accountId.Length; i++) {
                char c = accountId[i];
                bool ok = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
                          (c >= '0' && c <= '9') || c == '_' || c == '-';
                if (!ok) return false;
            }
            return true;
        }

        private string CredentialPath(string accountId) {
            if (!IsSafeAccountId(accountId)) throw new InvalidDataException("Invalid account identifier.");
            return Path.Combine(accountsDirectory, accountId + ".dpapi");
        }

        private static string GenerateAccountId() {
            byte[] raw = new byte[8];
            using (var rng = RandomNumberGenerator.Create()) rng.GetBytes(raw);
            var sb = new StringBuilder("acct_", 21);
            for (int i = 0; i < raw.Length; i++) sb.Append(raw[i].ToString("x2", CultureInfo.InvariantCulture));
            return sb.ToString();
        }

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

        // Automatically migrates v0.5.2 single-account managed-account.dpapi into
        // v0.5.3 multi-account accounts-v2.json + accounts/<id>.dpapi without
        // ever damaging the original file if migration fails.
        internal void MigrateLegacyIfNeeded() {
            lock (sync) {
                if (File.Exists(indexFile) || !File.Exists(legacyFile)) return;
                byte[] plain = null;
                byte[] verified = null;
                string newId = GenerateAccountId();
                string newCredFile = CredentialPath(newId);
                try {
                    plain = ProtectedData.Unprotect(
                        ReadBounded(legacyFile, MaxBytes + 4096),
                        LegacyPurpose,
                        DataProtectionScope.CurrentUser);
                    if (plain.Length == 0 || plain.Length > MaxBytes) throw new InvalidDataException("Legacy account length invalid.");

                    Directory.CreateDirectory(accountsDirectory);
                    byte[] sealedBytes = ProtectedData.Protect(plain, AccountPurpose(newId), DataProtectionScope.CurrentUser);
                    AppSettingsStore.AtomicWriteBytes(newCredFile, sealedBytes);

                    // Verify round-trip before finalizing index or deleting legacy file.
                    verified = ProtectedData.Unprotect(
                        ReadBounded(newCredFile, MaxBytes + 4096),
                        AccountPurpose(newId),
                        DataProtectionScope.CurrentUser);
                    if (!BytesEqual(plain, verified)) throw new CryptographicException("Migrated credential mismatch.");

                    long nowMs = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
                    var record = new AccountRecord {
                        Id = newId,
                        DisplayName = "默认账户",
                        CreatedAtMs = nowMs,
                        LastUsedAtMs = 0,
                        LastVerifiedAtMs = 0,
                        State = "saved",
                        Active = true
                    };
                    WriteIndexLocked(newId, new List<AccountRecord> { record });

                    // Only delete legacy file after v2 index and credential are verified on disk.
                    try { File.Delete(legacyFile + ".new"); } catch (IOException) {}
                    try { File.Delete(legacyFile); } catch (IOException) {}
                    MigratedFromV1 = true;
                    MigrationError = null;
                } catch (Exception ex) {
                    MigrationError = ex.GetType().Name;
                    try { if (File.Exists(newCredFile)) File.Delete(newCredFile); } catch (IOException) {}
                    try { if (File.Exists(newCredFile + ".new")) File.Delete(newCredFile + ".new"); } catch (IOException) {}
                } finally {
                    if (plain != null) Array.Clear(plain, 0, plain.Length);
                    if (verified != null) Array.Clear(verified, 0, verified.Length);
                }
            }
        }

        private static bool BytesEqual(byte[] a, byte[] b) {
            if (a == null || b == null || a.Length != b.Length) return false;
            int diff = 0;
            for (int i = 0; i < a.Length; i++) diff |= a[i] ^ b[i];
            return diff == 0;
        }

        internal bool Exists {
            get {
                lock (sync) {
                    string activeId;
                    try {
                        if (ReadIndexLocked(out activeId, true).Count > 0) return true;
                    } catch (InvalidDataException) { return true; }
                    return File.Exists(legacyFile) || File.Exists(legacyFile + ".new");
                }
            }
        }

        internal bool IndexUnreadable {
            get {
                lock (sync) {
                    string activeId;
                    try { ReadIndexLocked(out activeId, true); }
                    catch (InvalidDataException) { return true; }
                    return false;
                }
            }
        }

        internal string ActiveAccountId {
            get {
                lock (sync) {
                    string activeId;
                    ReadIndexLocked(out activeId);
                    return activeId;
                }
            }
        }

        internal List<AccountRecord> ListAccounts() {
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId);
                string resolvedActive = ResolveActiveId(list, activeId);
                var copy = new List<AccountRecord>(list.Count);
                for (int i = 0; i < list.Count; i++) {
                    var item = list[i].Clone();
                    item.Active = !String.IsNullOrEmpty(resolvedActive) && item.Id == resolvedActive;
                    copy.Add(item);
                }
                return copy;
            }
        }

        private static string ResolveActiveId(List<AccountRecord> list, string activeId) {
            if (list == null || list.Count == 0) return "";
            if (!String.IsNullOrEmpty(activeId)) {
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == activeId && list[i].Enabled) return activeId;
                }
            }
            for (int i = 0; i < list.Count; i++) {
                if (list[i].Enabled) return list[i].Id;
            }
            return "";
        }

        internal AccountRecord GetAccount(string accountId) {
            if (String.IsNullOrEmpty(accountId)) return null;
            var all = ListAccounts();
            for (int i = 0; i < all.Count; i++) {
                if (all[i].Id == accountId) return all[i];
            }
            return null;
        }

        internal AccountRecord GetActiveAccount() {
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId);
                string resolved = ResolveActiveId(list, activeId);
                if (String.IsNullOrEmpty(resolved)) return null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == resolved) {
                        var found = list[i].Clone();
                        found.Active = true;
                        return found;
                    }
                }
                return null;
            }
        }

        internal AccountRecord AddAccount(string displayName, byte[] input, bool deviceBound, bool makeActive) {
            if (input == null || input.Length == 0 || input.Length > MaxBytes) throw new InvalidDataException();
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                string id = GenerateAccountId();
                string name = String.IsNullOrEmpty(displayName) ? ("账户 " + (list.Count + 1).ToString(CultureInfo.InvariantCulture)) : displayName.Trim();
                SaveCredentialLocked(id, input);
                long nowMs = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
                var record = new AccountRecord {
                    Id = id,
                    DisplayName = name,
                    CreatedAtMs = nowMs,
                    State = "saved",
                    DeviceBound = deviceBound,
                    SessionAnchor = BrowserKeepAliveHost.ComputeSessionAnchor(input),
                    Active = makeActive || String.IsNullOrEmpty(activeId)
                };
                list.Add(record);
                if (record.Active) activeId = id;
                WriteIndexLocked(activeId, list);
                return record.Clone();
            }
        }

        internal AccountRecord UpdateCredentials(string accountId, byte[] input, bool deviceBound) {
            if (String.IsNullOrEmpty(accountId) || input == null || input.Length == 0 || input.Length > MaxBytes) {
                throw new InvalidDataException();
            }
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord target = null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { target = list[i]; break; }
                }
                if (target == null) throw new FileNotFoundException("Account not found.");
                SaveCredentialLocked(accountId, input);
                target.DeviceBound = deviceBound;
                target.SessionAnchor = BrowserKeepAliveHost.ComputeSessionAnchor(input);
                target.State = "saved";
                target.LastError = "";
                WriteIndexLocked(activeId, list);
                var copy = target.Clone();
                copy.Active = target.Id == activeId;
                return copy;
            }
        }

        internal AccountRecord RenameAccount(string accountId, string newDisplayName) {
            if (String.IsNullOrEmpty(accountId) || String.IsNullOrWhiteSpace(newDisplayName)) throw new ArgumentException();
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord target = null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { target = list[i]; break; }
                }
                if (target == null) return null;
                target.DisplayName = newDisplayName.Trim();
                target.CustomNamed = true;
                WriteIndexLocked(activeId, list);
                var copy = target.Clone();
                copy.Active = target.Id == activeId;
                return copy;
            }
        }

        internal bool SetActiveAccount(string accountId, bool requireEnabled = false) {
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord target = null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { target = list[i]; break; }
                }
                if (target == null || (requireEnabled && !target.Enabled)) return false;
                target.Enabled = true;
                WriteIndexLocked(accountId, list);
                return true;
            }
        }

        internal AccountRecord SetAccountEnabled(string accountId, bool enabled, out bool wasActiveDisabled, out string nextActiveId) {
            wasActiveDisabled = false;
            nextActiveId = "";
            if (String.IsNullOrEmpty(accountId)) return null;
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                string prevResolved = ResolveActiveId(list, activeId);
                int targetIdx = -1;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { targetIdx = i; break; }
                }
                if (targetIdx < 0) return null;

                var target = list[targetIdx];
                target.Enabled = enabled;

                if (!enabled && prevResolved == accountId) {
                    wasActiveDisabled = true;
                    string candidate = "";
                    for (int step = 1; step < list.Count; step++) {
                        var cand = list[(targetIdx + step) % list.Count];
                        if (cand.Enabled) {
                            candidate = cand.Id;
                            break;
                        }
                    }
                    activeId = candidate;
                } else if (enabled && String.IsNullOrEmpty(prevResolved)) {
                    activeId = accountId;
                } else {
                    activeId = ResolveActiveId(list, activeId);
                }

                nextActiveId = ResolveActiveId(list, activeId);
                WriteIndexLocked(nextActiveId, list);
                var copy = target.Clone();
                copy.Active = !String.IsNullOrEmpty(nextActiveId) && copy.Id == nextActiveId;
                return copy;
            }
        }

        internal int BatchSetAccountsEnabled(bool enabled, out string nextActiveId) {
            nextActiveId = "";
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                for (int i = 0; i < list.Count; i++) {
                    list[i].Enabled = enabled;
                }
                nextActiveId = enabled ? ResolveActiveId(list, activeId) : "";
                WriteIndexLocked(nextActiveId, list);
                return list.Count;
            }
        }

        internal bool DeleteAccount(string accountId, out bool wasActive, out string nextActiveId) {
            wasActive = false;
            nextActiveId = "";
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                string prevResolved = ResolveActiveId(list, activeId);
                int idx = -1;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { idx = i; break; }
                }
                if (idx < 0) return false;
                wasActive = (prevResolved == accountId);
                list.RemoveAt(idx);
                activeId = ResolveActiveId(list, wasActive ? "" : prevResolved);
                nextActiveId = activeId;
                WriteIndexLocked(activeId, list);
                string cred = CredentialPath(accountId);
                try { if (File.Exists(cred + ".new")) File.Delete(cred + ".new"); } catch (IOException) {}
                try { if (File.Exists(cred)) File.Delete(cred); } catch (IOException) {}
                return true;
            }
        }

        internal void UpdateMetadata(string accountId, string state, int modelCount, bool deviceBound, string lastError, long lastVerifiedMs, long lastUsedMs) {
            if (String.IsNullOrEmpty(accountId)) return;
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord target = null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { target = list[i]; break; }
                }
                if (target == null) return;
                if (!String.IsNullOrEmpty(state)) target.State = state;
                if (modelCount >= 0) target.ModelCount = modelCount;
                target.DeviceBound = deviceBound;
                if (lastError != null) target.LastError = lastError;
                if (lastVerifiedMs > 0) target.LastVerifiedAtMs = lastVerifiedMs;
                if (lastUsedMs > 0) target.LastUsedAtMs = lastUsedMs;
                WriteIndexLocked(activeId, list);
            }
        }

        internal List<AccountRecord> BackfillAndListAnchors() {
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId);
                if (list.Count == 0) return list;
                string resolvedActive = ResolveActiveId(list, activeId);
                bool dirty = false;
                for (int i = 0; i < list.Count; i++) {
                    var rec = list[i];
                    if (String.IsNullOrEmpty(rec.SessionAnchor)) {
                        byte[] raw = null;
                        try {
                            raw = LoadCredentials(rec.Id);
                            string anchor = BrowserKeepAliveHost.ComputeSessionAnchor(raw);
                            if (!String.IsNullOrEmpty(anchor)) {
                                rec.SessionAnchor = anchor;
                                dirty = true;
                            }
                        } catch (Exception) {
                        } finally {
                            if (raw != null) Array.Clear(raw, 0, raw.Length);
                        }
                    }
                }
                if (dirty) {
                    try { WriteIndexLocked(activeId, list); } catch (Exception) {}
                }
                var copy = new List<AccountRecord>(list.Count);
                for (int i = 0; i < list.Count; i++) {
                    var item = list[i].Clone();
                    item.Active = !String.IsNullOrEmpty(resolvedActive) && item.Id == resolvedActive;
                    copy.Add(item);
                }
                return copy;
            }
        }

        internal bool ApplyExtensionSync(
            string accountId,
            byte[] input,
            string sessionAnchor,
            bool deviceBound,
            string instanceId,
            string browserLabel,
            long syncedAtMs
        ) {
            if (String.IsNullOrEmpty(accountId) || input == null || input.Length == 0 || input.Length > MaxBytes) return false;
            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord target = null;
                for (int i = 0; i < list.Count; i++) {
                    if (list[i].Id == accountId) { target = list[i]; break; }
                }
                if (target == null) return false;
                SaveCredentialLocked(accountId, input);
                target.DeviceBound = deviceBound;
                if (!String.IsNullOrEmpty(sessionAnchor)) target.SessionAnchor = sessionAnchor;
                if (!String.IsNullOrEmpty(instanceId)) target.OwnerInstanceId = instanceId;
                if (!String.IsNullOrEmpty(browserLabel)) target.OwnerBrowserLabel = browserLabel;
                target.LastKeepaliveSyncAtMs = syncedAtMs > 0 ? syncedAtMs : DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();
                if (target.State == "expired") {
                    target.State = "saved";
                    target.LastError = "";
                }
                WriteIndexLocked(activeId, list);
                return true;
            }
        }

        internal AccountRecord UpsertImportedSubAccount(
            string displayName,
            string email,
            int authUser,
            string benefitTier,
            byte[] input,
            string sessionAnchor,
            bool deviceBound,
            string instanceId,
            string browserLabel,
            long importedAtMs,
            bool hasCustomName,
            bool forceMakeActive,
            HashSet<string> excludedIds,
            out bool createdNew
        ) {
            createdNew = false;
            if (input == null || input.Length == 0 || input.Length > MaxBytes) throw new InvalidDataException();
            string anchor = !String.IsNullOrEmpty(sessionAnchor) ? sessionAnchor : BrowserKeepAliveHost.ComputeSessionAnchor(input);
            string normEmail = (email ?? "").Trim().ToLowerInvariant();
            int normSlot = authUser < 0 ? 0 : authUser;
            string cleanTier = (benefitTier ?? "").Trim();
            long nowMs = importedAtMs > 0 ? importedAtMs : DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();

            lock (sync) {
                string activeId;
                var list = ReadIndexLocked(out activeId, true);
                AccountRecord existing = null;

                // Priority 1: Claim by real email (prevents u/0 <-> u/1 mixup on re-login and avoids duplicate accounts!)
                if (!String.IsNullOrEmpty(normEmail)) {
                    for (int i = 0; i < list.Count; i++) {
                        var cand = list[i];
                        if (excludedIds != null && excludedIds.Contains(cand.Id)) continue;
                        if (String.Equals((cand.Email ?? "").Trim(), normEmail, StringComparison.OrdinalIgnoreCase) && cand.AuthUser == normSlot) {
                            existing = cand;
                            break;
                        }
                    }
                    if (existing == null) {
                        for (int i = 0; i < list.Count; i++) {
                            var cand = list[i];
                            if (excludedIds != null && excludedIds.Contains(cand.Id)) continue;
                            if (String.Equals((cand.Email ?? "").Trim(), normEmail, StringComparison.OrdinalIgnoreCase)) {
                                existing = cand;
                                break;
                            }
                            if (String.IsNullOrEmpty(cand.Email) &&
                                String.Equals((cand.DisplayName ?? "").Trim(), normEmail, StringComparison.OrdinalIgnoreCase)) {
                                existing = cand;
                                break;
                            }
                        }
                    }
                }

                // Priority 2: Fallback match by (SessionAnchor + AuthUser) when email was unavailable
                if (existing == null && !String.IsNullOrEmpty(anchor)) {
                    for (int i = 0; i < list.Count; i++) {
                        var cand = list[i];
                        if (excludedIds != null && excludedIds.Contains(cand.Id)) continue;
                        if (cand.SessionAnchor == anchor && cand.AuthUser == normSlot &&
                            (String.IsNullOrEmpty(normEmail) || String.IsNullOrEmpty(cand.Email))) {
                            existing = cand;
                            break;
                        }
                    }
                }

                if (existing != null) {
                    SaveCredentialLocked(existing.Id, input);
                    existing.AuthUser = normSlot;
                    if (!String.IsNullOrEmpty(normEmail)) existing.Email = normEmail;
                    if (!String.IsNullOrEmpty(cleanTier)) existing.BenefitTier = cleanTier;
                    if (hasCustomName && !String.IsNullOrWhiteSpace(displayName)) {
                        existing.DisplayName = displayName.Trim();
                        existing.CustomNamed = true;
                    } else if (!existing.CustomNamed && !String.IsNullOrEmpty(normEmail)) {
                        existing.DisplayName = normEmail;
                    }
                    existing.DeviceBound = deviceBound;
                    if (!String.IsNullOrEmpty(anchor)) existing.SessionAnchor = anchor;
                    if (!String.IsNullOrEmpty(instanceId)) existing.OwnerInstanceId = instanceId;
                    if (!String.IsNullOrEmpty(browserLabel)) existing.OwnerBrowserLabel = browserLabel;
                    if (!String.IsNullOrEmpty(instanceId) || !String.IsNullOrEmpty(browserLabel)) {
                        existing.LastKeepaliveSyncAtMs = nowMs;
                    }
                    if (existing.State == "expired" || existing.State == "rate_limited") {
                        existing.State = "saved";
                        existing.LastError = "";
                    }
                    if (forceMakeActive || String.IsNullOrEmpty(activeId)) {
                        activeId = existing.Id;
                    }
                    WriteIndexLocked(activeId, list);
                    if (excludedIds != null) excludedIds.Add(existing.Id);
                    var updated = existing.Clone();
                    updated.Active = existing.Id == ResolveActiveId(list, activeId);
                    return updated;
                }

                createdNew = true;
                string id = GenerateAccountId();
                string name = !String.IsNullOrWhiteSpace(displayName)
                    ? displayName.Trim()
                    : (!String.IsNullOrEmpty(normEmail)
                        ? normEmail
                        : ("Google 账号 " + (list.Count + 1).ToString(CultureInfo.InvariantCulture) + " (u/" + normSlot.ToString(CultureInfo.InvariantCulture) + ")"));
                SaveCredentialLocked(id, input);
                bool becomeActive = forceMakeActive || list.Count == 0 || String.IsNullOrEmpty(activeId);
                var record = new AccountRecord {
                    Id = id,
                    DisplayName = name,
                    Email = normEmail,
                    AuthUser = normSlot,
                    BenefitTier = cleanTier,
                    CustomNamed = hasCustomName,
                    CreatedAtMs = nowMs,
                    State = "saved",
                    DeviceBound = deviceBound,
                    SessionAnchor = anchor,
                    OwnerInstanceId = instanceId ?? "",
                    OwnerBrowserLabel = browserLabel ?? "",
                    LastKeepaliveSyncAtMs = (!String.IsNullOrEmpty(instanceId) || !String.IsNullOrEmpty(browserLabel)) ? nowMs : 0,
                    Active = becomeActive
                };
                list.Add(record);
                if (becomeActive) activeId = id;
                WriteIndexLocked(activeId, list);
                if (excludedIds != null) excludedIds.Add(id);
                var created = record.Clone();
                created.Active = id == ResolveActiveId(list, activeId);
                return created;
            }
        }

        internal byte[] LoadCredentials(string accountId) {
            if (String.IsNullOrEmpty(accountId)) throw new FileNotFoundException();
            string path = CredentialPath(accountId);
            return ProtectedData.Unprotect(ReadBounded(path, MaxBytes + 4096), AccountPurpose(accountId), DataProtectionScope.CurrentUser);
        }

        // Backward-compatible single-account wrappers operating on the active account.
        internal byte[] Load() {
            var active = GetActiveAccount();
            if (active != null) return LoadCredentials(active.Id);
            return ProtectedData.Unprotect(ReadBounded(legacyFile, MaxBytes + 4096), LegacyPurpose, DataProtectionScope.CurrentUser);
        }

        internal void Save(byte[] input) {
            var active = GetActiveAccount();
            if (active != null) {
                UpdateCredentials(active.Id, input, active.DeviceBound);
            } else {
                AddAccount("默认账户", input, false, true);
            }
        }

        internal void Clear() {
            lock (sync) {
                if (Directory.Exists(accountsDirectory)) {
                    foreach (string file in Directory.GetFiles(accountsDirectory)) {
                        File.Delete(file);
                    }
                    try { Directory.Delete(accountsDirectory, true); } catch (IOException) {}
                }
                if (File.Exists(indexFile + ".new")) File.Delete(indexFile + ".new");
                if (File.Exists(indexFile)) File.Delete(indexFile);
                if (File.Exists(legacyFile + ".new")) File.Delete(legacyFile + ".new");
                if (File.Exists(legacyFile)) File.Delete(legacyFile);
            }
        }

        private void SaveCredentialLocked(string accountId, byte[] input) {
            Directory.CreateDirectory(accountsDirectory);
            byte[] encrypted = ProtectedData.Protect(input, AccountPurpose(accountId), DataProtectionScope.CurrentUser);
            AppSettingsStore.AtomicWriteBytes(CredentialPath(accountId), encrypted);
        }

        private List<AccountRecord> ReadIndexLocked(out string activeId, bool requireValid = false) {
            activeId = "";
            var result = new List<AccountRecord>();
            try {
                string text = File.ReadAllText(indexFile, new UTF8Encoding(false, true));
                var root = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(text);
                if (root == null) throw new InvalidDataException("账户索引格式无效。");
                object activeObj;
                if (root.TryGetValue("activeAccountId", out activeObj) && activeObj != null) {
                    activeId = Convert.ToString(activeObj, CultureInfo.InvariantCulture) ?? "";
                }
                object accountsObj;
                if (!root.TryGetValue("accounts", out accountsObj)) throw new InvalidDataException("账户索引缺少账户列表。");
                {
                    var arr = accountsObj as object[];
                    var listObj = accountsObj as System.Collections.ArrayList;
                    System.Collections.IEnumerable items = (System.Collections.IEnumerable)arr ?? listObj;
                    if (items == null) throw new InvalidDataException("账户列表格式无效。");
                    var ids = new HashSet<string>(StringComparer.Ordinal);
                    {
                        foreach (object item in items) {
                            var map = item as Dictionary<string, object>;
                            if (map == null) throw new InvalidDataException("账户记录格式无效。");
                            string id = GetStr(map, "id", "");
                            if (!IsSafeAccountId(id) || !ids.Add(id)) throw new InvalidDataException("账户 ID 无效或重复。");
                            result.Add(new AccountRecord {
                                Id = id,
                                DisplayName = GetStr(map, "displayName", id),
                                Email = GetStr(map, "email", ""),
                                AuthUser = Math.Max(0, (int)GetLong(map, "authUser", 0)),
                                BenefitTier = GetStr(map, "benefitTier", ""),
                                CustomNamed = GetBool(map, "customNamed", false),
                                CreatedAtMs = GetLong(map, "createdAtMs", 0),
                                LastUsedAtMs = GetLong(map, "lastUsedAtMs", 0),
                                LastVerifiedAtMs = GetLong(map, "lastVerifiedAtMs", 0),
                                State = GetStr(map, "state", "saved"),
                                DeviceBound = GetBool(map, "deviceBound", false),
                                LastError = GetStr(map, "lastError", ""),
                                ModelCount = (int)GetLong(map, "modelCount", 0),
                                Enabled = GetBool(map, "enabled", true),
                                SessionAnchor = GetStr(map, "sessionAnchor", ""),
                                OwnerInstanceId = GetStr(map, "ownerInstanceId", ""),
                                OwnerBrowserLabel = GetStr(map, "ownerBrowserLabel", ""),
                                LastKeepaliveSyncAtMs = GetLong(map, "lastKeepaliveSyncAtMs", 0),
                                Active = id == activeId
                            });
                        }
                    }
                }
            } catch (FileNotFoundException) {
                return result;
            } catch (DirectoryNotFoundException) {
                return result;
            } catch (Exception e) {
                if (requireValid) throw new InvalidDataException("无法读取账户索引，已保留现有账户数据。", e);
                activeId = "";
                return new List<AccountRecord>();
            }
            return result;
        }

        private void WriteIndexLocked(string activeId, List<AccountRecord> accounts) {
            var serializedAccounts = new List<Dictionary<string, object>>(accounts.Count);
            for (int i = 0; i < accounts.Count; i++) {
                var a = accounts[i];
                serializedAccounts.Add(new Dictionary<string, object> {
                    { "id", a.Id },
                    { "displayName", a.DisplayName },
                    { "email", a.Email ?? "" },
                    { "authUser", a.AuthUser < 0 ? 0 : a.AuthUser },
                    { "benefitTier", a.BenefitTier ?? "" },
                    { "customNamed", a.CustomNamed },
                    { "createdAtMs", a.CreatedAtMs },
                    { "lastUsedAtMs", a.LastUsedAtMs },
                    { "lastVerifiedAtMs", a.LastVerifiedAtMs },
                    { "state", a.State ?? "saved" },
                    { "deviceBound", a.DeviceBound },
                    { "lastError", a.LastError ?? "" },
                    { "modelCount", a.ModelCount },
                    { "enabled", a.Enabled },
                    { "sessionAnchor", a.SessionAnchor ?? "" },
                    { "ownerInstanceId", a.OwnerInstanceId ?? "" },
                    { "ownerBrowserLabel", a.OwnerBrowserLabel ?? "" },
                    { "lastKeepaliveSyncAtMs", a.LastKeepaliveSyncAtMs }
                });
            }
            var root = new Dictionary<string, object> {
                { "schemaVersion", 2 },
                { "activeAccountId", activeId ?? "" },
                { "accounts", serializedAccounts }
            };
            string json = new JavaScriptSerializer().Serialize(root);
            AppSettingsStore.AtomicWriteBytes(indexFile, Encoding.UTF8.GetBytes(json));
        }

        private static string GetStr(Dictionary<string, object> map, string key, string fallback) {
            object v;
            if (!map.TryGetValue(key, out v) || v == null) return fallback;
            return Convert.ToString(v, CultureInfo.InvariantCulture) ?? fallback;
        }

        private static long GetLong(Dictionary<string, object> map, string key, long fallback) {
            object v;
            if (!map.TryGetValue(key, out v) || v == null) return fallback;
            try { return Convert.ToInt64(v, CultureInfo.InvariantCulture); }
            catch (Exception) { return fallback; }
        }

        private static bool GetBool(Dictionary<string, object> map, string key, bool fallback) {
            object v;
            if (!map.TryGetValue(key, out v) || v == null) return fallback;
            try { return Convert.ToBoolean(v, CultureInfo.InvariantCulture); }
            catch (Exception) { return fallback; }
        }
    }

    internal sealed partial class CompanionForm {
        private ManagedAccountVault managedAccount;
        private Label managedAccountStatus;
        private ComboBox accountSelector;
        private Button refreshManagedAccount;
        private Button clearManagedAccount;
        private Button renameAccountButton;
        private Button deleteAccountButton;
        private bool updatingAccountSelector;
        private string managedAccountState;
        private int managedModelCount;
        private bool managedDeviceBound;
        private System.Windows.Forms.Timer managedAccountPoll;

        private void AddManagedAccountControls(Control layout, string directory) {
            managedAccount = new ManagedAccountVault(directory);
            layout.Controls.Add(new Label { Text = "本机账户（多账户管理）", AutoSize = true, Margin = new Padding(3, 12, 3, 2) });
            var selectorRow = new FlowLayoutPanel { AutoSize = true, Width = 525, WrapContents = true };
            layout.Controls.Add(selectorRow);
            accountSelector = new ComboBox { Width = 220, DropDownStyle = ComboBoxStyle.DropDownList };
            accountSelector.SelectedIndexChanged += delegate {
                if (updatingAccountSelector) return;
                var selected = accountSelector.SelectedItem as AccountComboItem;
                if (selected != null && selected.Id != managedAccount.ActiveAccountId) {
                    SwitchManagedAccount(selected.Id, false);
                }
            };
            selectorRow.Controls.Add(accountSelector);
            renameAccountButton = AddButton(selectorRow, "重命名", RenameActiveAccount);
            deleteAccountButton = AddButton(selectorRow, "删除账户", DeleteActiveAccount);
            AddButton(selectorRow, "清除会话缓存", ClearActiveAccountCache);

            managedAccountStatus = new Label { AutoSize = true, MaximumSize = new Size(515, 0) };
            layout.Controls.Add(managedAccountStatus);
            var buttons = new FlowLayoutPanel { AutoSize = true, Width = 525, WrapContents = true };
            layout.Controls.Add(buttons);
            AddButton(buttons, "打开 Google AI Studio", OpenGoogleAiStudio);
            AddButton(buttons, "导入会话文件", ImportManagedFile);
            AddButton(buttons, "输入 Cookie", ImportManagedCookie);
            refreshManagedAccount = AddButton(buttons, "验证 / 刷新模型", RefreshManagedAccount);
            clearManagedAccount = AddButton(buttons, "退出并清除本机账户", ClearManagedAccount);
            managedAccountPoll = new System.Windows.Forms.Timer { Interval = 1500 };
            managedAccountPoll.Tick += delegate {
                if (worker == null || (managedAccountState != "mock_ready" && managedAccountState != "verifying" && managedAccountState != "online_ready")) return;
                try { worker.WriteLine("account_status"); }
                catch (IOException) { managedAccountPoll.Stop(); }
                catch (InvalidOperationException) { managedAccountPoll.Stop(); }
            };
            RefreshAccountSelector();
            SetManagedAccountStatus(managedAccount.Exists ? "saved" : "empty", 0);
            layout.Controls.Add(new Label { Text = "离线测试入口", AutoSize = true, Margin = new Padding(3, 12, 3, 0) });
        }

        private void OpenGoogleAiStudio() {
            try {
                using (Process.Start(new ProcessStartInfo("https://aistudio.google.com/") { UseShellExecute = true })) {}
            } catch (System.ComponentModel.Win32Exception) {
                ShowManagedError("无法打开浏览器。请在浏览器中访问 aistudio.google.com。");
            }
        }

        private sealed class AccountComboItem {
            internal readonly string Id;
            internal readonly string Label;
            internal AccountComboItem(string id, string label) { Id = id; Label = label; }
            public override string ToString() { return Label; }
        }

        private void RefreshAccountSelector() {
            PostToUi(delegate {
                if (accountSelector == null || managedAccount == null) return;
                updatingAccountSelector = true;
                try {
                    accountSelector.Items.Clear();
                    var list = managedAccount.ListAccounts();
                    int activeIdx = -1;
                    for (int i = 0; i < list.Count; i++) {
                        var a = list[i];
                        string label = a.DisplayName + " (" + (a.State ?? "saved") + ")";
                        accountSelector.Items.Add(new AccountComboItem(a.Id, label));
                        if (a.Active) activeIdx = i;
                    }
                    if (activeIdx >= 0) accountSelector.SelectedIndex = activeIdx;
                    else if (accountSelector.Items.Count > 0) accountSelector.SelectedIndex = 0;
                    bool hasAny = list.Count > 0;
                    if (renameAccountButton != null) renameAccountButton.Enabled = hasAny;
                    if (deleteAccountButton != null) deleteAccountButton.Enabled = hasAny;
                } finally {
                    updatingAccountSelector = false;
                }
            });
        }

        private void SwitchManagedAccount(string accountId, bool forceCancel) {
            var target = managedAccount.GetAccount(accountId);
            if (target == null) return;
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
                    if (reply != null && !reply.Ok && reply.ErrorCode == "busy") {
                        if (MessageBox.Show(this, "当前账户仍有进行中或排队中的请求，是否取消这些请求并切换账户？", "切换账户",
                            MessageBoxButtons.OKCancel, MessageBoxIcon.Question) == DialogResult.OK) {
                            SwitchManagedAccount(accountId, true);
                        } else {
                            RefreshAccountSelector();
                        }
                        return;
                    }
                    if (!AccountActivationAccepted(reply)) {
                        ShowManagedError("核心未能切换账户，请稍后重试或查看诊断报告。");
                        RefreshAccountSelector();
                        return;
                    }
                    managedAccount.SetActiveAccount(accountId);
                    string nextState = ExtractResultString(reply, "state", "verifying");
                    SetManagedAccountStatus(nextState, 0, target.DeviceBound);
                } else {
                    managedAccount.SetActiveAccount(accountId);
                    SetManagedAccountStatus("saved", 0, target.DeviceBound);
                }
                RefreshAccountSelector();
            } catch (Exception) {
                ShowManagedError("无法切换到所选账户，请检查加密凭据或重新导入。");
                RefreshAccountSelector();
            } finally {
                if (creds != null) Array.Clear(creds, 0, creds.Length);
            }
        }

        private void RenameActiveAccount() {
            var active = managedAccount.GetActiveAccount();
            if (active == null) return;
            using (var dialog = new Form {
                Text = "修改账户名称", StartPosition = FormStartPosition.CenterParent,
                ClientSize = new Size(360, 128), FormBorderStyle = FormBorderStyle.FixedDialog,
                MaximizeBox = false, MinimizeBox = false, ShowInTaskbar = false
            }) {
                var field = new TextBox { Left = 14, Top = 18, Width = 330, Text = active.DisplayName, MaxLength = 64 };
                var save = new Button { Text = "保存", Left = 178, Top = 68, DialogResult = DialogResult.OK };
                var cancel = new Button { Text = "取消", Left = 266, Top = 68, DialogResult = DialogResult.Cancel };
                dialog.Controls.AddRange(new Control[] { field, save, cancel });
                dialog.AcceptButton = save;
                dialog.CancelButton = cancel;
                if (dialog.ShowDialog(this) != DialogResult.OK || String.IsNullOrWhiteSpace(field.Text)) return;
                try {
                    managedAccount.RenameAccount(active.Id, field.Text.Trim());
                    RefreshAccountSelector();
                } catch (InvalidDataException) { SetManagedAccountStatus("index_unreadable"); }
            }
        }

        private void DeleteActiveAccount() {
            var active = managedAccount.GetActiveAccount();
            if (active == null) return;
            if (MessageBox.Show(this, "确定删除账户「" + active.DisplayName + "」及其加密凭据？", "删除账户",
                MessageBoxButtons.OKCancel, MessageBoxIcon.Question) != DialogResult.OK) return;
            bool wasActive;
            string nextActiveId;
            if (IsWorkerResponsiveState()) {
                var reply = SendControlRequest("account.clear_active", new Dictionary<string, object> { { "force_cancel", true } });
                if (reply == null || !reply.Ok) {
                    ShowManagedError("核心未能清除活动账户，请稍后重试。");
                    return;
                }
            }
            try { managedAccount.DeleteAccount(active.Id, out wasActive, out nextActiveId); }
            catch (InvalidDataException) { SetManagedAccountStatus("index_unreadable"); return; }
            RefreshAccountSelector();
            if (wasActive && !String.IsNullOrEmpty(nextActiveId)) {
                SwitchManagedAccount(nextActiveId, true);
            } else if (!managedAccount.Exists) {
                SetManagedAccountStatus("empty", 0, false);
            }
            ShowDiagnostics();
        }

        private void ClearActiveAccountCache() {
            var active = managedAccount.GetActiveAccount();
            if (active == null || !IsWorkerResponsiveState()) return;
            SendControlRequest("account.clear_cache", new Dictionary<string, object> { { "account_id", active.Id } });
            ShowManagedError("已清除当前活动账户的思考签名、会话历史缓存与临时模型状态。");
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
            if (nextState == "empty" && managedAccount.Exists && !IsWorkerResponsiveState()) {
                SetManagedAccountStatus("saved", 0, bound);
                return;
            }
            var active = managedAccount.GetActiveAccount();
            if (active != null && nextState != "empty" &&
                (active.State != nextState || active.ModelCount != count || active.DeviceBound != bound)) {
                long verifiedMs = nextState == "online_ready" && active.State != "online_ready"
                    ? DateTimeOffset.UtcNow.ToUnixTimeMilliseconds() : 0;
                try { managedAccount.UpdateMetadata(active.Id, nextState, count, bound, null, verifiedMs, 0); }
                catch (InvalidDataException) { SetManagedAccountStatus("index_unreadable"); return; }
            }
            if (nextState != managedAccountState || count != managedModelCount || bound != managedDeviceBound) {
                SetManagedAccountStatus(nextState, count, bound);
                RefreshAccountSelector();
                if (IsWorkerResponsiveState() && (nextState == "online_ready" || nextState == "expired" || nextState == "restricted")) {
                    ReadDiagnostics(false);
                }
            }
        }

        private void SetManagedAccountStatus(string state, int modelCount = 0, bool? deviceBound = null) {
            if (state != "clear_failed" && managedAccount != null && managedAccount.IndexUnreadable) state = "index_unreadable";
            managedAccountState = state;
            managedModelCount = modelCount;
            if (deviceBound.HasValue) managedDeviceBound = deviceBound.Value;
            else if (state == "empty" || state == "mock_ready") managedDeviceBound = false;
            string capturedState = state;
            int capturedCount = modelCount;
            bool capturedBound = managedDeviceBound;
            PostToUi(delegate {
                if (managedAccountStatus == null) return;
                bool hasAccount = managedAccount != null && managedAccount.Exists;
                if (clearManagedAccount != null) clearManagedAccount.Enabled = hasAccount || capturedState == "clear_failed";
                if (refreshManagedAccount != null) {
                    refreshManagedAccount.Enabled = IsWorkerResponsiveState() && hasAccount &&
                        capturedState != "verifying" && capturedState != "mock_ready" && capturedState != "index_unreadable";
                }
                if (managedAccountPoll != null) {
                    managedAccountPoll.Enabled = IsWorkerResponsiveState() &&
                        (capturedState == "mock_ready" || capturedState == "verifying" || capturedState == "online_ready");
                }
                string boundSuffix = capturedBound
                    ? "\n提示：当前为设备绑定会话（含 __Secure-1PSIDRTS），存在随时到期风险（通常约 2 小时后可能失效），失效后重新导入即可。"
                    : "";
                switch (capturedState) {
                    case "empty":
                        managedAccountStatus.Text = "尚未导入账户。请导入本人 Google AI Studio 的 Cookie 或会话文件。";
                        break;
                    case "saved":
                        managedAccountStatus.Text = "账户材料已加密保存，启动服务后读取。" + boundSuffix;
                        break;
                    case "stored_offline":
                    case "unverified":
                        managedAccountStatus.Text = "会话格式已检查并加密保存。启动服务后将自动在线验证并获取真实模型。" + boundSuffix;
                        break;
                    case "verifying":
                        managedAccountStatus.Text = "正在在线验证 Google 账户并获取真实模型列表…" + boundSuffix;
                        break;
                    case "online_ready":
                        managedAccountStatus.Text = String.Format(CultureInfo.InvariantCulture,
                            "账户已在线就绪（已获取 {0} 个真实模型）。请在酒馆刷新模型并选择真实模型聊天。", capturedCount) + boundSuffix;
                        break;
                    case "mock_ready":
                        managedAccountStatus.Text = "虚拟会话已就绪。刷新酒馆模型，选择 ais-account-mock。";
                        break;
                    case "expired":
                        managedAccountStatus.Text = "账户登录状态已失效或已过期。请重新导入最新的 Cookie 或会话文件。"
                            + (capturedBound ? "\n（设备绑定会话可能较快到期，属正常现象。）" : "");
                        break;
                    case "restricted":
                        managedAccountStatus.Text = "当前 Google 账户被 AI Studio 限制访问，请检查账户状态或更换账户。";
                        break;
                    case "rate_limited":
                        managedAccountStatus.Text = "当前账户触发上游临时限流（429），请稍候后重试或点击「验证 / 刷新模型」。" + boundSuffix;
                        break;
                    case "network_error":
                        managedAccountStatus.Text = "在线验证失败（网络或代理异常）。请检查网络或代理配置后点击「验证 / 刷新模型」。" + boundSuffix;
                        break;
                    case "runtime_error":
                        managedAccountStatus.Text = "核心运行时异常，请导出脱敏诊断报告并尝试重启服务。";
                        break;
                    case "index_unreadable":
                        managedAccountStatus.Text = "账户索引损坏。本机凭据已保留，可使用「退出并清除本机账户」重置后重新导入。";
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
            });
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
                ClientSize = new Size(440, 186), FormBorderStyle = FormBorderStyle.FixedDialog,
                MaximizeBox = false, MinimizeBox = false, ShowInTaskbar = false
            }) {
                var note = new Label { Text = "凭据仅保存在本机加密存储，启动服务后直连 Google AI Studio 验证。", Left = 12, Top = 12, AutoSize = true };
                var nameLabel = new Label { Text = "账户名称（可选）：", Left = 12, Top = 40, AutoSize = true };
                var nameField = new TextBox { Left = 136, Top = 36, Width = 290, MaxLength = 64 };
                var field = new TextBox { Left = 12, Top = 74, Width = 414, UseSystemPasswordChar = true, MaxLength = ManagedAccountVault.MaxBytes };
                var save = new Button { Text = "导入", Left = 252, Top = 124, DialogResult = DialogResult.OK };
                var cancel = new Button { Text = "取消", Left = 340, Top = 124, DialogResult = DialogResult.Cancel };
                dialog.Controls.AddRange(new Control[] { note, nameLabel, nameField, field, save, cancel });
                dialog.AcceptButton = save;
                dialog.CancelButton = cancel;
                if (dialog.ShowDialog(this) != DialogResult.OK) return;
                byte[] bytes = Encoding.UTF8.GetBytes(field.Text);
                string customName = nameField.Text;
                field.Clear();
                ImportManagedBytes(bytes, customName, false);
            }
        }

        private void ShowManagedError(string text) {
            MessageBox.Show(this, text, "本机账户", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }

        private void ImportManagedBytes(byte[] bytes) {
            ImportManagedBytes(bytes, null, false);
        }

        private void ImportManagedBytes(byte[] bytes, string displayName, bool addAsInactive) {
            try {
                string checkRaw = CheckManagedAccount(bytes) ?? "invalid";
                bool deviceBound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
                string result = deviceBound ? checkRaw.Substring(0, checkRaw.Length - " bound".Length) : checkRaw;
                if (result != "stored_offline" && result != "mock_ready") {
                    ShowManagedError(result == "unsupported" ? "当前构建不支持此会话类型（如外部浏览器自动续签扩展）。"
                        : result == "expired" ? "此虚拟会话已失效。"
                        : "无法识别会话格式，或者缺少所需的 Google 登录 Cookie（如 __Secure-1PSID / SAPISID）。");
                    return;
                }
                AccountRecord saved;
                if (managedAccount.Exists && !addAsInactive) {
                    var choice = MessageBox.Show(this, "选择「是」作为新账户添加并启用，选择「否」更新当前活动账户凭据。", "导入账户",
                        MessageBoxButtons.YesNoCancel, MessageBoxIcon.Question);
                    if (choice == DialogResult.Cancel) return;
                    if (choice == DialogResult.Yes) {
                        saved = managedAccount.AddAccount(displayName, bytes, deviceBound, true);
                    } else {
                        var cur = managedAccount.GetActiveAccount();
                        saved = cur != null ? managedAccount.UpdateCredentials(cur.Id, bytes, deviceBound)
                            : managedAccount.AddAccount(displayName, bytes, deviceBound, true);
                    }
                } else {
                    saved = managedAccount.AddAccount(displayName, bytes, deviceBound, !addAsInactive);
                }
                RefreshAccountSelector();
                if (saved.Active && IsWorkerResponsiveState()) {
                    var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                        { "account_id", saved.Id },
                        { "display_name", saved.DisplayName },
                        { "auth_user", saved.AuthUser },
                        { "credentials_base64", Convert.ToBase64String(bytes) },
                        { "force_cancel", true }
                    });
                    string applied = ExtractResultString(reply, "state", "unavailable");
                    bool ok = applied == result || (result == "stored_offline" && applied == "verifying");
                    if (!ok) {
                        StopWorker();
                        SetManagedAccountStatus("unsynced", 0, false);
                        return;
                    }
                    SetManagedAccountStatus(applied, 0, deviceBound);
                } else if (saved.Active) {
                    SetManagedAccountStatus("saved", 0, deviceBound);
                }
                if (deviceBound) {
                    ShowManagedError("检测到此 Cookie 含设备绑定字段（__Secure-1PSIDRTS），已放行并继续验证。\n\n该会话绑定原浏览器设备，存在随时到期风险（通常约 2 小时后可能失效），失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 Google AI Studio 后导出。");
                }
            } catch (InvalidDataException) {
                SetManagedAccountStatus("index_unreadable");
            } catch (Exception) {
                ShowManagedError("无法检查或保存本机账户。");
            } finally {
                Array.Clear(bytes, 0, bytes.Length);
            }
        }

        private void RefreshManagedAccount() {
            if (!IsWorkerResponsiveState() || !managedAccount.Exists) return;
            if (managedAccountState == "online_ready" || managedAccountState == "network_error" || managedAccountState == "rate_limited") {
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
                RedirectStandardOutput = true, RedirectStandardError = true,
                StandardOutputEncoding = Encoding.UTF8, StandardErrorEncoding = Encoding.UTF8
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
            if (current == null || current.Exited) return "unavailable";
            try {
                lock (current.AccountReplyLock) {
                    if (current.Exited) return "unavailable";
                    current.AccountReply = null;
                    lock (current.InputLock) {
                        var stream = current.Input;
                        if (current.Exited || stream == null) return "unavailable";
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
                    }
                    if (!current.Exited && current.AccountReply == null) Monitor.Wait(current.AccountReplyLock, 4000);
                    return current.AccountReply ?? "unavailable";
                }
            } catch (IOException) { return "unavailable"; }
            catch (InvalidOperationException) { return "unavailable"; }
        }

        private void RestoreManagedAccount() {
            var active = managedAccount.GetActiveAccount();
            if (active == null) return;
            byte[] bytes = null;
            try {
                bytes = managedAccount.LoadCredentials(active.Id);
                string checkRaw = CheckManagedAccount(bytes) ?? "";
                bool bound = checkRaw.EndsWith(" bound", StringComparison.Ordinal);
                var reply = SendControlRequest("account.set_active", new Dictionary<string, object> {
                    { "account_id", active.Id },
                    { "display_name", active.DisplayName },
                    { "auth_user", active.AuthUser },
                    { "credentials_base64", Convert.ToBase64String(bytes) },
                    { "force_cancel", true }
                });
                string state = ExtractResultString(reply, "state", "unavailable");
                SetManagedAccountStatus(state, 0, bound);
            } catch (Exception) {
                SetManagedAccountStatus("unavailable", 0, false);
            } finally {
                if (bytes != null) Array.Clear(bytes, 0, bytes.Length);
            }
        }

        private void ClearManagedAccount() {
            if (MessageBox.Show(this, "退出并删除伴侣保存的全部账户记录？原始导入文件仍由你管理。", "本机账户",
                MessageBoxButtons.OKCancel, MessageBoxIcon.Question) != DialogResult.OK) return;
            if (IsWorkerResponsiveState() && SendManagedCommand("account_clear") != "empty") StopWorker();
            try {
                managedAccount.Clear();
                try {
                    if (Directory.Exists(runtimeCacheDirectory)) Directory.Delete(runtimeCacheDirectory, true);
                } catch (IOException) {}
                catch (UnauthorizedAccessException) {}
                RefreshAccountSelector();
                SetManagedAccountStatus("empty", 0, false);
                ShowDiagnostics();
            } catch (IOException) { SetManagedAccountStatus("clear_failed", 0); }
            catch (UnauthorizedAccessException) { SetManagedAccountStatus("clear_failed", 0); }
        }
    }
}
