package app.ais.local.companion;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.os.IBinder;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class CompanionService extends Service {
    static final String START = "start";
    static final String STOP = "stop";
    static final String FORGET = "forget";
    private static final String CHANNEL = "ais-companion";
    private static final ExecutorService WORKER = Executors.newSingleThreadExecutor();
    static volatile String status = "服务已停止";
    private static boolean loaded;
    private volatile boolean destroyed;

    private static native int startNative(String key);
    private static native void stopNative();

    @Override public void onCreate() {
        super.onCreate();
        getSystemService(NotificationManager.class).createNotificationChannel(
            new NotificationChannel(CHANNEL, "AIS 本地服务", NotificationManager.IMPORTANCE_LOW));
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        final String action = intent == null ? STOP : intent.getAction();
        startForeground(41891, notification());
        WORKER.execute(() -> {
            if (destroyed) return;
            if (START.equals(action)) {
                status = "正在启动离线核心…";
                try {
                    if (!loaded) {
                        System.loadLibrary("ais");
                        loaded = true;
                    }
                    if (startNative(PairingVault.getOrCreate(this)) != 0) {
                        throw new IllegalStateException("Native start failed");
                    }
                    status = "离线服务运行中";
                    return;
                } catch (Exception | LinkageError e) {
                    status = "启动失败。检查本地端口是否占用，或重置配对密钥。";
                }
            } else {
                if (loaded) stopNative();
                status = "服务已停止";
                if (FORGET.equals(action)) {
                    try {
                        PairingVault.remove(this);
                        status = "配对密钥已删除";
                    } catch (Exception e) {
                        status = "配对密钥删除失败";
                    }
                }
            }
            stopSelf(startId);
        });
        return START_NOT_STICKY;
    }

    private Notification notification() {
        int immutable = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), immutable);
        PendingIntent stop = PendingIntent.getService(this, 1,
            new Intent(this, CompanionService.class).setAction(STOP), immutable);
        return new Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_dialog_info)
            .setContentTitle("AIS 本地伴侣").setContentText("离线开发服务")
            .setContentIntent(open).setOngoing(true)
            .addAction(new Notification.Action.Builder(null, "停止", stop).build())
            .build();
    }

    @Override public void onDestroy() {
        destroyed = true;
        WORKER.execute(() -> { if (loaded) stopNative(); });
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }
}
