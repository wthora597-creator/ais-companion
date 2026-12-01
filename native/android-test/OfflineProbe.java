package app.ais.local.companion;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;
import android.os.SystemClock;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Arrays;

public final class OfflineProbe extends Instrumentation {
    private Context app;
    private String expectedEngine;
    private boolean pairingOnly;

    @Override public void onCreate(Bundle args) {
        super.onCreate(args);
        expectedEngine = args.getString("engine", "mag-receive-fixture");
        pairingOnly = "pairing-fingerprint".equals(args.getString("mode"));
        start();
    }

    @Override public void onStart() {
        Bundle result = new Bundle();
        try {
            app = getTargetContext();
            if (pairingOnly) {
                byte[] fingerprint = MessageDigest.getInstance("SHA-256")
                    .digest(PairingVault.getOrCreate(app).getBytes(StandardCharsets.US_ASCII));
                StringBuilder encoded = new StringBuilder();
                for (byte value : fingerprint) encoded.append(String.format("%02x", value & 255));
                result.putString("pairingFingerprint", encoded.toString());
                finish(Activity.RESULT_OK,result);
                return;
            }
            startActivitySync(new Intent(app, MainActivity.class)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
            long started = SystemClock.elapsedRealtime();
            command(CompanionService.START);
            check(waitForHealth(true).contains(expectedEngine), "wrong engine identity");
            long ready = SystemClock.elapsedRealtime() - started;
            String key = PairingVault.getOrCreate(app);
            check(read("/v1/models",null,null).contains(" 401 "), "unauthorized request accepted");
            check(read("/v1/models",key,null).contains("ais-offline"), "authenticated models missing");
            long[] latencies = new long[100];
            for (int i = 0; i < latencies.length; i++) {
                started = SystemClock.elapsedRealtime();
                String response = read("/v1/chat/completions",key,i == 99 ? new String(new char[1024*1024]).replace('\0','x') : "离线验证");
                int done = response.indexOf("[DONE]");
                check(response.contains("本地") && response.contains("响应🙂") &&
                    done >= 0 && done == response.lastIndexOf("[DONE]"), "missing stream content or duplicate terminal");
                latencies[i] = SystemClock.elapsedRealtime() - started;
            }
            Arrays.sort(latencies);
            check(read("/v1/chat/completions",key,"[ais-test:quota]").contains(" 429 "), "quota mapping missing");
            String truncated = read("/v1/chat/completions",key,"[ais-test:truncate]");
            check(truncated.contains("generation_failed") && !truncated.contains("[DONE]"), "truncation terminal invalid");
            started = SystemClock.elapsedRealtime();
            try (Socket connection = connect("/v1/chat/completions",key,"[ais-test:hold]")) {
                BufferedReader stream = reader(connection);
                String line;
                do { line = stream.readLine(); } while (line != null && !line.contains("本地"));
                check(line != null, "held stream never emitted first delta");
                check(read("/v1/chat/completions",key,"离线验证").contains(" 429 "), "held request did not reserve slot");
                connection.setSoLinger(true, 0);
            }
            for (;;) {
                if (read("/v1/chat/completions",key,"重新连接").contains("[DONE]")) break;
                check(SystemClock.elapsedRealtime() - started < 1500, "cancel did not release request");
                SystemClock.sleep(10);
            }
            long recovered = SystemClock.elapsedRealtime() - started;
            command(CompanionService.STOP);
            waitForHealth(false);
            command(CompanionService.START);
            waitForHealth(true);
            check(read("/v1/models",key,null).contains("ais-offline"), "pairing key changed across restart");
            command(CompanionService.FORGET);
            waitForHealth(false);
            long limit = SystemClock.elapsedRealtime() + 3000;
            while (!CompanionService.status.equals("配对密钥已删除") && SystemClock.elapsedRealtime() < limit) SystemClock.sleep(20);
            command(CompanionService.START);
            waitForHealth(true);
            check(read("/v1/models",key,null).contains(" 401 "), "revoked key still accepted");
            command(CompanionService.STOP);
            waitForHealth(false);
            result.putString("stream", "passed 100 requests with 2 frames and a single DONE each");
            result.putString("results", "JNI load, 401, 429, truncation, cancel, stop/reopen, vault persistence and revocation passed");
            result.putLong("firstHealthMs",ready);
            result.putLong("fixtureTotalP50Ms",latencies[49]);
            result.putLong("fixtureTotalP95Ms",latencies[94]);
            result.putLong("cancelAndNextCompletionMs",recovered);
            finish(Activity.RESULT_OK,result);
        } catch (Exception e) {
            result.putString("failure", e.getClass().getSimpleName() + " " + e.getMessage());
            finish(Activity.RESULT_CANCELED,result);
        }
    }

    private void command(String action) {
        app.startForegroundService(new Intent(app,CompanionService.class).setAction(action));
    }

    private String waitForHealth(boolean expected) throws Exception {
        long limit = SystemClock.elapsedRealtime() + 6000;
        while (SystemClock.elapsedRealtime() < limit) {
            try {
                String text = read("/health",null,null);
                if (expected && text.contains("ais-companion")) return text;
            } catch (IOException e) { if (!expected) return ""; }
            SystemClock.sleep(30);
        }
        throw new IOException("Service didn't reach expected state: " + expected);
    }

    private static void check(boolean ok, String failure) {
        if (!ok) throw new IllegalStateException(failure);
    }

    private static Socket connect(String path, String key, String prompt) throws IOException {
        Socket socket = new Socket();
        try {
            socket.connect(new InetSocketAddress("127.0.0.1",41891),3000);
            socket.setSoTimeout(6500);
            String auth = key == null ? "" : "Authorization: Bearer " + key + "\r\n";
            String body = prompt == null ? "" : "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"" + prompt + "\"}]}";
            byte[] encoded = body.getBytes(StandardCharsets.UTF_8);
            String headers = (prompt == null ? "GET " : "POST ") + path + " HTTP/1.1\r\n"
                + "Host: 127.0.0.1:41891\r\nConnection: close\r\n" + auth
                + "Content-Type: application/json\r\nContent-Length: " + encoded.length + "\r\n\r\n";
            OutputStream output = socket.getOutputStream();
            output.write(headers.getBytes(StandardCharsets.US_ASCII));
            output.write(encoded);
            output.flush();
            return socket;
        } catch (IOException e) {
            socket.close();
            throw e;
        }
    }

    private static BufferedReader reader(Socket connection) throws IOException {
        return new BufferedReader(new InputStreamReader(connection.getInputStream(), StandardCharsets.UTF_8));
    }

    private static String read(String path, String key, String prompt) throws IOException {
        try (Socket connection = connect(path,key,prompt);
             BufferedReader reader = reader(connection)) {
            StringBuilder data = new StringBuilder();
            for (String line; (line = reader.readLine()) != null; ) data.append(line).append('\n');
            return data.toString();
        }
    }
}
