package app.ais.local.companion;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

public final class ManagedAccountVault {
    public static final int MAX_BYTES = 256 * 1024;
    private static final String LEGACY_ALIAS = "ais-companion-managed-account-v1";
    private static final String V2_ALIAS = "ais-companion-managed-account-v2";
    private static final int NONCE = 12;
    private static final int TAG = 16;
    private static final Object LOCK = new Object();

    public static final class AccountRecord {
        public String id;
        public String displayName;
        public long createdAtMs;
        public long lastUsedAtMs;
        public long lastVerifiedAtMs;
        public String state;
        public boolean deviceBound;
        public String lastError;
        public int modelCount;
        public boolean active;

        public JSONObject toJson() throws JSONException {
            JSONObject obj = new JSONObject();
            obj.put("id", id);
            obj.put("displayName", displayName);
            obj.put("createdAtMs", createdAtMs);
            obj.put("lastUsedAtMs", lastUsedAtMs);
            obj.put("lastVerifiedAtMs", lastVerifiedAtMs);
            obj.put("state", state != null ? state : "saved");
            obj.put("deviceBound", deviceBound);
            obj.put("lastError", lastError != null ? lastError : "");
            obj.put("modelCount", modelCount);
            obj.put("active", active);
            return obj;
        }
    }

    private static AtomicFile legacyFile(Context app) {
        return new AtomicFile(new File(app.getNoBackupFilesDir(), "sealed-managed-account"));
    }

    private static AtomicFile indexFile(Context app) {
        return new AtomicFile(new File(app.getNoBackupFilesDir(), "accounts-v2.json"));
    }

    private static File accountsDir(Context app) {
        return new File(app.getNoBackupFilesDir(), "accounts");
    }

    private static AtomicFile credFile(Context app, String accountId) {
        return new AtomicFile(new File(accountsDir(app), accountId + ".sealed"));
    }

    private static boolean atomicExists(AtomicFile af) {
        File base = af.getBaseFile();
        return base.exists() || new File(base.getPath() + ".bak").exists();
    }

    private static String generateAccountId() {
        byte[] raw = new byte[8];
        new SecureRandom().nextBytes(raw);
        StringBuilder sb = new StringBuilder("acct_");
        for (byte b : raw) sb.append(String.format(Locale.ROOT, "%02x", b & 0xff));
        return sb.toString();
    }

