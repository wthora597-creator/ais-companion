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
    private String cookieFile;
    private String cookieB64;

    @Override public void onCreate(Bundle args) {
        super.onCreate(args);
        expectedEngine = args.getString("engine", "mag-receive-fixture");
        mode = args.getString("mode", "lifecycle");
        idleSamples = args.getString("idle_seconds", "60,300,600,900");
        cookieFile = args.getString("cookie_file", "");
        cookieB64 = args.getString("cookie_b64", "");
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
            if ("online-protocol".equals(mode)) {
                testOnlineProtocol(result);
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("device-smoke".equals(mode)) {
                testDeviceSmoke(result);
                finish(Activity.RESULT_OK, result);
                return;
            }
            if ("v054-stability".equals(mode)) {
                testV054Stability(result);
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
            check((truncated.contains("generation_failed") || truncated.contains("upstream_stream_interrupted")) && !truncated.contains("[DONE]"), "truncation terminal invalid");
            started = SystemClock.elapsedRealtime();
            CompanionService.sendControlSync("config.update_scheduler", new JSONObject().put("max_queue_size", 0).put("queue_timeout_ms", 60000));
            try (Socket connection = connect("/v1/chat/completions",key,"[ais-test:hold]")) {
                BufferedReader stream = reader(connection);
                String line;
                do { line = stream.readLine(); } while (line != null && !line.contains("本地"));
                check(line != null, "held stream never emitted first delta");
                check(read("/v1/chat/completions",key,"离线验证").contains(" 429 "), "held request did not reserve slot");
                connection.setSoLinger(true, 0);
            } finally {
                CompanionService.sendControlSync("config.update_scheduler", new JSONObject().put("max_queue_size", 4).put("queue_timeout_ms", 60000));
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
            StringBuilder st = new StringBuilder();
            for (StackTraceElement f : e.getStackTrace()) {
                if (f.getClassName().contains("OfflineProbe")) {
                    st.append(" @").append(f.getMethodName()).append(":").append(f.getLineNumber());
                }
            }
            result.putString("failure", e.getClass().getSimpleName() + " " + e.getMessage() + st);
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

    private void testDeviceSmoke(Bundle result) throws Exception {
        // Non-destructive verification on a real device: preserves existing Keystore pairing key & saved account.
        command(CompanionService.START);
        check(waitForHealth(true).contains("0.5.5"), "service did not report version 0.5.5");
        JSONObject health = null;
        long startWait = SystemClock.elapsedRealtime();
        while (SystemClock.elapsedRealtime() - startWait < 30000) {
            health = parseBodyJson(readRawOnline("/health", null, null, 10000));
            String st = health.optString("account_state", "");
            if (!"verifying".equals(st) && !("empty".equals(st) && ManagedAccountVault.exists(app) && SystemClock.elapsedRealtime() - startWait < 6000)) {
                break;
            }
            SystemClock.sleep(500);
        }
        String key = PairingVault.getOrCreate(app);
        check(readRawOnline("/v1/models", null, null, 5000).contains(" 401 "), "unauthorized /v1/models accepted");
        String modelsRaw = readRawOnline("/v1/models", key, null, 5000);
        check(modelsRaw.contains(" 200 ") && modelsRaw.contains("ais-offline"), "authenticated /v1/models failed");

        // 1. Offline stream & non-stream
        String sRaw = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"Android 0.5.2 实机校验\"}]}", 15000);
        check(sRaw.contains(" 200 ") && sRaw.contains("本地") && sRaw.contains("响应🙂") && sRaw.contains("[DONE]"), "offline stream failed");
        String nsRaw = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":false,\"messages\":[{\"role\":\"user\",\"content\":\"非流式\"}]}", 15000);
        check(nsRaw.contains(" 200 ") && nsRaw.contains("本地响应🙂"), "offline non-stream failed");

        // 2. Protocol validation (must return 400, never silently drop!)
        String badTool = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"tools\":[{\"type\":\"code_interpreter\"}],\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}", 10000);
        check(badTool.contains(" 400 ") && badTool.contains("unsupported_tool_type"), "unsupported tool type not rejected: " + badTool);
        String badChoice = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"tools\":[{\"type\":\"function\",\"function\":{\"name\":\"a\"}}],\"tool_choice\":{\"type\":\"function\",\"function\":{\"name\":\"missing\"}},\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}", 10000);
        check(badChoice.contains(" 400 ") && badChoice.contains("invalid_input"), "undeclared tool_choice not rejected: " + badChoice);
        String badMedia = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"messages\":[{\"role\":\"user\",\"content\":[{\"type\":\"image_url\",\"image_url\":{\"url\":\"https://example.invalid/x.png\"}}]}]}", 10000);
        check(badMedia.contains(" 400 ") && badMedia.contains("unsupported_content_type"), "multimodal block not rejected: " + badMedia);

        // 3. Quota 429 & Truncation error terminal without [DONE]
        String quota = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"[ais-test:quota]\"}]}", 10000);
        check(quota.contains(" 429 "), "quota 429 failed");
        String trunc = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"[ais-test:truncate]\"}]}", 10000);
        check((trunc.contains("generation_failed") || trunc.contains("upstream_stream_interrupted")) && !trunc.contains("[DONE]"), "truncate terminal failed: " + trunc);

        // 4. Mid-stream cancel & recovery
        try (Socket conn = connect("/v1/chat/completions", key, "[ais-test:hold]")) {
            BufferedReader r = reader(conn);
            String line;
            do { line = r.readLine(); } while (line != null && !line.contains("本地"));
            check(line != null, "hold first delta missing");
            conn.setSoLinger(true, 0);
        }
        long recStart = SystemClock.elapsedRealtime();
        for (;;) {
            String rec = readRawOnline("/v1/chat/completions", key,
                "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"取消后恢复\"}]}", 10000);
            if (rec.contains(" 200 ") && rec.contains("[DONE]")) break;
            check(SystemClock.elapsedRealtime() - recStart < 2000, "cancel recovery timed out");
            SystemClock.sleep(25);
        }

        // 5. Diagnostics & v0.5.3 control RPC, queue, history, port rebind & Keystore v2 migration checks
        JSONObject diag = remoteDiagnostics(key);
        check("0.5.3".equals(diag.optString("version")), "diagnostics version mismatch");
        check("initialized".equals(diag.optString("spidermonkey")), "SpiderMonkey not initialized on device");
        check(!diag.toString().contains(key), "key leaked in diagnostics");

        JSONObject statusRpc = CompanionService.sendControlSync("service.status", null);
        check(statusRpc.optBoolean("ok"), "control RPC service.status failed");
        JSONObject errCat = CompanionService.sendControlSync("errors.catalog", null);
        check(errCat.optBoolean("ok") && errCat.optJSONArray("result").length() >= 21, "errors.catalog incomplete");
        JSONObject histRpc = CompanionService.sendControlSync("history.list", new JSONObject().put("limit", 20));
        check(histRpc.optBoolean("ok") && histRpc.optJSONArray("result").length() >= 1, "history.list empty");
        check(!histRpc.toString().contains("Android 0.5.2") && !histRpc.toString().contains("取消后恢复"), "prompt leaked into history");
        JSONObject proxyTest = CompanionService.sendControlSync("config.test_proxy",
            new JSONObject().put("proxy", new JSONObject().put("mode", "direct")));
        check(proxyTest.optBoolean("ok") && proxyTest.optJSONObject("result").optBoolean("ok"), "direct proxy test failed");

        // Live port rebind 41891 -> 41899 -> 41891
        JSONObject rebind1 = CompanionService.sendControlSync("config.update_port", new JSONObject().put("port", 41899));
        check(rebind1.optBoolean("ok") && rebind1.optJSONObject("result").optInt("listen_port") == 41899, "port rebind to 41899 failed");
        JSONObject rebindBad = CompanionService.sendControlSync("config.update_port", new JSONObject().put("port", 80));
        check(!rebindBad.optBoolean("ok"), "invalid port 80 accepted");
        JSONObject rebindBack = CompanionService.sendControlSync("config.update_port", new JSONObject().put("port", 41891));
        check(rebindBack.optBoolean("ok") && rebindBack.optJSONObject("result").optInt("listen_port") == 41891, "port rebind back to 41891 failed");

        java.util.List<ManagedAccountVault.AccountRecord> accounts = ManagedAccountVault.listAccounts(app);
        boolean v2Migrated = new File(app.getNoBackupFilesDir(), "accounts-v2.json").exists();

        JSONObject out = new JSONObject()
            .put("version", diag.optString("version"))
            .put("abi", diag.optString("abi"))
            .put("engine", diag.optString("engine"))
            .put("spidermonkey", diag.optString("spidermonkey"))
            .put("vaultPreserved", ManagedAccountVault.exists(app))
            .put("v2AccountsFile", v2Migrated)
            .put("accountCount", accounts.size())
            .put("accountStateAfterUpgrade", health != null ? health.optString("account_state") : "")
            .put("accountDeviceBound", health != null && health.optBoolean("account_device_bound"))
            .put("onlineModels", health != null ? health.optInt("online_models") : 0)
            .put("controlRpcAndPortRebind", "PASS")
            .put("protocolValidation", "PASS")
            .put("offlineAndCancelRecovery", "PASS");
        result.putString("deviceSmoke", out.toString());
    }

    private void testOnlineProtocol(Bundle result) throws Exception {
        String importedState = "none";
        if (cookieB64 != null && !cookieB64.isEmpty()) {
            byte[] raw = android.util.Base64.decode(cookieB64, android.util.Base64.DEFAULT);
            cookieB64 = "";
            try {
                importedState = managedResult(done -> CompanionService.importManagedAccount(app, ctx -> raw, done));
                result.putString("importedState", importedState);
            } finally {
                Arrays.fill(raw, (byte) 0);
            }
        } else if (cookieFile != null && !cookieFile.isEmpty()) {
            File cf = new File(cookieFile);
            if (cf.exists() && cf.canRead()) {
                byte[] raw = Files.readAllBytes(cf.toPath());
                cf.delete();
                try {
                    importedState = managedResult(done -> CompanionService.importManagedAccount(app, ctx -> raw, done));
                    result.putString("importedState", importedState);
                } finally {
                    Arrays.fill(raw, (byte) 0);
                }
            } else {
                importedState = "unreadable_or_missing:" + cf.exists() + "/" + cf.canRead();
                result.putString("importedState", importedState);
            }
        }
        // Ensure foreground service is running and wait for saved real Google account to reach online_ready.
        command(CompanionService.START);
        check(waitForHealth(true).contains("0.5.5"), "service did not report version 0.5.5");
        JSONObject health = null;
        long startWait = SystemClock.elapsedRealtime();
        long deadline = startWait + 95000;
        while (SystemClock.elapsedRealtime() < deadline) {
            health = parseBodyJson(readRawOnline("/health", null, null, 10000));
            String st = health.optString("account_state", "");
            if ("online_ready".equals(st) && health.optInt("online_models", 0) > 0) break;
            if ("expired".equals(st) || "restricted".equals(st)) {
                String diagDetail = "";
                try {
                    JSONObject d = remoteDiagnostics(PairingVault.getOrCreate(app));
                    diagDetail = " last_error=" + d.optString("last_error") + " last_error_code=" + d.optString("last_error_code")
                        + " account_device_bound=" + d.optBoolean("account_device_bound");
                } catch (Exception ignored) {}
                throw new IllegalStateException("online account not ready: state=" + st + " importedState=" + importedState + diagDetail);
            }
            if ("empty".equals(st) && SystemClock.elapsedRealtime() - startWait > 8000) {
                throw new IllegalStateException("online account stayed empty after 8s: vaultExists=" + ManagedAccountVault.exists(app) + " importedState=" + importedState);
            }
            SystemClock.sleep(1000);
        }
        check(health != null && "online_ready".equals(health.optString("account_state")), "timed out waiting for online_ready: " + health);
        result.putString("health", health.toString());

        String key = PairingVault.getOrCreate(app);
        JSONObject modelsResp = parseBodyJson(readRawOnline("/v1/models", key, null, 15000));
        JSONArray data = modelsResp.getJSONArray("data");
        java.util.List<String> googleModels = new java.util.ArrayList<>();
        for (int i = 0; i < data.length(); i++) {
            JSONObject item = data.getJSONObject(i);
            if ("google".equals(item.optString("owned_by"))) {
                googleModels.add(item.getString("id"));
            }
        }
        check(!googleModels.isEmpty(), "no live Google models discovered");
        result.putInt("googleModelCount", googleModels.size());
        result.putString("googleModels", String.join(",", googleModels));

        // Pick primary and secondary distinct live models from catalog (prefer callable fast + pro/thinking models).
        String[] preferred = new String[] {
            "gemini-3.8-flash", "gemini-flash-latest", "gemini-3-flash-preview",
            "gemini-3.1-pro-preview", "gemini-pro-latest", "gemini-3.5-flash-lite"
        };
        java.util.List<String> targets = new java.util.ArrayList<>();
        for (String p : preferred) {
            if (googleModels.contains(p)) targets.add(p);
        }
        if (targets.isEmpty()) targets.add(googleModels.get(0));
        // Probe for first callable model so a single PERMISSION_DENIED model does not abort the suite.
        String primary = targets.get(0);
        for (String cand : targets) {
            SystemClock.sleep(3000);
            String probeRaw = readRawOnline("/v1/chat/completions", key,
                "{\"model\":\"" + cand + "\",\"stream\":false,\"messages\":[{\"role\":\"user\",\"content\":\"回复OK\"}]}", 90000);
            if (probeRaw.contains(" 200 ")) {
                primary = cand;
                break;
            }
        }
        result.putString("primaryModel", primary);

        JSONObject summary = new JSONObject();

        // 1. Offline model still works alongside active online session.
        String offlineRaw = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"离线回归\"}]}", 15000);
        check(offlineRaw.contains(" 200 ") && offlineRaw.contains("响应🙂") && offlineRaw.contains("[DONE]"), "offline model broken during online session");
        summary.put("offlineRegression", "PASS");

        // 2a. Normal streaming chat expecting clean finish_reason="stop" with real usageMetadata.
        JSONObject chatReq = new JSONObject();
        chatReq.put("model", primary);
        chatReq.put("stream", true);
        chatReq.put("max_tokens", 1024);
        chatReq.put("stream_options", new JSONObject().put("include_usage", true));
        chatReq.put("messages", new JSONArray().put(new JSONObject().put("role", "user").put("content", "请用一句话回复：你好，我是酒馆测试。")));
        String streamChatRaw = readRawOnlinePaced("/v1/chat/completions", key, chatReq.toString(), 90000);
        JSONObject streamChatParsed = parseSSE(streamChatRaw);
        check(streamChatParsed.optBoolean("done"), "normal stream missing [DONE]: " + snippet(streamChatRaw));
        check(streamChatParsed.optString("content").length() > 0, "normal stream empty content");
        check("stop".equals(streamChatParsed.optString("finish_reason")), "normal stream expected finish_reason=stop, got " + streamChatParsed.optString("finish_reason"));
        summary.put("normalStream", new JSONObject()
            .put("model", primary)
            .put("finish_reason", streamChatParsed.optString("finish_reason"))
            .put("content_len", streamChatParsed.optString("content").length())
            .put("reasoning_len", streamChatParsed.optString("reasoning").length())
            .put("has_usage", streamChatParsed.has("usage"))
            .put("usage", streamChatParsed.optJSONObject("usage")));

        // 2b. Explicit length-truncation check (max_tokens=16 -> finish_reason="length").
        JSONObject truncReq = new JSONObject();
        truncReq.put("model", primary);
        truncReq.put("stream", true);
        truncReq.put("max_tokens", 16);
        truncReq.put("messages", new JSONArray().put(new JSONObject().put("role", "user").put("content", "请从1数到200，每个数字用逗号分隔，详细写出不要省略。")));
        String truncRaw = readRawOnlinePaced("/v1/chat/completions", key, truncReq.toString(), 90000);
        JSONObject truncParsed = parseSSE(truncRaw);
        check(truncParsed.optBoolean("done"), "length truncation stream missing [DONE]: " + snippet(truncRaw));
        check("length".equals(truncParsed.optString("finish_reason")), "expected finish_reason=length under max_tokens=16, got " + truncParsed.optString("finish_reason"));
        summary.put("lengthTruncationStream", new JSONObject()
            .put("model", primary)
            .put("max_tokens", 16)
            .put("finish_reason", truncParsed.optString("finish_reason"))
            .put("content_len", truncParsed.optString("content").length())
            .put("reasoning_len", truncParsed.optString("reasoning").length()));

        // 3. Forced & ST-style complex tool call (streaming) + multi-turn tool result round-trip!
        JSONObject tavernToolParams = new JSONObject()
            .put("type", "object")
            .put("properties", new JSONObject()
                .put("scene", new JSONObject().put("type", "string").put("description", "当前酒馆场景名"))
                .put("narrative", new JSONObject().put("type", "string").put("description", "一段完整的中文叙事正文，可包含引号与换行"))
                .put("mood", new JSONObject().put("type", "string").put("enum", new JSONArray().put("calm").put("tense").put("cheerful")))
                .put("tags", new JSONObject().put("type", "array").put("items", new JSONObject().put("type", "string"))))
            .put("required", new JSONArray().put("scene").put("narrative").put("mood"));
        JSONObject tavernTool = new JSONObject()
            .put("type", "function")
            .put("function", new JSONObject()
                .put("name", "render_tavern_scene")
                .put("description", "酒馆结构化回合渲染工具：所有剧情正文与状态更新必须通过本工具提交。")
                .put("parameters", tavernToolParams));

        JSONObject toolReq = new JSONObject()
            .put("model", primary)
            .put("stream", true)
            .put("stream_options", new JSONObject().put("include_usage", true))
            .put("tools", new JSONArray().put(tavernTool))
            .put("tool_choice", new JSONObject().put("type", "function").put("function", new JSONObject().put("name", "render_tavern_scene")))
            .put("messages", new JSONArray()
                .put(new JSONObject().put("role", "system").put("content", "你是酒馆主持人，必须调用 render_tavern_scene 提交回合。"))
                .put(new JSONObject().put("role", "user").put("content", "主角推开雨夜酒馆木门，请输出一段约80字中文描写并调用工具。")));

        String toolStreamRaw = readRawOnlinePaced("/v1/chat/completions", key, toolReq.toString(), 90000);
        JSONObject toolParsed = parseSSE(toolStreamRaw);
        JSONArray calls = toolParsed.optJSONArray("tool_calls");
        check(toolParsed.optBoolean("done"), "tool stream missing [DONE]: " + snippet(toolStreamRaw));
        check("tool_calls".equals(toolParsed.optString("finish_reason")), "expected finish_reason=tool_calls, got " + toolParsed.optString("finish_reason"));
        check(calls != null && calls.length() >= 1, "no tool calls received");
        JSONObject firstCall = calls.getJSONObject(0);
        String callId = firstCall.getString("id");
        String callName = firstCall.getJSONObject("function").getString("name");
        String callArgsStr = firstCall.getJSONObject("function").getString("arguments");
        check(callId.length() > 0 && "render_tavern_scene".equals(callName), "bad tool call id/name: " + firstCall);
        JSONObject parsedArgs = new JSONObject(callArgsStr);
        check(parsedArgs.optString("scene").length() > 0 && parsedArgs.optString("narrative").length() > 0, "invalid tool args JSON: " + callArgsStr);
        summary.put("tavernToolStream", new JSONObject()
            .put("model", primary)
            .put("call_id_nonempty", true)
            .put("name", callName)
            .put("args_valid_json", true)
            .put("args_len", callArgsStr.length())
            .put("has_signature", firstCall.has("extra_content"))
            .put("finish_reason", toolParsed.optString("finish_reason"))
            .put("usage", toolParsed.optJSONObject("usage")));

        // 4. Multi-turn tool result round-trip (client omits extra_content signature to verify server-side signature restoration!).
        JSONObject assistantTurn = new JSONObject()
            .put("role", "assistant")
            .put("content", JSONObject.NULL)
            .put("tool_calls", new JSONArray().put(new JSONObject()
                .put("id", callId)
                .put("type", "function")
                .put("function", new JSONObject().put("name", callName).put("arguments", callArgsStr))));
        JSONObject toolResultTurn = new JSONObject()
            .put("role", "tool")
            .put("tool_call_id", callId)
            .put("content", "{\"rendered\":true,\"secret_code\":\"TAVERN-9527\"}");
        JSONObject round2Req = new JSONObject()
            .put("model", primary)
            .put("stream", true)
            .put("tools", new JSONArray().put(tavernTool))
            .put("tool_choice", "none")
            .put("messages", new JSONArray()
                .put(new JSONObject().put("role", "system").put("content", "你是酒馆主持人，必须调用 render_tavern_scene 提交回合。"))
                .put(new JSONObject().put("role", "user").put("content", "主角推开雨夜酒馆木门，请输出一段约80字中文描写并调用工具。"))
                .put(assistantTurn)
                .put(toolResultTurn)
                .put(new JSONObject().put("role", "developer").put("content", "请直接用纯文本确认工具已成功渲染，并原样复述工具返回中的 secret_code。")));

        String round2Raw = readRawOnlinePaced("/v1/chat/completions", key, round2Req.toString(), 90000);
        JSONObject round2Parsed = parseSSE(round2Raw);
        check(round2Parsed.optBoolean("done"), "round2 missing [DONE]: " + snippet(round2Raw));
        check("stop".equals(round2Parsed.optString("finish_reason")), "round2 expected stop, got " + round2Parsed.optString("finish_reason"));
        check(round2Parsed.optString("content").contains("TAVERN-9527"), "round2 did not observe tool result secret_code");
        summary.put("multiTurnToolResult", new JSONObject()
            .put("model", primary)
            .put("observed_tool_result", true)
            .put("finish_reason", round2Parsed.optString("finish_reason")));

        // 5. Structured Output: json_schema (non-streaming) with $defs/$ref + usage check.
        JSONObject schemaReq = new JSONObject()
            .put("model", primary)
            .put("stream", false)
            .put("response_format", new JSONObject()
                .put("type", "json_schema")
                .put("json_schema", new JSONObject()
                    .put("name", "npc_card")
                    .put("strict", true)
                    .put("schema", new JSONObject()
                        .put("type", "object")
                        .put("$defs", new JSONObject().put("Stat", new JSONObject()
                            .put("type", "object")
                            .put("properties", new JSONObject().put("hp", new JSONObject().put("type", "integer")).put("mp", new JSONObject().put("type", "integer")))
                            .put("required", new JSONArray().put("hp").put("mp"))))
                        .put("properties", new JSONObject()
                            .put("name", new JSONObject().put("type", "string"))
                            .put("stats", new JSONObject().put("$ref", "#/$defs/Stat")))
                        .put("required", new JSONArray().put("name").put("stats")))))
            .put("messages", new JSONArray().put(new JSONObject().put("role", "user").put("content", "生成一个酒馆老板娘的数值卡。")));
        String schemaRaw = readRawOnlinePaced("/v1/chat/completions", key, schemaReq.toString(), 90000);
        JSONObject schemaResp = parseBodyJson(schemaRaw);
        String schemaContent = schemaResp.getJSONArray("choices").getJSONObject(0).getJSONObject("message").getString("content");
        JSONObject npc = new JSONObject(schemaContent);
        check(npc.optString("name").length() > 0 && npc.getJSONObject("stats").has("hp"), "structured output failed schema: " + schemaContent);
        summary.put("structuredJsonSchema", new JSONObject()
            .put("model", primary)
            .put("valid", true)
            .put("has_usage", schemaResp.has("usage"))
            .put("usage", schemaResp.optJSONObject("usage")));

        // 6. Legacy functions + function_call (non-streaming).
        JSONObject legacyReq = new JSONObject()
            .put("model", primary)
            .put("stream", false)
            .put("functions", new JSONArray().put(new JSONObject()
                .put("name", "roll_d20")
                .put("description", "投掷二十面骰")
                .put("parameters", new JSONObject()
                    .put("type", "object")
                    .put("properties", new JSONObject().put("reason", new JSONObject().put("type", "string")))
                    .put("required", new JSONArray().put("reason")))))
            .put("function_call", new JSONObject().put("name", "roll_d20"))
            .put("messages", new JSONArray().put(new JSONObject().put("role", "user").put("content", "检定潜行")));
        String legacyRaw = readRawOnlinePaced("/v1/chat/completions", key, legacyReq.toString(), 90000);
        JSONObject legacyResp = parseBodyJson(legacyRaw);
        JSONObject legacyChoice = legacyResp.getJSONArray("choices").getJSONObject(0);
        JSONObject legacyFc = legacyChoice.getJSONObject("message").getJSONObject("function_call");
        check("function_call".equals(legacyChoice.optString("finish_reason")) && "roll_d20".equals(legacyFc.optString("name")),
            "legacy function_call failed: " + legacyResp);
        summary.put("legacyFunctionCall", new JSONObject().put("model", primary).put("ok", true));

        // 7. Cross-model verification on additional live models (up to 3 total models).
        JSONArray extraModels = new JSONArray();
        for (int i = 0; i < targets.size() && extraModels.length() < 2; i++) {
            String m = targets.get(i);
            if (m.equals(primary)) continue;
            SystemClock.sleep(5000);
            JSONObject probe = new JSONObject().put("model", m);
            try {
                JSONObject mReq = new JSONObject()
                    .put("model", m)
                    .put("stream", false)
                    .put("tools", new JSONArray().put(new JSONObject()
                        .put("type", "function")
                        .put("function", new JSONObject()
                            .put("name", "ping_tool")
                            .put("description", "Return pong")
                            .put("parameters", new JSONObject()
                                .put("type", "object")
                                .put("properties", new JSONObject().put("note", new JSONObject().put("type", "string")))
                                .put("required", new JSONArray().put("note"))))))
                    .put("tool_choice", new JSONObject().put("type", "function").put("function", new JSONObject().put("name", "ping_tool")))
                    .put("messages", new JSONArray().put(new JSONObject().put("role", "user").put("content", "请调用 ping_tool")));
                String mRaw = readRawOnline("/v1/chat/completions", key, mReq.toString(), 90000);
                JSONObject mResp = parseBodyJson(mRaw);
                if (mResp.has("choices")) {
                    JSONObject ch = mResp.getJSONArray("choices").getJSONObject(0);
                    JSONObject msg = ch.getJSONObject("message");
                    probe.put("status", "PASS");
                    probe.put("finish_reason", ch.optString("finish_reason"));
                    probe.put("tool_calls", msg.has("tool_calls") ? msg.getJSONArray("tool_calls").length() : 0);
                    probe.put("has_reasoning", msg.optString("reasoning_content").length() > 0);
                    probe.put("has_usage", mResp.has("usage"));
                } else {
                    probe.put("status", "ERROR");
                    probe.put("error", mResp.optJSONObject("error"));
                }
            } catch (Exception ex) {
                probe.put("status", "EXCEPTION");
                probe.put("detail", ex.getClass().getSimpleName());
            }
            extraModels.put(probe);
        }
        summary.put("crossModelToolChecks", extraModels);

        // 8. Final sanitized diagnostics snapshot.
        JSONObject diag = remoteDiagnostics(key);
        JSONObject diagEnv = diag.optJSONObject("account_environment");
        check(diagEnv != null && diagEnv.optString("timezone").length() > 0 && !"UTC".equalsIgnoreCase(diagEnv.optString("timezone")),
            "online diagnostics missing non-UTC account_environment: " + diagEnv);
        summary.put("diagnostics", new JSONObject()
            .put("version", diag.optString("version"))
            .put("mode", diag.optString("mode"))
            .put("account_state", diag.optString("account_state"))
            .put("account_environment", diagEnv)
            .put("last_usage_source", diag.optString("last_usage_source"))
            .put("last_schema_mode", diag.optString("last_schema_mode"))
            .put("successful", diag.optLong("successful"))
            .put("failed", diag.optLong("failed")));

        result.putString("onlineProtocolSummary", summary.toString());
    }

    private static String snippet(String raw) {
        if (raw == null) return "null";
        String clean = raw.replace('\r', ' ').replace('\n', ' ').trim();
        return clean.length() <= 260 ? clean : clean.substring(0, 260);
    }

    private static String readRawOnlinePaced(String path, String key, String jsonBody, int timeoutMs) throws IOException {
        String raw = "";
        for (int attempt = 0; attempt < 3; attempt++) {
            SystemClock.sleep(attempt == 0 ? 5000 : 8000);
            raw = readRawOnline(path, key, jsonBody, timeoutMs);
            if (!raw.contains("model_permission_denied")) {
                return raw;
            }
        }
        return raw;
    }

    private static String readRawOnline(String path, String key, String jsonBody, int timeoutMs) throws IOException {
        byte[] request = jsonBody == null ? null : jsonBody.getBytes(StandardCharsets.UTF_8);
        Socket socket = new Socket();
        try {
            socket.connect(new InetSocketAddress("127.0.0.1", 41891), 5000);
            socket.setSoTimeout(timeoutMs);
            String auth = key == null ? "" : "Authorization: Bearer " + key + "\r\n";
            String headers = (request == null ? "GET " : "POST ") + path + " HTTP/1.1\r\n"
                + "Host: 127.0.0.1:41891\r\nConnection: close\r\n" + auth
                + "Content-Type: application/json\r\nContent-Length: " + (request == null ? 0 : request.length) + "\r\n\r\n";
            OutputStream output = socket.getOutputStream();
            output.write(headers.getBytes(StandardCharsets.US_ASCII));
            if (request != null) output.write(request);
            output.flush();
            try (BufferedReader reader = reader(socket)) {
                StringBuilder data = new StringBuilder();
                for (String line; (line = reader.readLine()) != null; ) data.append(line).append('\n');
                return data.toString();
            }
        } finally {
            socket.close();
        }
    }

    private static JSONObject parseBodyJson(String raw) throws Exception {
        int sep = raw.indexOf("\n\n");
        String body = sep >= 0 ? raw.substring(sep + 2).trim() : raw.trim();
        int start = body.indexOf('{');
        int end = body.lastIndexOf('}');
        check(start >= 0 && end > start, "HTTP response missing JSON body: " + raw.substring(0, Math.min(raw.length(), 240)));
        return new JSONObject(body.substring(start, end + 1));
    }

    private static JSONObject parseSSE(String raw) throws Exception {
        StringBuilder content = new StringBuilder();
        StringBuilder reasoning = new StringBuilder();
        java.util.Map<Integer, JSONObject> calls = new java.util.TreeMap<>();
        String finishReason = "";
        boolean done = false;
        JSONObject usage = null;
        for (String line : raw.split("\n")) {
            if (!line.startsWith("data: ")) continue;
            String payload = line.substring(6).trim();
            if ("[DONE]".equals(payload)) {
                done = true;
                continue;
            }
            JSONObject obj = new JSONObject(payload);
            if (obj.has("usage") && !obj.isNull("usage")) {
                usage = obj.getJSONObject("usage");
            }
            JSONArray choices = obj.optJSONArray("choices");
            if (choices == null || choices.length() == 0) continue;
            JSONObject choice = choices.getJSONObject(0);
            if (!choice.isNull("finish_reason") && choice.optString("finish_reason").length() > 0) {
                finishReason = choice.getString("finish_reason");
            }
            JSONObject delta = choice.optJSONObject("delta");
            if (delta == null) continue;
            if (delta.has("content") && !delta.isNull("content")) content.append(delta.getString("content"));
            if (delta.has("reasoning_content") && !delta.isNull("reasoning_content")) reasoning.append(delta.getString("reasoning_content"));
            JSONArray tcs = delta.optJSONArray("tool_calls");
            if (tcs != null) {
                for (int i = 0; i < tcs.length(); i++) {
                    JSONObject td = tcs.getJSONObject(i);
                    int idx = td.optInt("index", i);
                    JSONObject acc = calls.get(idx);
                    if (acc == null) {
                        acc = new JSONObject().put("id", "").put("type", "function")
                            .put("function", new JSONObject().put("name", "").put("arguments", ""));
                        calls.put(idx, acc);
                    }
                    if (td.optString("id").length() > 0) acc.put("id", td.getString("id"));
                    if (td.has("extra_content")) acc.put("extra_content", td.getJSONObject("extra_content"));
                    JSONObject fn = td.optJSONObject("function");
                    if (fn != null) {
                        JSONObject accFn = acc.getJSONObject("function");
                        if (fn.optString("name").length() > 0) accFn.put("name", fn.getString("name"));
                        if (fn.has("arguments") && !fn.isNull("arguments")) {
                            accFn.put("arguments", accFn.getString("arguments") + fn.getString("arguments"));
                        }
                    }
                }
            }
        }
        JSONArray callList = new JSONArray();
        for (JSONObject c : calls.values()) callList.put(c);
        JSONObject out = new JSONObject()
            .put("done", done)
            .put("finish_reason", finishReason)
            .put("content", content.toString())
            .put("reasoning", reasoning.toString())
            .put("tool_calls", callList);
        if (usage != null) out.put("usage", usage);
        return out;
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

    private void testV054Stability(Bundle result) throws Exception {
        JSONObject summary = new JSONObject();
        startActivitySync(new Intent(app, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK));
        command(CompanionService.START);
        check(waitForHealth(true).contains("ais-companion"), "service failed to start");

        // 1. Idempotent duplicate START must preserve running service without disruption.
        command(CompanionService.START);
        command(CompanionService.START);
        SystemClock.sleep(300);
        check(waitForHealth(true).contains("\"service_state\":\"running\"") || waitForHealth(true).contains("ais-companion"),
            "service broken after duplicate START");
        summary.put("idempotentStart", true);

        // 2. Layered health check must never claim upstream_verified_live=true.
        JSONObject healthReply = sendCtrl("service.health_check", new JSONObject().put("probe_network", false));
        check(healthReply.optBoolean("ok"), "service.health_check failed: " + healthReply);
        JSONObject h = healthReply.getJSONObject("result");
        check("ok".equals(h.optString("local_listener")), "local_listener not ok: " + h);
        check("ok".equals(h.optString("go_core")) || "recovering".equals(h.optString("go_core")), "go_core unexpected: " + h);
        check("ok".equals(h.optString("control_channel")), "control_channel not ok: " + h);
        check(!h.optBoolean("upstream_verified_live", true), "local health must not claim upstream_verified_live");
        summary.put("healthCheck", h);

        // 3. JNI concurrent control stress (6 threads x 10 ops = 60 concurrent calls).
        final int threads = 6;
        final int perThread = 10;
        final CountDownLatch latch = new CountDownLatch(threads);
        final AtomicReference<Throwable> jniErr = new AtomicReference<>();
        for (int t = 0; t < threads; t++) {
            final int tid = t;
            new Thread(() -> {
                try {
                    for (int i = 0; i < perThread; i++) {
                        JSONObject r1 = CompanionService.sendControlSync("service.status", null);
                        if (!r1.optBoolean("ok")) throw new AssertionError("service.status failed: " + r1);
                        JSONObject r2 = CompanionService.sendControlSync("events.status", null);
                        if (!r2.optBoolean("ok")) throw new AssertionError("events.status failed: " + r2);
                        if ((tid + i) % 3 == 0) {
                            JSONObject r3 = CompanionService.sendControlSync("queue.status", null);
                            if (!r3.optBoolean("ok")) throw new AssertionError("queue.status failed: " + r3);
                        }
                    }
                } catch (Throwable ex) {
                    jniErr.compareAndSet(null, ex);
                } finally {
                    latch.countDown();
                }
            }, "jni-stress-" + t).start();
        }
        check(latch.await(20, TimeUnit.SECONDS), "JNI concurrent control timed out (possible deadlock)");
        if (jniErr.get() != null) throw new AssertionError("JNI concurrent control failed", jniErr.get());
        summary.put("jniConcurrentOps", threads * perThread * 2);

        // 4. Debounced network offline -> online recovery check via control RPC.
        JSONObject netOff = sendCtrl("network.changed", new JSONObject().put("available", false).put("reason", "probe_offline"));
        check(netOff.optBoolean("ok"), "network.changed offline failed");
        SystemClock.sleep(150);
        JSONObject netOn = sendCtrl("network.changed", new JSONObject().put("available", true).put("reason", "probe_online"));
        check(netOn.optBoolean("ok"), "network.changed online failed");
        SystemClock.sleep(800);
        summary.put("networkRecoveryTrigger", netOn.optJSONObject("result"));

        // 5. Event stream status & update status check.
        JSONObject evtStatus = sendCtrl("events.status", null);
        check(evtStatus.optBoolean("ok") && evtStatus.getJSONObject("result").optLong("latest_seq", 0) > 0,
            "events.status invalid: " + evtStatus);
        summary.put("eventsStatus", evtStatus.getJSONObject("result"));

        JSONObject updStatus = sendCtrl("update.status", null);
        check(updStatus.optBoolean("ok") && "0.5.5".equals(updStatus.getJSONObject("result").optString("current_version")),
            "update.status version mismatch: " + updStatus);
        summary.put("updateStatus", updStatus.getJSONObject("result"));

        // 6. APK validator negative checks (missing file + self APK downgrade rejection).
        JSONObject badApk = UpdateApkValidator.validateApk(app, "/nonexistent/fake.apk", "");
        check(!badApk.optBoolean("ok") && "update_verify_failed".equals(badApk.optString("error_code")),
            "expected missing APK rejection: " + badApk);
        String selfApk = app.getApplicationInfo().sourceDir;
        JSONObject selfCheck = UpdateApkValidator.validateApk(app, selfApk, "");
        check(!selfCheck.optBoolean("ok") && "update_verify_failed".equals(selfCheck.optString("error_code")),
            "expected same/lower versionCode rejection: " + selfCheck);
        summary.put("apkValidatorNegativeChecks", "PASS");

        // 7. Resource & WakeLock verification (idle WakeLock must be inactive).
        JSONObject diag = fetchDiagnostics();
        check(diag != null, "diagnostics null");
        check(!diag.optBoolean("android_wakelock_active", true), "WakeLock must not remain held while idle");
        summary.put("resources", new JSONObject()
            .put("pss_kib", diag.optLong("android_process_pss_kib"))
            .put("java_heap_kib", diag.optLong("android_java_heap_used_kib"))
            .put("native_heap_kib", diag.optLong("android_native_heap_kib"))
            .put("threads", diag.optInt("android_thread_count"))
            .put("fds", diag.optInt("android_fd_count"))
            .put("wakelock_active", diag.optBoolean("android_wakelock_active"))
            .put("wakelock_acquires", diag.optInt("android_wakelock_acquires")));

        // 8. Offline generation still healthy after all stress/recovery checks.
        String key = PairingVault.getOrCreate(app);
        String offlineRaw = readRawOnline("/v1/chat/completions", key,
            "{\"model\":\"ais-offline\",\"stream\":true,\"messages\":[{\"role\":\"user\",\"content\":\"v054稳定性检查\"}]}", 15000);
        check(offlineRaw.contains(" 200 ") && offlineRaw.contains("[DONE]"), "offline check failed after stability test");
        summary.put("postRecoveryOfflineChat", "PASS");
        result.putString("v054Stability", summary.toString());
    }

    private JSONObject fetchDiagnostics() throws Exception {
        CountDownLatch latch = new CountDownLatch(1);
        AtomicReference<JSONObject> ref = new AtomicReference<>();
        CompanionService.diagnostics(app, r -> { ref.set(r); latch.countDown(); });
        check(latch.await(10, TimeUnit.SECONDS), "diagnostics timed out");
        return ref.get();
    }

    private JSONObject sendCtrl(String method, JSONObject params) throws Exception {
        CountDownLatch latch = new CountDownLatch(1);
        AtomicReference<JSONObject> ref = new AtomicReference<>();
        CompanionService.sendControl(method, params, r -> { ref.set(r); latch.countDown(); });
        check(latch.await(10, TimeUnit.SECONDS), "control RPC timed out: " + method);
        return ref.get();
    }
}
