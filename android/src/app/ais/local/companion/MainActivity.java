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
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import java.text.DateFormat;
import java.util.Date;
import org.json.JSONException;
import org.json.JSONObject;

public final class MainActivity extends Activity {
    private static final String ENDPOINT = "http://127.0.0.1:41891/v1";
    private static final String PROBE = "Mag 接收侧夹具";
    private static final int NOTIFICATIONS = 1;
    private static final int EXPORT = 2;
    private TextView statusView;
    private TextView accountView;
    private Button startButton;
    private Button stopButton;
    private Button signInButton;
    private Button clearAccountButton;
    private boolean resumed;
    private static int copyVersion;
    private String pendingReport;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Runnable showStatus = this::updateServiceStatus;
    private final Runnable checkExpiry = () -> account(CompanionService.AccountAction.READ);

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
        addText(content, "0.3.0 账户联调版 · " + PROBE, 16);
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
        addText(content, ENDPOINT, 16).setTextIsSelectable(true);
        addText(content, "在 SillyTavern 或 TauriTavern 选择 Custom (OpenAI-compatible)，填入地址和配对密钥，选择 ais-offline。", 15);
        addButton(content, "复制 API 地址", () -> {
            copyToClipboard("AIS 本地端点", ENDPOINT, false);
            toast("已复制 API 地址");
        });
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

    @Override public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (request == NOTIFICATIONS) command(CompanionService.START);
    }

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        CompanionService.listen(showStatus);
        updateServiceStatus();
        account(CompanionService.AccountAction.READ);
    }

    @Override protected void onPause() {
        resumed = false;
        CompanionService.unlisten(showStatus);
        handler.removeCallbacks(checkExpiry);
        super.onPause();
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        if (pendingReport != null) state.putString("report", pendingReport);
    }

    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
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
        boolean running = "running".equals(state);
        if ("stopped".equals(state) && CompanionService.wasRunning(this)) {
            statusView.setText("上次服务已结束。点击启动可恢复连接。");
        } else {
            statusView.setText(CompanionService.status);
        }
        startButton.setEnabled(!busy && !running);
        stopButton.setEnabled(running || "starting".equals(state));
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
        if ("mag-client-spidermonkey-fixture".equals(path)) path = "Mag Client.Generate（离线夹具传输）";
        else if ("mag-receive-fixture".equals(path)) path = "Mag 接收侧解码夹具";
        else if ("none".equals(path)) path = "尚无生成请求";
        return "设备 ABI：" + report.optJSONArray("android_supported_abis") +
            "\n核心 ABI：" + report.optString("abi") +
            "\n核心版本：" + report.optString("core_version") +
            "\nSpiderMonkey：" + report.optString("spidermonkey") +
            "\n运行模式：离线夹具" +
            "\n核心测试会话：" + (report.optBoolean("fixture_session_active") ? "有效" : "未启用") +
            "\n服务状态：" + CompanionService.status +
            "\n生成路径：" + path +
            "\n成功 " + report.optLong("successful") + " · 失败 " + report.optLong("failed") +
            " · 已取消 " + report.optLong("cancelled") +
            "\n最近错误：" + (report.optString("last_error").isEmpty() ? "无" : report.optString("last_error")) +
            "\n资源回收：" + report.optString("cleanup");
    }

    private void command(String action) {
        try { startForegroundService(new Intent(this, CompanionService.class).setAction(action)); }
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
            int version = copyVersion;
            handler.postDelayed(() -> { if (version == copyVersion) clearPairingClipboard(version); }, 60000);
        }
        getSystemService(ClipboardManager.class).setPrimaryClip(clip);
    }

    private void clearPairingClipboard() {
        clearPairingClipboard(0);
    }

    private void clearPairingClipboard(int version) {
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