    private static KeyStore keyStore() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
    }

    private static SecretKey createFreshKey(String alias) throws Exception {
        KeyStore store = keyStore();
        try { store.deleteEntry(alias); } catch (Exception ignored) {}
        KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
            .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return generator.generateKey();
    }

    private static SecretKey getOrCreateKey(String alias) throws Exception {
        SecretKey key = null;
        try { key = (SecretKey) keyStore().getKey(alias, null); }
        catch (Exception ignored) {}
        if (key == null) key = createFreshKey(alias);
        return key;
    }

    static byte[] readBounded(InputStream stream, int limit) throws IOException {
        if (stream == null) throw new IOException("Missing input");
        byte[] buffer = new byte[limit + 1];
        try (InputStream input = stream) {
            int used = 0;
            while (used < buffer.length) {
                int count = input.read(buffer, used, buffer.length - used);
                if (count < 0) break;
                if (count == 0) throw new IOException("Incomplete input");
                used += count;
            }
            if (used == 0 || used > limit) throw new IOException("Invalid length");
            return Arrays.copyOf(buffer, used);
        } finally {
            Arrays.fill(buffer, (byte) 0);
        }
    }

    private static void writeAtomicBytes(AtomicFile target, byte[] data) throws IOException {
        File parent = target.getBaseFile().getParentFile();
        if (parent != null && !parent.exists()) parent.mkdirs();
        FileOutputStream output = target.startWrite();
        try {
            output.write(data);
            output.getFD().sync();
            target.finishWrite(output);
        } catch (IOException e) {
            target.failWrite(output);
            throw e;
        }
    }

    private static byte[] decryptLegacy(Context app) throws Exception {
        byte[] sealed = readBounded(legacyFile(app).openRead(), MAX_BYTES + NONCE + TAG);
        SecretKey key = (SecretKey) keyStore().getKey(LEGACY_ALIAS, null);
        if (key == null || sealed.length <= NONCE + TAG) throw new IOException("Unavailable legacy account");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, sealed, 0, NONCE));
        return cipher.doFinal(sealed, NONCE, sealed.length - NONCE);
    }

    private static void saveCredentialLocked(Context app, String accountId, byte[] input) throws Exception {
        if (input == null || input.length == 0 || input.length > MAX_BYTES) throw new IOException("Invalid length");
        SecretKey key = getOrCreateKey(V2_ALIAS);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        try {
            cipher.init(Cipher.ENCRYPT_MODE, key);
        } catch (Exception invalidated) {
            // Self-heal permanently invalidated Keystore key when no readable encrypted accounts exist.
            File dir = accountsDir(app);
            File[] existing = dir.exists() ? dir.listFiles() : null;
            boolean hasOtherCreds = false;
            if (existing != null) {
                String selfName = accountId + ".sealed";
                for (File f : existing) {
                    if (f.isFile() && !f.getName().equals(selfName)) { hasOtherCreds = true; break; }
                }
            }
            if (hasOtherCreds) throw invalidated;
            key = createFreshKey(V2_ALIAS);
            cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.ENCRYPT_MODE, key);
        }
        cipher.updateAAD(accountId.getBytes(StandardCharsets.UTF_8));
        byte[] nonce = cipher.getIV();
        if (nonce.length != NONCE) throw new IOException("Unexpected nonce");
        byte[] sealed = cipher.doFinal(input);
        byte[] combined = new byte[nonce.length + sealed.length];
        System.arraycopy(nonce, 0, combined, 0, nonce.length);
        System.arraycopy(sealed, 0, combined, nonce.length, sealed.length);
        writeAtomicBytes(credFile(app, accountId), combined);

        byte[] verified = loadCredentialLocked(app, accountId);
        try {
            if (!Arrays.equals(verified, input)) throw new IOException("Account write verification failed");
        } finally {
            Arrays.fill(verified, (byte) 0);
        }
    }

    private static byte[] loadCredentialLocked(Context app, String accountId) throws Exception {
        byte[] sealed = readBounded(credFile(app, accountId).openRead(), MAX_BYTES + NONCE + TAG);
        SecretKey key = (SecretKey) keyStore().getKey(V2_ALIAS, null);
        if (key == null || sealed.length <= NONCE + TAG) throw new IOException("Unavailable account");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, sealed, 0, NONCE));
        cipher.updateAAD(accountId.getBytes(StandardCharsets.UTF_8));
        return cipher.doFinal(sealed, NONCE, sealed.length - NONCE);
    }

    /**
     * Automatically migrates v0.5.2 single-account sealed-managed-account to v2
     * multi-account vault without ever damaging the legacy file on failure.
     */
    static boolean migrateLegacyIfNeeded(Context app) {
        synchronized (LOCK) {
            if (atomicExists(indexFile(app)) || !atomicExists(legacyFile(app))) return false;
            byte[] plain = null;
            String newId = generateAccountId();
            try {
                plain = decryptLegacy(app);
                saveCredentialLocked(app, newId, plain);
                AccountRecord rec = new AccountRecord();
                rec.id = newId;
                rec.displayName = "默认账户";
                rec.createdAtMs = System.currentTimeMillis();
                rec.state = "saved";
                rec.active = true;
                List<AccountRecord> list = new ArrayList<>();
                list.add(rec);
                writeIndexLocked(app, newId, list);
                // Only remove legacy file & key after v2 index and credential verified.
                try { keyStore().deleteEntry(LEGACY_ALIAS); } catch (Exception ignored) {}
                legacyFile(app).delete();
                return true;
            } catch (Exception e) {
                credFile(app, newId).delete();
                return false;
            } finally {
                if (plain != null) Arrays.fill(plain, (byte) 0);
            }
        }
    }

    static boolean exists(Context app) {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            try {
                if (!listAccountsLocked(app, new String[1]).isEmpty()) return true;
            } catch (IllegalStateException e) {
                return true;
            }
            return atomicExists(legacyFile(app));
        }
    }

    public static boolean isIndexUnreadable(Context app) {
        synchronized (LOCK) {
            try {
                listAccountsLocked(app, new String[1], true);
                return false;
            } catch (IllegalStateException e) {
                return true;
            }
        }
    }

    static List<AccountRecord> listAccounts(Context app) {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            return listAccountsLocked(app, new String[1], false);
        }
    }

    static AccountRecord getActiveAccount(Context app) {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut, false);
            if (list.isEmpty()) return null;
            for (AccountRecord rec : list) {
                if (rec.id.equals(activeOut[0])) return rec;
            }
            return list.get(0);
        }
    }

    static AccountRecord getAccount(Context app, String accountId) {
        if (accountId == null || accountId.isEmpty()) return null;
        for (AccountRecord rec : listAccounts(app)) {
            if (accountId.equals(rec.id)) return rec;
        }
        return null;
    }

    static AccountRecord addAccount(Context app, String displayName, byte[] input, boolean deviceBound, boolean makeActive) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut);
            String id = generateAccountId();
            saveCredentialLocked(app, id, input);
            AccountRecord rec = new AccountRecord();
            rec.id = id;
            rec.displayName = (displayName == null || displayName.trim().isEmpty())
                ? ("账户 " + (list.size() + 1)) : displayName.trim();
            rec.createdAtMs = System.currentTimeMillis();
            rec.state = "saved";
            rec.deviceBound = deviceBound;
            String nextActive = (makeActive || activeOut[0] == null || activeOut[0].isEmpty()) ? id : activeOut[0];
            rec.active = id.equals(nextActive);
            list.add(rec);
            writeIndexLocked(app, nextActive, list);
            return rec;
        }
    }

    static AccountRecord updateCredentials(Context app, String accountId, byte[] input, boolean deviceBound) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut);
            AccountRecord target = null;
            for (AccountRecord rec : list) {
                if (rec.id.equals(accountId)) { target = rec; break; }
            }
            if (target == null) throw new IOException("Account not found");
            saveCredentialLocked(app, accountId, input);
            target.deviceBound = deviceBound;
            target.state = "saved";
            target.lastError = "";
            writeIndexLocked(app, activeOut[0], list);
            return target;
        }
    }

    static AccountRecord renameAccount(Context app, String accountId, String newDisplayName) throws Exception {
        if (newDisplayName == null || newDisplayName.trim().isEmpty()) throw new IOException("Empty name");
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut);
            AccountRecord target = null;
            for (AccountRecord rec : list) {
                if (rec.id.equals(accountId)) { target = rec; break; }
            }
            if (target == null) return null;
            target.displayName = newDisplayName.trim();
            writeIndexLocked(app, activeOut[0], list);
            return target;
        }
    }

    static boolean setActiveAccount(Context app, String accountId) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut);
            boolean found = false;
            for (AccountRecord rec : list) {
                if (rec.id.equals(accountId)) { found = true; break; }
            }
            if (!found) return false;
            writeIndexLocked(app, accountId, list);
            return true;
        }
    }

    static String deleteAccount(Context app, String accountId, boolean[] wasActiveOut) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            String[] activeOut = new String[1];
            List<AccountRecord> list = listAccountsLocked(app, activeOut);
            int idx = -1;
            for (int i = 0; i < list.size(); i++) {
                if (list.get(i).id.equals(accountId)) { idx = i; break; }
            }
            if (idx < 0) return activeOut[0] != null ? activeOut[0] : "";
            boolean wasActive = accountId.equals(activeOut[0]);
            if (wasActiveOut != null && wasActiveOut.length > 0) wasActiveOut[0] = wasActive;
            list.remove(idx);
            String nextActive = wasActive ? (list.isEmpty() ? "" : list.get(0).id) : activeOut[0];
            writeIndexLocked(app, nextActive, list);
            credFile(app, accountId).delete();
            return nextActive != null ? nextActive : "";
        }
    }

    static void updateMetadata(Context app, String accountId, String state, int modelCount, boolean deviceBound, String lastError, long verifiedMs, long usedMs) {
        if (accountId == null || accountId.isEmpty()) return;
        synchronized (LOCK) {
            try {
                String[] activeOut = new String[1];
                List<AccountRecord> list = listAccountsLocked(app, activeOut);
                AccountRecord target = null;
                for (AccountRecord rec : list) {
                    if (rec.id.equals(accountId)) { target = rec; break; }
                }
                if (target == null) return;
                if (state != null && !state.isEmpty()) target.state = state;
                if (modelCount >= 0) target.modelCount = modelCount;
                target.deviceBound = deviceBound;
                if (lastError != null) target.lastError = lastError;
                if (verifiedMs > 0) target.lastVerifiedAtMs = verifiedMs;
                if (usedMs > 0) target.lastUsedAtMs = usedMs;
                writeIndexLocked(app, activeOut[0], list);
            } catch (Exception ignored) {}
        }
    }

    static byte[] loadCredentials(Context app, String accountId) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            return loadCredentialLocked(app, accountId);
        }
    }

    // Backward-compatible single-account wrappers operating on the active account.
    static byte[] load(Context app) throws Exception {
        synchronized (LOCK) {
            migrateLegacyIfNeeded(app);
            AccountRecord active = getActiveAccount(app);
            if (active != null) return loadCredentialLocked(app, active.id);
            return decryptLegacy(app);
        }
    }

    static void save(Context app, byte[] input) throws Exception {
        AccountRecord active = getActiveAccount(app);
        if (active != null) {
            updateCredentials(app, active.id, input, active.deviceBound);
        } else {
            addAccount(app, "默认账户", input, false, true);
        }
    }

    static void clear(Context app) throws Exception {
        synchronized (LOCK) {
            File dir = accountsDir(app);
            if (dir.exists()) {
                File[] files = dir.listFiles();
                if (files != null) {
                    for (File f : files) f.delete();
                }
                dir.delete();
            }
            indexFile(app).delete();
            legacyFile(app).delete();
            if (dir.exists() || atomicExists(indexFile(app)) || atomicExists(legacyFile(app))) {
                throw new IOException("Account delete failed");
            }
            try {
                KeyStore store = keyStore();
                store.deleteEntry(V2_ALIAS);
                store.deleteEntry(LEGACY_ALIAS);
            } catch (Exception ignored) {}
        }
    }

    private static List<AccountRecord> listAccountsLocked(Context app, String[] activeIdOut) {
        return listAccountsLocked(app, activeIdOut, true);
    }

    private static List<AccountRecord> listAccountsLocked(Context app, String[] activeIdOut, boolean requireValid) {
        List<AccountRecord> result = new ArrayList<>();
        String activeId = "";
        if (!atomicExists(indexFile(app))) {
            activeIdOut[0] = "";
            return result;
        }
        try {
            byte[] raw = readBounded(indexFile(app).openRead(), 512 * 1024);
            JSONObject root = new JSONObject(StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(raw)).toString());
            activeId = root.optString("activeAccountId", "");
            JSONArray arr = root.getJSONArray("accounts");
            java.util.Set<String> ids = new java.util.HashSet<>();
            {
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject item = arr.getJSONObject(i);
                    String id = item.getString("id");
                    if (id.isEmpty() || !ids.add(id)) throw new IOException("Invalid account id");
                    AccountRecord rec = new AccountRecord();
                    rec.id = id;
                    rec.displayName = item.optString("displayName", id);
                    rec.createdAtMs = item.optLong("createdAtMs", 0);
                    rec.lastUsedAtMs = item.optLong("lastUsedAtMs", 0);
                    rec.lastVerifiedAtMs = item.optLong("lastVerifiedAtMs", 0);
                    rec.state = item.optString("state", "saved");
                    rec.deviceBound = item.optBoolean("deviceBound", false);
                    rec.lastError = item.optString("lastError", "");
                    rec.modelCount = item.optInt("modelCount", 0);
                    rec.active = id.equals(activeId);
                    result.add(rec);
                }
            }
        } catch (Exception e) {
            if (requireValid) throw new IllegalStateException("无法读取账户索引，已保留现有账户数据。", e);
            activeIdOut[0] = "";
            return new ArrayList<>();
        }
        activeIdOut[0] = activeId;
        return result;
    }

    private static void writeIndexLocked(Context app, String activeId, List<AccountRecord> accounts) throws Exception {
        JSONArray arr = new JSONArray();
        for (AccountRecord rec : accounts) {
            rec.active = rec.id.equals(activeId);
            arr.put(rec.toJson());
        }
        JSONObject root = new JSONObject();
        root.put("schemaVersion", 2);
        root.put("activeAccountId", activeId != null ? activeId : "");
        root.put("accounts", arr);
        writeAtomicBytes(indexFile(app), root.toString().getBytes(StandardCharsets.UTF_8));
    }

    private ManagedAccountVault() {}
}
