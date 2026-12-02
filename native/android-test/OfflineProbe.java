package app.ais.local.companion;

import android.accessibilityservice.AccessibilityService;
import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;
import android.os.Debug;
import android.os.SystemClock;
import java.io.BufferedReader;
import java.io.File;
import java.io.FileReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.file.Files;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

public final class OfflineProbe extends Instrumentation {
    private static final String MANAGED_SAMPLE = "{\"cookies\":[{\"name\":\"ais_mock_session\",\"value\":\"valid\",\"domain\":\"ais-companion.invalid\",\"path\":\"/\",\"expires\":-1}],\"origins\":[]}";
    private static final String MANAGED_MODEL = "ais-account-mock";
    private Context app;
    private String expectedEngine;
    private boolean pairingOnly;
    private String mode;
    private String idleSamples;

    @Override public void onCreate(Bundle args) {
        super.onCreate(args);
        expectedEngine = args.getString("engine", "mag-receive-fixture");
        mode = args.getString("mode", "lifecycle");
        idleSamples = args.getString("idle_seconds", "60,300,600,900");
        pairingOnly = "pairing-fingerprint".equals(mode);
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
            if (mode.startsWith("account-")) {
                testAccount(result);
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("fixture-session".equals(mode)) {
                testFixtureSession();
                result.putString("fixtureSession", "model discovery, persisted restore, stream revocation and offline recovery passed");
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("managed-account".equals(mode)) {
                testManagedAccount();
                result.putString("managedAccount", "JNI import, Keystore at rest and restore, streamed logout, authentication failure, and no credential in API/diagnostics passed");
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("managed-account-seed".equals(mode)) {
                check(!ManagedAccountVault.exists(app), "test needs an empty managed account vault");
                check(managedResult(done -> CompanionService.importManagedAccount(app,
                    context -> MANAGED_SAMPLE.getBytes(StandardCharsets.UTF_8), done)).equals("mock_ready"), "cold restart seed failed");
                result.putString("managedAccount", "virtual session saved");
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("managed-account-restore".equals(mode)) {
                verifyManagedColdRestore();
                result.putString("managedAccount", "app cold restart restored the Keystore-backed session and cleared it afterward");
                finish(Activity.RESULT_OK, result);
                return;
            }
            if (mode.startsWith("performance")) {
                testPerformance();
                result.putString("performance", "complete");
                finish(Activity.RESULT_OK, result);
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
            check(read("/v1/diagnostics",null,null).contains(" 401 "), "unauthorized diagnostics accepted");
            JSONObject initial = remoteDiagnostics(key);
            check(initial.getString("request_path").equals("none"), "diagnostics claim unobserved request path");
            check(initial.getString("engine").equals(expectedEngine), "diagnostics report incorrect engine");
            if (expectedEngine.equals("mag-client-spidermonkey-fixture")) {
                check(initial.getString("spidermonkey").equals("initialized"), "SpiderMonkey initialization missing");
            }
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
            JSONObject diagnostics = remoteDiagnostics(key);
            check(diagnostics.getString("request_path").equals(expectedEngine), "generated path not recorded");
            check(diagnostics.getLong("successful") == 101, "incorrect successful request count");
            check(diagnostics.getLong("failed") >= 2, "incorrect failed request count");
            check(diagnostics.getLong("cancelled") == 1, "cancellation was not counted");
            check(diagnostics.getString("cleanup").equals("request_drained"), "request cleanup not visible");
            JSONObject uiReport = localDiagnostics();
            check(uiReport.getLong("successful") == 101, "UI diagnostics disagree with server");
            check(!uiReport.toString().contains(key) && !uiReport.toString().contains("离线验证"), "private data in UI diagnostic report");
            command(CompanionService.STOP);
            waitForHealth(false);
            check(localDiagnostics().getString("cleanup").equals("engine_released"), "released engine not recorded after stop");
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
            result.putString("results", "JNI load, 401, 429, truncation, cancel, diagnostics, stop/reopen, vault persistence and revocation passed");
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

    private void testPerformance() throws Exception {
        long timeline = SystemClock.elapsedRealtime();
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        samplePerformance("activity_only", timeline);
        long start = SystemClock.elapsedRealtime();
        command(CompanionService.START);
        check(waitForHealth(true).contains(expectedEngine), "performance engine mismatch");
        statusJSON(new JSONObject().put("engineReadyMs", SystemClock.elapsedRealtime() - start));
        samplePerformance("engine_ready_before_generation", timeline);
        String key = PairingVault.getOrCreate(app);
        performanceWorkload("first_request", key, messages("测量 🙂 Ελληνικά العربية"), 1, timeline);
        performanceWorkload("small", key, messages(repeatedText(6144)), 10, timeline);
        performanceWorkload("one_mib", key, messages(repeatedText(1048576)), 10, timeline);
        JSONArray history = new JSONArray();
        String chunk = repeatedText(65536);
        for (int i = 0; i < 47; i++) {
            history.put(new JSONObject().put("role", i % 2 == 0 ? "user" : "assistant").put("content", chunk));
        }
        performanceWorkload("large_history", key, history, 5, timeline);
        performanceWorkload("continuous", key, messages(repeatedText(6144)), 100, timeline);
        JSONArray cancellations = new JSONArray();
        for (int i = 0; i < 10; i++) {
            start = SystemClock.elapsedRealtime();
            try (Socket connection = connect("/v1/chat/completions", key, "[ais-test:hold]")) {
                BufferedReader reply = reader(connection);
                String line;
                do { line = reply.readLine(); } while (line != null && !line.contains("本地"));
                check(line != null, "no first frame during cancellation probe");
                connection.setSoLinger(true, 0);
            }
            while (!read("/v1/chat/completions", key, "重新生成").contains("[DONE]")) {
                check(SystemClock.elapsedRealtime() - start < 1500, "cancel did not drain");
                SystemClock.sleep(10);
            }
            cancellations.put(SystemClock.elapsedRealtime() - start);
        }
        statusJSON(new JSONObject().put("cancelAndRecoverMs", cancellations));
        samplePerformance("after_cancellations", timeline);

        check(getUiAutomation().performGlobalAction(AccessibilityService.GLOBAL_ACTION_HOME), "failed to background companion UI");
        long idle = SystemClock.elapsedRealtime();
        for (String value : idleSamples.split(",")) {
            long seconds = Long.parseLong(value);
            check(seconds >= 0 && seconds <= 3600, "invalid idle duration");
            SystemClock.sleep(Math.max(0, idle + seconds * 1000 - SystemClock.elapsedRealtime()));
            samplePerformance("background_idle_" + seconds + "s", timeline);
        }
        performanceWorkload("after_idle_recovery", key, messages("后台恢复"), 1, timeline);
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        JSONArray cycles = new JSONArray();
        for (int i = 0; i < 5; i++) {
            start = SystemClock.elapsedRealtime();
            command(CompanionService.STOP);
            waitForHealth(false);
            long stopped = SystemClock.elapsedRealtime();
            samplePerformance("stopped_" + (i + 1), timeline);
            command(CompanionService.START);
            waitForHealth(true);
            cycles.put(new JSONObject().put("stopMs", stopped - start)
                .put("readyMs", SystemClock.elapsedRealtime() - stopped));
        }
        statusJSON(new JSONObject().put("serviceCycles", cycles));
        command(CompanionService.STOP);
        waitForHealth(false);
        samplePerformance("final_stop", timeline);
    }

    private static String repeatedText(int size) {
        char[] text = new char[size];
        Arrays.fill(text, 'x');
        return new String(text);
    }

    private static JSONArray messages(String text) throws Exception {
        return new JSONArray().put(new JSONObject().put("role", "user").put("content", text));
    }

    private void performanceWorkload(String label, String key, JSONArray messages, int count, long timeline) throws Exception {
        JSONArray rows = new JSONArray();
        byte[] request = new JSONObject().put("model", "ais-offline").put("stream", true)
            .put("messages", messages).toString().getBytes(StandardCharsets.UTF_8);
        for (int i = 0; i < count; i++) {
            long start = SystemClock.elapsedRealtimeNanos();
            long first = 0;
            boolean finished = false;
            try (Socket connection = connect("/v1/chat/completions", key, request);
                 BufferedReader reply = reader(connection)) {
                for (String line; (line = reply.readLine()) != null; ) {
                    if (first == 0 && line.startsWith("data:") && line.contains("\"content\"")) {
                        first = SystemClock.elapsedRealtimeNanos();
                    }
                    if (line.equals("data: [DONE]")) finished = true;
                }
            }
            check(first != 0 && finished, "performance workload ended early");
            rows.put(new JSONObject().put("firstDeltaMs", (first - start) / 1000000.0)
                .put("totalMs", (SystemClock.elapsedRealtimeNanos() - start) / 1000000.0));
        }
        statusJSON(new JSONObject().put("workload", label).put("httpBodyBytes", request.length).put("rows", rows));
        samplePerformance("after_" + label, timeline);
    }

    private void samplePerformance(String stage, long timeline) throws Exception {
        JSONObject sample = new JSONObject().put("stage", stage)
            .put("elapsedMs", SystemClock.elapsedRealtime() - timeline)
            .put("pssKiB", Debug.getPss())
            .put("nativeHeapAllocatedBytes", Debug.getNativeHeapAllocatedSize());
        Runtime runtime = Runtime.getRuntime();
        sample.put("jvmUsedBytes", runtime.totalMemory() - runtime.freeMemory());
        try (BufferedReader procStatus = new BufferedReader(new FileReader("/proc/self/status"))) {
            for (String line; (line = procStatus.readLine()) != null; ) {
                if (line.startsWith("VmRSS:")) {
                    sample.put("rssKiB", Long.parseLong(line.trim().split("\\s+")[1]));
                    break;
                }
            }
        }
        if (!mode.equals("performance-baseline")) sample.put("nativeDiagnostics", localDiagnostics());
        statusJSON(sample);
    }

    private void statusJSON(JSONObject value) {
        Bundle bundle = new Bundle();
        bundle.putString("sample", value.toString());
        sendStatus(0, bundle);
    }

    private void testAccount(Bundle result) throws Exception {
        long now = System.currentTimeMillis();
        if (mode.equals("account-login")) {
            AccountVault.remove(app);
            check(AccountVault.inspect(app, now).state == AccountVault.State.SIGNED_OUT, "pre-test account clear failed");
            AccountVault.signIn(app, now);
            AccountVault.Session active = AccountVault.inspect(app, now);
            check(active.state == AccountVault.State.ACTIVE, "test session does not validate");
            check(AccountVault.inspect(app, active.expiresAt).state == AccountVault.State.EXPIRED, "expired session accepted");
        } else if (mode.equals("account-clear")) {
            AccountVault.remove(app);
            check(AccountVault.inspect(app, now).state == AccountVault.State.SIGNED_OUT, "account vault retained after clear");
        }
        result.putString("accountState", AccountVault.inspect(app, now).state.name());
    }

    private void testFixtureSession() throws Exception {
        check(AccountVault.inspect(app, System.currentTimeMillis()).state == AccountVault.State.SIGNED_OUT,
            "fixture-session test requires a signed-out test account");
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        command(CompanionService.START);
        try {
            check(waitForHealth(true).contains(expectedEngine), "wrong engine");
            String key = PairingVault.getOrCreate(app);
            String model = "ais-session-fixture";
            check(!read("/v1/models", key, null).contains(model), "session model visible before sign-in");
            check(changeAccount(CompanionService.AccountAction.SIGN_IN) == AccountVault.State.ACTIVE, "fixture sign-in failed");
            check(read("/v1/models", key, null).contains(model), "session model missing after sign-in");
            command(CompanionService.STOP);
            waitForHealth(false);
            command(CompanionService.START);
            waitForHealth(true);
            check(read("/v1/models", key, null).contains(model), "session model missing after restart");
            byte[] body = new JSONObject().put("model", model).put("stream", true)
                .put("messages", messages("[ais-test:hold]")).toString().getBytes(StandardCharsets.UTF_8);
            try (Socket socket = connect("/v1/chat/completions", key, body);
                 BufferedReader stream = reader(socket)) {
                String line;
                do { line = stream.readLine(); } while (line != null && !line.contains("本地"));
                check(line != null, "no first chunk for test session");
                check(changeAccount(CompanionService.AccountAction.CLEAR) == AccountVault.State.SIGNED_OUT, "fixture clear failed");
                boolean ended = false;
                while ((line = stream.readLine()) != null) {
                    check(!line.contains("[DONE]"), "ended test session emitted [DONE]");
                    ended |= line.contains("fixture_session_ended");
                }
                check(ended, "no explicit test session end error");
            }
            check(!read("/v1/models", key, null).contains(model), "session model visible after logout");
            check(read("/v1/chat/completions", key, "离线恢复").contains("[DONE]"), "logout broke the offline model");
        } finally {
            changeAccount(CompanionService.AccountAction.CLEAR);
            command(CompanionService.STOP);
            waitForHealth(false);
        }
    }

    private AccountVault.State changeAccount(CompanionService.AccountAction action) throws Exception {
        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<AccountVault.State> state = new AtomicReference<>();
        CompanionService.account(app, action, session -> {
            state.set(session.state);
            done.countDown();
        });
        check(done.await(5, TimeUnit.SECONDS), "fixture account operation timed out");
        return state.get();
    }

    private void testManagedAccount() throws Exception {
        // The managed-account probe mutates only an initially empty vault.
        check(!ManagedAccountVault.exists(app), "test needs an empty managed account vault");
        String mock = MANAGED_SAMPLE;
        String model = MANAGED_MODEL;
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        command(CompanionService.START);
        try {
            check(waitForHealth(true).contains(expectedEngine), "wrong engine");
            String key = PairingVault.getOrCreate(app);
            check(!read("/v1/models", key, null).contains(model), "model available before import");
            check(managedResult(done -> CompanionService.importManagedAccount(app,
                context -> mock.getBytes(StandardCharsets.UTF_8), done)).equals("mock_ready"), "mock import failed");
            File file = new File(app.getNoBackupFilesDir(), "sealed-managed-account");
            byte[] outer = Files.readAllBytes(file.toPath());
            check(outer.length > mock.length() && !new String(outer, StandardCharsets.UTF_8).contains("ais_mock_session"), "plaintext in Android vault");
            check(read("/v1/models", key, null).contains(model), "import did not publish the model");
            check(managedChat(key, model, "中文验证").contains("[DONE]"), "mock did not generate");
            check(!localDiagnostics().toString().contains("ais_mock_session"), "account content in app report");
            command(CompanionService.STOP);
            waitForHealth(false);
            command(CompanionService.START);
            waitForHealth(true);
            check(managedResult(done -> CompanionService.managedAccountStatus(app, done)).equals("mock_ready"), "restored account not ready");
            byte[] held = new JSONObject().put("model", model).put("stream", true).put("messages", messages("[ais-test:hold]"))
                .toString().getBytes(StandardCharsets.UTF_8);
            try (Socket socket = connect("/v1/chat/completions", key, held);
                 BufferedReader stream = reader(socket)) {
                String line;
                do { line = stream.readLine(); } while (line != null && !line.contains("本地"));
                check(line != null, "no first chunk");
                check(managedResult(done -> CompanionService.clearManagedAccount(app, done)).equals("empty"), "managed logout failed");
                boolean ended = false;
                while ((line = stream.readLine()) != null) {
                    check(!line.contains("[DONE]"), "revoked session emitted DONE");
                    ended |= line.contains("account_session_ended");
                }
                check(ended, "missing end-of-session error");
            }
            check(!ManagedAccountVault.exists(app) && !read("/v1/models", key, null).contains(model), "logout left account state");
            check(managedResult(done -> CompanionService.importManagedAccount(app,
                context -> mock.getBytes(StandardCharsets.UTF_8), done)).equals("mock_ready"), "reimport failed");
            check(managedChat(key, model, "[ais-test:auth-expired]").contains("account_auth_expired"), "missing authentication error");
            check(managedResult(done -> CompanionService.managedAccountStatus(app, done)).equals("expired"), "invalidated account status unavailable");
            check(!read("/v1/models", key, null).contains(model), "invalidated model still discoverable");
            check(read("/v1/chat/completions", key, "回到离线").contains("[DONE]"), "offline model no longer available");
        } finally {
            managedResult(done -> CompanionService.clearManagedAccount(app, done));
            command(CompanionService.STOP);
            waitForHealth(false);
        }
    }

    private void verifyManagedColdRestore() throws Exception {
        check(ManagedAccountVault.exists(app), "persisted account missing at process start");
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        command(CompanionService.START);
        try {
            check(waitForHealth(true).contains(expectedEngine), "wrong engine");
            String key = PairingVault.getOrCreate(app);
            check(managedResult(done -> CompanionService.managedAccountStatus(app, done)).equals("mock_ready"), "cold restart did not restore account");
            check(managedChat(key, MANAGED_MODEL, "重启后生成").contains("[DONE]"), "restored account did not generate");
        } finally {
            check(managedResult(done -> CompanionService.clearManagedAccount(app, done)).equals("empty"), "cold restart cleanup failed");
            command(CompanionService.STOP);
            waitForHealth(false);
        }
    }

    private String managedChat(String key, String model, String prompt) throws Exception {
        byte[] request = new JSONObject().put("model", model).put("stream", true).put("messages", messages(prompt))
            .toString().getBytes(StandardCharsets.UTF_8);
        try (Socket socket = connect("/v1/chat/completions", key, request);
             BufferedReader stream = reader(socket)) {
            StringBuilder response = new StringBuilder();
            for (String line; (line = stream.readLine()) != null;) response.append(line);
            return response.toString();
        }
    }

    private static String managedResult(Consumer<Consumer<String>> action) throws Exception {
        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<String> state = new AtomicReference<>();
        action.accept(value -> {
            state.set(value);
            done.countDown();
        });
        check(done.await(8, TimeUnit.SECONDS) && state.get() != null, "managed account operation timed out");
        return state.get();
    }

    private JSONObject remoteDiagnostics(String key) throws Exception {
        String raw = read("/v1/diagnostics", key, null);
        int body = raw.indexOf('{');
        check(body >= 0, "diagnostics response missing JSON");
        return new JSONObject(raw.substring(body, raw.lastIndexOf('}') + 1));
    }

    private JSONObject localDiagnostics() throws Exception {
        CountDownLatch ready = new CountDownLatch(1);
        AtomicReference<JSONObject> result = new AtomicReference<>();
        CompanionService.diagnostics(app, report -> {
            result.set(report);
            ready.countDown();
        });
        check(ready.await(5, TimeUnit.SECONDS) && result.get() != null, "UI diagnostics report unavailable");
        return result.get();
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
        String body = prompt == null ? null : "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"" + prompt + "\"}]}";
        return connect(path, key, body == null ? null : body.getBytes(StandardCharsets.UTF_8));
    }

    private static Socket connect(String path, String key, byte[] request) throws IOException {
        Socket socket = new Socket();
        try {
            socket.connect(new InetSocketAddress("127.0.0.1",41891),3000);
            socket.setSoTimeout(6500);
            String auth = key == null ? "" : "Authorization: Bearer " + key + "\r\n";
            String headers = (request == null ? "GET " : "POST ") + path + " HTTP/1.1\r\n"
                + "Host: 127.0.0.1:41891\r\nConnection: close\r\n" + auth
                + "Content-Type: application/json\r\nContent-Length: " + (request == null ? 0 : request.length) + "\r\n\r\n";
            OutputStream output = socket.getOutputStream();
            output.write(headers.getBytes(StandardCharsets.US_ASCII));
            if (request != null) output.write(request);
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
