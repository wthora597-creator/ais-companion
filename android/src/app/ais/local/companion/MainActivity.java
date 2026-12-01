package app.ais.local.companion;

import android.Manifest;
import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.PersistableBundle;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private static final String ENDPOINT = "http://127.0.0.1:41891/v1";
    private static final String PROBE = "Mag 接收侧夹具";
    private TextView statusView;
    private int copyVersion;
    private final Handler handler = new Handler();
    private final Runnable showStatus = new Runnable() {
        @Override public void run() {
            statusView.setText(CompanionService.status);
            handler.postDelayed(this, 500);
        }
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        int margin = Math.round(24 * getResources().getDisplayMetrics().density);
        content.setPadding(margin, margin, margin, margin);
        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.addView(content);
        setContentView(scroll);
        addText(content, "AIS 本地伴侣", 28);
        addText(content, "离线原型 · " + PROBE, 16);
        statusView = addText(content, "", 17);
        addText(content, ENDPOINT, 16).setTextIsSelectable(true);
        addText(content, "本机 SillyTavern 或 TauriTavern：选择 Custom (OpenAI-compatible)，填入端点与配对密钥，选择 ais-offline。", 15);
        addButton(content, "启动服务", () -> {
            if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, 1);
            } else {
                command(CompanionService.START);
            }
        });
        addButton(content, "停止服务", () -> command(CompanionService.STOP));
        addButton(content, "复制端点", () -> copyToClipboard("AIS 本地端点", ENDPOINT, false));
        addButton(content, "复制配对密钥", () -> {
            try { copyToClipboard("AIS 配对密钥", PairingVault.getOrCreate(this), true); }
            catch (Exception e) { CompanionService.status = "无法读取密钥。请先重置配对密钥。"; }
        });
        addButton(content, "删除配对密钥并停止", () -> {
            clearPairingClipboard();
            command(CompanionService.FORGET);
        });
    }

    @Override public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (request == 1) command(CompanionService.START);
    }

    @Override protected void onResume() {
        super.onResume();
        handler.post(showStatus);
    }

    @Override protected void onPause() {
        handler.removeCallbacks(showStatus);
        super.onPause();
    }

    private void command(String action) {
        try { startForegroundService(new Intent(this, CompanionService.class).setAction(action)); }
        catch (IllegalStateException | SecurityException e) { CompanionService.status = "Android 拒绝了服务操作，请在应用前台重试。"; }
    }

    private void copyToClipboard(String label, String value, boolean sensitive) {
        ClipData clip = ClipData.newPlainText(label, value);
        if (sensitive) {
            PersistableBundle flags = new PersistableBundle();
            flags.putBoolean("android.content.extra.IS_SENSITIVE", true);
            flags.putInt("aisCopyVersion", ++copyVersion);
            clip.getDescription().setExtras(flags);
            int version = copyVersion;
            handler.postDelayed(() -> { if (version == copyVersion) clearPairingClipboard(); }, 60000);
        }
        getSystemService(ClipboardManager.class).setPrimaryClip(clip);
    }

    private void clearPairingClipboard() {
        ClipboardManager clipboard = getSystemService(ClipboardManager.class);
        android.content.ClipDescription description = clipboard.getPrimaryClipDescription();
        if (description == null || !"AIS 配对密钥".contentEquals(description.getLabel())) return;
        if (Build.VERSION.SDK_INT >= 28) clipboard.clearPrimaryClip();
        else clipboard.setPrimaryClip(ClipData.newPlainText("", ""));
    }

    private TextView addText(LinearLayout content, String text, int size) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(size);
        view.setPadding(0, 0, 0, 12);
        content.addView(view, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        return view;
    }

    private void addButton(LinearLayout content, String text, Runnable action) {
        Button button = new Button(this);
        button.setText(text);
        button.setOnClickListener(view -> action.run());
        content.addView(button);
    }
}
