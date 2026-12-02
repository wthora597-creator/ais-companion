package app.ais.local.companion;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.security.KeyStore;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

final class ManagedAccountVault {
    static final int MAX_BYTES = 256 * 1024;
    private static final String ALIAS = "ais-companion-managed-account-v1";
    private static final int NONCE = 12;
    private static final int TAG = 16;

    private static AtomicFile file(Context app) {
        return new AtomicFile(new File(app.getNoBackupFilesDir(), "sealed-managed-account"));
    }

    static boolean exists(Context app) {
        File base = file(app).getBaseFile();
        return base.exists() || new File(base.getPath() + ".bak").exists()
            || new File(base.getPath() + ".new").exists();
    }

    private static KeyStore keyStore() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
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

    static byte[] load(Context app) throws Exception {
        byte[] sealed = readBounded(file(app).openRead(), MAX_BYTES + NONCE + TAG);
        SecretKey key = (SecretKey) keyStore().getKey(ALIAS, null);
        if (key == null || sealed.length <= NONCE + TAG) throw new IOException("Unavailable account");
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(TAG * 8, sealed, 0, NONCE));
        return cipher.doFinal(sealed, NONCE, sealed.length - NONCE);
    }

    static void save(Context app, byte[] input) throws Exception {
        if (input.length == 0 || input.length > MAX_BYTES) throw new IOException("Invalid length");
        SecretKey key = (SecretKey) keyStore().getKey(ALIAS, null);
        if (key == null) {
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
            key = generator.generateKey();
        }
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, key);
        byte[] nonce = cipher.getIV();
        if (nonce.length != NONCE) throw new IOException("Unexpected nonce");
        byte[] sealed = cipher.doFinal(input);
        AtomicFile target = file(app);
        FileOutputStream output = target.startWrite();
        try {
            output.write(nonce);
            output.write(sealed);
            output.getFD().sync();
            target.finishWrite(output);
        } catch (IOException e) {
            target.failWrite(output);
            throw e;
        }
        byte[] verified = load(app);
        try {
            if (!Arrays.equals(verified, input)) throw new IOException("Account write failed");
        } finally {
            Arrays.fill(verified, (byte) 0);
        }
    }

    static void clear(Context app) throws Exception {
        try {
            keyStore().deleteEntry(ALIAS);
        } finally {
            file(app).delete();
        }
        if (exists(app)) throw new IOException("Account delete failed");
    }

    private ManagedAccountVault() {}
}
