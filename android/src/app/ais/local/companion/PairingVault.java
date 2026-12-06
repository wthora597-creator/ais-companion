package app.ais.local.companion;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

final class PairingVault {
    private static final String ALIAS = "ais-companion-pairing";
    private static final String ENTRY = "sealed-key";

    private static SharedPreferences preferences(Context context) {
        return context.getSharedPreferences("pairing", Context.MODE_PRIVATE);
    }

    private static KeyStore keyStore() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        return store;
    }

    static synchronized String getOrCreate(Context context) throws Exception {
        SharedPreferences preferences = preferences(context);
        KeyStore store = keyStore();
        String saved = preferences.getString(ENTRY, null);
        SecretKey key = (SecretKey) store.getKey(ALIAS, null);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        if (saved != null) {
            byte[] packed = Base64.decode(saved, Base64.NO_WRAP);
            if (key == null || packed.length < 29) throw new IllegalStateException("Missing key material");
            cipher.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(128, packed, 0, 12));
            byte[] raw = cipher.doFinal(packed, 12, packed.length - 12);
            try { return new String(raw, StandardCharsets.US_ASCII); }
            finally { Arrays.fill(raw, (byte) 0); }
        }
        if (key == null) {
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build());
            key = generator.generateKey();
        }
        byte[] random = new byte[32];
        new SecureRandom().nextBytes(random);
        String token = Base64.encodeToString(random, Base64.URL_SAFE | Base64.NO_PADDING | Base64.NO_WRAP);
        Arrays.fill(random, (byte) 0);
        cipher.init(Cipher.ENCRYPT_MODE, key);
        byte[] iv = cipher.getIV();
        if (iv.length != 12) throw new IllegalStateException("Unexpected vault nonce");
        byte[] encrypted = cipher.doFinal(token.getBytes(StandardCharsets.US_ASCII));
        byte[] packed = ByteBuffer.allocate(iv.length + encrypted.length).put(iv).put(encrypted).array();
        if (!preferences.edit().putString(ENTRY, Base64.encodeToString(packed, Base64.NO_WRAP)).commit()) {
            throw new IllegalStateException("Could not save the pairing key");
        }
        return token;
    }

    static synchronized void remove(Context context) throws Exception {
        if (!preferences(context).edit().remove(ENTRY).commit()) {
            throw new IllegalStateException("Could not remove encrypted data");
        }
        try { keyStore().deleteEntry(ALIAS); } catch (Exception ignored) {}
    }

    private PairingVault() {}
}
