package app.ais.local.companion;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Insets;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.os.SystemClock;
import android.text.InputFilter;
import android.text.InputType;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import java.nio.charset.StandardCharsets;
import java.text.DateFormat;
import java.util.Date;
import org.json.JSONException;
import org.json.JSONObject;

public final class MainActivity extends Activity {
    private static final String PROBE = "Mag 接收侧夹具";
    private static final int NOTIFICATIONS = 1;
    private static final int EXPORT = 2;
    private static final int IMPORT_ACCOUNT = 3;
    private TextView statusView;
    private TextView endpointView;
    private TextView accountView;
    private Button startButton;
    private Button stopButton;
    private Button signInButton;
    private Button clearAccountButton;
    private TextView managedView;
    private Button importAccountFile, pasteAccount, refreshManaged, clearManaged;
    private boolean managedBusy;
    private boolean resumed;
    private static int copyVersion;
    private static long pairingCopiedAt;
    private static boolean pendingClipboardClear;
    private String pendingReport;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Runnable showStatus = this::updateServiceStatus;
    private final Runnable checkExpiry = () -> account(CompanionService.AccountAction.READ);
    private final Runnable checkManaged = this::refreshManagedAccount;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        if (state != null) pendingReport = state.getString("report");
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        int margin = dp(24);
        content.setPadding(margin, margin, margin, margin);
        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.addView(content);
        scroll.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
                view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            } else {
                view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(),
                    insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            }
            return Build.VERSION.SDK_INT >= 30 ? WindowInsets.CONSUMED : insets.consumeSystemWindowInsets();
        });
        setContentView(scroll);
        addText(content, "AIS 本地伴侣", 28);
        addText(content, installedVersion() + " 完整在线版 · " + PROBE, 16);
        addText(content, "本机账户（多账户管理）", 20);
        managedView = addText(content, "正在读取账户状态…", 16);
        addButton(content, "打开 Google AI Studio", this::openGoogleAiStudio);
        importAccountFile = addButton(content, "导入会话文件", this::pickAccountFile);
        pasteAccount = addButton(content, "输入 Cookie", this::pasteAccount);
        addButton(content, "切换 / 管理账户", this::manageAccountsDialog);
        refreshManaged = addButton(content, "验证 / 刷新模型", this::verifyManaged);
        clearManaged = addButton(content, "退出并清除本机账户", this::clearManaged);
        addText(content, "测试账户", 20);
        accountView = addText(content, "正在读取测试账户状态…", 16);
        addText(content, "测试会话保存在此设备。离线服务可独立运行。", 15);
        signInButton = addButton(content, "登录本地测试账户", () -> account(CompanionService.AccountAction.SIGN_IN));
        clearAccountButton = addButton(content, "退出并清除认证数据", () -> {
            new AlertDialog.Builder(this).setTitle("清除测试账户？")
                .setMessage("此设备上的测试会话将失效。")
                .setNegativeButton("取消", null)
                .setPositiveButton("退出并清除", (dialog, which) -> account(CompanionService.AccountAction.CLEAR))
                .show();
        });
        addText(content, "本机服务", 20);
        statusView = addText(content, "", 17);
        startButton = addButton(content, "启动服务", this::requestStart);
        stopButton = addButton(content, "停止服务", () -> command(CompanionService.STOP));
        addText(content, "连接酒馆", 20);
        endpointView = addText(content, CompanionService.currentEndpoint(this), 16);
        endpointView.setTextIsSelectable(true);
        addText(content, "在 SillyTavern 或 TauriTavern 选择 Custom (OpenAI-compatible)，填入地址和配对密钥，刷新后选择真实 Gemini 模型（离线测试可选 ais-offline）。", 15);
        addButton(content, "复制 API 地址", () -> {
            copyToClipboard("AIS 本地端点", CompanionService.currentEndpoint(this), false);
            toast("已复制 API 地址");
        });
        addButton(content, "修改监听端口 / 代理配置", this::openNetworkConfigDialog);
        addButton(content, "复制配对密钥", () -> {
            try {
                copyToClipboard("AIS 配对密钥", PairingVault.getOrCreate(this), true);
                toast("已复制配对密钥");
            } catch (Exception e) {
                toast("无法读取密钥。请先重置配对密钥。");
            }
        });
        addButton(content, "删除配对密钥并停止", () -> {
            new AlertDialog.Builder(this).setTitle("撤销现有的酒馆配对？")
                .setMessage("下次连接需在酒馆中填写新的配对密钥。")
                .setNegativeButton("取消", null)
                .setPositiveButton("撤销配对", (dialog, which) -> {
                    clearPairingClipboard();
                    command(CompanionService.FORGET);
                }).show();
        });
        addText(content, "诊断", 20);
        addButton(content, "查看诊断", () -> diagnostics(false));
        addButton(content, "导出脱敏诊断", () -> diagnostics(true));
    }

    private void openGoogleAiStudio() {
        Intent browser = new Intent(Intent.ACTION_VIEW, Uri.parse("https://aistudio.google.com/"));
        browser.addCategory(Intent.CATEGORY_BROWSABLE);
        try {
            startActivity(browser);
        } catch (android.content.ActivityNotFoundException | SecurityException e) {
            toast("无法打开浏览器。请在浏览器中访问 aistudio.google.com。");
        }
    }

    @Override public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (request == NOTIFICATIONS) command(CompanionService.START);
    }

    private String installedVersion() {
        try {
            return getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
        } catch (PackageManager.NameNotFoundException e) {
            return "";
        }
    }

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        CompanionService.listen(showStatus);
        updateServiceStatus();
        if ("stopped".equals(CompanionService.state) && CompanionService.wasRunning(this) &&
                getSharedPreferences("companion-service", MODE_PRIVATE).getBoolean("boot_recovery_deferred", false)) {
            command(CompanionService.START);
        }
        account(CompanionService.AccountAction.READ);
        flushPendingClipboardClear();
    }

    @Override public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus) flushPendingClipboardClear();
    }

    @Override protected void onPause() {
        resumed = false;
        CompanionService.unlisten(showStatus);
        handler.removeCallbacks(checkExpiry);
        handler.removeCallbacks(checkManaged);
        super.onPause();
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        if (pendingReport != null) state.putString("report", pendingReport);
    }

    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (request == IMPORT_ACCOUNT) {
            if (result == RESULT_OK && data != null && data.getData() != null) {
                Uri uri = data.getData();
                importManaged(app -> ManagedAccountVault.readBounded(app.getContentResolver().openInputStream(uri), ManagedAccountVault.MAX_BYTES));
            }
            return;
        }
        if (request != EXPORT) return;
        String report = pendingReport;
        pendingReport = null;
        if (result != RESULT_OK || data == null || report == null) return;
        Uri destination = data.getData();
        if (destination != null) CompanionService.saveDiagnostics(this, destination, report,
            saved -> toast(saved ? "已导出诊断报告" : "文件保存失败，请重试。"));
    }

    private void requestStart() {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED &&
            !getPreferences(MODE_PRIVATE).getBoolean("notification_prompted", false)) {
            getPreferences(MODE_PRIVATE).edit().putBoolean("notification_prompted", true).apply();
            requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, NOTIFICATIONS);
            return;
        }
        command(CompanionService.START);
    }

    private void updateServiceStatus() {
        String state = CompanionService.state;
        boolean busy = "starting".equals(state) || "stopping".equals(state);
        boolean running = CompanionService.isRunningLikeState(state);
        if ("stopped".equals(state) && CompanionService.wasRunning(this)) {
            statusView.setText("上次服务已结束。点击启动可恢复连接。");
        } else {
            statusView.setText(CompanionService.status);
        }
        startButton.setEnabled(!busy && !running);
        stopButton.setEnabled(running || "starting".equals(state));
        refreshManagedAccount();
    }

    private void pickAccountFile() {
        Intent picker = new Intent(Intent.ACTION_GET_CONTENT).setType("*/*")
            .addCategory(Intent.CATEGORY_OPENABLE).putExtra(Intent.EXTRA_LOCAL_ONLY, true);
        try { startActivityForResult(picker, IMPORT_ACCOUNT); }
        catch (android.content.ActivityNotFoundException e) { toast("无法打开本机文件选择器。"); }
    }

    private void pasteAccount() {
        EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        input.setImeOptions(EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        input.setSaveEnabled(false);
        input.setFilters(new InputFilter[] {new InputFilter.LengthFilter(ManagedAccountVault.MAX_BYTES)});
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle("输入自己的 Cookie")
            .setMessage("凭据仅保存在本机加密存储，启动服务后直连 Google AI Studio 验证。")
            .setView(input).setNegativeButton("取消", null)
            .setPositiveButton("导入", (ignored, which) -> {
                byte[] bytes = input.getText().toString().getBytes(StandardCharsets.UTF_8);
                input.getText().clear();
                importManaged(app -> bytes, () -> java.util.Arrays.fill(bytes, (byte) 0));
            }).create();
        dialog.setOnDismissListener(d -> input.getText().clear());
        if (dialog.getWindow() != null) dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.show();
    }

    private void importManaged(CompanionService.AccountInput input) {
        importManaged(input, () -> {});
    }

    private void importManaged(CompanionService.AccountInput input, Runnable discard) {
        if (ManagedAccountVault.getActiveAccount(this) == null) {
            importManaged(input, false);
            return;
        }
        boolean[] submitted = {false};
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle("导入账户")
            .setMessage("添加新账户，或更新当前活动账户的凭据。")
            .setPositiveButton("添加账户", (d, w) -> {
                submitted[0] = true;
                importManaged(input, true);
            })
            .setNeutralButton("更新当前账户", (d, w) -> {
                submitted[0] = true;
                importManaged(input, false);
            })
            .setNegativeButton("取消", null)
            .create();
        dialog.setOnDismissListener(d -> { if (!submitted[0]) discard.run(); });
        dialog.show();
    }

    private void importManaged(CompanionService.AccountInput input, boolean addAsNew) {
        setManagedBusy(true);
        CompanionService.importManagedAccount(this, null, addAsNew, input, result -> {
            setManagedBusy(false);
            if (resumed) {
                boolean deviceBoundNotice = result != null && result.endsWith(":bound");
                String state = deviceBoundNotice ? result.substring(0, result.length() - ":bound".length()) : result;
                switch (state) {
                    case "invalid": toast("无法识别会话格式、缺少所需 Google Cookie，或文件超过 256 KiB。"); break;
                    case "unsupported": toast("当前构建不支持此会话类型（如外部浏览器自动续签扩展）。"); break;
                    case "expired": toast("此虚拟会话已失效。"); break;
                    case "unavailable": toast("无法读取、保存或恢复本机账户。"); break;
                }
                if (deviceBoundNotice && !isFinishing() && !isDestroyed()) {
                    new AlertDialog.Builder(this).setTitle("已导入设备绑定会话")
                        .setMessage("检测到此 Cookie 含设备绑定字段（__Secure-1PSIDRTS），已放行并继续验证。\n\n该会话绑定原浏览器设备，通常约 2 小时后可能失效，失效后重新导出导入即可；如需更长有效期，建议改用 Firefox 或无痕窗口重新登录 Google AI Studio 后导出。")
                        .setPositiveButton("知道了", null)
                        .show();
                }
                refreshManagedAccount();
            }
        });
    }

    private void verifyManaged() {
        if (!CompanionService.isRunningLikeState(CompanionService.state)) {
            toast("请先启动本机服务。");
            return;
        }
        setManagedBusy(true);
        CompanionService.refreshManagedAccount(this, result -> {
            setManagedBusy(false);
            if (resumed) showManagedAccount(result);
        });
    }

    private void manageAccountsDialog() {
        java.util.List<ManagedAccountVault.AccountRecord> list = ManagedAccountVault.listAccounts(this);
        if (list.isEmpty()) {
            toast("尚未导入任何账户。");
            return;
        }
        String[] labels = new String[list.size()];
        for (int i = 0; i < list.size(); i++) {
            ManagedAccountVault.AccountRecord rec = list.get(i);
            labels[i] = (rec.active ? "★ " : "") + rec.displayName + " (" + rec.state + ")";
        }
        new AlertDialog.Builder(this).setTitle("选择活动账户")
            .setItems(labels, (d, idx) -> {
                ManagedAccountVault.AccountRecord selected = list.get(idx);
                if (!selected.active) {
                    CompanionService.switchManagedAccount(this, selected.id, false, reply -> {
                        if (isFinishing() || isDestroyed()) return;
                        if (reply != null && !reply.optBoolean("ok") && "busy".equals(reply.optString("error_code"))) {
                            new AlertDialog.Builder(this).setTitle("账户忙碌")
                                .setMessage("当前账户仍有进行中或排队中的请求，是否取消并切换？")
                                .setNegativeButton("取消", null)
                                .setPositiveButton("取消并切换", (d2, w2) ->
                                    CompanionService.switchManagedAccount(this, selected.id, true, r2 -> refreshManagedAccount()))
                                .show();
                        } else {
                            refreshManagedAccount();
                        }
                    });
                }
            })
            .setNegativeButton("关闭", null)
            .show();
    }

    private void openNetworkConfigDialog() {
        ConfigVault.ServiceConfig svcCfg = ConfigVault.loadServiceConfig(this);
        ConfigVault.ProxySettings proxyCfg = ConfigVault.loadProxy(this);
        LinearLayout panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        int pad = dp(16);
        panel.setPadding(pad, pad, pad, pad);
        EditText portEdit = new EditText(this);
        portEdit.setHint("监听端口 (1024-65535)");
        portEdit.setInputType(InputType.TYPE_CLASS_NUMBER);
        portEdit.setText(String.valueOf(svcCfg.listenPort));
        EditText modeEdit = new EditText(this);
        modeEdit.setHint("代理模式: system / direct / http / socks5");
        modeEdit.setText(proxyCfg.mode);
        EditText hostEdit = new EditText(this);
        hostEdit.setHint("代理主机 (如 127.0.0.1)");
        hostEdit.setText(proxyCfg.host);
        EditText proxyPortEdit = new EditText(this);
        proxyPortEdit.setHint("代理端口");
        proxyPortEdit.setInputType(InputType.TYPE_CLASS_NUMBER);
        if (proxyCfg.port > 0) proxyPortEdit.setText(String.valueOf(proxyCfg.port));
        panel.addView(portEdit);
        panel.addView(modeEdit);
        panel.addView(hostEdit);
        panel.addView(proxyPortEdit);
        new AlertDialog.Builder(this).setTitle("监听端口与代理配置")
            .setView(panel)
            .setNegativeButton("取消", null)
            .setPositiveButton("保存", (d, w) -> {
                try {
                    int nextPort = Integer.parseInt(portEdit.getText().toString().trim());
                    if (nextPort != svcCfg.listenPort) {
                        CompanionService.updateListenPort(this, nextPort, reply -> {
                            if (reply != null && reply.optBoolean("ok")) {
                                endpointView.setText(CompanionService.currentEndpoint(this));
                                toast("端口已更新为 " + nextPort + "，请在酒馆同步更新 API 地址。");
                            } else {
                                toast("端口更新失败（可能被占用），已保留原端口。");
                            }
                        });
                    }
                    ConfigVault.ProxySettings nextProxy = new ConfigVault.ProxySettings();
                    nextProxy.mode = modeEdit.getText().toString().trim();
                    if (nextProxy.mode.isEmpty()) nextProxy.mode = "system";
                    nextProxy.scheme = nextProxy.mode.equalsIgnoreCase(proxyCfg.mode) ? proxyCfg.scheme : "";
                    if ("http".equalsIgnoreCase(nextProxy.mode) || "socks5".equalsIgnoreCase(nextProxy.mode)) {
                        nextProxy.username = proxyCfg.username;
                        nextProxy.password = proxyCfg.password;
                    }
                    nextProxy.host = hostEdit.getText().toString().trim();
                    String pp = proxyPortEdit.getText().toString().trim();
                    nextProxy.port = pp.isEmpty() ? 0 : Integer.parseInt(pp);
                    if (nextProxy.mode.equalsIgnoreCase(proxyCfg.mode) && nextProxy.host.equals(proxyCfg.host) &&
                            nextProxy.port == proxyCfg.port && nextProxy.username.equals(proxyCfg.username) &&
                            nextProxy.password.equals(proxyCfg.password)) return;
                    CompanionService.updateProxyConfig(this, nextProxy, false, reply -> {
                        if (reply != null && !reply.optBoolean("ok")) {
                            toast("代理配置无效，未应用。");
                        }
                    });
                } catch (NumberFormatException e) {
                    toast("端口号格式无效。");
                }
            }).show();
    }

    private void clearManaged() {
        new AlertDialog.Builder(this).setTitle("退出并清除本机账户？")
            .setMessage("原始导入文件仍由你管理。")
            .setNegativeButton("取消", null).setPositiveButton("退出并清除", (dialog, which) -> {
                setManagedBusy(true);
                CompanionService.clearManagedAccount(this, result -> {
                    setManagedBusy(false);
                    if (resumed) showManagedAccount(result);
                });
            }).show();
    }

    private void setManagedBusy(boolean busy) {
        managedBusy = busy;
        importAccountFile.setEnabled(!busy);
        pasteAccount.setEnabled(!busy);
        refreshManaged.setEnabled(false);
        clearManaged.setEnabled(false);
    }

    private void refreshManagedAccount() {
        if (!resumed || managedBusy) return;
        CompanionService.managedAccountStatus(this, result -> {
            if (resumed && !managedBusy) showManagedAccount(result);
        });
    }

    private void showManagedAccount(String result) {
        handler.removeCallbacks(checkManaged);
        boolean running = CompanionService.isRunningLikeState(CompanionService.state);
        clearManaged.setEnabled(!"empty".equals(result));
        refreshManaged.setEnabled(running && !"empty".equals(result) && !"verifying".equals(result) && !"mock_ready".equals(result));
        boolean deviceBound = CompanionService.isManagedDeviceBound();
        String boundSuffix = deviceBound
            ? "\n提示：当前为设备绑定会话（含 __Secure-1PSIDRTS），约 2 小时后可能失效，失效后重新导入即可。"
            : "";
        switch (result) {
            case "empty":
                managedView.setText("尚未导入账户。请导入本人 Google AI Studio 的 Cookie 或会话文件。");
                break;
            case "saved":
                managedView.setText("账户材料已加密保存，启动服务后自动在线验证并获取真实模型。" + boundSuffix);
                break;
            case "stored_offline":
                managedView.setText("会话格式已检查并加密保存。启动服务后将自动在线验证。" + boundSuffix);
                break;
            case "verifying":
                managedView.setText("正在在线验证 Google 账户并获取真实模型列表…" + boundSuffix);
                handler.postDelayed(checkManaged, 1200);
                break;
            case "online_ready":
                managedView.setText("账户已在线就绪（已获取 " + CompanionService.managedModelCount()
                    + " 个真实模型）。请在酒馆刷新模型并选择真实模型聊天。" + boundSuffix);
                handler.postDelayed(checkManaged, 2000);
                break;
            case "mock_ready":
                managedView.setText("虚拟会话已就绪。刷新酒馆模型，选择 ais-account-mock。");
                handler.postDelayed(checkManaged, 1500);
                break;
            case "expired":
                managedView.setText("账户登录状态已失效或已过期。请重新导入最新的 Cookie 或会话文件。"
                    + (deviceBound ? "\n（设备绑定会话通常约 2 小时后到期，属正常现象。）" : ""));
                break;
            case "restricted":
                managedView.setText("当前 Google 账户被 AI Studio 限制访问，请检查账户状态或更换账户。");
                break;
            case "network_error":
                managedView.setText("在线验证失败（网络或代理异常）。请检查网络后点击「验证 / 刷新模型」。" + boundSuffix);
                break;
            case "rate_limited":
                managedView.setText("账户达到上游请求限制，请稍后重试。");
                break;
            case "runtime_error":
                managedView.setText("账户运行时异常，请查看诊断。");
                break;
            case "clear_failed":
                managedView.setText("生成会话已撤销。未能删除本机记录，请重试清除。");
                break;
            default:
                managedView.setText("无法恢复账户材料。可以重新导入或清除记录。");
                break;
        }
    }

    private void account(CompanionService.AccountAction action) {
        signInButton.setEnabled(false);
        clearAccountButton.setEnabled(false);
        CompanionService.account(this, action, session -> {
            if (!resumed) return;
            handler.removeCallbacks(checkExpiry);
            signInButton.setEnabled(true);
            clearAccountButton.setEnabled(session.state != AccountVault.State.SIGNED_OUT);
            switch (session.state) {
                case ACTIVE:
                    accountView.setText("测试会话有效至 " + DateFormat.getDateTimeInstance().format(new Date(session.expiresAt))
                        + "。在酒馆刷新模型，选择 ais-session-fixture。");
                    handler.postDelayed(checkExpiry, Math.max(1, session.expiresAt - System.currentTimeMillis()));
                    break;
                case EXPIRED:
                    accountView.setText("测试会话已失效，请重新登录。");
                    break;
                case UNAVAILABLE:
                    accountView.setText("无法读取或保存测试会话。请清除认证数据后重试。");
                    break;
                default:
                    accountView.setText("未登录测试账户");
                    if (action == CompanionService.AccountAction.CLEAR) toast("已清除认证数据");
            }
        });
    }

    private void diagnostics(boolean export) {
        CompanionService.diagnostics(this, report -> {
            if (!resumed || isFinishing()) return;
            if (report == null) {
                toast("无法读取诊断，请重试。");
                return;
            }
            if (export) {
                try {
                    pendingReport = report.toString(2) + "\n";
                    Intent picker = new Intent(Intent.ACTION_CREATE_DOCUMENT)
                        .addCategory(Intent.CATEGORY_OPENABLE).setType("application/json")
                        .putExtra(Intent.EXTRA_TITLE, "ais-diagnostics.json");
                    startActivityForResult(picker, EXPORT);
                } catch (JSONException | android.content.ActivityNotFoundException e) {
                    pendingReport = null;
                    toast("无法打开文件保存界面。");
                }
                return;
            }
            new AlertDialog.Builder(this).setTitle("本机诊断")
                .setMessage(reportSummary(report)).setPositiveButton("关闭", null).show();
        });
    }

    private static String reportSummary(JSONObject report) {
        String path = report.optString("request_path", "none");
        if ("mag-client-spidermonkey-online".equals(path)) path = "Mag Client + SpiderMonkey（在线传输）";
        else if ("mag-client-spidermonkey-fixture".equals(path)) path = "Mag Client.Generate（离线夹具传输）";
        else if ("mag-receive-fixture".equals(path)) path = "Mag 接收侧解码夹具";
        else if ("none".equals(path)) path = "尚无生成请求";
        String mode = "online".equals(report.optString("mode")) ? "在线服务" : "离线夹具";
        return "设备 ABI：" + report.optJSONArray("android_supported_abis") +
            "\n核心 ABI：" + report.optString("abi") +
            "\n核心版本：" + report.optString("core_version") +
            "\nSpiderMonkey：" + report.optString("spidermonkey") +
            "\n运行模式：" + mode +
            "\n本机账户：" + report.optString("account_state", "empty") +
            "（在线模型 " + report.optInt("online_models", 0) +
            (report.optBoolean("account_device_bound", false) ? " · 设备绑定" : "") + "）" +
            "\n核心测试会话：" + (report.optBoolean("fixture_session_active") ? "有效" : "未启用") +
            "\n服务状态：" + CompanionService.status +
            "\n生成路径：" + path +
            "\n成功 " + report.optLong("successful") + " · 失败 " + report.optLong("failed") +
            " · 已取消 " + report.optLong("cancelled") +
            "\n最近错误：" + (report.optString("last_error").isEmpty() ? "无" : report.optString("last_error")) +
            "\n资源回收：" + report.optString("cleanup");
    }

    private void command(String action) {
        try {
            if (CompanionService.STOP.equals(action)) CompanionService.requestStop(this);
            else startForegroundService(new Intent(this, CompanionService.class).setAction(action));
        }
        catch (IllegalStateException | SecurityException e) { toast("Android 拒绝了服务操作，请在应用前台重试。"); }
    }

    private void toast(String message) { Toast.makeText(this, message, Toast.LENGTH_SHORT).show(); }

    private int dp(int value) { return Math.round(value * getResources().getDisplayMetrics().density); }

    private void copyToClipboard(String label, String value, boolean sensitive) {
        ClipData clip = ClipData.newPlainText(label, value);
        if (sensitive) {
            PersistableBundle flags = new PersistableBundle();
            flags.putBoolean("android.content.extra.IS_SENSITIVE", true);
            flags.putInt("aisCopyVersion", ++copyVersion);
            clip.getDescription().setExtras(flags);
            pairingCopiedAt = SystemClock.elapsedRealtime();
            pendingClipboardClear = true;
            flushPendingClipboardClear();
        }
        getSystemService(ClipboardManager.class).setPrimaryClip(clip);
    }

    private final Runnable finishClipboardClear = this::flushPendingClipboardClear;

    private void flushPendingClipboardClear() {
        handler.removeCallbacks(finishClipboardClear);
        if (!pendingClipboardClear || !resumed || !hasWindowFocus()) return;
        long remaining = 60000 - (SystemClock.elapsedRealtime() - pairingCopiedAt);
        if (remaining > 0) handler.postDelayed(finishClipboardClear, remaining);
        else clearPairingClipboard(copyVersion);
    }

    private void clearPairingClipboard() {
        pendingClipboardClear = false;
        clearPairingClipboard(0);
    }

    private void clearPairingClipboard(int version) {
        pendingClipboardClear = false;
        ClipboardManager clipboard = getSystemService(ClipboardManager.class);
        android.content.ClipDescription description = clipboard.getPrimaryClipDescription();
        if (description == null || !"AIS 配对密钥".contentEquals(description.getLabel())) return;
        if (version != 0 && (description.getExtras() == null || description.getExtras().getInt("aisCopyVersion") != version)) return;
        if (Build.VERSION.SDK_INT >= 28) clipboard.clearPrimaryClip();
        else clipboard.setPrimaryClip(ClipData.newPlainText("", ""));
    }

    private TextView addText(LinearLayout content, String text, int size) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(size);
        view.setPadding(0, 0, 0, dp(8));
        content.addView(view, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        return view;
    }

    private Button addButton(LinearLayout content, String text, Runnable action) {
        Button button = new Button(this);
        button.setText(text);
        button.setOnClickListener(view -> action.run());
        content.addView(button);
        return button;
    }
}
