package app.ais.local.companion;

import android.content.Context;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.ByteBuffer;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

final class AccountVault {
    private static final String ALIAS = "ais-companion-test-account-v1";
    private static final long VALIDITY_MS = 24L * 60 * 60 * 1000;
    private static final int NONCE_BYTES = 12;
    private static final int TOKEN_BYTES = 32;
    private static final int PAYLOAD_BYTES = Long.BYTES + TOKEN_BYTES;

    enum State { SIGNED_OUT, ACTIVE, EXPIRED, UNAVAILABLE }

    static final class Session {
        final State state;
        final long expiresAt;

        Session(State state, long expiresAt) {
            this.state = state;
            this.expiresAt = expiresAt;
        }
    }

    private static AtomicFile file(Context context) {
        return new AtomicFile(new File(context.getNoBackupFilesDir(), "sealed-test-account"));
    }

    private static boolean hasFiles(AtomicFile file) {
        File base = file.getBaseFile();
        return base.exists() || new File(base.getPath() + ".new").exists() || new File(base.getPath() + ".bak").exists();
    }

    private static KeyStore keyStore() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
    }

    static synchronized Session inspect(Context context, long now) {
        AtomicFile file = file(context);
        if (!hasFiles(file)) return new Session(State.SIGNED_OUT, 0);
        try {
            byte[] packed = file.readFully();
            SecretKey key = (SecretKey) keyStore().getKey(ALIAS, null);
            if (key == null || packed.length != NONCE_BYTES + PAYLOAD_BYTES + 16) {
                return new Session(State.UNAVAILABLE, 0);
            }
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(128, packed, 0, NONCE_BYTES));
            byte[] plain = cipher.doFinal(packed, NONCE_BYTES, packed.length - NONCE_BYTES);
            try {
                long expiry = ByteBuffer.wrap(plain).getLong();
                if (expiry <= now || expiry - now > VALIDITY_MS) return new Session(State.EXPIRED, 0);
                return new Session(State.ACTIVE, expiry);
            } finally {
                Arrays.fill(plain, (byte) 0);
            }
        } catch (Exception e) {
            return new Session(State.UNAVAILABLE, 0);
        }
    }

    static synchronized void signIn(Context context, long now) throws Exception {
        SecretKey key = (SecretKey) keyStore().getKey(ALIAS, null);
        if (key == null) {
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build());
            key = generator.generateKey();
        }
        byte[] payload = new byte[PAYLOAD_BYTES];
        byte[] encrypted;
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        try {
            new SecureRandom().nextBytes(payload);
            ByteBuffer.wrap(payload).putLong(now + VALIDITY_MS);
            cipher.init(Cipher.ENCRYPT_MODE, key);
            encrypted = cipher.doFinal(payload);
        } finally {
            Arrays.fill(payload, (byte) 0);
        }
        byte[] nonce = cipher.getIV();
        if (nonce.length != NONCE_BYTES) throw new IllegalStateException("Unexpected account vault nonce");
        AtomicFile file = file(context);
        FileOutputStream output = file.startWrite();
        try {
            output.write(nonce);
            output.write(encrypted);
            file.finishWrite(output);
        } catch (Exception e) {
            file.failWrite(output);
            throw e;
        }
        if (inspect(context, now).state != State.ACTIVE) throw new IllegalStateException("Account vault verification failed");
    }

    static synchronized void remove(Context context) throws Exception {
        AtomicFile file = file(context);
        file.delete();
        if (hasFiles(file)) throw new IllegalStateException("Could not remove encrypted account data");
        try { keyStore().deleteEntry(ALIAS); } catch (Exception ignored) {}
    }

    private AccountVault() {}
}
